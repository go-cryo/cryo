package server

import (
	"context"

	"github.com/go-cryo/cryo/internal/model"
)

// The stores the controllers read and write, declared where they are consumed (DES-004); the repository
// layer implements them.

// ResticRepositoryStore keeps the restic repositories.
type ResticRepositoryStore interface {
	List(ctx context.Context) ([]*model.ResticRepository, error)
	Get(ctx context.Context, namespace, name string) (*model.ResticRepository, error)
	Create(ctx context.Context, input *model.CreateResticRepositoryInput) (*model.ResticRepository, error)
	Update(ctx context.Context, namespace, name string, input *model.UpdateResticRepositoryInput) (*model.ResticRepository, error)
	Delete(ctx context.Context, namespace, name string) error
}

// HostStore keeps the repository hosts.
type HostStore interface {
	List(ctx context.Context) ([]*model.Host, error)
	Get(ctx context.Context, namespace, name string) (*model.Host, error)
	Create(ctx context.Context, input *model.CreateHostInput) (*model.Host, error)
	Update(ctx context.Context, namespace, name string, input *model.UpdateHostInput) (*model.Host, error)
	Delete(ctx context.Context, namespace, name string) error
}

// BackupJobStore keeps the backup jobs.
type BackupJobStore interface {
	List(ctx context.Context) ([]*model.BackupJob, error)
	Get(ctx context.Context, namespace, name string) (*model.BackupJob, error)
	Create(ctx context.Context, input *model.CreateBackupJobInput) (*model.BackupJob, error)
	Update(ctx context.Context, namespace, name string, input *model.UpdateBackupJobInput) (*model.BackupJob, error)
	Delete(ctx context.Context, namespace, name string) error
}

// BackupRunStore reads the runs of the backup jobs.
type BackupRunStore interface {
	GetActive(namespace, jobName string) *model.BackupRun
	List(ctx context.Context, namespace, jobName string) ([]*model.BackupRun, error)
}

// SettingsStore keeps the settings.
type SettingsStore interface {
	Get(ctx context.Context) (*model.Settings, error)
	Update(ctx context.Context, input *model.UpdateSettingsInput) (*model.Settings, error)
}

// ResticClient runs the restic commands behind the repository endpoints.
type ResticClient interface {
	Check(ctx context.Context, repository *model.ResticRepository) (*model.RepositoryStatus, error)
	Snapshots(ctx context.Context, repository *model.ResticRepository) ([]*model.Snapshot, error)
	Browse(ctx context.Context, repository *model.ResticRepository, snapshotID, directory string) (*model.SnapshotDirectory, error)
}
