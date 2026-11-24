package model

import "testing"

func TestDefaultSettings(t *testing.T) {
	settings := DefaultSettings()
	if settings.DefaultStorageClassName != "" || settings.DefaultRetention != nil {
		t.Errorf("DefaultSettings() = %+v, want no storage class and no retention", settings)
	}
	if settings.JobTTLSeconds != 604800 {
		t.Errorf("JobTTLSeconds = %d, want 604800", settings.JobTTLSeconds)
	}
}
