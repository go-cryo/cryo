package controller

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"testing"

	"github.com/govengers/livewire"
	"github.com/stretchr/testify/require"

	"github.com/go-cryo/cryo/internal/model"
)

// The REST paths are the API's contract with scripts and runbooks: they stay as they were before livewire.
func TestContractKeepsTheRESTRoutes(t *testing.T) {
	t.Parallel()
	registry, err := Contract()
	require.NoError(t, err)
	routes := map[string]string{}
	for _, declaration := range registry.Declarations() {
		routes[declaration.Name()] = declaration.Method() + " " + declaration.Path()
	}
	require.Equal(t, map[string]string{
		"hosts":            "GET /hosts",
		"host":             "GET /hosts/{namespace}/{name}",
		"createHost":       "POST /hosts",
		"updateHost":       "PUT /hosts/{namespace}/{name}",
		"deleteHost":       "DELETE /hosts/{namespace}/{name}",
		"repositories":     "GET /repositories",
		"repository":       "GET /repositories/{namespace}/{name}",
		"repositoryCheck":  "GET /repositories/{namespace}/{name}/check",
		"snapshots":        "GET /repositories/{namespace}/{name}/snapshots",
		"snapshotEntries":  "GET /repositories/{namespace}/{name}/snapshots/{snapshotId}/browse",
		"createRepository": "POST /repositories",
		"updateRepository": "PUT /repositories/{namespace}/{name}",
		"deleteRepository": "DELETE /repositories/{namespace}/{name}",
		"backupJobs":       "GET /backupjobs",
		"backupJob":        "GET /backupjobs/{namespace}/{name}",
		"backupRuns":       "GET /backupjobs/{namespace}/{name}/runs",
		"createBackupJob":  "POST /backupjobs",
		"updateBackupJob":  "PUT /backupjobs/{namespace}/{name}",
		"deleteBackupJob":  "DELETE /backupjobs/{namespace}/{name}",
		"triggerBackupJob": "POST /backupjobs/{namespace}/{name}/trigger",
		"settings":         "GET /settings",
		"updateSettings":   "PUT /settings",
	}, routes)
	require.Equal(t, BasePath, registry.BasePath())
}

func TestDeclareNeedsEveryService(t *testing.T) {
	t.Parallel()
	_, err := Declare(&Options{Hosts: struct{ HostService }{}})
	require.Error(t, err)
}

func TestResponseErrorMapsTheDomainErrors(t *testing.T) {
	t.Parallel()
	deadline := &model.FieldError{Field: "jobDeadlineSeconds", Reason: "must be more than 0 seconds, got 0"}
	tests := []struct {
		name   string
		err    error
		status int
		fields map[string]string
	}{
		{"one field", deadline, http.StatusBadRequest, map[string]string{"jobDeadlineSeconds": deadline.Reason}},
		{"joined fields", fmt.Errorf("create: %w", errors.Join(
			&model.FieldError{Field: "s3.stagingVolume", Reason: "unknown"},
			&model.FieldError{Field: "s3.stagingSize", Reason: "not a quantity"},
		)), http.StatusBadRequest, map[string]string{"s3.stagingVolume": "unknown", "s3.stagingSize": "not a quantity"}},
		{"invalid without a field", fmt.Errorf("parse config: %w", model.ErrInvalid), http.StatusBadRequest, nil},
		{"not found", fmt.Errorf("get host: %w", model.ErrNotFound), http.StatusNotFound, nil},
		{"conflict", model.ErrConflict, http.StatusConflict, nil},
		{"in progress", fmt.Errorf("snapshots: %w", model.ErrInProgress), http.StatusConflict, nil},
		{"referenced", &model.ReferencedError{References: []string{"cryo/repository"}}, http.StatusConflict, nil},
		{"anything else", errors.New("apiserver down"), http.StatusInternalServerError, nil},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			status, body := livewire.ResponseFor(responseError(test.err))
			require.Equal(t, test.status, status)
			require.Equal(t, test.fields, body.Fields)
		})
	}
	require.NoError(t, responseError(nil))
}

// browsingRepositories answers Browse with the directory it was asked for.
type browsingRepositories struct {
	ResticRepositoryService
	directory string
}

func (r *browsingRepositories) Browse(_ context.Context, _, _, _, directory string) (*model.SnapshotDirectory, error) {
	r.directory = directory
	return &model.SnapshotDirectory{Entries: []*model.SnapshotEntry{{Name: "data", Type: "dir", Path: directory + "data"}}}, nil
}

func TestSnapshotEntriesBrowseTheRootWithoutAPath(t *testing.T) {
	t.Parallel()
	repositories := &browsingRepositories{}
	controller := &resticRepositoryController{repositories: repositories}
	parameters := &SnapshotEntriesParameters{ObjectParameters: ObjectParameters{Namespace: "cryo", Name: "repository"}, SnapshotID: "abc"}
	entries, err := controller.snapshotEntries(t.Context(), parameters)
	require.NoError(t, err)
	require.Equal(t, "/", repositories.directory)
	require.Equal(t, []SnapshotEntryItem{{Name: "data", Type: "dir", Path: "/data"}}, entries)

	parameters.Path = new("/data/")
	_, err = controller.snapshotEntries(t.Context(), parameters)
	require.NoError(t, err)
	require.Equal(t, "/data/", repositories.directory)
}

func TestItemsCarryTheirNamespacedID(t *testing.T) {
	t.Parallel()
	started := model.BackupRun{JobName: "nightly", Namespace: "cryo", Name: "cryo-s3-nightly-20261124-010000", Status: model.BackupRunStatusRunning}
	job := toBackupJobItem(&model.BackupJob{Name: "nightly", Namespace: "cryo", S3: &model.S3Config{Bucket: "b", SecretKey: "secret"}, LastRun: &started})
	require.Equal(t, "cryo/nightly", job.ID)
	require.Equal(t, "cryo/cryo-s3-nightly-20261124-010000", job.LastRun.ID)
	require.Equal(t, "b", job.S3.Bucket)
	require.Equal(t, "cryo/backups", toHostItem(&model.Host{Name: "backups", Namespace: "cryo"}).ID)
}

// The region reaches the item, the access keys in the credentials never do.
func TestHostItemCarriesTheRegionButNoKeys(t *testing.T) {
	t.Parallel()
	host := &model.Host{
		Name: "backups", Namespace: "cryo", Type: model.BackendTypeS3, BaseURL: "s3:http://storage:9000", AWSDefaultRegion: "eu-central-1",
		Credentials: map[string]string{"AWS_ACCESS_KEY_ID": "key-id", "AWS_SECRET_ACCESS_KEY": "secret-key", "AWS_DEFAULT_REGION": "eu-central-1"},
	}
	encoded, err := json.Marshal(toHostItem(host))
	require.NoError(t, err)
	require.JSONEq(t, `{"id":"cryo/backups","name":"backups","namespace":"cryo","type":"s3","baseUrl":"s3:http://storage:9000","awsDefaultRegion":"eu-central-1"}`, string(encoded))
}
