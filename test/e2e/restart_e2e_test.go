//go:build e2e

package e2e

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/govengers/livewire"
	batchv1 "k8s.io/api/batch/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	"github.com/go-cryo/cryo/internal/controller"
	"github.com/go-cryo/cryo/internal/model"
)

// TestE2E_ARestartAdoptsTheRunsInFlight kills a controller while two runs are in flight and starts a new
// one: the run still going is adopted (no second worker, a trigger answers 409) and seen through to
// Succeeded with its staging PVC deleted; the run that failed while no controller watched gets its run
// error after the restart. The controllers run in a namespace of their own, without logins, so the
// suite's controller and session stay untouched.
func TestE2E_ARestartAdoptsTheRunsInFlight(t *testing.T) {
	namespace := "cryo-e2e-restart-" + uuid.NewString()[:8]
	if err := createNamespace(t.Context(), namespace); err != nil {
		t.Fatalf("creating namespace %s: %v", namespace, err)
	}
	t.Cleanup(func() { deleteNamespace(context.Background(), namespace) })
	ctx := context.WithoutCancel(t.Context()) // the controllers outlive t.Context() until the cleanups
	client := &http.Client{Timeout: 30 * time.Second, Transport: idempotentWrites{next: http.DefaultTransport}}

	first, err := startController(ctx, "restart-first", namespace)
	if err != nil {
		t.Fatalf("starting the first controller: %v", err)
	}
	t.Cleanup(func() { _ = first.command.Process.Kill() }) // killed by the test already unless it failed before
	// RustFS runs in the suite's namespace; the workers of this namespace reach it by its full name.
	rustfs := "http://rustfs." + testNamespace + ".svc:9000"
	mustPost(t, client, first.url+"/api/v1/hosts", controller.CreateHostPayload{
		Name: "restart-host", Namespace: namespace, BaseURL: "s3:" + rustfs + "/cryo-repo",
		AWSAccessKeyID: "rustfsadmin", AWSSecretAccessKey: "rustfsadmin",
	})
	mustPost(t, client, first.url+"/api/v1/repositories", controller.CreateResticRepositoryPayload{
		Name: "restart-repo", Namespace: namespace, HostRef: namespace + "/restart-host",
		Path: "restart-e2e-" + namespace, ResticPassword: "e2e-test-password",
	})
	job := func(name string) controller.CreateBackupJobPayload {
		return controller.CreateBackupJobPayload{
			Name: name, Namespace: namespace, Type: model.BackupJobTypeS3, Schedule: "0 0 1 1 *",
			RepositoryRef: namespace + "/restart-repo",
			S3:            &controller.S3ConfigPayload{Endpoint: rustfs, Bucket: "test-source", AccessKey: "rustfsadmin", SecretKey: "rustfsadmin"},
		}
	}
	mustPost(t, client, first.url+"/api/v1/backupjobs", job("going"))
	doomed := job("doomed")
	doomed.DeadlineSeconds = new(int64(1)) // fails while no controller watches
	mustPost(t, client, first.url+"/api/v1/backupjobs", doomed)

	going := mustTrigger(t, client, first.url, namespace, "going")
	failing := mustTrigger(t, client, first.url, namespace, "doomed")
	waitForWorkerJob(t, namespace, going.Name)
	// Suspended, the worker does not run until the new controller is up: the run is in flight throughout.
	patchJob(t, namespace, going.Name, `{"spec":{"suspend":true}}`)
	waitForWorkerJob(t, namespace, failing.Name)

	if err := first.command.Process.Kill(); err != nil {
		t.Fatalf("killing the first controller: %v", err)
	}
	if err := <-first.exited; err == nil {
		t.Fatal("the killed controller exited cleanly")
	}
	waitForJobFailed(t, namespace, failing.Name)

	second, err := startController(ctx, "restart-second", namespace)
	if err != nil {
		t.Fatalf("starting the second controller: %v", err)
	}
	t.Cleanup(func() {
		if err := second.stop(); err != nil {
			t.Errorf("stopping the second controller: %v", err)
		}
	})
	waitForLog(t, second.logPath, "backup.recover")

	if status, answer := trigger(t, client, fmt.Sprintf("%s/api/v1/backupjobs/%s/going/trigger", second.url, namespace)); status != http.StatusConflict {
		t.Fatalf("trigger beside the adopted run answered %d: %s, want 409", status, answer)
	}

	// The run that failed meanwhile carries its error now, as if its controller had seen it.
	waitFor(t, "the doomed run's error", time.Minute, func() bool {
		worker, err := clientSet.BatchV1().Jobs(namespace).Get(t.Context(), failing.Name, metav1.GetOptions{})
		message := worker.Annotations["go-cryo.github.com/run-error"]
		return err == nil && strings.Contains(message, "before a controller restart") && strings.Contains(message, "deadline")
	})

	patchJob(t, namespace, going.Name, `{"spec":{"suspend":false}}`)
	runsURL := fmt.Sprintf("%s/api/v1/backupjobs/%s/going/runs", second.url, namespace)
	waitFor(t, "the adopted run to end", 5*time.Minute, func() bool {
		status := runStatus(t, client, runsURL, going.Name)
		return status == model.BackupRunStatusSucceeded || status == model.BackupRunStatusFailed
	})
	if status := runStatus(t, client, runsURL, going.Name); status != model.BackupRunStatusSucceeded {
		t.Fatalf("the adopted run ended %s, want Succeeded (log: %s)", status, second.logPath)
	}
	waitFor(t, "the adopted run's staging PVC deleted", time.Minute, func() bool {
		_, err := clientSet.CoreV1().PersistentVolumeClaims(namespace).Get(t.Context(), going.Name+"-staging", metav1.GetOptions{})
		return apierrors.IsNotFound(err)
	})
	workers, err := clientSet.BatchV1().Jobs(namespace).List(t.Context(), metav1.ListOptions{LabelSelector: "go-cryo.github.com/backup-job=going"})
	if err != nil || len(workers.Items) != 1 {
		t.Fatalf("worker Jobs of going: %v, %v; want only the adopted one", workers, err)
	}
	pods, err := clientSet.CoreV1().Pods(namespace).List(t.Context(), metav1.ListOptions{LabelSelector: "job-name=" + going.Name})
	if err != nil || len(pods.Items) != 0 {
		t.Errorf("pods of the adopted run: %d, %v; want them deleted", len(pods.Items), err)
	}
}

