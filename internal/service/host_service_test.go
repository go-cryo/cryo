package service

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/go-cryo/cryo/internal/model"
	"github.com/go-cryo/cryo/internal/repository"
	"k8s.io/client-go/kubernetes/fake"
)

// testRepositories are the repository layer on a fake clientset in namespace "ops".
type testRepositories struct {
	clientSet          *fake.Clientset
	hosts              *repository.HostRepository
	resticRepositories *repository.ResticRepositoryRepository
	backupJobs         *repository.BackupJobRepository
	backupRuns         *repository.BackupRunRepository
}

func newTestRepositories(t *testing.T) *testRepositories {
	t.Helper()
	clientSet := fake.NewClientset()
	hosts, err := repository.NewHostRepository(&repository.HostRepositoryOptions{ClientSet: clientSet, Namespace: "ops"})
	if err != nil {
		t.Fatal(err)
	}
	resticRepositories, err := repository.NewResticRepositoryRepository(&repository.ResticRepositoryRepositoryOptions{
		ClientSet: clientSet, Namespace: "ops", Hosts: hosts,
	})
	if err != nil {
		t.Fatal(err)
	}
	backupJobs, err := repository.NewBackupJobRepository(&repository.BackupJobRepositoryOptions{ClientSet: clientSet, Namespace: "ops"})
	if err != nil {
		t.Fatal(err)
	}
	backupRuns, err := repository.NewBackupRunRepository(&repository.BackupRunRepositoryOptions{ClientSet: clientSet})
	if err != nil {
		t.Fatal(err)
	}
	return &testRepositories{
		clientSet: clientSet, hosts: hosts, resticRepositories: resticRepositories, backupJobs: backupJobs, backupRuns: backupRuns,
	}
}

// createHostAndRepository stores host ops/storage and repository ops/nightly on it.
func (r *testRepositories) createHostAndRepository(t *testing.T) {
	t.Helper()
	ctx := context.Background()
	if _, err := r.hosts.Create(ctx, &model.CreateHostInput{Name: "storage", Namespace: "ops", BaseURL: "s3:http://storage:9000"}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.resticRepositories.Create(ctx, &model.CreateResticRepositoryInput{
		Name: "nightly", Namespace: "ops", HostRef: "ops/storage", Path: "/nightly", ResticPassword: "secret",
	}); err != nil {
		t.Fatal(err)
	}
}

func newTestHostService(t *testing.T, repositories *testRepositories) *HostService {
	t.Helper()
	hosts, err := NewHostService(&HostServiceOptions{Hosts: repositories.hosts, Repositories: repositories.resticRepositories})
	if err != nil {
		t.Fatal(err)
	}
	return hosts
}

func TestHostServiceDeleteRefusesReferencedHost(t *testing.T) {
	repositories := newTestRepositories(t)
	repositories.createHostAndRepository(t)
	hosts := newTestHostService(t, repositories)

	err := hosts.Delete(context.Background(), "ops", "storage")
	var referenced *model.ReferencedError
	if !errors.As(err, &referenced) || !errors.Is(err, model.ErrReferenced) {
		t.Fatalf("Delete = %v, want a ReferencedError", err)
	}
	if !slices.Equal(referenced.References, []string{"ops/nightly"}) {
		t.Errorf("References = %v, want [ops/nightly]", referenced.References)
	}
	if _, err := hosts.Get(context.Background(), "ops", "storage"); err != nil {
		t.Errorf("the referenced host is gone: %v", err)
	}
}

func TestHostServiceDeleteRemovesUnreferencedHost(t *testing.T) {
	repositories := newTestRepositories(t)
	repositories.createHostAndRepository(t)
	hosts := newTestHostService(t, repositories)
	if err := repositories.resticRepositories.Delete(context.Background(), "ops", "nightly"); err != nil {
		t.Fatal(err)
	}

	if err := hosts.Delete(context.Background(), "ops", "storage"); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if _, err := hosts.Get(context.Background(), "ops", "storage"); !errors.Is(err, model.ErrNotFound) {
		t.Errorf("Get after Delete = %v, want ErrNotFound", err)
	}
}

func TestNewHostServiceRequiresStores(t *testing.T) {
	if _, err := NewHostService(&HostServiceOptions{}); err == nil {
		t.Error("NewHostService without stores succeeded")
	}
}

func TestHostServiceUpdateClearsTheRegion(t *testing.T) {
	repositories := newTestRepositories(t)
	hosts := newTestHostService(t, repositories)
	ctx := context.Background()
	if _, err := hosts.Create(ctx, &model.CreateHostInput{Name: "storage", Namespace: "ops", BaseURL: "s3:http://storage:9000", AWSDefaultRegion: "eu-central-1"}); err != nil {
		t.Fatal(err)
	}
	var fieldError *model.FieldError
	if _, err := hosts.Update(ctx, "ops", "storage", &model.UpdateHostInput{AWSDefaultRegion: "us-east-1", ClearAWSDefaultRegion: true}); !errors.As(err, &fieldError) || fieldError.Field != "clearAwsDefaultRegion" {
		t.Fatalf("a region and its clear flag = %v, want a FieldError on clearAwsDefaultRegion", err)
	}
	cleared, err := hosts.Update(ctx, "ops", "storage", &model.UpdateHostInput{ClearAWSDefaultRegion: true})
	if err != nil {
		t.Fatal(err)
	}
	if cleared.AWSDefaultRegion != "" || cleared.BaseURL != "s3:http://storage:9000" {
		t.Errorf("after clearing: %+v, want no region and the base URL kept", cleared)
	}
}

func TestHostServiceUpdateClearsTheCredentials(t *testing.T) {
	repositories := newTestRepositories(t)
	hosts := newTestHostService(t, repositories)
	ctx := context.Background()
	if _, err := hosts.Create(ctx, &model.CreateHostInput{Name: "storage", Namespace: "ops", BaseURL: "s3:http://storage:9000", AWSAccessKeyID: "id", AWSSecretAccessKey: "secret"}); err != nil {
		t.Fatal(err)
	}
	var fieldError *model.FieldError
	if _, err := hosts.Update(ctx, "ops", "storage", &model.UpdateHostInput{AWSSecretAccessKey: "new", ClearAWSCredentials: true}); !errors.As(err, &fieldError) || fieldError.Field != "clearAwsCredentials" {
		t.Fatalf("a key and the clear flag = %v, want a FieldError on clearAwsCredentials", err)
	}
	if _, err := hosts.Update(ctx, "ops", "storage", &model.UpdateHostInput{ClearAWSCredentials: true}); err != nil {
		t.Fatal(err)
	}
	host, err := hosts.Get(ctx, "ops", "storage")
	if err != nil {
		t.Fatal(err)
	}
	if host.Credentials["AWS_ACCESS_KEY_ID"] != "" || host.Credentials["AWS_SECRET_ACCESS_KEY"] != "" {
		t.Errorf("credentials after clearing: %v, want no access key pair", host.Credentials)
	}
}
