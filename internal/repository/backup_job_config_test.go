package repository

import (
	"errors"
	"testing"

	"github.com/go-cryo/cryo/internal/model"
)

// parseBackupJobConfig reads and validates the YAML of a backup job the way toBackupJob does; a config
// that fails validation wraps a *model.FieldError (so model.ErrInvalid) and still comes back as far as it
// parsed.
func parseBackupJobConfig(data string) (*backupJobConfig, error) {
	config, err := unmarshalBackupJobConfig(data)
	if err != nil {
		return config, err
	}
	return config, config.validated()
}

func TestParseBackupJobConfigValidPSQL(t *testing.T) {
	data := `
type: psql
schedule: "0 2 * * *"
repositoryRef: default/my-repo
psql:
  hostname: db.example.com
  port: 5432
  username: admin
  database: mydb
`
	config, err := parseBackupJobConfig(data)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if config.Type != model.BackupJobTypePostgres {
		t.Errorf("Type = %q, want %q", config.Type, model.BackupJobTypePostgres)
	}
	if config.Schedule != "0 2 * * *" {
		t.Errorf("Schedule = %q, want %q", config.Schedule, "0 2 * * *")
	}
	if config.RepositoryRef != "default/my-repo" {
		t.Errorf("RepositoryRef = %q, want %q", config.RepositoryRef, "default/my-repo")
	}
	if config.Postgres == nil {
		t.Fatal("PSQL config is nil")
	}
	if config.Postgres.Hostname != "db.example.com" {
		t.Errorf("PSQL.Hostname = %q, want %q", config.Postgres.Hostname, "db.example.com")
	}
	if config.Postgres.Port != 5432 {
		t.Errorf("PSQL.Port = %d, want %d", config.Postgres.Port, 5432)
	}
}

func TestParseBackupJobConfigValidS3(t *testing.T) {
	data := `
type: s3
schedule: "0 3 * * *"
repositoryRef: default/my-repo
s3:
  endpoint: s3.amazonaws.com
  bucket: my-bucket
`
	config, err := parseBackupJobConfig(data)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if config.Type != model.BackupJobTypeS3 {
		t.Errorf("Type = %q, want %q", config.Type, model.BackupJobTypeS3)
	}
	if config.S3 == nil {
		t.Fatal("S3 config is nil")
	}
	if config.S3.Endpoint != "s3.amazonaws.com" {
		t.Errorf("S3.Endpoint = %q, want %q", config.S3.Endpoint, "s3.amazonaws.com")
	}
	if config.S3.Bucket != "my-bucket" {
		t.Errorf("S3.Bucket = %q, want %q", config.S3.Bucket, "my-bucket")
	}
}

func TestParseBackupJobConfigValidPVC(t *testing.T) {
	data := `
type: pvc
schedule: "0 4 * * *"
repositoryRef: default/my-repo
pvc:
  claimName: my-pvc
  volumeSnapshotClassName: csi-snapclass
  snapshotRetention: 3
  stagingStorageClassName: fast-delete
`
	config, err := parseBackupJobConfig(data)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if config.Type != model.BackupJobTypePVC {
		t.Errorf("Type = %q, want %q", config.Type, model.BackupJobTypePVC)
	}
	if config.PVC == nil {
		t.Fatal("PVC config is nil")
	}
	if config.PVC.ClaimName != "my-pvc" {
		t.Errorf("PVC.ClaimName = %q, want %q", config.PVC.ClaimName, "my-pvc")
	}
	if config.PVC.VolumeSnapshotClassName != "csi-snapclass" {
		t.Errorf("PVC.VolumeSnapshotClassName = %q, want %q", config.PVC.VolumeSnapshotClassName, "csi-snapclass")
	}
	if config.PVC.SnapshotRetention != 3 {
		t.Errorf("PVC.SnapshotRetention = %d, want %d", config.PVC.SnapshotRetention, 3)
	}
	if config.PVC.StagingStorageClassName != "fast-delete" {
		t.Errorf("PVC.StagingStorageClassName = %q, want %q", config.PVC.StagingStorageClassName, "fast-delete")
	}
}

