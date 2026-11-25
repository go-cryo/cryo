package model

import (
	"errors"
	"strings"
	"testing"
)

func TestBackupJobValidate(t *testing.T) {
	tests := []struct {
		name      string
		postgres  *PostgresConfig
		s3        *S3Config
		wantField string // the field of the one problem; empty means valid
	}{
		{"absent means pvc", &PostgresConfig{}, nil, ""},
		{"pvc with storage class", &PostgresConfig{StagingVolume: StagingVolumePVC, StagingStorageClassName: "fast", StagingSize: "5Gi"}, nil, ""},
		{"emptyDir with size", nil, &S3Config{StagingVolume: StagingVolumeEmptyDir, StagingSize: "20Gi"}, ""},
		{"unknown volume", nil, &S3Config{StagingVolume: "hostPath"}, "s3.stagingVolume"},
		{"emptyDir with storage class", &PostgresConfig{StagingVolume: StagingVolumeEmptyDir, StagingStorageClassName: "fast"}, nil, "psql.stagingStorageClassName"},
		{"bad quantity", nil, &S3Config{StagingSize: "twenty gigs"}, "s3.stagingSize"},
		{"pvc job without blocks", nil, nil, ""},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			err := (&BackupJob{Postgres: test.postgres, S3: test.s3}).Validate()
			if test.wantField == "" {
				if err != nil {
					t.Fatalf("Validate = %v, want valid", err)
				}
				return
			}
			var fieldError *FieldError
			if !errors.As(err, &fieldError) || fieldError.Field != test.wantField || !errors.Is(err, ErrInvalid) {
				t.Fatalf("Validate = %v, want an ErrInvalid FieldError for %s", err, test.wantField)
			}
		})
	}
}

func TestBackupJobValidateDeadline(t *testing.T) {
	for _, seconds := range []int64{0, -1} {
		var fieldError *FieldError
		err := (&BackupJob{DeadlineSeconds: &seconds}).Validate()
		if !errors.As(err, &fieldError) || fieldError.Field != "deadlineSeconds" {
			t.Errorf("deadlineSeconds %d: Validate = %v, want a FieldError for deadlineSeconds", seconds, err)
		}
	}
	hours := int64(7200)
	if err := (&BackupJob{DeadlineSeconds: &hours}).Validate(); err != nil {
		t.Errorf("deadlineSeconds 7200: Validate = %v", err)
	}
}

func TestUpdateSettingsInputValidate(t *testing.T) {
	zero, day := int64(0), int64(86400)
	var fieldError *FieldError
	if err := (&UpdateSettingsInput{JobDeadlineSeconds: &zero}).Validate(); !errors.As(err, &fieldError) || fieldError.Field != "jobDeadlineSeconds" {
		t.Errorf("jobDeadlineSeconds 0: Validate = %v, want a FieldError", err)
	}
	if err := (&UpdateSettingsInput{JobDeadlineSeconds: &day}).Validate(); err != nil {
		t.Errorf("jobDeadlineSeconds 86400: Validate = %v", err)
	}
	if err := (&UpdateSettingsInput{}).Validate(); err != nil {
		t.Errorf("empty input: Validate = %v", err)
	}
}

func TestValidateNamesTheAllowedVolumes(t *testing.T) {
	err := (&BackupJob{S3: &S3Config{StagingVolume: "hostPath"}}).Validate()
	var fieldError *FieldError
	if !errors.As(err, &fieldError) || fieldError.Field != "s3.stagingVolume" || !strings.Contains(fieldError.Reason, "pvc, emptyDir") {
		t.Errorf("Validate = %v, want the allowed values named", err)
	}
}

func TestStagingVolumeOrDefault(t *testing.T) {
	if got := StagingVolume("").OrDefault(); got != StagingVolumePVC {
		t.Errorf("absent volume = %q, want pvc", got)
	}
	if got := StagingVolumeEmptyDir.OrDefault(); got != StagingVolumeEmptyDir {
		t.Errorf("emptyDir = %q", got)
	}
}
