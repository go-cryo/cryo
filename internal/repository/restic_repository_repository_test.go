package repository

import (
	"context"
	"errors"
	"testing"

	"github.com/go-cryo/cryo/internal/model"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"
)

func createHostSecret(t *testing.T, clientset *fake.Clientset, name, baseURL string, credentials map[string][]byte) {
	t.Helper()
	data := map[string][]byte{
		"BASE_URL": []byte(baseURL),
	}
	for key, value := range credentials {
		data[key] = value
	}
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:      name,
			Namespace: "test-ns",
			Labels: map[string]string{
				"go-cryo.github.com/repository-host": "true",
			},
		},
		Data: data,
	}
	_, err := clientset.CoreV1().Secrets("test-ns").Create(context.Background(), secret, metav1.CreateOptions{})
	if err != nil {
		t.Fatalf("failed to create host secret: %v", err)
	}
}

func TestResticRepositoryRepositoryCRUD(t *testing.T) {
	clientset := fake.NewClientset()
	ctx := context.Background()

	createHostSecret(t, clientset, "my-host", "s3:https://bucket.s3.amazonaws.com", map[string][]byte{
		"AWS_ACCESS_KEY_ID":     []byte("AKID"),
		"AWS_SECRET_ACCESS_KEY": []byte("secret-key"),
	})

	hostProvider := newTestHosts(t, clientset, "test-ns")
	resticRepositories := newTestResticRepositories(t, clientset, hostProvider)

	resticRepository, err := resticRepositories.Create(ctx, &model.CreateResticRepositoryInput{
		Name:           "my-repo",
		Namespace:      "test-ns",
		HostRef:        "test-ns/my-host",
		Path:           "backups/db",
		ResticPassword: "restic-pass",
	})
	if err != nil {
		t.Fatalf("Create error: %v", err)
	}
	if resticRepository.Name != "my-repo" {
		t.Errorf("expected name my-repo, got %s", resticRepository.Name)
	}
	if resticRepository.Namespace != "test-ns" {
		t.Errorf("expected namespace test-ns, got %s", resticRepository.Namespace)
	}
	if resticRepository.Type != model.BackendTypeS3 {
		t.Errorf("expected type s3, got %s", resticRepository.Type)
	}
	if resticRepository.URL != "s3:https://bucket.s3.amazonaws.com/backups/db" {
		t.Errorf("expected URL s3:https://bucket.s3.amazonaws.com/backups/db, got %s", resticRepository.URL)
	}
	if resticRepository.HostRef != "test-ns/my-host" {
		t.Errorf("expected hostRef test-ns/my-host, got %s", resticRepository.HostRef)
	}
	if resticRepository.Path != "backups/db" {
		t.Errorf("expected path backups/db, got %s", resticRepository.Path)
	}

	repositories, err := resticRepositories.List(ctx)
	if err != nil {
		t.Fatalf("List error: %v", err)
	}
	if len(repositories) != 1 {
		t.Fatalf("expected 1 repository, got %d", len(repositories))
	}

	resticRepository, err = resticRepositories.Get(ctx, "test-ns", "my-repo")
	if err != nil {
		t.Fatalf("Get error: %v", err)
	}
	if resticRepository.Credentials["RESTIC_PASSWORD"] != "restic-pass" {
		t.Errorf("expected RESTIC_PASSWORD=restic-pass, got %s", resticRepository.Credentials["RESTIC_PASSWORD"])
	}
	if resticRepository.Credentials["AWS_ACCESS_KEY_ID"] != "AKID" {
		t.Errorf("expected merged AWS_ACCESS_KEY_ID=AKID, got %s", resticRepository.Credentials["AWS_ACCESS_KEY_ID"])
	}

	resticRepository, err = resticRepositories.Update(ctx, "test-ns", "my-repo", &model.UpdateResticRepositoryInput{
		Path: "backups/new-db",
	})
	if err != nil {
		t.Fatalf("Update error: %v", err)
	}
	if resticRepository.URL != "s3:https://bucket.s3.amazonaws.com/backups/new-db" {
		t.Errorf("expected updated URL, got %s", resticRepository.URL)
	}

	err = resticRepositories.Delete(ctx, "test-ns", "my-repo")
	if err != nil {
		t.Fatalf("Delete error: %v", err)
	}
	repositories, err = resticRepositories.List(ctx)
	if err != nil {
		t.Fatalf("List after delete error: %v", err)
	}
	if len(repositories) != 0 {
		t.Errorf("expected 0 repositories after delete, got %d", len(repositories))
	}
}

