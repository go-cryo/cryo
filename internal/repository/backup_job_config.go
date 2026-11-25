package repository

import (
	"errors"
	"fmt"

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
// wraps model.ErrInvalid and still comes back as far as it parsed.
func parseBackupJobConfig(data string) (*backupJobConfig, error) {
	var config backupJobConfig
	if err := yaml.Unmarshal([]byte(data), &config); err != nil {
		return &backupJobConfig{}, fmt.Errorf("parsing backup job config: %w: %w", model.ErrInvalid, err)
	}
	if err := config.validate(); err != nil {
		return &config, fmt.Errorf("backup job config %w: %w", model.ErrInvalid, err)
	}
	return &config, nil
}

func (c *backupJobConfig) validate() error {
	switch {
	case c.Type == "":
		return errors.New("missing 'type' field")
	case c.Schedule == "":
		return errors.New("missing 'schedule' field")
	case c.RepositoryRef == "":
		return errors.New("missing 'repositoryRef' field")
	}
	switch c.Type {
	case model.BackupJobTypePostgres:
		if c.Postgres == nil {
			return errors.New("type 'psql' requires 'psql' config block")
		}
	case model.BackupJobTypeS3:
		if c.S3 == nil {
			return errors.New("type 's3' requires 's3' config block")
		}
	case model.BackupJobTypePVC:
		if c.PVC == nil {
			return errors.New("type 'pvc' requires 'pvc' config block")
		}
	default:
		return fmt.Errorf("unknown backup job type: %s", c.Type)
	}
	return nil
}

// apply copies the non-empty values of input into the config. The credential blocks are replaced by
// the caller once their Secrets are written.
func (c *backupJobConfig) apply(input *model.UpdateBackupJobInput) {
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
