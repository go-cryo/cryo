package controller

import (
	"context"
	"net/http"

	"github.com/govengers/auth/authorization"
	"github.com/govengers/livewire"

	"github.com/go-cryo/cryo/internal/model"
)

// HostService is what the host declarations call.
type HostService interface {
	List(ctx context.Context) ([]*model.Host, error)
	Get(ctx context.Context, namespace, name string) (*model.Host, error)
	Create(ctx context.Context, input *model.CreateHostInput) (*model.Host, error)
	Update(ctx context.Context, namespace, name string, input *model.UpdateHostInput) (*model.Host, error)
	Delete(ctx context.Context, namespace, name string) error
}

// HostItem is a repository host as the API answers it; the access keys never leave the server, the
// region (no secret) does.
type HostItem struct {
	ID               string            `json:"id"` // namespace/name
	Name             string            `json:"name"`
	Namespace        string            `json:"namespace"`
	Type             model.BackendType `json:"type"`
	BaseURL          string            `json:"baseUrl"`
	AWSDefaultRegion string            `json:"awsDefaultRegion,omitempty"`
}

// CreateHostPayload creates a host; without a namespace it goes into the controller's namespace.
type CreateHostPayload struct {
	Name               string `json:"name" check:"required"`
	Namespace          string `json:"namespace,omitempty"`
	BaseURL            string `json:"baseUrl" check:"required"`
	AWSAccessKeyID     string `json:"awsAccessKeyId,omitempty"`
	AWSSecretAccessKey string `json:"awsSecretAccessKey,omitempty"`
	AWSDefaultRegion   string `json:"awsDefaultRegion,omitempty"`
}

// UpdateHostPayload changes a host; an absent or empty value keeps the current one. clearAwsCredentials
// removes the access key pair, clearAwsDefaultRegion the region; a clear flag and a value for the same
// field are refused.
type UpdateHostPayload struct {
	BaseURL               string `json:"baseUrl,omitempty"`
	AWSAccessKeyID        string `json:"awsAccessKeyId,omitempty"`
	AWSSecretAccessKey    string `json:"awsSecretAccessKey,omitempty"`
	AWSDefaultRegion      string `json:"awsDefaultRegion,omitempty"`
	ClearAWSCredentials   bool   `json:"clearAwsCredentials,omitempty"`
	ClearAWSDefaultRegion bool   `json:"clearAwsDefaultRegion,omitempty"`
}

// hostController translates the host declarations into HostService calls.
type hostController struct {
	hosts HostService
}

func (c *hostController) declarations() []livewire.Declaration {
	return []livewire.Declaration{
		livewire.NewList("hosts", "/hosts", &livewire.ListOptions[HostItem, livewire.NoParameters]{
			Description: "The repository hosts: storage backends restic repositories live on.",
			Tables:      []string{tableHosts}, Read: authorization.IsUser(), Load: c.list,
		}),
		livewire.NewObject("host", "/hosts/{namespace}/{name}", &livewire.ObjectOptions[HostItem, ObjectParameters]{
			Description: "One repository host.",
			Tables:      []string{tableHosts}, Read: authorization.IsUser(), Load: c.get,
		}),
		livewire.NewMutation("createHost", http.MethodPost, "/hosts", &livewire.MutationOptions[livewire.NoParameters, CreateHostPayload, HostItem]{
			Description: "Creates a repository host.",
			Check:       authorization.IsUser(), Status: http.StatusCreated, Effect: livewire.Upserts("hosts"),
			Handle: validated(c.create),
		}),
		livewire.NewMutation("updateHost", http.MethodPut, "/hosts/{namespace}/{name}", &livewire.MutationOptions[ObjectParameters, UpdateHostPayload, HostItem]{
			Description: "Changes the values of a repository host that the body carries; an absent or empty value keeps the current one, clearAwsCredentials removes the access key pair, clearAwsDefaultRegion the region.",
			Check:       authorization.IsUser(), Effect: livewire.Upserts("hosts"),
			Handle: validated(c.update),
		}),
		livewire.NewMutation("deleteHost", http.MethodDelete, "/hosts/{namespace}/{name}", &livewire.MutationOptions[ObjectParameters, livewire.NoBody, livewire.NoContent]{
			Description: "Deletes a repository host; 409 conflict while repositories reference it.",
			Check:       authorization.IsUser(),
			Handle:      c.delete,
		}),
	}
}

func (c *hostController) list(ctx context.Context, _ *livewire.NoParameters) ([]HostItem, error) {
	hosts, err := c.hosts.List(ctx)
	if err != nil {
		return nil, responseError(err)
	}
	return mapItems(hosts, toHostItem), nil
}

func (c *hostController) get(ctx context.Context, parameters *ObjectParameters) (*HostItem, error) {
	host, err := c.hosts.Get(ctx, parameters.Namespace, parameters.Name)
	if err != nil {
		return nil, responseError(err)
	}
	return new(toHostItem(host)), nil
}

func (c *hostController) create(ctx context.Context, _ *livewire.NoParameters, body *CreateHostPayload) (*HostItem, error) {
	host, err := c.hosts.Create(ctx, &model.CreateHostInput{
		Name:               body.Name,
		Namespace:          body.Namespace,
		BaseURL:            body.BaseURL,
		AWSAccessKeyID:     body.AWSAccessKeyID,
		AWSSecretAccessKey: body.AWSSecretAccessKey,
		AWSDefaultRegion:   body.AWSDefaultRegion,
	})
	if err != nil {
		return nil, responseError(err)
	}
	return new(toHostItem(host)), nil
}

func (c *hostController) update(ctx context.Context, parameters *ObjectParameters, body *UpdateHostPayload) (*HostItem, error) {
	host, err := c.hosts.Update(ctx, parameters.Namespace, parameters.Name, &model.UpdateHostInput{
		BaseURL:               body.BaseURL,
		AWSAccessKeyID:        body.AWSAccessKeyID,
		AWSSecretAccessKey:    body.AWSSecretAccessKey,
		AWSDefaultRegion:      body.AWSDefaultRegion,
		ClearAWSCredentials:   body.ClearAWSCredentials,
		ClearAWSDefaultRegion: body.ClearAWSDefaultRegion,
	})
	if err != nil {
		return nil, responseError(err)
	}
	return new(toHostItem(host)), nil
}

func (c *hostController) delete(ctx context.Context, parameters *ObjectParameters, _ *livewire.NoBody) (*livewire.NoContent, error) {
	if err := c.hosts.Delete(ctx, parameters.Namespace, parameters.Name); err != nil {
		return nil, responseError(err)
	}
	return &livewire.NoContent{}, nil
}

func toHostItem(host *model.Host) HostItem {
	return HostItem{
		ID:               objectID(host.Namespace, host.Name),
		Name:             host.Name,
		Namespace:        host.Namespace,
		Type:             host.Type,
		BaseURL:          host.BaseURL,
		AWSDefaultRegion: host.AWSDefaultRegion,
	}
}
