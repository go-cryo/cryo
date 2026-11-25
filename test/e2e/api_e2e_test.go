//go:build e2e

package e2e

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"github.com/go-cryo/cryo/internal/controller"
	"github.com/go-cryo/cryo/internal/model"
	"github.com/govengers/livewire"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// objectURL is the API route of one namespaced object of resource in the test namespace.
func objectURL(resource, name string) string {
	return fmt.Sprintf("%s/api/v1/%s/%s/%s", serverURL, resource, testNamespace, name)
}

func TestE2E_HealthAndVersion(t *testing.T) {
	t.Run("health returns 200", func(t *testing.T) {
		var body map[string]string
		decodeJSON(t, call(t, http.MethodGet, serverURL+"/api/v1/health", nil, http.StatusOK), &body)
		if body["status"] != "ok" {
			t.Fatalf("expected status ok, got %q", body["status"])
		}
	})

	t.Run("liveness and readiness answer without a session", func(t *testing.T) {
		for _, route := range []string{"/api/health", "/api/ready"} {
			if status, answer := get(t, http.DefaultClient, serverURL+route); status != http.StatusOK {
				t.Fatalf("GET %s: expected 200, got %d: %s", route, status, answer)
			}
		}
	})

	t.Run("version returns 200", func(t *testing.T) {
		var body map[string]string
		decodeJSON(t, call(t, http.MethodGet, serverURL+"/api/v1/version", nil, http.StatusOK), &body)
		if body["version"] == "" {
			t.Fatal("expected the build's version, got none")
		}
	})
}

func TestE2E_HostCRUD(t *testing.T) {
	hostName := "e2e-test-host"
	hostURL := objectURL("hosts", hostName)

	// Create
	var createdHost controller.HostItem
	decodeJSON(t, call(t, http.MethodPost, serverURL+"/api/v1/hosts", controller.CreateHostPayload{
		Name:      hostName,
		Namespace: testNamespace,
		BaseURL:   "s3:https://s3.example.com/bucket",
	}, http.StatusCreated), &createdHost)
	if createdHost.Name != hostName {
		t.Fatalf("expected name %q, got %q", hostName, createdHost.Name)
	}
	if createdHost.Type != model.BackendTypeS3 {
		t.Fatalf("expected type s3, got %q", createdHost.Type)
	}

	// List
	var hosts livewire.ListResponse[controller.HostItem]
	decodeJSON(t, call(t, http.MethodGet, serverURL+"/api/v1/hosts", nil, http.StatusOK), &hosts)
	if !listed(hosts.Items, func(host controller.HostItem) bool { return host.Name == hostName && host.Namespace == testNamespace }) {
		t.Fatalf("created host not found in list")
	}

	// Get
	var gotHost controller.HostItem
	decodeJSON(t, call(t, http.MethodGet, hostURL, nil, http.StatusOK), &gotHost)
	if gotHost.BaseURL != "s3:https://s3.example.com/bucket" {
		t.Fatalf("expected baseUrl 's3:https://s3.example.com/bucket', got %q", gotHost.BaseURL)
	}

	// Update
	var updatedHost controller.HostItem
	decodeJSON(t, call(t, http.MethodPut, hostURL, controller.UpdateHostPayload{
		BaseURL: "s3:https://s3.updated.com/bucket",
	}, http.StatusOK), &updatedHost)
	if updatedHost.BaseURL != "s3:https://s3.updated.com/bucket" {
		t.Fatalf("expected updated baseUrl, got %q", updatedHost.BaseURL)
	}

	// Delete, then it is gone
	call(t, http.MethodDelete, hostURL, nil, http.StatusNoContent)
	call(t, http.MethodGet, hostURL, nil, http.StatusNotFound)
}

