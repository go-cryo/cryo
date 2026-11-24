package settings

import (
	"context"

	"github.com/go-cryo/cryo/internal/model"
)

type Provider interface {
	Get(ctx context.Context) (*model.Settings, error)
	Update(ctx context.Context, req *model.UpdateSettingsInput) (*model.Settings, error)
}
