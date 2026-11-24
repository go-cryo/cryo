package model

// DefaultJobTTLSeconds keeps finished backup Jobs, and with them the run history, for 7 days.
const DefaultJobTTLSeconds int32 = 604800

// Settings are the controller-wide defaults operators change at runtime.
type Settings struct {
	DefaultStorageClassName string           `json:"defaultStorageClassName" yaml:"defaultStorageClassName"`
	DefaultRetention        *RetentionPolicy `json:"defaultRetention,omitempty" yaml:"defaultRetention,omitempty"`
	JobTTLSeconds           int32            `json:"jobTTLSeconds" yaml:"jobTTLSeconds"`
}

// DefaultSettings are the settings before an operator changed anything.
func DefaultSettings() *Settings {
	return &Settings{JobTTLSeconds: DefaultJobTTLSeconds}
}

// UpdateSettingsInput changes the settings; nil values keep the current ones.
type UpdateSettingsInput struct {
	DefaultStorageClassName *string          `json:"defaultStorageClassName,omitempty"`
	DefaultRetention        *RetentionPolicy `json:"defaultRetention,omitempty"`
	JobTTLSeconds           *int32           `json:"jobTTLSeconds,omitempty"`
}