func TestE2E_RepositoryCRUD(t *testing.T) {
	hostName := "e2e-repo-host"
	repoName := "e2e-test-repo"
	repoURL := objectURL("repositories", repoName)

	// Create host first
	call(t, http.MethodPost, serverURL+"/api/v1/hosts", controller.CreateHostPayload{
		Name:      hostName,
		Namespace: testNamespace,
		BaseURL:   "s3:https://s3.example.com/bucket",
	}, http.StatusCreated)

	// Create repository
	var createdRepo controller.ResticRepositoryItem
	decodeJSON(t, call(t, http.MethodPost, serverURL+"/api/v1/repositories", controller.CreateResticRepositoryPayload{
		Name:           repoName,
		Namespace:      testNamespace,
		HostRef:        testNamespace + "/" + hostName,
		Path:           "backups/test",
		ResticPassword: "test-password",
	}, http.StatusCreated), &createdRepo)
	if createdRepo.Name != repoName {
		t.Fatalf("expected name %q, got %q", repoName, createdRepo.Name)
	}
	expectedURL := "s3:https://s3.example.com/bucket/backups/test"
	if createdRepo.URL != expectedURL {
		t.Fatalf("expected URL %q, got %q", expectedURL, createdRepo.URL)
	}

	// Get
	call(t, http.MethodGet, repoURL, nil, http.StatusOK)

	// List
	var repos livewire.ListResponse[controller.ResticRepositoryItem]
	decodeJSON(t, call(t, http.MethodGet, serverURL+"/api/v1/repositories", nil, http.StatusOK), &repos)
	if !listed(repos.Items, func(repo controller.ResticRepositoryItem) bool {
		return repo.Name == repoName && repo.Namespace == testNamespace
	}) {
		t.Fatalf("created repository not found in list")
	}

	// Update
	var updatedRepo controller.ResticRepositoryItem
	decodeJSON(t, call(t, http.MethodPut, repoURL, controller.UpdateResticRepositoryPayload{
		Path: "backups/updated",
	}, http.StatusOK), &updatedRepo)
	expectedURL = "s3:https://s3.example.com/bucket/backups/updated"
	if updatedRepo.URL != expectedURL {
		t.Fatalf("expected URL %q after update, got %q", expectedURL, updatedRepo.URL)
	}

	// Delete repository, then clean up the host
	call(t, http.MethodDelete, repoURL, nil, http.StatusNoContent)
	deleteResource(t, "hosts", testNamespace, hostName)
}

func TestE2E_BackupJobCRUD(t *testing.T) {
	hostName := "e2e-bj-host"
	repoName := "e2e-bj-repo"
	jobName := "e2e-test-job"
	jobURL := objectURL("backupjobs", jobName)

	// Create host and repository
	call(t, http.MethodPost, serverURL+"/api/v1/hosts", controller.CreateHostPayload{
		Name:      hostName,
		Namespace: testNamespace,
		BaseURL:   "s3:https://s3.example.com/bucket",
	}, http.StatusCreated)
	call(t, http.MethodPost, serverURL+"/api/v1/repositories", controller.CreateResticRepositoryPayload{
		Name:           repoName,
		Namespace:      testNamespace,
		HostRef:        testNamespace + "/" + hostName,
		Path:           "backups/bj-test",
		ResticPassword: "test-password",
	}, http.StatusCreated)
	defer deleteResource(t, "hosts", testNamespace, hostName)
	defer deleteResource(t, "repositories", testNamespace, repoName)

	// Create backup job
	var createdJob controller.BackupJobItem
	decodeJSON(t, call(t, http.MethodPost, serverURL+"/api/v1/backupjobs", controller.CreateBackupJobPayload{
		Name:          jobName,
		Namespace:     testNamespace,
		Type:          model.BackupJobTypePostgres,
		Schedule:      "0 2 * * *",
		RepositoryRef: testNamespace + "/" + repoName,
		Postgres: &controller.PostgresConfigPayload{
			Hostname: "postgres.default.svc",
			Port:     5432,
			Username: "backup_user",
			Database: "mydb",
			Password: "secret123",
		},
	}, http.StatusCreated), &createdJob)
	assertCreatedPostgresJob(t, createdJob, jobName)

	// List
	var jobs livewire.ListResponse[controller.BackupJobItem]
	decodeJSON(t, call(t, http.MethodGet, serverURL+"/api/v1/backupjobs", nil, http.StatusOK), &jobs)
	if !listed(jobs.Items, func(job controller.BackupJobItem) bool { return job.Name == jobName && job.Namespace == testNamespace }) {
		t.Fatalf("created backup job not found in list")
	}

	// Get
	call(t, http.MethodGet, jobURL, nil, http.StatusOK)

	// Update schedule
	var updatedJob controller.BackupJobItem
	decodeJSON(t, call(t, http.MethodPut, jobURL, controller.UpdateBackupJobPayload{
		Schedule: "0 3 * * *",
	}, http.StatusOK), &updatedJob)
	if updatedJob.Schedule != "0 3 * * *" {
		t.Fatalf("expected schedule '0 3 * * *', got %q", updatedJob.Schedule)
	}

	// Delete
	call(t, http.MethodDelete, jobURL, nil, http.StatusNoContent)
}

