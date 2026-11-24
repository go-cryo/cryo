package repositoryhost

import (
	"context"

	"github.com/go-cryo/cryo/internal/model"
)

type Provider interface {
	List(ctx context.Context) ([]*model.Host, error)
	Get(ctx context.Context, namespace, name string) (*model.Host, error)
	Create(ctx context.Context, req *model.CreateHostInput) (*model.Host, error)
	Update(ctx context.Context, namespace, name string, req *model.UpdateHostInput) (*model.Host, error)
	Delete(ctx context.Context, namespace, name string) error
}