func TestParseBackupJobConfigNamesTheInvalidField(t *testing.T) {
	tests := []struct {
		name      string
		data      string
		wantField string
	}{
		{"missing type", "schedule: \"0 2 * * *\"\nrepositoryRef: default/my-repo\npsql:\n  hostname: db.example.com\n", "type"},
		{"missing schedule", "type: psql\nrepositoryRef: default/my-repo\npsql:\n  hostname: db.example.com\n", "schedule"},
		{"schedule cron cannot parse", "type: psql\nschedule: nightly\nrepositoryRef: default/my-repo\npsql:\n  hostname: db.example.com\n", "schedule"},
		{"missing repositoryRef", "type: psql\nschedule: \"0 2 * * *\"\npsql:\n  hostname: db.example.com\n", "repositoryRef"},
		{"psql without its block", "type: psql\nschedule: \"0 2 * * *\"\nrepositoryRef: default/my-repo\n", "psql"},
		{"s3 without its block", "type: s3\nschedule: \"0 2 * * *\"\nrepositoryRef: default/my-repo\n", "s3"},
		{"pvc without its block", "type: pvc\nschedule: \"0 2 * * *\"\nrepositoryRef: default/my-repo\n", "pvc"},
		{"unknown type", "type: mysql\nschedule: \"0 2 * * *\"\nrepositoryRef: default/my-repo\n", "type"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			_, err := parseBackupJobConfig(test.data)
			var fieldError *model.FieldError
			if !errors.As(err, &fieldError) || !errors.Is(err, model.ErrInvalid) {
				t.Fatalf("error %v, want a *model.FieldError", err)
			}
			if fieldError.Field != test.wantField {
				t.Errorf("field %q, want %q", fieldError.Field, test.wantField)
			}
		})
	}
}

func TestParseBackupJobConfigInvalidYAML(t *testing.T) {
	data := `
type: psql
  bad indent: [
`
	_, err := parseBackupJobConfig(data)
	if err == nil {
		t.Fatal("expected error for invalid YAML")
	}
}

func TestParseBackupJobConfigRetentionPolicy(t *testing.T) {
	data := `
type: psql
schedule: "0 2 * * *"
repositoryRef: default/my-repo
retention:
  keepLast: 5
  keepDaily: 7
  keepWeekly: 4
  keepMonthly: 12
psql:
  hostname: db.example.com
  username: admin
  database: mydb
`
	config, err := parseBackupJobConfig(data)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if config.Retention == nil {
		t.Fatal("Retention is nil")
	}
	if config.Retention.KeepLast != 5 {
		t.Errorf("Retention.KeepLast = %d, want %d", config.Retention.KeepLast, 5)
	}
	if config.Retention.KeepDaily != 7 {
		t.Errorf("Retention.KeepDaily = %d, want %d", config.Retention.KeepDaily, 7)
	}
	if config.Retention.KeepWeekly != 4 {
		t.Errorf("Retention.KeepWeekly = %d, want %d", config.Retention.KeepWeekly, 4)
	}
	if config.Retention.KeepMonthly != 12 {
		t.Errorf("Retention.KeepMonthly = %d, want %d", config.Retention.KeepMonthly, 12)
	}
}

func TestParseBackupJobConfigSuspendAndImage(t *testing.T) {
	data := `
type: psql
schedule: "0 2 * * *"
repositoryRef: default/my-repo
suspend: true
image: custom-image:latest
psql:
  hostname: db.example.com
  username: admin
  database: mydb
`
	config, err := parseBackupJobConfig(data)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !config.Suspend {
		t.Error("Suspend should be true")
	}
	if config.Image != "custom-image:latest" {
		t.Errorf("Image = %q, want %q", config.Image, "custom-image:latest")
	}
}
