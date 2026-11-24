package service

import (
	"context"
	"errors"

	"github.com/go-cryo/cryo/internal/model"
)

// SettingsServiceOptions configures a SettingsService.
type SettingsServiceOptions struct {
	Settings settingsStore // required
}

// SettingsService reads and changes the controller-wide defaults.
type SettingsService struct {
	settings settingsStore
}

// NewSettingsService builds the service from options.
func NewSettingsService(options *SettingsServiceOptions) (*SettingsService, error) {
	if options == nil || options.Settings == nil {
		return nil, errors.New("settings service: Settings is required")
	}
	return &SettingsService{settings: options.Settings}, nil
}

// Get returns the settings, the defaults before an operator changed anything.
func (s *SettingsService) Get(ctx context.Context) (*model.Settings, error) {
	return s.settings.Get(ctx)
}

// Update changes the settings. Invalid values are a *model.FieldError.
func (s *SettingsService) Update(ctx context.Context, input *model.UpdateSettingsInput) (*model.Settings, error) {
	if err := input.Validate(); err != nil {
		return nil, err
	}
	return s.settings.Update(ctx, input)
}

// settingsReader supplies the staging and job TTL defaults.
type settingsReader interface {
	Get(ctx context.Context) (*model.Settings, error)
}

// settingsStore keeps the settings.
type settingsStore interface {
	settingsReader
	Update(ctx context.Context, input *model.UpdateSettingsInput) (*model.Settings, error)
}
