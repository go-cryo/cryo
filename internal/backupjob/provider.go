package backupjob

import (
	"context"

	"github.com/go-cryo/cryo/internal/model"
)

type Provider interface {
	List(ctx context.Context) ([]*model.BackupJob, error)
	Get(ctx context.Context, namespace, name string) (*model.BackupJob, error)
	Create(ctx context.Context, req *model.CreateBackupJobInput) (*model.BackupJob, error)
	Update(ctx context.Context, namespace, name string, req *model.UpdateBackupJobInput) (*model.BackupJob, error)
	Delete(ctx context.Context, namespace, name string) error
}
