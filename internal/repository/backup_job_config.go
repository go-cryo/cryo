package repository

import (
	"fmt"
	"slices"

	"github.com/go-cryo/cryo/internal/model"
	"gopkg.in/yaml.v3"
)

// backupJobConfig is the YAML a backup job ConfigMap holds under the "config" key, the format operators
// write through GitOps.
type backupJobConfig struct {
	Type          model.BackupJobType    `yaml:"type"`
	Schedule      string                 `yaml:"schedule"`
	Suspend       bool                   `yaml:"suspend,omitempty"`
	RepositoryRef string                 `yaml:"repositoryRef"`
	Image         string                 `yaml:"image,omitempty"`
	Retention     *model.RetentionPolicy `yaml:"retention,omitempty"`
	// DeadlineSeconds overrides the settings' jobDeadlineSeconds for this job.
	DeadlineSeconds *int64                `yaml:"deadlineSeconds,omitempty"`
	Postgres        *model.PostgresConfig `yaml:"psql,omitempty"`
	S3              *model.S3Config       `yaml:"s3,omitempty"`
	PVC             *model.PVCConfig      `yaml:"pvc,omitempty"`
}

// parseBackupJobConfig reads and validates the YAML of a backup job; a config that fails validation
// wraps a *model.FieldError (so model.ErrInvalid) and still comes back as far as it parsed.
func parseBackupJobConfig(data string) (*backupJobConfig, error) {
	config, err := unmarshalBackupJobConfig(data)
	if err != nil {
		return config, err
	}
	return config, config.validated()
}

// unmarshalBackupJobConfig reads the YAML of a backup job without validating it; YAML that does not
// parse is model.ErrInvalid and an empty config.
func unmarshalBackupJobConfig(data string) (*backupJobConfig, error) {
	var config backupJobConfig
	if err := yaml.Unmarshal([]byte(data), &config); err != nil {
		return &backupJobConfig{}, fmt.Errorf("parsing backup job config: %w: %w", model.ErrInvalid, err)
	}
	return &config, nil
}

// validated is validate's *model.FieldError wrapped as the invalid config it makes, nil for a valid one.
func (c *backupJobConfig) validated() error {
	if err := c.validate(); err != nil {
		return fmt.Errorf("backup job config %w: %w", model.ErrInvalid, err)
	}
	return nil
}

// knownType reports whether the config's type is one cryo runs.
func (c *backupJobConfig) knownType() bool {
	return slices.Contains([]model.BackupJobType{model.BackupJobTypePostgres, model.BackupJobTypeS3, model.BackupJobTypePVC}, c.Type)
}

// validate answers the first *model.FieldError of the config, named by its YAML key.
func (c *backupJobConfig) validate() error {
	switch {
	case c.Type == "":
		return &model.FieldError{Field: "type", Reason: "is required"}
	case model.ValidateSchedule(c.Schedule) != nil:
		return model.ValidateSchedule(c.Schedule) // the scheduler refuses it, so the job is invalid, not silently unscheduled
	case c.RepositoryRef == "":
		return &model.FieldError{Field: "repositoryRef", Reason: "is required"}
	}
	switch c.Type {
	case model.BackupJobTypePostgres:
		if c.Postgres == nil {
			return &model.FieldError{Field: "psql", Reason: "is required for type psql"}
		}
	case model.BackupJobTypeS3:
		if c.S3 == nil {
			return &model.FieldError{Field: "s3", Reason: "is required for type s3"}
		}
	case model.BackupJobTypePVC:
		if c.PVC == nil {
			return &model.FieldError{Field: "pvc", Reason: "is required for type pvc"}
		}
	default:
		return &model.FieldError{Field: "type", Reason: fmt.Sprintf("unknown backup job type %q, want psql, s3 or pvc", c.Type)}
	}
	return nil
}

// apply copies the non-empty values of input into the config. The credential blocks are replaced by
// the caller once their Secrets are written.
func (c *backupJobConfig) apply(input *model.UpdateBackupJobInput) {
	if input.Type != "" {
		c.Type = input.Type
	}
	if input.Schedule != "" {
		c.Schedule = input.Schedule
	}
	if input.Suspend != nil {
		c.Suspend = *input.Suspend
	}
	if input.RepositoryRef != "" {
		c.RepositoryRef = input.RepositoryRef
	}
	if input.Image != "" {
		c.Image = input.Image
	}
	if input.Retention != nil {
		c.Retention = input.Retention
	}
	if input.DeadlineSeconds != nil {
		c.DeadlineSeconds = input.DeadlineSeconds
	}
	if input.PVC != nil {
		c.PVC = input.PVC
	}
	if input.ClearImage {
		c.Image = ""
	}
	if input.ClearRetention {
		c.Retention = nil
	}
	if input.ClearDeadlineSeconds {
		c.DeadlineSeconds = nil
	}
}
