package service

import (
	"context"
	"errors"
	"fmt"

	"github.com/go-cryo/cryo/internal/model"
)

// HostServiceOptions configures a HostService.
type HostServiceOptions struct {
	Hosts        hostStore              // required
	Repositories resticRepositoryLister // required, to refuse deleting a host repositories still use
}

// HostService manages the repository hosts.
type HostService struct {
	hosts        hostStore
	repositories resticRepositoryLister
}

// NewHostService builds the service from options.
func NewHostService(options *HostServiceOptions) (*HostService, error) {
	if options == nil || options.Hosts == nil || options.Repositories == nil {
		return nil, errors.New("host service: Hosts and Repositories are required")
	}
	return &HostService{hosts: options.Hosts, repositories: options.Repositories}, nil
}

// List returns every host.
func (s *HostService) List(ctx context.Context) ([]*model.Host, error) {
	return s.hosts.List(ctx)
}

// Get returns one host.
func (s *HostService) Get(ctx context.Context, namespace, name string) (*model.Host, error) {
	return s.hosts.Get(ctx, namespace, name)
}

// Create stores a new host.
func (s *HostService) Create(ctx context.Context, input *model.CreateHostInput) (*model.Host, error) {
	return s.hosts.Create(ctx, input)
}

// Update changes a host.
func (s *HostService) Update(ctx context.Context, namespace, name string, input *model.UpdateHostInput) (*model.Host, error) {
	if err := input.ValidateClears(); err != nil {
		return nil, err
	}
	return s.hosts.Update(ctx, namespace, name, input)
}

// Delete removes a host no repository references; otherwise it returns a *model.ReferencedError naming
// the repositories.
func (s *HostService) Delete(ctx context.Context, namespace, name string) error {
	repositories, err := s.repositories.List(ctx)
	if err != nil {
		return fmt.Errorf("listing repositories for the host reference check: %w", err)
	}
	if references := repositoriesReferencing(repositories, namespace+"/"+name); len(references) > 0 {
		return &model.ReferencedError{References: references}
	}
	return s.hosts.Delete(ctx, namespace, name)
}

// repositoriesReferencing names (namespace/name) the repositories whose HostRef is hostReference.
func repositoriesReferencing(repositories []*model.ResticRepository, hostReference string) []string {
	var references []string
	for _, resticRepository := range repositories {
		if resticRepository.HostRef == hostReference {
			references = append(references, resticRepository.Namespace+"/"+resticRepository.Name)
		}
	}
	return references
}

// hostStore keeps the hosts.
type hostStore interface {
	List(ctx context.Context) ([]*model.Host, error)
	Get(ctx context.Context, namespace, name string) (*model.Host, error)
	Create(ctx context.Context, input *model.CreateHostInput) (*model.Host, error)
	Update(ctx context.Context, namespace, name string, input *model.UpdateHostInput) (*model.Host, error)
	Delete(ctx context.Context, namespace, name string) error
}

// resticRepositoryLister lists the restic repositories.
type resticRepositoryLister interface {
	List(ctx context.Context) ([]*model.ResticRepository, error)
}
