//go:build e2e

package e2e

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/go-cryo/cryo/internal/controller"
	"github.com/go-cryo/cryo/internal/model"
	"github.com/google/uuid"
	"github.com/govengers/livewire"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// applyManifest applies a YAML manifest file to the test namespace using kubectl.
func applyManifest(ctx context.Context, path string) error {
	command := exec.CommandContext(ctx, "kubectl", "apply", "-f", path, "-n", testNamespace)
	output, err := command.CombinedOutput()
	if err != nil {
		return fmt.Errorf("kubectl apply %s: %s: %w", path, string(output), err)
	}
	return nil
}

// waitForDeploymentReady polls until a Deployment has at least one available replica.
func waitForDeploymentReady(ctx context.Context, name string, timeout time.Duration) error {
	deadline := time.After(timeout)
	ticker := time.NewTicker(3 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-deadline:
			return fmt.Errorf("timeout waiting for deployment %s/%s to be ready", testNamespace, name)
		case <-ticker.C:
			deployment, err := clientSet.AppsV1().Deployments(testNamespace).Get(ctx, name, metav1.GetOptions{})
			if err != nil {
				continue
			}
			if deployment.Status.AvailableReplicas > 0 {
				return nil
			}
		}
	}
}

// waitForJobComplete polls until a K8s Job completes (succeeded or failed).
func waitForJobComplete(ctx context.Context, name string, timeout time.Duration) error {
	deadline := time.After(timeout)
	ticker := time.NewTicker(3 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-deadline:
			return jobTimeoutError(ctx, name)
		case <-ticker.C:
			job, err := clientSet.BatchV1().Jobs(testNamespace).Get(ctx, name, metav1.GetOptions{})
			if err != nil {
				continue
			}
			if done, err := jobDone(job); done {
				return err
			}
		}
	}
}

// jobDone reports whether the Job reached a final condition and, if it failed, why.
func jobDone(job *batchv1.Job) (bool, error) {
	for _, condition := range job.Status.Conditions {
		if condition.Type == batchv1.JobComplete && condition.Status == corev1.ConditionTrue {
			return true, nil
		}
		if condition.Type == batchv1.JobFailed && condition.Status == corev1.ConditionTrue {
			return true, fmt.Errorf("job %s failed: %s", job.Name, condition.Message)
		}
	}
	return false, nil
}

// jobTimeoutError names the waiting container of the Job's pods, if any, for debugging.
func jobTimeoutError(ctx context.Context, name string) error {
	pods, err := clientSet.CoreV1().Pods(testNamespace).List(ctx, metav1.ListOptions{LabelSelector: "job-name=" + name})
	if err == nil {
		for _, pod := range pods.Items {
			for _, status := range pod.Status.ContainerStatuses {
				if status.State.Waiting != nil {
					return fmt.Errorf("timeout waiting for job %s: pod %s container %s waiting: %s (%s)",
						name, pod.Name, status.Name, status.State.Waiting.Reason, status.State.Waiting.Message)
				}
			}
		}
	}
	return fmt.Errorf("timeout waiting for job %s/%s to complete", testNamespace, name)
}

// seedRustFS creates the buckets needed for testing (restic repository backend
// + S3 backup source) and uploads test data. The MinIO client (mc) speaks plain
// S3 and works against RustFS unchanged.
func seedRustFS(ctx context.Context) error {
	var backoffLimit int32 = 2
	job := &batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "rustfs-setup",
			Namespace: testNamespace,
		},
		Spec: batchv1.JobSpec{
			BackoffLimit: &backoffLimit,
			Template: corev1.PodTemplateSpec{
				Spec: corev1.PodSpec{
					RestartPolicy: corev1.RestartPolicyNever,
					Containers: []corev1.Container{
						{
							Name: "setup",
							// The cryo S3 backup image ships mc (MinIO no longer publishes it).
							Image:   s3Image(),
							Command: []string{"/bin/sh", "-c"},
							Args: []string{
								"until mc alias set rfs http://rustfs:9000 rustfsadmin rustfsadmin; do echo waiting for rustfs; sleep 2; done && " +
									"mc mb --ignore-existing rfs/cryo-repo && " +
									"mc mb --ignore-existing rfs/test-source && " +
									"echo 'test data for s3 backup' > /tmp/test-file.txt && " +
									"mc cp /tmp/test-file.txt rfs/test-source/test-file.txt",
							},
						},
					},
				},
			},
		},
	}

	_, err := clientSet.BatchV1().Jobs(testNamespace).Create(ctx, job, metav1.CreateOptions{})
	if err != nil {
		return fmt.Errorf("creating rustfs setup job: %w", err)
	}
	return waitForJobComplete(ctx, "rustfs-setup", 3*time.Minute)
}

