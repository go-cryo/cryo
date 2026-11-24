package backupjob

import (
	"fmt"

	"github.com/go-cryo/cryo/internal/model"
	"gopkg.in/yaml.v3"
)

type BackupJobConfig struct {
	Type          model.BackupJobType    `yaml:"type"`
	Schedule      string                 `yaml:"schedule"`
	Suspend       bool                   `yaml:"suspend,omitempty"`
	RepositoryRef string                 `yaml:"repositoryRef"`
	Image         string                 `yaml:"image,omitempty"`
	Retention     *model.RetentionPolicy `yaml:"retention,omitempty"`
	Postgres      *model.PostgresConfig  `yaml:"psql,omitempty"`
	S3            *model.S3Config        `yaml:"s3,omitempty"`
	PVC           *model.PVCConfig       `yaml:"pvc,omitempty"`
}

func ParseConfig(data string) (*BackupJobConfig, error) {
	var cfg BackupJobConfig
	if err := yaml.Unmarshal([]byte(data), &cfg); err != nil {
		return nil, fmt.Errorf("parsing backup job config: %w", err)
	}

	if cfg.Type == "" {
		return nil, fmt.Errorf("backup job config missing 'type' field")
	}
	if cfg.Schedule == "" {
		return nil, fmt.Errorf("backup job config missing 'schedule' field")
	}
	if cfg.RepositoryRef == "" {
		return nil, fmt.Errorf("backup job config missing 'repositoryRef' field")
	}

	switch cfg.Type {
	case model.BackupJobTypePostgres:
		if cfg.Postgres == nil {
			return nil, fmt.Errorf("backup job type 'psql' requires 'psql' config block")
		}
	case model.BackupJobTypeS3:
		if cfg.S3 == nil {
			return nil, fmt.Errorf("backup job type 's3' requires 's3' config block")
		}
	case model.BackupJobTypePVC:
		if cfg.PVC == nil {
			return nil, fmt.Errorf("backup job type 'pvc' requires 'pvc' config block")
		}
	default:
		return nil, fmt.Errorf("unknown backup job type: %s", cfg.Type)
	}

	return &cfg, nil
}
