package service

import (
	"context"
	"errors"
	"fmt"

	"github.com/go-cryo/cryo/internal/client/restic"
	"github.com/go-cryo/cryo/internal/model"
	wideevent "github.com/govengers/wide-event-logger"
)

// ResticRepositoryServiceOptions configures a ResticRepositoryService.
type ResticRepositoryServiceOptions struct {
	Repositories resticRepositoryStore // required
	Restic       resticClient          // required
	Emitter      wideevent.Emitter     // required, receives the repository.initialize events
}

// ResticRepositoryService manages the restic repositories and runs restic against them.
type ResticRepositoryService struct {
	repositories resticRepositoryStore
	restic       resticClient
	emitter      wideevent.Emitter
}

// NewResticRepositoryService builds the service from options.
func NewResticRepositoryService(options *ResticRepositoryServiceOptions) (*ResticRepositoryService, error) {
	if options == nil || options.Repositories == nil || options.Restic == nil || options.Emitter == nil {
		return nil, errors.New("restic repository service: Repositories, Restic and Emitter are required")
	}
	return &ResticRepositoryService{repositories: options.Repositories, restic: options.Restic, emitter: options.Emitter}, nil
}

// List returns every repository.
func (s *ResticRepositoryService) List(ctx context.Context) ([]*model.ResticRepository, error) {
	return s.repositories.List(ctx)
}

// Get returns one repository.
func (s *ResticRepositoryService) Get(ctx context.Context, namespace, name string) (*model.ResticRepository, error) {
	return s.repositories.Get(ctx, namespace, name)
}

// Create stores a new repository; the informer's add event initializes it.
func (s *ResticRepositoryService) Create(ctx context.Context, input *model.CreateResticRepositoryInput) (*model.ResticRepository, error) {
	return s.repositories.Create(ctx, input)
}

// Update changes a repository.
func (s *ResticRepositoryService) Update(ctx context.Context, namespace, name string, input *model.UpdateResticRepositoryInput) (*model.ResticRepository, error) {
	return s.repositories.Update(ctx, namespace, name, input)
}

// Delete removes the repository's Secret; the restic data stays on the host.
func (s *ResticRepositoryService) Delete(ctx context.Context, namespace, name string) error {
	return s.repositories.Delete(ctx, namespace, name)
}

// Check runs restic check on the repository. Its memory grows with the repository, so it runs on
// request only.
func (s *ResticRepositoryService) Check(ctx context.Context, namespace, name string) (*model.RepositoryStatus, error) {
	resticRepository, err := s.repositories.Get(ctx, namespace, name)
	if err != nil {
		return nil, err
	}
	return s.restic.Check(ctx, resticRepository)
}

// Snapshots lists the repository's snapshots.
func (s *ResticRepositoryService) Snapshots(ctx context.Context, namespace, name string) ([]*model.Snapshot, error) {
	resticRepository, err := s.repositories.Get(ctx, namespace, name)
	if err != nil {
		return nil, err
	}
	return s.restic.Snapshots(ctx, resticRepository)
}

// Browse lists the direct children of directory in one of the repository's snapshots.
func (s *ResticRepositoryService) Browse(ctx context.Context, namespace, name, snapshotID, directory string) (*model.SnapshotDirectory, error) {
	resticRepository, err := s.repositories.Get(ctx, namespace, name)
	if err != nil {
		return nil, err
	}
	return s.restic.Browse(ctx, resticRepository, snapshotID, directory)
}

// Initialize is the unit of work for one repository event (LOG-001): restic init when nothing exists
// at the repository's URL yet. Its outcome goes to its repository.initialize event.
func (s *ResticRepositoryService) Initialize(ctx context.Context, namespace, name string) {
	event := wideevent.Begin(s.emitter, "repository.initialize").
		String("repository.namespace", namespace).
		String("repository.name", name)
	defer event.Emit()
	if err := s.ensureInitialized(wideevent.NewContext(ctx, event), namespace, name); err != nil {
		event.Failure(err)
		return
	}
	event.Success()
}

// ensureInitialized probes the repository with restic cat config and runs restic init only when nothing
// is there. It never runs restic check: that loads the whole index and ran the controller out of
// memory on large repositories.
func (s *ResticRepositoryService) ensureInitialized(ctx context.Context, namespace, name string) error {
	resticRepository, err := s.repositories.Get(ctx, namespace, name)
	if err != nil {
		return fmt.Errorf("resolve repository: %w", err)
	}
	probe, err := s.restic.Probe(ctx, resticRepository)
	if err != nil {
		return err
	}
	wideevent.FromContext(ctx).String("restic.probe", string(probe))
	switch probe {
	case restic.ProbeMissing:
		return s.restic.Init(ctx, resticRepository)
	case restic.ProbeWrongPassword:
		return errors.New("a repository exists at the URL, but its password does not open it")
	default:
		return nil
	}
}

// resticRepositoryStore keeps the restic repositories.
type resticRepositoryStore interface {
	resticRepositoryLister
	resticRepositoryReader
	Create(ctx context.Context, input *model.CreateResticRepositoryInput) (*model.ResticRepository, error)
	Update(ctx context.Context, namespace, name string, input *model.UpdateResticRepositoryInput) (*model.ResticRepository, error)
	Delete(ctx context.Context, namespace, name string) error
}

// resticRepositoryReader reads one restic repository with its resolved URL and credentials.
type resticRepositoryReader interface {
	Get(ctx context.Context, namespace, name string) (*model.ResticRepository, error)
}

// resticClient runs the restic commands.
type resticClient interface {
	Probe(ctx context.Context, repository *model.ResticRepository) (restic.ProbeResult, error)
	Init(ctx context.Context, repository *model.ResticRepository) error
	Check(ctx context.Context, repository *model.ResticRepository) (*model.RepositoryStatus, error)
	Snapshots(ctx context.Context, repository *model.ResticRepository) ([]*model.Snapshot, error)
	Browse(ctx context.Context, repository *model.ResticRepository, snapshotID, directory string) (*model.SnapshotDirectory, error)
}