// seedPostgres creates test tables and data in PostgreSQL.
func seedPostgres(ctx context.Context) error {
	var backoffLimit int32 = 0
	job := &batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "postgres-setup",
			Namespace: testNamespace,
		},
		Spec: batchv1.JobSpec{
			BackoffLimit: &backoffLimit,
			Template: corev1.PodTemplateSpec{
				Spec: corev1.PodSpec{
					RestartPolicy: corev1.RestartPolicyNever,
					Containers: []corev1.Container{
						{
							Name:  "setup",
							Image: "postgres:16-alpine",
							Env: []corev1.EnvVar{
								{Name: "PGPASSWORD", Value: "testpass"},
							},
							Command: []string{"/bin/sh", "-c"},
							Args: []string{
								"psql -h postgres -U testuser -d testdb -c " +
									"\"CREATE TABLE IF NOT EXISTS e2e_test (id serial PRIMARY KEY, data text); " +
									"INSERT INTO e2e_test (data) VALUES ('row1'), ('row2'), ('row3');\"",
							},
						},
					},
				},
			},
		},
	}

	_, err := clientSet.BatchV1().Jobs(testNamespace).Create(ctx, job, metav1.CreateOptions{})
	if err != nil {
		return fmt.Errorf("creating postgres setup job: %w", err)
	}
	return waitForJobComplete(ctx, "postgres-setup", 3*time.Minute)
}

// seedTestPVC writes test files into the test-data PVC.
func seedTestPVC(ctx context.Context) error {
	var backoffLimit int32 = 0
	job := &batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "pvc-setup",
			Namespace: testNamespace,
		},
		Spec: batchv1.JobSpec{
			BackoffLimit: &backoffLimit,
			Template: corev1.PodTemplateSpec{
				Spec: corev1.PodSpec{
					RestartPolicy: corev1.RestartPolicyNever,
					Containers: []corev1.Container{
						{
							Name:    "setup",
							Image:   "alpine:3.20",
							Command: []string{"/bin/sh", "-c"},
							Args: []string{
								"mkdir -p /data/subdir && " +
									"echo 'test file 1' > /data/file1.txt && " +
									"echo 'test file 2' > /data/file2.txt && " +
									"echo 'nested file' > /data/subdir/nested.txt && " +
									// Only its owner may read it: the pvc worker must read it all the same, or restic
									// exits 3 and the run fails.
									"mkdir -p /data/private && echo 'owner only' > /data/private/secret.txt && " +
									"chown -R 1234:1234 /data/private && chmod 600 /data/private/secret.txt && chmod 700 /data/private && " +
									"echo 'PVC seeded successfully'",
							},
							VolumeMounts: []corev1.VolumeMount{
								{Name: "data", MountPath: "/data"},
							},
						},
					},
					Volumes: []corev1.Volume{
						{
							Name: "data",
							VolumeSource: corev1.VolumeSource{
								PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{
									ClaimName: "test-data",
								},
							},
						},
					},
				},
			},
		},
	}

	_, err := clientSet.BatchV1().Jobs(testNamespace).Create(ctx, job, metav1.CreateOptions{})
	if err != nil {
		return fmt.Errorf("creating pvc setup job: %w", err)
	}
	return waitForJobComplete(ctx, "pvc-setup", 3*time.Minute)
}

