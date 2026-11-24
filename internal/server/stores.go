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
