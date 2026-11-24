package service

import (
	"context"
	"testing"

	"github.com/go-cryo/cryo/internal/model"
	"github.com/go-cryo/cryo/internal/repository"
	"k8s.io/client-go/kubernetes/fake"
)

func TestSettingsService(t *testing.T) {
	settingsRepository, err := repository.NewSettingsRepository(&repository.SettingsRepositoryOptions{ClientSet: fake.NewClientset(), Namespace: "ops"})
	if err != nil {
		t.Fatal(err)
	}
	settings, err := NewSettingsService(&SettingsServiceOptions{Settings: settingsRepository})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()

	current, err := settings.Get(ctx)
	if err != nil || current.JobTTLSeconds != model.DefaultJobTTLSeconds {
		t.Fatalf("Get = %+v, %v; want the defaults", current, err)
	}
	storageClass := "fast"
	if _, err := settings.Update(ctx, &model.UpdateSettingsInput{DefaultStorageClassName: &storageClass}); err != nil {
		t.Fatal(err)
	}
	if current, err := settings.Get(ctx); err != nil || current.DefaultStorageClassName != "fast" {
		t.Errorf("Get after Update = %+v, %v; want storage class fast", current, err)
	}
}