func mustPost(t *testing.T, client *http.Client, url string, payload any) {
	t.Helper()
	if status, answer := post(t, client, url, payload); status != http.StatusCreated {
		t.Fatalf("POST %s answered %d: %s, want 201", url, status, answer)
	}
}

func mustTrigger(t *testing.T, client *http.Client, baseURL, namespace, jobName string) controller.BackupRunItem {
	t.Helper()
	status, answer := trigger(t, client, fmt.Sprintf("%s/api/v1/backupjobs/%s/%s/trigger", baseURL, namespace, jobName))
	if status != http.StatusAccepted {
		t.Fatalf("trigger of %s answered %d: %s, want 202", jobName, status, answer)
	}
	var run controller.BackupRunItem
	decodeJSON(t, answer, &run)
	return run
}

// trigger posts a trigger without a body, as the UI does.
func trigger(t *testing.T, client *http.Client, url string) (int, []byte) {
	t.Helper()
	request, err := http.NewRequestWithContext(t.Context(), http.MethodPost, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	return send(t, client, request)
}

// runStatus is the status of the run runName in the runs list at runsURL, empty while it is not listed.
func runStatus(t *testing.T, client *http.Client, runsURL, runName string) model.BackupRunStatus {
	t.Helper()
	_, answer := get(t, client, runsURL)
	var runs livewire.ListResponse[controller.BackupRunItem]
	if err := json.Unmarshal(answer, &runs); err != nil {
		t.Fatalf("decoding the runs at %s: %v", runsURL, err)
	}
	for _, run := range runs.Items {
		if run.Name == runName {
			return run.Status
		}
	}
	return ""
}

func waitForWorkerJob(t *testing.T, namespace, name string) {
	t.Helper()
	waitFor(t, "worker Job "+name, time.Minute, func() bool {
		_, err := clientSet.BatchV1().Jobs(namespace).Get(t.Context(), name, metav1.GetOptions{})
		return err == nil
	})
}

func waitForJobFailed(t *testing.T, namespace, name string) {
	t.Helper()
	waitFor(t, "worker Job "+name+" to fail", 2*time.Minute, func() bool {
		job, err := clientSet.BatchV1().Jobs(namespace).Get(t.Context(), name, metav1.GetOptions{})
		if err != nil {
			return false
		}
		for _, condition := range job.Status.Conditions {
			if condition.Type == batchv1.JobFailed && condition.Status == "True" {
				return true
			}
		}
		return false
	})
}

func patchJob(t *testing.T, namespace, name, patch string) {
	t.Helper()
	if _, err := clientSet.BatchV1().Jobs(namespace).Patch(t.Context(), name, types.MergePatchType, []byte(patch), metav1.PatchOptions{}); err != nil {
		t.Fatalf("patching worker Job %s with %s: %v", name, patch, err)
	}
}

func waitForLog(t *testing.T, path, text string) {
	t.Helper()
	waitFor(t, text+" in "+path, time.Minute, func() bool {
		content, err := os.ReadFile(path) //nolint:gosec // G304: the suite's own controller log
		return err == nil && strings.Contains(string(content), text)
	})
}

func waitFor(t *testing.T, what string, timeout time.Duration, condition func() bool) {
	t.Helper()
	for deadline := time.Now().Add(timeout); !condition(); time.Sleep(time.Second) {
		if time.Now().After(deadline) {
			t.Fatalf("timed out after %s waiting for %s", timeout, what)
		}
	}
}
