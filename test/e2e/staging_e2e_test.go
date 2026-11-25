//go:build e2e

package e2e

import (
	"encoding/json"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"github.com/govengers/livewire"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/watch"

	cryokubernetes "github.com/go-cryo/cryo/internal/kubernetes"
	"github.com/go-cryo/cryo/internal/model"
)

const emptyDirSize = "64Mi"

func TestE2E_BackupExecution_S3EmptyDirStaging(t *testing.T) {
	hostName := "e2e-emptydir-host"
	repositoryName := "e2e-emptydir-repo"
	jobName := "e2e-emptydir-job"

	createHost(t, hostName)
	defer deleteResource(t, "hosts", testNamespace, hostName)
	createRepository(t, repositoryName, hostName, "s3-emptydir-e2e")
	defer deleteResource(t, "repositories", testNamespace, repositoryName)

	job := s3Job(jobName, repositoryName)
	job.S3.StagingVolume = model.StagingVolumeEmptyDir
	job.S3.StagingSize = emptyDirSize
	createBackupJob(t, job)
	defer deleteResource(t, "backupjobs", testNamespace, jobName)

	stagingClaimsCreated := watchStagingClaims(t)
	run := triggerBackup(t, jobName)
	waitForBackupRunSucceeded(t, jobName, run.Name, 5*time.Minute)

	if created := stagingClaimsCreated.Load(); created != 0 {
		t.Fatalf("an emptyDir run created %d staging PVCs, want none", created)
	}
	worker, err := clientSet.BatchV1().Jobs(testNamespace).Get(t.Context(), run.Name, metav1.GetOptions{})
	if err != nil {
		t.Fatalf("reading the worker Job %s: %v", run.Name, err)
	}
	podSpec := worker.Spec.Template.Spec
	assertEmptyDirStaging(t, podSpec.Volumes)
	request := podSpec.Containers[0].Resources.Requests[corev1.ResourceEphemeralStorage]
	if request.Cmp(resource.MustParse(emptyDirSize)) != 0 {
		t.Fatalf("worker requests ephemeral-storage %s, want %s", request.String(), emptyDirSize)
	}
}

// watchStagingClaims counts the staging PVCs created in the test namespace from now until the test ends.
func watchStagingClaims(t *testing.T) *atomic.Int32 {
	t.Helper()
	claims := clientSet.CoreV1().PersistentVolumeClaims(testNamespace)
	selector := cryokubernetes.LabelStaging + "=true"
	existing, err := claims.List(t.Context(), metav1.ListOptions{LabelSelector: selector})
	if err != nil {
		t.Fatalf("listing staging PVCs: %v", err)
	}
	watcher, err := claims.Watch(t.Context(), metav1.ListOptions{LabelSelector: selector, ResourceVersion: existing.ResourceVersion})
	if err != nil {
		t.Fatalf("watching staging PVCs: %v", err)
	}
	t.Cleanup(watcher.Stop)
	var created atomic.Int32
	go func() {
		for event := range watcher.ResultChan() {
			if event.Type == watch.Added {
				created.Add(1)
			}
		}
	}()
	return &created
}

func assertEmptyDirStaging(t *testing.T, volumes []corev1.Volume) {
	t.Helper()
	for _, volume := range volumes {
		if volume.Name != "staging" {
			continue
		}
		if volume.EmptyDir == nil || volume.PersistentVolumeClaim != nil {
			t.Fatalf("staging volume is %+v, want an emptyDir", volume.VolumeSource)
		}
		if volume.EmptyDir.SizeLimit == nil || volume.EmptyDir.SizeLimit.Cmp(resource.MustParse(emptyDirSize)) != 0 {
			t.Fatalf("staging emptyDir sizeLimit is %v, want %s", volume.EmptyDir.SizeLimit, emptyDirSize)
		}
		return
	}
	t.Fatalf("worker pod has no staging volume: %+v", volumes)
}

func TestE2E_EmptyDirWithStagingStorageClassIsRefused(t *testing.T) {
	job := s3Job("e2e-emptydir-refused", "e2e-unused-repo")
	job.S3.StagingVolume = model.StagingVolumeEmptyDir
	job.S3.StagingStorageClassName = "csi-hostpath-sc"
	status, answer := post(t, authClient, serverURL+"/api/v1/backupjobs", job)
	if status != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d: %s", status, answer)
	}
	var refusal livewire.ErrorBody
	if err := json.Unmarshal(answer, &refusal); err != nil {
		t.Fatalf("decoding the refusal %s: %v", answer, err)
	}
	if _, named := refusal.Fields["s3.stagingStorageClassName"]; !named {
		t.Fatalf("refusal %s does not name s3.stagingStorageClassName", answer)
	}
}
