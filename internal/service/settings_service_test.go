package service

import (
	"context"
	"errors"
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
	if current.JobDeadlineSeconds != model.DefaultJobDeadlineSeconds {
		t.Errorf("JobDeadlineSeconds = %d, want the default", current.JobDeadlineSeconds)
	}

	twoDays, zero := int64(172800), int64(0)
	if updated, err := settings.Update(ctx, &model.UpdateSettingsInput{JobDeadlineSeconds: &twoDays}); err != nil || updated.JobDeadlineSeconds != twoDays {
		t.Errorf("Update deadline = %+v, %v", updated, err)
	}
	var fieldError *model.FieldError
	if _, err := settings.Update(ctx, &model.UpdateSettingsInput{JobDeadlineSeconds: &zero}); !errors.As(err, &fieldError) {
		t.Errorf("Update with a zero deadline = %v, want a FieldError", err)
	}
	if current, err := settings.Get(ctx); err != nil || current.JobDeadlineSeconds != twoDays {
		t.Errorf("after a refused update the settings are %+v, %v, want the deadline unchanged", current, err)
	}
}

func TestSettingsServiceClearsTheDefaults(t *testing.T) {
	settingsRepository, err := repository.NewSettingsRepository(&repository.SettingsRepositoryOptions{ClientSet: fake.NewClientset(), Namespace: "ops"})
	if err != nil {
		t.Fatal(err)
	}
	settings, err := NewSettingsService(&SettingsServiceOptions{Settings: settingsRepository})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	storageClass, empty := "fast", ""
	if _, err := settings.Update(ctx, &model.UpdateSettingsInput{DefaultStorageClassName: &storageClass, DefaultRetention: &model.RetentionPolicy{KeepDaily: 7}}); err != nil {
		t.Fatal(err)
	}
	var fieldError *model.FieldError
	if _, err := settings.Update(ctx, &model.UpdateSettingsInput{DefaultRetention: &model.RetentionPolicy{KeepDaily: 1}, ClearDefaultRetention: true}); !errors.As(err, &fieldError) || fieldError.Field != "clearDefaultRetention" {
		t.Fatalf("a retention and its clear flag = %v, want a FieldError on clearDefaultRetention", err)
	}
	cleared, err := settings.Update(ctx, &model.UpdateSettingsInput{DefaultStorageClassName: &empty, ClearDefaultRetention: true})
	if err != nil {
		t.Fatal(err)
	}
	if cleared.DefaultStorageClassName != "" || cleared.DefaultRetention != nil {
		t.Errorf("after clearing: %+v, want no storage class and no retention", cleared)
	}
}