// triggerBackup starts a run of the job and answers the run the trigger names: running, under the name
// its worker Job carries.
func triggerBackup(tb testing.TB, jobName string) controller.BackupRunItem {
	tb.Helper()
	triggerURL := fmt.Sprintf("%s/api/v1/backupjobs/%s/%s/trigger", serverURL, testNamespace, jobName)
	response, err := postJSON(tb.Context(), authClient, triggerURL, nil)
	if err != nil {
		tb.Fatalf("triggering backup: %v", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusAccepted {
		tb.Fatalf("expected 202 for trigger, got %d", response.StatusCode)
	}
	var run controller.BackupRunItem
	if err := json.NewDecoder(response.Body).Decode(&run); err != nil {
		tb.Fatalf("decoding the triggered run: %v", err)
	}
	if run.JobName != jobName || run.Status != model.BackupRunStatusRunning || run.Name == "" {
		tb.Fatalf("trigger answered %+v, want the running run of %s", run, jobName)
	}
	return run
}

// get sends a GET with tb's context and answers the status and the body.
func get(tb testing.TB, client *http.Client, url string) (int, []byte) {
	tb.Helper()
	request, err := http.NewRequestWithContext(tb.Context(), http.MethodGet, url, nil)
	if err != nil {
		tb.Fatalf("GET %s: %v", url, err)
	}
	return send(tb, client, request)
}

// post sends payload as JSON with tb's context and answers the status and the body.
func post(tb testing.TB, client *http.Client, url string, payload any) (int, []byte) {
	tb.Helper()
	body, err := json.Marshal(payload)
	if err != nil {
		tb.Fatalf("encoding the body for %s: %v", url, err)
	}
	request, err := http.NewRequestWithContext(tb.Context(), http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		tb.Fatalf("POST %s: %v", url, err)
	}
	request.Header.Set("Content-Type", "application/json")
	return send(tb, client, request)
}

// call sends method to url with the admin session (authClient), payload as JSON (no body when nil) and
// tb's context, fails tb unless the answer has status want, and answers the body.
func call(tb testing.TB, method, url string, payload any, want int) []byte {
	tb.Helper()
	var body io.Reader
	if payload != nil {
		encoded, err := json.Marshal(payload)
		if err != nil {
			tb.Fatalf("encoding the body for %s %s: %v", method, url, err)
		}
		body = bytes.NewReader(encoded)
	}
	request, err := http.NewRequestWithContext(tb.Context(), method, url, body)
	if err != nil {
		tb.Fatalf("%s %s: %v", method, url, err)
	}
	if payload != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	status, answer := send(tb, authClient, request)
	if status != want {
		tb.Fatalf("%s %s: status %d, want %d: %s", method, url, status, want, answer)
	}
	return answer
}

// decodeJSON decodes answer into target and fails tb when it cannot.
func decodeJSON(tb testing.TB, answer []byte, target any) {
	tb.Helper()
	if err := json.Unmarshal(answer, target); err != nil {
		tb.Fatalf("decoding %s: %v", answer, err)
	}
}

func send(tb testing.TB, client *http.Client, request *http.Request) (int, []byte) {
	tb.Helper()
	response, err := client.Do(request)
	if err != nil {
		tb.Fatalf("%s %s: %v", request.Method, request.URL, err)
	}
	defer response.Body.Close()
	answer, err := io.ReadAll(response.Body)
	if err != nil {
		tb.Fatalf("reading the answer of %s %s: %v", request.Method, request.URL, err)
	}
	return response.StatusCode, answer
}

// postJSON posts body as JSON with ctx.
func postJSON(ctx context.Context, client *http.Client, url string, body io.Reader) (*http.Response, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, url, body)
	if err != nil {
		return nil, err
	}
	request.Header.Set("Content-Type", "application/json")
	return client.Do(request)
}

// waitForBackupRunSucceeded polls the runs API until the run runName of the job reaches Succeeded.
func waitForBackupRunSucceeded(tb testing.TB, jobName, runName string, timeout time.Duration) {
	tb.Helper()
	run := waitForBackupRunFinished(tb, jobName, runName, timeout)
	if run.Status != model.BackupRunStatusSucceeded {
		tb.Fatalf("backup run %s failed: %s", run.Name, run.Message)
	}
}

// waitForBackupRunFinished polls the runs API until the run runName of the job is Succeeded or Failed.
func waitForBackupRunFinished(tb testing.TB, jobName, runName string, timeout time.Duration) controller.BackupRunItem {
	tb.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		for _, run := range listRuns(tb, jobName) {
			if run.Name == runName && run.Status != model.BackupRunStatusRunning {
				return run
			}
		}
		time.Sleep(3 * time.Second)
	}
	tb.Fatalf("timeout waiting for backup run %s of %s to finish", runName, jobName)
	return controller.BackupRunItem{}
}

