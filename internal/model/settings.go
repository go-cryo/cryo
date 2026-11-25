package model

import (
	"errors"
	"fmt"
)

// DefaultJobTTLSeconds keeps finished backup Jobs, and with them the run history, for 7 days.
const DefaultJobTTLSeconds int32 = 604800

// DefaultJobDeadlineSeconds bounds a worker Job, retries included, to 24 h like the CronJob cryo
// replaced: a stuck worker fails its run and alerts instead of holding the backup job forever.
const DefaultJobDeadlineSeconds int64 = 86400

// Settings are the controller-wide defaults operators change at runtime.
type Settings struct {
	DefaultStorageClassName string           `json:"defaultStorageClassName" yaml:"defaultStorageClassName"`
	DefaultRetention        *RetentionPolicy `json:"defaultRetention,omitempty" yaml:"defaultRetention,omitempty"`
	JobTTLSeconds           int32            `json:"jobTTLSeconds" yaml:"jobTTLSeconds"`
	// JobDeadlineSeconds is the worker deadline of every job without its own deadlineSeconds.
	JobDeadlineSeconds int64 `json:"jobDeadlineSeconds" yaml:"jobDeadlineSeconds"`
}

// DefaultSettings are the settings before an operator changed anything.
func DefaultSettings() *Settings {
	return &Settings{JobTTLSeconds: DefaultJobTTLSeconds, JobDeadlineSeconds: DefaultJobDeadlineSeconds}
}

// UpdateSettingsInput changes the settings; nil values keep the current ones, an empty
// DefaultStorageClassName clears it and ClearDefaultRetention removes the default retention.
type UpdateSettingsInput struct {
	DefaultStorageClassName *string          `json:"defaultStorageClassName,omitempty"`
	DefaultRetention        *RetentionPolicy `json:"defaultRetention,omitempty"`
	JobTTLSeconds           *int32           `json:"jobTTLSeconds,omitempty"`
	JobDeadlineSeconds      *int64           `json:"jobDeadlineSeconds,omitempty"`
	ClearDefaultRetention   bool             `json:"clearDefaultRetention,omitempty"`
}

// Validate checks the given values; every problem is a *FieldError.
func (i *UpdateSettingsInput) Validate() error {
	var problems []error
	if i.JobDeadlineSeconds != nil && *i.JobDeadlineSeconds <= 0 {
		problems = append(problems, &FieldError{Field: "jobDeadlineSeconds", Reason: fmt.Sprintf("must be more than 0 seconds, got %d", *i.JobDeadlineSeconds)})
	}
	if i.ClearDefaultRetention && i.DefaultRetention != nil {
		problems = append(problems, &FieldError{Field: "clearDefaultRetention", Reason: clearConflictReason})
	}
	return errors.Join(problems...)
}
