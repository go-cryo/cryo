//go:build e2e

package e2e

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"testing"
	"time"

	"github.com/go-cryo/cryo/internal/controller"
	"github.com/go-cryo/cryo/internal/model"
)

func TestE2E_BackupExecution_PSQL(t *testing.T) {
	hostName := "e2e-exec-psql-host"
	repoName := "e2e-exec-psql-repo"
	jobName := "e2e-exec-psql-job"

	// Create host pointing to MinIO
	createHost(t, hostName)
	defer deleteResource(t, "hosts", testNamespace, hostName)

	// Create repository
	createRepo(t, repoName, hostName, "psql-e2e")
	defer deleteResource(t, "repositories", testNamespace, repoName)

	// Create PSQL backup job
	jobReq := controller.CreateBackupJobPayload{
		Name:          jobName,
		Namespace:     testNamespace,
		Type:          model.BackupJobTypePostgres,
		Schedule:      "0 0 1 1 *", // yearly, won't trigger during test
		RepositoryRef: testNamespace + "/" + repoName,
		Postgres: &controller.PostgresConfigPayload{
			Hostname: "postgres",
			Port:     5432,
			Username: "testuser",
			Password: "testpass",
			Database: "testdb",
		},
	}
	createBackupJob(t, jobReq)
	defer deleteResource(t, "backupjobs", testNamespace, jobName)

	run := triggerBackup(t, jobName)

	// Wait for run to succeed
	t.Log("Waiting for PSQL backup to complete...")
	waitForBackupRunSucceeded(t, jobName, run.Name, 5*time.Minute)
	t.Log("PSQL backup succeeded")
}

func TestE2E_BackupExecution_S3(t *testing.T) {
	hostName := "e2e-exec-s3-host"
	repoName := "e2e-exec-s3-repo"
	jobName := "e2e-exec-s3-job"

	// Create host pointing to MinIO
	createHost(t, hostName)
	defer deleteResource(t, "hosts", testNamespace, hostName)

	// Create repository
	createRepo(t, repoName, hostName, "s3-e2e")
	defer deleteResource(t, "repositories", testNamespace, repoName)

	createBackupJob(t, s3Job(jobName, repoName))
	defer deleteResource(t, "backupjobs", testNamespace, jobName)

	// The runs list is live: the socket pushes the run's progress, nothing polls.
	socket := dialSocket(t, authClient, serverURL)
	subscription := subscribe(t, socket, "backupRuns", map[string]string{"namespace": testNamespace, "name": jobName})

	run := triggerBackup(t, jobName)

	t.Log("Waiting for the socket to push the S3 run as Succeeded...")
	waitForRunPushed(t, socket, subscription, run.Name, 5*time.Minute)
	assertRunListed(t, jobName, run.Name, model.BackupRunStatusSucceeded)
	t.Log("S3 backup succeeded")
}

func TestE2E_BackupExecution_PVC(t *testing.T) {
	hostName := "e2e-exec-pvc-host"
	repoName := "e2e-exec-pvc-repo"
	jobName := "e2e-exec-pvc-job"

	// Create host pointing to MinIO
	createHost(t, hostName)
	defer deleteResource(t, "hosts", testNamespace, hostName)

	// Create repository
	createRepo(t, repoName, hostName, "pvc-e2e")
	defer deleteResource(t, "repositories", testNamespace, repoName)

	// Create PVC backup job
	jobReq := controller.CreateBackupJobPayload{
		Name:          jobName,
		Namespace:     testNamespace,
		Type:          model.BackupJobTypePVC,
		Schedule:      "0 0 1 1 *",
		RepositoryRef: testNamespace + "/" + repoName,
		PVC: &controller.PVCConfig{
			ClaimName:               "test-data",
			VolumeSnapshotClassName: "csi-hostpath-snapclass",
			SnapshotRetention:       3,
		},
	}
	createBackupJob(t, jobReq)
	defer deleteResource(t, "backupjobs", testNamespace, jobName)

	run := triggerBackup(t, jobName)

	// PVC backup is slower due to snapshot creation
	t.Log("Waiting for PVC backup to complete (snapshot creation may take time)...")
	waitForBackupRunSucceeded(t, jobName, run.Name, 8*time.Minute)
	t.Log("PVC backup succeeded")
}

// createHost creates a repository host pointing to MinIO via the API.
func createHost(t testing.TB, name string) {
	t.Helper()
	hostReq := controller.CreateHostPayload{
		Name:               name,
		Namespace:          testNamespace,
		BaseURL:            "s3:http://rustfs:9000/cryo-repo",
		AWSAccessKeyID:     "rustfsadmin",
		AWSSecretAccessKey: "rustfsadmin",
	}
	body, _ := json.Marshal(hostReq)
	resp, err := authClient.Post(serverURL+"/api/v1/hosts", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatalf("creating host %s: %v", name, err)
	}
	respBody, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("expected 201 for host %s, got %d: %s", name, resp.StatusCode, string(respBody))
	}
}

// createRepo creates a repository referencing a host via the API.
func createRepo(t testing.TB, name, hostName, path string) {
	t.Helper()
	repoReq := controller.CreateResticRepositoryPayload{
		Name:           name,
		Namespace:      testNamespace,
		HostRef:        testNamespace + "/" + hostName,
		Path:           path,
		ResticPassword: "e2e-test-password",
	}
	body, _ := json.Marshal(repoReq)
	resp, err := authClient.Post(serverURL+"/api/v1/repositories", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatalf("creating repository %s: %v", name, err)
	}
	respBody, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("expected 201 for repo %s, got %d: %s", name, resp.StatusCode, string(respBody))
	}
}

// s3Job is an s3 backup job of the seeded test-source bucket into the repository repositoryName.
func s3Job(jobName, repositoryName string) controller.CreateBackupJobPayload {
	return controller.CreateBackupJobPayload{
		Name:          jobName,
		Namespace:     testNamespace,
		Type:          model.BackupJobTypeS3,
		Schedule:      "0 0 1 1 *", // yearly, never fires during the test
		RepositoryRef: testNamespace + "/" + repositoryName,
		S3: &controller.S3ConfigPayload{
			Endpoint:  "http://rustfs:9000",
			Bucket:    "test-source",
			AccessKey: "rustfsadmin",
			SecretKey: "rustfsadmin",
		},
	}
}

// createBackupJob creates job through the API and fails the test unless it answers 201.
func createBackupJob(tb testing.TB, job controller.CreateBackupJobPayload) {
	tb.Helper()
	status, answer := post(tb, authClient, serverURL+"/api/v1/backupjobs", job)
	if status != http.StatusCreated {
		tb.Fatalf("expected 201 for backup job %s, got %d: %s", job.Name, status, answer)
	}
}