// assertRunListed fails the test unless the runs API lists runName of the job with status.
func assertRunListed(tb testing.TB, jobName, runName string, status model.BackupRunStatus) {
	tb.Helper()
	for _, run := range listRuns(tb, jobName) {
		if run.Name == runName {
			if run.Status != status {
				tb.Fatalf("runs list %s as %s, want %s", runName, run.Status, status)
			}
			return
		}
	}
	tb.Fatalf("runs of %s do not list %s", jobName, runName)
}

// listRuns reads the runs of the job in the test namespace.
func listRuns(tb testing.TB, jobName string) []controller.BackupRunItem {
	tb.Helper()
	status, answer := get(tb, authClient, fmt.Sprintf("%s/api/v1/backupjobs/%s/%s/runs", serverURL, testNamespace, jobName))
	if status != http.StatusOK {
		tb.Fatalf("GET runs of %s: status %d: %s", jobName, status, answer)
	}
	var runs livewire.ListResponse[controller.BackupRunItem]
	if err := json.Unmarshal(answer, &runs); err != nil {
		tb.Fatalf("decoding runs of %s: %v", jobName, err)
	}
	return runs.Items
}

// deleteResource deletes a named API resource, whatever the answer: it cleans up after a test.
func deleteResource(tb testing.TB, resource, namespace, name string) {
	tb.Helper()
	url := fmt.Sprintf("%s/api/v1/%s/%s/%s", serverURL, resource, namespace, name)
	request, err := http.NewRequestWithContext(tb.Context(), http.MethodDelete, url, nil)
	if err != nil {
		tb.Fatalf("DELETE %s: %v", url, err)
	}
	send(tb, authClient, request)
}

// loginAdmin reads the bootstrapped admin credentials from the Kubernetes secret
// and logs in, returning an http.Client whose cookie jar carries the session.
func loginAdmin(ctx context.Context) (*http.Client, error) {
	secret, err := clientSet.CoreV1().Secrets(testNamespace).Get(ctx, adminSecretName, metav1.GetOptions{})
	if err != nil {
		return nil, fmt.Errorf("getting admin secret %q: %w", adminSecretName, err)
	}
	username := string(secret.Data["USERNAME"])
	password := string(secret.Data["PASSWORD"])
	if username == "" || password == "" {
		return nil, fmt.Errorf("admin secret %q missing USERNAME/PASSWORD", adminSecretName)
	}

	jar, err := cookiejar.New(nil)
	if err != nil {
		return nil, fmt.Errorf("creating cookie jar: %w", err)
	}
	client := newClient(jar)

	body, err := json.Marshal(map[string]string{"identifier": username, "password": password})
	if err != nil {
		return nil, fmt.Errorf("encoding the login body: %w", err)
	}
	response, err := postJSON(ctx, client, serverURL+"/auth/password/login", bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("posting login: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		responseBody, err := io.ReadAll(response.Body)
		if err != nil {
			return nil, fmt.Errorf("login failed: status %d, reading the answer: %w", response.StatusCode, err)
		}
		return nil, fmt.Errorf("login failed: status %d: %s", response.StatusCode, string(responseBody))
	}
	return client, nil
}

// requestTimeout fails the one request a hung controller does not answer, instead of the whole suite at
// go test's timeout.
const requestTimeout = 30 * time.Second

// newClient is the suite's HTTP client: requestTimeout, API writes with an Idempotency-Key, and the
// session cookies of jar (nil: no session).
func newClient(jar http.CookieJar) *http.Client {
	return &http.Client{Timeout: requestTimeout, Jar: jar, Transport: idempotentWrites{next: http.DefaultTransport}}
}

// idempotentWrites sends every API write with an Idempotency-Key, as the generated clients do.
type idempotentWrites struct {
	next http.RoundTripper
}

func (w idempotentWrites) RoundTrip(request *http.Request) (*http.Response, error) {
	if request.Method != http.MethodGet && strings.HasPrefix(request.URL.Path, "/api/") {
		request = request.Clone(request.Context())
		request.Header.Set("Idempotency-Key", uuid.NewString())
	}
	return w.next.RoundTrip(request)
}

// environmentOrDefault returns the value of the named environment variable or the default value.
func environmentOrDefault(key, defaultValue string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return defaultValue
}
