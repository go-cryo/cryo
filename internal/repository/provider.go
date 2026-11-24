package repository

import (
	"context"

	"github.com/go-cryo/cryo/internal/model"
)

type Provider interface {
	List(ctx context.Context) ([]*model.ResticRepository, error)
	Get(ctx context.Context, namespace, name string) (*model.ResticRepository, error)
	Create(ctx context.Context, repo *model.CreateResticRepositoryInput) (*model.ResticRepository, error)
	Update(ctx context.Context, namespace, name string, req *model.UpdateResticRepositoryInput) (*model.ResticRepository, error)
	Delete(ctx context.Context, namespace, name string) error
}
