package repository

import (
	"context"
	"testing"

	"github.com/go-cryo/cryo/internal/model"
	"k8s.io/client-go/kubernetes/fake"
)

func TestSettingsRepositoryGetCreatesDefaults(t *testing.T) {
	clientset := fake.NewClientset()
	settingsRepository := newTestSettings(t, clientset, "test-ns")
	ctx := context.Background()

	settings, err := settingsRepository.Get(ctx)
	if err != nil {
		t.Fatalf("Get error: %v", err)
	}

	if settings.JobTTLSeconds != 604800 {
		t.Errorf("expected default JobTTLSeconds 604800, got %d", settings.JobTTLSeconds)
	}
	if settings.DefaultStorageClassName != "" {
		t.Errorf("expected empty DefaultStorageClassName, got %s", settings.DefaultStorageClassName)
	}
	if settings.DefaultRetention != nil {
		t.Errorf("expected nil DefaultRetention, got %+v", settings.DefaultRetention)
	}

	// Second Get should return the same defaults (reading from existing ConfigMap)
	reread, err := settingsRepository.Get(ctx)
	if err != nil {
		t.Fatalf("second Get error: %v", err)
	}
	if reread.JobTTLSeconds != 604800 {
		t.Errorf("expected JobTTLSeconds 604800 on second get, got %d", reread.JobTTLSeconds)
	}
}

func TestSettingsRepositoryUpdate(t *testing.T) {
	clientset := fake.NewClientset()
	settingsRepository := newTestSettings(t, clientset, "test-ns")
	ctx := context.Background()

	// Get first to create defaults
	_, err := settingsRepository.Get(ctx)
	if err != nil {
		t.Fatalf("Get error: %v", err)
	}

	// Update with new values
	newStorageClass := "fast-ssd"
	var newTTL int32 = 86400
	settings, err := settingsRepository.Update(ctx, &model.UpdateSettingsInput{
		DefaultStorageClassName: &newStorageClass,
		JobTTLSeconds:           &newTTL,
		DefaultRetention: &model.RetentionPolicy{
			KeepLast:  5,
			KeepDaily: 7,
		},
	})
	if err != nil {
		t.Fatalf("Update error: %v", err)
	}

	if settings.DefaultStorageClassName != "fast-ssd" {
		t.Errorf("expected DefaultStorageClassName fast-ssd, got %s", settings.DefaultStorageClassName)
	}
	if settings.JobTTLSeconds != 86400 {
		t.Errorf("expected JobTTLSeconds 86400, got %d", settings.JobTTLSeconds)
	}
	if settings.DefaultRetention == nil {
		t.Fatal("expected DefaultRetention to be set")
	}
	if settings.DefaultRetention.KeepLast != 5 {
		t.Errorf("expected KeepLast 5, got %d", settings.DefaultRetention.KeepLast)
	}
	if settings.DefaultRetention.KeepDaily != 7 {
		t.Errorf("expected KeepDaily 7, got %d", settings.DefaultRetention.KeepDaily)
	}

	// Verify persisted by reading again
	reread, err := settingsRepository.Get(ctx)
	if err != nil {
		t.Fatalf("Get after update error: %v", err)
	}
	if reread.DefaultStorageClassName != "fast-ssd" {
		t.Errorf("expected persisted DefaultStorageClassName fast-ssd, got %s", reread.DefaultStorageClassName)
	}
	if reread.JobTTLSeconds != 86400 {
		t.Errorf("expected persisted JobTTLSeconds 86400, got %d", reread.JobTTLSeconds)
	}
}

func TestSettingsRepositoryJobTTLMinimum(t *testing.T) {
	clientset := fake.NewClientset()
	settingsRepository := newTestSettings(t, clientset, "test-ns")
	ctx := context.Background()

	// Get to create defaults
	_, err := settingsRepository.Get(ctx)
	if err != nil {
		t.Fatalf("Get error: %v", err)
	}

	// Update with JobTTLSeconds = 0
	var zeroTTL int32 = 0
	_, err = settingsRepository.Update(ctx, &model.UpdateSettingsInput{
		JobTTLSeconds: &zeroTTL,
	})
	if err != nil {
		t.Fatalf("Update error: %v", err)
	}

	// On read, parseSettings should default 0 back to 604800
	settings, err := settingsRepository.Get(ctx)
	if err != nil {
		t.Fatalf("Get after zero TTL update error: %v", err)
	}
	if settings.JobTTLSeconds != 604800 {
		t.Errorf("expected JobTTLSeconds to be defaulted to 604800 when 0, got %d", settings.JobTTLSeconds)
	}
}

func TestSettingsRepositoryEmptyNamespaceFallback(t *testing.T) {
	clientset := fake.NewClientset()
	// Empty namespace should fall back to "default"
	settingsRepository := newTestSettings(t, clientset, "")
	ctx := context.Background()

	settings, err := settingsRepository.Get(ctx)
	if err != nil {
		t.Fatalf("Get error: %v", err)
	}
	if settings.JobTTLSeconds != 604800 {
		t.Errorf("expected default JobTTLSeconds 604800, got %d", settings.JobTTLSeconds)
	}
}

func TestSettingsRepositoryPartialUpdate(t *testing.T) {
	clientset := fake.NewClientset()
	settingsRepository := newTestSettings(t, clientset, "test-ns")
	ctx := context.Background()

	// Create defaults
	_, err := settingsRepository.Get(ctx)
	if err != nil {
		t.Fatalf("Get error: %v", err)
	}

	// Update only storage class
	storageClass := "premium"
	_, err = settingsRepository.Update(ctx, &model.UpdateSettingsInput{
		DefaultStorageClassName: &storageClass,
	})
	if err != nil {
		t.Fatalf("Update error: %v", err)
	}

	settings, err := settingsRepository.Get(ctx)
	if err != nil {
		t.Fatalf("Get error: %v", err)
	}
	if settings.DefaultStorageClassName != "premium" {
		t.Errorf("expected premium, got %s", settings.DefaultStorageClassName)
	}
	// TTL should still be default
	if settings.JobTTLSeconds != 604800 {
		t.Errorf("expected JobTTLSeconds to remain 604800, got %d", settings.JobTTLSeconds)
	}
}

func newTestSettings(t *testing.T, clientset *fake.Clientset, namespace string) *SettingsRepository {
	t.Helper()
	settingsRepository, err := NewSettingsRepository(&SettingsRepositoryOptions{ClientSet: clientset, Namespace: namespace})
	if err != nil {
		t.Fatalf("NewSettingsRepository: %v", err)
	}
	return settingsRepository
}