func TestResticRepositoryRepositoryHostResolution(t *testing.T) {
	clientset := fake.NewClientset()
	ctx := context.Background()

	createHostSecret(t, clientset, "s3-host", "s3:https://my-bucket.s3.amazonaws.com", map[string][]byte{
		"AWS_ACCESS_KEY_ID":     []byte("key123"),
		"AWS_SECRET_ACCESS_KEY": []byte("secret456"),
		"AWS_DEFAULT_REGION":    []byte("eu-west-1"),
	})

	hostProvider := newTestHosts(t, clientset, "test-ns")
	resticRepositories := newTestResticRepositories(t, clientset, hostProvider)

	resticRepository, err := resticRepositories.Create(ctx, &model.CreateResticRepositoryInput{
		Name:           "resolved-repo",
		Namespace:      "test-ns",
		HostRef:        "test-ns/s3-host",
		Path:           "data/backups",
		ResticPassword: "pass",
	})
	if err != nil {
		t.Fatalf("Create error: %v", err)
	}

	// the URL joins the host base URL and the path
	expectedURL := "s3:https://my-bucket.s3.amazonaws.com/data/backups"
	if resticRepository.URL != expectedURL {
		t.Errorf("expected URL %s, got %s", expectedURL, resticRepository.URL)
	}

	// Credentials should be merged from host
	if resticRepository.Credentials["RESTIC_REPOSITORY"] != expectedURL {
		t.Errorf("expected RESTIC_REPOSITORY credential, got %s", resticRepository.Credentials["RESTIC_REPOSITORY"])
	}
	if resticRepository.Credentials["RESTIC_PASSWORD"] != "pass" {
		t.Errorf("expected RESTIC_PASSWORD=pass, got %s", resticRepository.Credentials["RESTIC_PASSWORD"])
	}
	if resticRepository.Credentials["AWS_ACCESS_KEY_ID"] != "key123" {
		t.Errorf("expected AWS_ACCESS_KEY_ID=key123, got %s", resticRepository.Credentials["AWS_ACCESS_KEY_ID"])
	}
	if resticRepository.Credentials["AWS_SECRET_ACCESS_KEY"] != "secret456" {
		t.Errorf("expected AWS_SECRET_ACCESS_KEY=secret456, got %s", resticRepository.Credentials["AWS_SECRET_ACCESS_KEY"])
	}
	if resticRepository.Credentials["AWS_DEFAULT_REGION"] != "eu-west-1" {
		t.Errorf("expected AWS_DEFAULT_REGION=eu-west-1, got %s", resticRepository.Credentials["AWS_DEFAULT_REGION"])
	}
}

