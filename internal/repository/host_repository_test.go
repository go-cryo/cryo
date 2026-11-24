package repository

import (
	"context"
	"testing"

	"github.com/go-cryo/cryo/internal/model"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
)

func TestHostRepositoryCRUD(t *testing.T) {
	clientset := fake.NewClientset()
	hosts := newTestHosts(t, clientset, "test-ns")
	ctx := context.Background()

	// Create
	host, err := hosts.Create(ctx, &model.CreateHostInput{
		Name:               "my-s3",
		Namespace:          "test-ns",
		BaseURL:            "s3:https://bucket.s3.amazonaws.com",
		AWSAccessKeyID:     "AKID",
		AWSSecretAccessKey: "secret",
		AWSDefaultRegion:   "us-east-1",
	})
	if err != nil {
		t.Fatalf("Create error: %v", err)
	}
	if host.Name != "my-s3" {
		t.Errorf("expected name my-s3, got %s", host.Name)
	}
	if host.Namespace != "test-ns" {
		t.Errorf("expected namespace test-ns, got %s", host.Namespace)
	}
	if host.Type != model.BackendTypeS3 {
		t.Errorf("expected type s3, got %s", host.Type)
	}
	if host.BaseURL != "s3:https://bucket.s3.amazonaws.com" {
		t.Errorf("expected baseURL s3:https://bucket.s3.amazonaws.com, got %s", host.BaseURL)
	}

	// List
	found, err := hosts.List(ctx)
	if err != nil {
		t.Fatalf("List error: %v", err)
	}
	if len(found) != 1 {
		t.Fatalf("expected 1 host, got %d", len(found))
	}

	// Get
	host, err = hosts.Get(ctx, "test-ns", "my-s3")
	if err != nil {
		t.Fatalf("Get error: %v", err)
	}
	if host.AWSDefaultRegion != "us-east-1" {
		t.Errorf("expected AWSDefaultRegion us-east-1, got %q", host.AWSDefaultRegion)
	}
	if host.Credentials["AWS_ACCESS_KEY_ID"] != "AKID" {
		t.Errorf("expected AWS_ACCESS_KEY_ID=AKID, got %s", host.Credentials["AWS_ACCESS_KEY_ID"])
	}
	if host.Credentials["AWS_SECRET_ACCESS_KEY"] != "secret" {
		t.Errorf("expected AWS_SECRET_ACCESS_KEY=secret, got %s", host.Credentials["AWS_SECRET_ACCESS_KEY"])
	}
	if host.Credentials["AWS_DEFAULT_REGION"] != "us-east-1" {
		t.Errorf("expected AWS_DEFAULT_REGION=us-east-1, got %s", host.Credentials["AWS_DEFAULT_REGION"])
	}

	// Update
	host, err = hosts.Update(ctx, "test-ns", "my-s3", &model.UpdateHostInput{
		BaseURL: "s3:https://new-bucket.s3.amazonaws.com",
	})
	if err != nil {
		t.Fatalf("Update error: %v", err)
	}
	if host.BaseURL != "s3:https://new-bucket.s3.amazonaws.com" {
		t.Errorf("expected updated baseURL, got %s", host.BaseURL)
	}
	// Credentials should still be present
	if host.Credentials["AWS_ACCESS_KEY_ID"] != "AKID" {
		t.Errorf("expected AWS_ACCESS_KEY_ID preserved, got %s", host.Credentials["AWS_ACCESS_KEY_ID"])
	}

	// Delete
	err = hosts.Delete(ctx, "test-ns", "my-s3")
	if err != nil {
		t.Fatalf("Delete error: %v", err)
	}
	found, err = hosts.List(ctx)
	if err != nil {
		t.Fatalf("List after delete error: %v", err)
	}
	if len(found) != 0 {
		t.Errorf("expected 0 hosts after delete, got %d", len(found))
	}
}

func TestHostRepositoryNamespaceFallback(t *testing.T) {
	clientset := fake.NewClientset()

	// a repository that watches "watched-ns"
	hosts := newTestHosts(t, clientset, "watched-ns")
	ctx := context.Background()

	// a create without a namespace falls back to the watched namespace
	host, err := hosts.Create(ctx, &model.CreateHostInput{
		Name:    "fallback-host",
		BaseURL: "rest:https://backup.example.com",
	})
	if err != nil {
		t.Fatalf("Create error: %v", err)
	}
	if host.Namespace != "watched-ns" {
		t.Errorf("expected namespace watched-ns, got %s", host.Namespace)
	}

	// a repository without a watched namespace falls back to "default"
	defaultHosts := newTestHosts(t, clientset, "")
	defaultHost, err := defaultHosts.Create(ctx, &model.CreateHostInput{
		Name:    "default-host",
		BaseURL: "/local/path",
	})
	if err != nil {
		t.Fatalf("Create error: %v", err)
	}
	if defaultHost.Namespace != "default" {
		t.Errorf("expected namespace default, got %s", defaultHost.Namespace)
	}
}

func TestHostRepositorySecretLabels(t *testing.T) {
	clientset := fake.NewClientset()
	hosts := newTestHosts(t, clientset, "test-ns")
	ctx := context.Background()

	_, err := hosts.Create(ctx, &model.CreateHostInput{
		Name:    "label-test",
		BaseURL: "s3:https://bucket.s3.amazonaws.com",
	})
	if err != nil {
		t.Fatalf("Create error: %v", err)
	}

	// Fetch the raw secret to check labels
	secret, err := clientset.CoreV1().Secrets("test-ns").Get(ctx, "label-test", metav1.GetOptions{})
	if err != nil {
		t.Fatalf("Get secret error: %v", err)
	}

	labelVal, ok := secret.Labels["go-cryo.github.com/repository-host"]
	if !ok {
		t.Error("expected label go-cryo.github.com/repository-host to be present")
	}
	if labelVal != "true" {
		t.Errorf("expected label value true, got %s", labelVal)
	}
}

func TestHostRepositoryHostTypes(t *testing.T) {
	clientset := fake.NewClientset()
	hosts := newTestHosts(t, clientset, "test-ns")
	ctx := context.Background()

	tests := []struct {
		name     string
		baseURL  string
		wantType model.BackendType
	}{
		{"s3-host", "s3:https://bucket.s3.amazonaws.com", model.BackendTypeS3},
		{"sftp-host", "sftp:user@host:/path", model.BackendTypeSFTP},
		{"rest-host", "rest:https://backup.example.com", model.BackendTypeREST},
		{"local-host", "/local/backup/path", model.BackendTypeLocal},
	}

	for _, test := range tests {
		host, err := hosts.Create(ctx, &model.CreateHostInput{
			Name:    test.name,
			BaseURL: test.baseURL,
		})
		if err != nil {
			t.Fatalf("Create %s error: %v", test.name, err)
		}
		if host.Type != test.wantType {
			t.Errorf("%s: expected type %s, got %s", test.name, test.wantType, host.Type)
		}
	}
}

func newTestHosts(t *testing.T, clientset *fake.Clientset, namespace string) *HostRepository {
	t.Helper()
	hosts, err := NewHostRepository(&HostRepositoryOptions{ClientSet: clientset, Namespace: namespace})
	if err != nil {
		t.Fatalf("NewHostRepository: %v", err)
	}
	return hosts
}
