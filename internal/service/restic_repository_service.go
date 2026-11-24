package service

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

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
	mutex        sync.Mutex
	initialized  map[string]bool        // namespace/name -> restic opened or created the repository at its current URL
	retries      map[string]*time.Timer // namespace/name -> the pending retry of a failed initialization
	retryDelay   time.Duration          // before the first retry; it doubles up to maximumInitializeRetryDelay
	timeout      time.Duration          // of one initialization attempt
}

const (
	// initializeTimeout bounds one initialization: restic retries an unreachable backend for minutes,
	// and the informer runs the initializations of all repositories one after another.
	initializeTimeout = 30 * time.Second
	// firstInitializeRetryDelay and maximumInitializeRetryDelay space the retries of a failed initialization.
	firstInitializeRetryDelay   = time.Minute
	maximumInitializeRetryDelay = 30 * time.Minute
)

// NewResticRepositoryService builds the service from options.
func NewResticRepositoryService(options *ResticRepositoryServiceOptions) (*ResticRepositoryService, error) {
	if options == nil || options.Repositories == nil || options.Restic == nil || options.Emitter == nil {
		return nil, errors.New("restic repository service: Repositories, Restic and Emitter are required")
	}
	return &ResticRepositoryService{
		repositories: options.Repositories, restic: options.Restic, emitter: options.Emitter,
		initialized: map[string]bool{}, retries: map[string]*time.Timer{}, retryDelay: firstInitializeRetryDelay, timeout: initializeTimeout,
	}, nil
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
	resticRepository, err := s.repositories.Create(ctx, input)
	if err == nil {
		s.setInitialized(resticRepository.Namespace, resticRepository.Name, false)
	}
	return resticRepository, err
}

// Update changes a repository; the informer's update event initializes it at its new URL.
func (s *ResticRepositoryService) Update(ctx context.Context, namespace, name string, input *model.UpdateResticRepositoryInput) (*model.ResticRepository, error) {
	s.setInitialized(namespace, name, false)
	return s.repositories.Update(ctx, namespace, name, input)
}

// Delete removes the repository's Secret; the restic data stays on the host.
func (s *ResticRepositoryService) Delete(ctx context.Context, namespace, name string) error {
	s.setInitialized(namespace, name, false)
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
	snapshots, err := s.restic.Snapshots(ctx, resticRepository)
	return snapshots, s.resticError(ctx, namespace, name, err)
}

// Browse lists the direct children of directory in one of the repository's snapshots.
func (s *ResticRepositoryService) Browse(ctx context.Context, namespace, name, snapshotID, directory string) (*model.SnapshotDirectory, error) {
	resticRepository, err := s.repositories.Get(ctx, namespace, name)
	if err != nil {
		return nil, err
	}
	listing, err := s.restic.Browse(ctx, resticRepository, snapshotID, directory)
	return listing, s.resticError(ctx, namespace, name, err)
}

// resticError turns what restic reported into the condition a caller branches on and records it with
// restic's error on the wide event: an unknown snapshot is ErrNotFound; a URL without a repository is
// ErrInProgress while the repository was not initialized at that URL yet (right after a create or a URL
// change, or while initialization keeps failing), ErrConflict after it was; a wrong password is
// ErrConflict. Any other failure stays as it is.
func (s *ResticRepositoryService) resticError(ctx context.Context, namespace, name string, err error) error {
	if err == nil {
		return nil
	}
	var condition error
	var failure string
	switch {
	case errors.Is(err, restic.ErrSnapshotNotFound):
		condition, failure = model.ErrNotFound, "snapshot_not_found"
	case errors.Is(err, restic.ErrRepositoryMissing) && !s.isInitialized(namespace, name):
		condition, failure = model.ErrInProgress, "initializing"
	case errors.Is(err, restic.ErrRepositoryMissing):
		condition, failure = model.ErrConflict, "repository_missing"
	case errors.Is(err, restic.ErrWrongPassword):
		condition, failure = model.ErrConflict, "wrong_password"
	default:
		return err // the request's outcome records it, restic's stderr included
	}
	wideevent.FromContext(ctx).String("restic.failure", failure).Err("restic.error", err)
	return fmt.Errorf("%w: %w", condition, err)
}

func (s *ResticRepositoryService) setInitialized(namespace, name string, initialized bool) {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	if initialized {
		s.initialized[namespace+"/"+name] = true
		return
	}
	delete(s.initialized, namespace+"/"+name)
}

func (s *ResticRepositoryService) isInitialized(namespace, name string) bool {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	return s.initialized[namespace+"/"+name]
}

// Initialize is the unit of work for one repository event (LOG-001): restic init when nothing exists
// at the repository's URL yet. Its outcome goes to its repository.initialize event. One attempt takes at
// most initializeTimeout; a failed one is retried later with a growing delay until one succeeds, the
// repository is gone or its next event starts over.
func (s *ResticRepositoryService) Initialize(ctx context.Context, namespace, name string) {
	s.initialize(ctx, namespace, name, 0)
}

func (s *ResticRepositoryService) initialize(ctx context.Context, namespace, name string, attempt int) {
	event := wideevent.Begin(s.emitter, "repository.initialize").
		String("repository.namespace", namespace).
		String("repository.name", name).
		Int("repository.attempt", attempt+1)
	defer event.Emit()
	s.cancelRetry(namespace, name)
	s.setInitialized(namespace, name, false) // the event may be a URL change
	attemptContext, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()
	err := s.ensureInitialized(wideevent.NewContext(attemptContext, event), namespace, name)
	if err == nil {
		s.setInitialized(namespace, name, true)
		event.Success()
		return
	}
	if errors.Is(attemptContext.Err(), context.DeadlineExceeded) {
		event.Duration("repository.timeout", s.timeout)
	}
	event.Failure(err)
	if !errors.Is(err, model.ErrNotFound) { // a deleted repository needs no retry
		event.Duration("repository.retry_in", s.scheduleRetry(namespace, name, attempt+1))
	}
}

// scheduleRetry starts the next attempt after a delay that doubles with every attempt, and answers it.
func (s *ResticRepositoryService) scheduleRetry(namespace, name string, attempt int) time.Duration {
	delay := s.retryDelay << min(attempt-1, 5)
	delay = min(delay, maximumInitializeRetryDelay)
	s.mutex.Lock()
	defer s.mutex.Unlock()
	key := namespace + "/" + name
	if pending := s.retries[key]; pending != nil {
		pending.Stop()
	}
	s.retries[key] = time.AfterFunc(delay, func() { s.initialize(context.Background(), namespace, name, attempt) })
	return delay
}

func (s *ResticRepositoryService) cancelRetry(namespace, name string) {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	key := namespace + "/" + name
	if pending := s.retries[key]; pending != nil {
		pending.Stop()
		delete(s.retries, key)
	}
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