func TestResticRepositoryRepositoryLegacyFormat(t *testing.T) {
	clientset := fake.NewClientset()
	ctx := context.Background()

	// Create a legacy secret with RESTIC_REPOSITORY directly (no HOST_REF)
	legacySecret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "legacy-repo",
			Namespace: "test-ns",
			Labels: map[string]string{
				"go-cryo.github.com/repository": "true",
			},
		},
		Data: map[string][]byte{
			"RESTIC_REPOSITORY": []byte("s3:https://old-bucket.s3.amazonaws.com/backups"),
			"RESTIC_PASSWORD":   []byte("legacy-pass"),
			"AWS_ACCESS_KEY_ID": []byte("old-key"),
		},
	}
	_, err := clientset.CoreV1().Secrets("test-ns").Create(ctx, legacySecret, metav1.CreateOptions{})
	if err != nil {
		t.Fatalf("create legacy secret: %v", err)
	}

	hostProvider := newTestHosts(t, clientset, "test-ns")
	resticRepositories := newTestResticRepositories(t, clientset, hostProvider)

	resticRepository, err := resticRepositories.Get(ctx, "test-ns", "legacy-repo")
	if err != nil {
		t.Fatalf("Get error: %v", err)
	}

	if resticRepository.URL != "s3:https://old-bucket.s3.amazonaws.com/backups" {
		t.Errorf("expected legacy URL, got %s", resticRepository.URL)
	}
	if resticRepository.Type != model.BackendTypeS3 {
		t.Errorf("expected type s3, got %s", resticRepository.Type)
	}
	if resticRepository.Credentials["RESTIC_PASSWORD"] != "legacy-pass" {
		t.Errorf("expected RESTIC_PASSWORD=legacy-pass, got %s", resticRepository.Credentials["RESTIC_PASSWORD"])
	}
	if resticRepository.Credentials["AWS_ACCESS_KEY_ID"] != "old-key" {
		t.Errorf("expected AWS_ACCESS_KEY_ID=old-key, got %s", resticRepository.Credentials["AWS_ACCESS_KEY_ID"])
	}
	// Legacy format should have no host ref
	if resticRepository.HostRef != "" {
		t.Errorf("expected empty HostRef for legacy format, got %s", resticRepository.HostRef)
	}
}

func TestResticRepositoryRepositorySFTPURL(t *testing.T) {
	clientset := fake.NewClientset()
	ctx := context.Background()

	// SFTP host with trailing colon
	createHostSecret(t, clientset, "sftp-host", "sftp:user@host:", nil)

	hostProvider := newTestHosts(t, clientset, "test-ns")
	resticRepositories := newTestResticRepositories(t, clientset, hostProvider)

	resticRepository, err := resticRepositories.Create(ctx, &model.CreateResticRepositoryInput{
		Name:           "sftp-repo",
		Namespace:      "test-ns",
		HostRef:        "test-ns/sftp-host",
		Path:           "backup/data",
		ResticPassword: "pass",
	})
	if err != nil {
		t.Fatalf("Create error: %v", err)
	}

	// SFTP with trailing colon: baseURL + path (no extra slash)
	expectedURL := "sftp:user@host:backup/data"
	if resticRepository.URL != expectedURL {
		t.Errorf("expected URL %s, got %s", expectedURL, resticRepository.URL)
	}
	if resticRepository.Type != model.BackendTypeSFTP {
		t.Errorf("expected type sftp, got %s", resticRepository.Type)
	}

	// SFTP host without trailing colon
	createHostSecret(t, clientset, "sftp-host2", "sftp:user@host", nil)

	secondRepository, err := resticRepositories.Create(ctx, &model.CreateResticRepositoryInput{
		Name:           "sftp-repo2",
		Namespace:      "test-ns",
		HostRef:        "test-ns/sftp-host2",
		Path:           "backup/data",
		ResticPassword: "pass",
	})
	if err != nil {
		t.Fatalf("Create error: %v", err)
	}

	// SFTP without trailing colon: baseURL + "/" + path
	expectedURL2 := "sftp:user@host/backup/data"
	if secondRepository.URL != expectedURL2 {
		t.Errorf("expected URL %s, got %s", expectedURL2, secondRepository.URL)
	}
}

func TestResticRepositoryRepositorySecretLabels(t *testing.T) {
	clientset := fake.NewClientset()
	ctx := context.Background()

	createHostSecret(t, clientset, "label-host", "s3:https://bucket.s3.amazonaws.com", nil)

	hostProvider := newTestHosts(t, clientset, "test-ns")
	resticRepositories := newTestResticRepositories(t, clientset, hostProvider)

	_, err := resticRepositories.Create(ctx, &model.CreateResticRepositoryInput{
		Name:           "label-repo",
		Namespace:      "test-ns",
		HostRef:        "test-ns/label-host",
		Path:           "data",
		ResticPassword: "pass",
	})
	if err != nil {
		t.Fatalf("Create error: %v", err)
	}

	secret, err := clientset.CoreV1().Secrets("test-ns").Get(ctx, "label-repo", metav1.GetOptions{})
	if err != nil {
		t.Fatalf("Get secret error: %v", err)
	}

	labelVal, ok := secret.Labels["go-cryo.github.com/repository"]
	if !ok {
		t.Error("expected label go-cryo.github.com/repository to be present")
	}
	if labelVal != "true" {
		t.Errorf("expected label value true, got %s", labelVal)
	}
}

