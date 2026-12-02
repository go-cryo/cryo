package controller

import (
	"context"
	"net/http"

	"github.com/govengers/auth/authorization"
	"github.com/govengers/livewire"

	"github.com/go-cryo/cryo/internal/model"
)

// SettingsService is what the settings declarations call.
type SettingsService interface {
	Get(ctx context.Context) (*model.Settings, error)
	Update(ctx context.Context, input *model.UpdateSettingsInput) (*model.Settings, error)
}

// SettingsItem are the controller-wide defaults: the staging storage class, the retention of jobs
// without their own, how long finished worker Jobs (the run history) stay, and the worker deadline of
// jobs without their own deadlineSeconds.
type SettingsItem struct {
	DefaultStorageClassName string     `json:"defaultStorageClassName"`
	DefaultRetention        *Retention `json:"defaultRetention,omitempty"`
	JobTTLSeconds           int32      `json:"jobTTLSeconds"`
	JobDeadlineSeconds      int64      `json:"jobDeadlineSeconds"`
}

// UpdateSettingsPayload changes the settings; an absent value keeps the current one, an empty
// defaultStorageClassName clears it and clearDefaultRetention removes the default retention (not
// together with a new one).
type UpdateSettingsPayload struct {
	DefaultStorageClassName *string    `json:"defaultStorageClassName,omitempty"`
	DefaultRetention        *Retention `json:"defaultRetention,omitempty"`
	JobTTLSeconds           *int32     `json:"jobTTLSeconds,omitempty" check:"omitnil,gte=0"`
	JobDeadlineSeconds      *int64     `json:"jobDeadlineSeconds,omitempty"`
	ClearDefaultRetention   bool       `json:"clearDefaultRetention,omitempty"`
}

// settingsController translates the settings declarations into SettingsService calls.
type settingsController struct {
	settings SettingsService
}

func (c *settingsController) declarations() []livewire.Declaration {
	return []livewire.Declaration{
		livewire.NewObject("settings", "/settings", &livewire.ObjectOptions[SettingsItem, livewire.NoParameters]{
			Description: "The controller-wide defaults.",
			Tables:      []string{tableSettings}, Read: authorization.IsUser(), Load: c.get,
		}),
		livewire.NewMutation("updateSettings", http.MethodPut, "/settings", &livewire.MutationOptions[livewire.NoParameters, UpdateSettingsPayload, SettingsItem]{
			Description: "Changes the settings the body carries; jobDeadlineSeconds must be more than 0, an empty defaultStorageClassName clears it, clearDefaultRetention removes the default retention.",
			Check:       authorization.IsUser(),
			Handle:      validated(c.update),
		}),
	}
}

func (c *settingsController) get(ctx context.Context, _ *livewire.NoParameters) (*SettingsItem, error) {
	settings, err := c.settings.Get(ctx)
	if err != nil {
		return nil, responseError(err)
	}
	return new(toSettingsItem(settings)), nil
}

func (c *settingsController) update(ctx context.Context, _ *livewire.NoParameters, body *UpdateSettingsPayload) (*SettingsItem, error) {
	settings, err := c.settings.Update(ctx, &model.UpdateSettingsInput{
		DefaultStorageClassName: body.DefaultStorageClassName,
		DefaultRetention:        toRetentionPolicy(body.DefaultRetention),
		JobTTLSeconds:           body.JobTTLSeconds,
		JobDeadlineSeconds:      body.JobDeadlineSeconds,
		ClearDefaultRetention:   body.ClearDefaultRetention,
	})
	if err != nil {
		return nil, responseError(err)
	}
	return new(toSettingsItem(settings)), nil
}

func toSettingsItem(settings *model.Settings) SettingsItem {
	return SettingsItem{
		DefaultStorageClassName: settings.DefaultStorageClassName,
		DefaultRetention:        toRetention(settings.DefaultRetention),
		JobTTLSeconds:           settings.JobTTLSeconds,
		JobDeadlineSeconds:      settings.JobDeadlineSeconds,
	}
}