// assertCreatedPostgresJob checks the created psql job and that its password went into a credential
// Secret in Kubernetes.
func assertCreatedPostgresJob(t *testing.T, createdJob controller.BackupJobItem, jobName string) {
	t.Helper()
	if createdJob.Name != jobName {
		t.Fatalf("expected name %q, got %q", jobName, createdJob.Name)
	}
	if createdJob.Type != model.BackupJobTypePostgres {
		t.Fatalf("expected type psql, got %q", createdJob.Type)
	}
	if createdJob.Postgres == nil {
		t.Fatal("expected PSQL config to be set")
	}
	// Password should be cleared after credential secret is created
	if createdJob.Postgres.CredentialSecretRef == "" {
		t.Fatal("expected credentialSecretRef to be set after creation")
	}
	secretName := jobName + "-psql-credentials"
	if _, err := clientSet.CoreV1().Secrets(testNamespace).Get(t.Context(), secretName, metav1.GetOptions{}); err != nil {
		t.Fatalf("expected credential secret %q to exist: %v", secretName, err)
	}
}

// listed reports whether an item of items matches.
func listed[Item any](items []Item, matches func(Item) bool) bool {
	for _, item := range items {
		if matches(item) {
			return true
		}
	}
	return false
}

func TestE2E_HostDeleteBlocked(t *testing.T) {
	hostName := "e2e-blocked-host"
	repoName := "e2e-blocked-repo"
	hostURL := objectURL("hosts", hostName)

	// Create host and a repository referencing it
	call(t, http.MethodPost, serverURL+"/api/v1/hosts", controller.CreateHostPayload{
		Name:      hostName,
		Namespace: testNamespace,
		BaseURL:   "s3:https://s3.example.com/bucket",
	}, http.StatusCreated)
	call(t, http.MethodPost, serverURL+"/api/v1/repositories", controller.CreateResticRepositoryPayload{
		Name:           repoName,
		Namespace:      testNamespace,
		HostRef:        testNamespace + "/" + hostName,
		Path:           "backups/blocked",
		ResticPassword: "test-password",
	}, http.StatusCreated)

	// Try to delete host - should get 409 Conflict
	var conflictBody map[string]any
	decodeJSON(t, call(t, http.MethodDelete, hostURL, nil, http.StatusConflict), &conflictBody)
	if conflictBody["code"] != "conflict" {
		t.Fatal("expected the conflict code in the error body")
	}

	// Delete repo first, then deleting the host succeeds
	call(t, http.MethodDelete, objectURL("repositories", repoName), nil, http.StatusNoContent)
	call(t, http.MethodDelete, hostURL, nil, http.StatusNoContent)
}

func TestE2E_SettingsCRUD(t *testing.T) {
	settingsURL := serverURL + "/api/v1/settings"

	// Get current settings so we can restore them after the test
	var original controller.SettingsItem
	decodeJSON(t, call(t, http.MethodGet, settingsURL, nil, http.StatusOK), &original)

	// Restore original settings when done so other tests aren't affected; t's context has ended by then
	t.Cleanup(func() {
		restore := controller.UpdateSettingsPayload{
			DefaultStorageClassName: &original.DefaultStorageClassName,
			JobTTLSeconds:           &original.JobTTLSeconds,
		}
		body, err := json.Marshal(restore)
		if err != nil {
			t.Fatalf("encoding the settings: %v", err)
		}
		request, err := http.NewRequestWithContext(context.Background(), http.MethodPut, settingsURL, bytes.NewReader(body))
		if err != nil {
			t.Fatalf("restoring the settings: %v", err)
		}
		request.Header.Set("Content-Type", "application/json")
		if status, answer := send(t, authClient, request); status != http.StatusOK {
			t.Errorf("restoring the settings: status %d: %s", status, answer)
		}
	})

	if original.JobTTLSeconds != 604800 {
		t.Fatalf("expected default jobTTLSeconds 604800, got %d", original.JobTTLSeconds)
	}

	// Update settings
	newTTL := int32(3600)
	newClassName := "fast-storage"
	var updated controller.SettingsItem
	decodeJSON(t, call(t, http.MethodPut, settingsURL, controller.UpdateSettingsPayload{
		DefaultStorageClassName: &newClassName,
		JobTTLSeconds:           &newTTL,
	}, http.StatusOK), &updated)
	if updated.DefaultStorageClassName != "fast-storage" {
		t.Fatalf("expected defaultStorageClassName 'fast-storage', got %q", updated.DefaultStorageClassName)
	}
	if updated.JobTTLSeconds != 3600 {
		t.Fatalf("expected jobTTLSeconds 3600, got %d", updated.JobTTLSeconds)
	}

	// Verify by re-reading
	var verified controller.SettingsItem
	decodeJSON(t, call(t, http.MethodGet, settingsURL, nil, http.StatusOK), &verified)
	if verified.DefaultStorageClassName != "fast-storage" {
		t.Fatalf("expected persisted defaultStorageClassName 'fast-storage', got %q", verified.DefaultStorageClassName)
	}
	if verified.JobTTLSeconds != 3600 {
		t.Fatalf("expected persisted jobTTLSeconds 3600, got %d", verified.JobTTLSeconds)
	}
}