func newTestResticRepositories(t *testing.T, clientset *fake.Clientset, hosts hostReader) *ResticRepositoryRepository {
	t.Helper()
	resticRepositories, err := NewResticRepositoryRepository(&ResticRepositoryRepositoryOptions{
		ClientSet: clientset,
		Namespace: "test-ns",
		Hosts:     hosts,
	})
	if err != nil {
		t.Fatalf("NewResticRepositoryRepository: %v", err)
	}
	return resticRepositories
}

func TestResticRepositoryRepositoryUpdateConflict(t *testing.T) {
	clientset := fake.NewClientset()
	createHostSecret(t, clientset, "my-host", "s3:https://bucket.example.com", nil)
	resticRepositories := newTestResticRepositories(t, clientset, newTestHosts(t, clientset, "test-ns"))
	ctx := context.Background()
	if _, err := resticRepositories.Create(ctx, &model.CreateResticRepositoryInput{
		Name: "my-repo", Namespace: "test-ns", HostRef: "test-ns/my-host", Path: "data", ResticPassword: "pass",
	}); err != nil {
		t.Fatalf("Create: %v", err)
	}
	// The fake clientset does not check resourceVersion; the apiserver answers a stale one with 409.
	clientset.PrependReactor("update", "secrets", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, apierrors.NewConflict(schema.GroupResource{Resource: "secrets"}, "my-repo", errors.New("object has been modified"))
	})

	_, err := resticRepositories.Update(ctx, "test-ns", "my-repo", &model.UpdateResticRepositoryInput{Path: "other"})
	if !errors.Is(err, model.ErrConflict) {
		t.Fatalf("Update error = %v, want model.ErrConflict", err)
	}
}

func TestResticRepositoryRepositoryGetMissing(t *testing.T) {
	clientset := fake.NewClientset()
	resticRepositories := newTestResticRepositories(t, clientset, newTestHosts(t, clientset, "test-ns"))
	if _, err := resticRepositories.Get(context.Background(), "test-ns", "missing"); !errors.Is(err, model.ErrNotFound) {
		t.Fatalf("Get error = %v, want model.ErrNotFound", err)
	}
}

// The list reads every host once, not one host per repository (DAT-013).
func TestResticRepositoryRepositoryListReadsTheHostsOnce(t *testing.T) {
	clientset := fake.NewClientset()
	createHostSecret(t, clientset, "my-host", "s3:https://bucket.example.com", nil)
	resticRepositories := newTestResticRepositories(t, clientset, newTestHosts(t, clientset, "test-ns"))
	ctx := context.Background()
	for _, name := range []string{"first", "second", "third"} {
		if _, err := resticRepositories.Create(ctx, &model.CreateResticRepositoryInput{
			Name: name, Namespace: "test-ns", HostRef: "test-ns/my-host", Path: name, ResticPassword: "pass",
		}); err != nil {
			t.Fatal(err)
		}
	}
	clientset.ClearActions()

	listed, err := resticRepositories.List(ctx)
	if err != nil || len(listed) != 3 || listed[0].URL != "s3:https://bucket.example.com/"+listed[0].Path {
		t.Fatalf("List = %v, %v; want the three repositories resolved against the host", listed, err)
	}
	for _, action := range clientset.Actions() {
		if action.GetVerb() == "get" {
			t.Errorf("List read %s on its own: one host list is enough", action.GetResource().Resource)
		}
	}
}
