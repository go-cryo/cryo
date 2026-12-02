package service

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"runtime/debug"
	"strings"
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
	// OnInitializationChange is told of every repository whose initialization state changed, so the
	// live repository reads re-run: the state lives in memory, no informer reports it. Optional.
	OnInitializationChange func(namespace, name string)
}

// ResticRepositoryService manages the restic repositories and runs restic against them.
type ResticRepositoryService struct {
	repositories resticRepositoryStore
	restic       resticClient
	emitter      wideevent.Emitter
	onChange     func(namespace, name string)
	mutex        sync.Mutex
	states       map[string]initializationAt // namespace/name -> its state and the URL it holds for; absent is pending
	retries      map[string]*time.Timer      // namespace/name -> the pending retry of a failed initialization
	retryDelay   time.Duration               // before the first retry; it doubles up to maximumInitializeRetryDelay
	timeout      time.Duration               // of one initialization attempt
}

const (
	// initializeTimeout bounds one initialization: restic retries an unreachable backend for minutes,
	// and the informer runs the initializations of all repositories one after another.
	initializeTimeout = 30 * time.Second
	// firstInitializeRetryDelay and maximumInitializeRetryDelay space the retries of a failed initialization.
	firstInitializeRetryDelay   = time.Minute
	maximumInitializeRetryDelay = 30 * time.Minute
)

func NewResticRepositoryService(options *ResticRepositoryServiceOptions) (*ResticRepositoryService, error) {
	if options == nil || options.Repositories == nil || options.Restic == nil || options.Emitter == nil {
		return nil, errors.New("restic repository service: Repositories, Restic and Emitter are required")
	}
	onChange := options.OnInitializationChange
	if onChange == nil {
		onChange = func(string, string) {}
	}
	return &ResticRepositoryService{
		repositories: options.Repositories, restic: options.Restic, emitter: options.Emitter, onChange: onChange,
		states: map[string]initializationAt{}, retries: map[string]*time.Timer{}, retryDelay: firstInitializeRetryDelay, timeout: initializeTimeout,
	}, nil
}

// List returns every repository with its initialization state.
func (s *ResticRepositoryService) List(ctx context.Context) ([]*model.ResticRepository, error) {
	resticRepositories, err := s.repositories.List(ctx)
	for _, resticRepository := range resticRepositories {
		resticRepository.Initialization = s.initialization(resticRepository)
	}
	return resticRepositories, err
}

// Get returns one repository with its initialization state.
func (s *ResticRepositoryService) Get(ctx context.Context, namespace, name string) (*model.ResticRepository, error) {
	resticRepository, err := s.repositories.Get(ctx, namespace, name)
	if err == nil {
		resticRepository.Initialization = s.initialization(resticRepository)
	}
	return resticRepository, err
}

// Create stores a new repository; the informer's add event initializes it.
func (s *ResticRepositoryService) Create(ctx context.Context, input *model.CreateResticRepositoryInput) (*model.ResticRepository, error) {
	resticRepository, err := s.repositories.Create(ctx, input)
	if err == nil {
		s.resetInitialization(resticRepository.Namespace, resticRepository.Name)
	}
	return resticRepository, err
}

// Update changes a repository; the informer's update event initializes it at its new URL. The state
// stays until then: a failed or unchanged write brings no event.
func (s *ResticRepositoryService) Update(ctx context.Context, namespace, name string, input *model.UpdateResticRepositoryInput) (*model.ResticRepository, error) {
	return s.repositories.Update(ctx, namespace, name, input)
}

// Delete removes the repository's Secret and its initialization state; the restic data stays on the
// host.
func (s *ResticRepositoryService) Delete(ctx context.Context, namespace, name string) error {
	if err := s.repositories.Delete(ctx, namespace, name); err != nil {
		return err
	}
	s.cancelRetry(namespace, name)
	s.resetInitialization(namespace, name)
	return nil
}

// InitializeHostRepositories initializes again the repositories on the host namespace/name after the
// host changed (its URL or credentials): their state at the old host says nothing about the new one.
func (s *ResticRepositoryService) InitializeHostRepositories(ctx context.Context, namespace, name string) {
	s.initializeHostRepositories(ctx, namespace, name, func(model.Initialization) bool { return true })
}

// InitializeWaitingRepositories initializes the failed repositories on the host namespace/name once the
// host appeared, such as the ones applied before their host: they wait for it.
func (s *ResticRepositoryService) InitializeWaitingRepositories(ctx context.Context, namespace, name string) {
	s.initializeHostRepositories(ctx, namespace, name, func(state model.Initialization) bool {
		return state.State == model.InitializationFailed
	})
}

func (s *ResticRepositoryService) initializeHostRepositories(ctx context.Context, namespace, name string, selected func(model.Initialization) bool) {
	resticRepositories, err := s.repositories.List(ctx)
	if err != nil {
		wideevent.Begin(s.emitter, "repository.initialize").String("repository.host", namespace+"/"+name).Failure(err).Emit()
		return
	}
	for _, resticRepository := range resticRepositories {
		if resticRepository.HostRef == namespace+"/"+name && selected(s.initialization(resticRepository)) {
			s.Initialize(ctx, resticRepository.Namespace, resticRepository.Name)
		}
	}
}

// Check runs restic check on the repository. Its memory grows with the repository, so it runs on
// request only.
func (s *ResticRepositoryService) Check(ctx context.Context, namespace, name string) (*model.RepositoryStatus, error) {
	resticRepository, err := s.repositories.Get(ctx, namespace, name)
	if err != nil {
		return nil, err
	}
	status, err := s.restic.Check(ctx, resticRepository)
	if err == nil && !status.OK {
		// A failed check is the answer, not the request's error; its event still says why (LOG-002).
		status.Message = redactCredentials(status.Message, resticRepository.Credentials)
		wideevent.FromContext(ctx).String("restic.failure", "check_failed").Err("restic.error", errors.New(status.Message))
	}
	return status, err
}

// Snapshots lists the repository's snapshots.
func (s *ResticRepositoryService) Snapshots(ctx context.Context, namespace, name string) ([]*model.Snapshot, error) {
	resticRepository, err := s.repositories.Get(ctx, namespace, name)
	if err != nil {
		return nil, err
	}
	snapshots, err := s.restic.Snapshots(ctx, resticRepository)
	return snapshots, s.resticError(ctx, resticRepository, err)
}

// Browse lists the direct children of directory in one of the repository's snapshots.
func (s *ResticRepositoryService) Browse(ctx context.Context, namespace, name, snapshotID, directory string) (*model.SnapshotDirectory, error) {
	resticRepository, err := s.repositories.Get(ctx, namespace, name)
	if err != nil {
		return nil, err
	}
	listing, err := s.restic.Browse(ctx, resticRepository, snapshotID, directory)
	return listing, s.resticError(ctx, resticRepository, err)
}

// resticError turns what restic reported into the condition a caller branches on and records it with
// restic's error on the wide event: an unknown snapshot is ErrNotFound; a URL without a repository is
// ErrInProgress while the repository's initialization is pending (right after a create or a URL change),
// ErrConflict once its initialization failed (the repository read names the error) or after it was
// initialized; a wrong password is ErrConflict. Any other failure stays as it is.
func (s *ResticRepositoryService) resticError(ctx context.Context, resticRepository *model.ResticRepository, err error) error {
	if err == nil {
		return nil
	}
	err = redactError(err, resticRepository.Credentials) // restic's stderr can echo the repository URL with its password
	var condition error
	var failure string
	switch {
	case errors.Is(err, restic.ErrSnapshotNotFound):
		condition, failure = model.ErrNotFound, "snapshot_not_found"
	case errors.Is(err, restic.ErrRepositoryMissing) && s.initialization(resticRepository).State == model.InitializationPending:
		condition, failure = model.ErrInProgress, "initializing"
	case errors.Is(err, restic.ErrRepositoryMissing) && s.initialization(resticRepository).State == model.InitializationFailed:
		condition, failure = model.ErrConflict, "initialization_failed"
	case errors.Is(err, restic.ErrRepositoryMissing):
		condition, failure = model.ErrConflict, "repository_missing"
	case errors.Is(err, restic.ErrWrongPassword):
		condition, failure = model.ErrConflict, "wrong_password"
	default:
		return err // the request's outcome records it, restic's stderr included, redacted
	}
	wideevent.FromContext(ctx).String("restic.failure", failure).Err("restic.error", err)
	return fmt.Errorf("%w: %w", condition, err)
}

// initializationAt is a repository's initialization state and the URL it holds for; empty is a failure
// before the URL was known (the host was missing), which holds for any URL.
type initializationAt struct {
	url   string
	state model.Initialization
}

// initialization answers the repository's initialization state at its current URL: a state of another
// URL (the repository's path or its host's base URL changed) is pending until the next attempt.
func (s *ResticRepositoryService) initialization(resticRepository *model.ResticRepository) model.Initialization {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	if stored, found := s.states[resticRepository.Namespace+"/"+resticRepository.Name]; found && (stored.url == "" || stored.url == resticRepository.URL) {
		return stored.state
	}
	return model.Initialization{State: model.InitializationPending}
}

// setInitialization records the repository's state at url and reports the change.
func (s *ResticRepositoryService) setInitialization(namespace, name, url string, state model.Initialization) {
	s.mutex.Lock()
	s.states[namespace+"/"+name] = initializationAt{url: url, state: state}
	s.mutex.Unlock()
	s.onChange(namespace, name)
}

// resetInitialization makes the repository pending again (a new URL or a new repository), reported when it
// was not pending before.
func (s *ResticRepositoryService) resetInitialization(namespace, name string) {
	s.mutex.Lock()
	_, found := s.states[namespace+"/"+name]
	delete(s.states, namespace+"/"+name)
	s.mutex.Unlock()
	if found {
		s.onChange(namespace, name)
	}
}

// Initialize is the unit of work for one repository event (LOG-001): restic init when nothing exists
// at the repository's URL yet. Its outcome goes to its repository.initialize event. One attempt takes at
// most initializeTimeout; a failed one is retried later with a growing delay until one succeeds, the
// repository is gone or its next event starts over.
func (s *ResticRepositoryService) Initialize(ctx context.Context, namespace, name string) {
	s.initialize(ctx, namespace, name, 0)
}

func (s *ResticRepositoryService) initialize(ctx context.Context, namespace, name string, attempt int) {
	we := wideevent.Begin(s.emitter, "repository.initialize").
		String("repository.namespace", namespace).
		String("repository.name", name).
		Int("repository.attempt", attempt+1)
	defer we.Emit()
	defer recoverFailure(we, "initialize")
	s.cancelRetry(namespace, name)
	if attempt == 0 {
		s.resetInitialization(namespace, name) // the event may be a URL change; a retry keeps the failed state
	}
	started := time.Now()
	attemptContext, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()
	resticRepository, err := s.attemptInitialization(wideevent.NewContext(attemptContext, we), namespace, name)
	url, credentials := "", map[string]string(nil)
	if resticRepository != nil {
		url, credentials = resticRepository.URL, resticRepository.Credentials
	}
	if err == nil {
		s.setInitialization(namespace, name, url, model.Initialization{State: model.InitializationReady, LastAttempt: &started})
		we.Success()
		return
	}
	if errors.Is(attemptContext.Err(), context.DeadlineExceeded) {
		we.Duration("repository.timeout", s.timeout)
	}
	err = redactError(err, credentials)
	we.Failure(err)
	// A deleted repository needs no retry and no state; one whose host is missing waits for it.
	if errors.Is(err, model.ErrNotFound) && !errors.Is(err, model.ErrHostMissing) {
		s.resetInitialization(namespace, name)
		return
	}
	if ctx.Err() != nil { // the informers stopped: no retry outlives them
		return
	}
	delay := s.scheduleRetry(ctx, namespace, name, attempt+1)
	we.Duration("repository.retry_in", delay)
	next := started.Add(delay)
	s.setInitialization(namespace, name, url, model.Initialization{
		State: model.InitializationFailed, LastError: redact(err.Error(), credentials), LastAttempt: &started, NextAttempt: &next,
	})
}

// attemptInitialization is ensureInitialized with a panic answered as its error, so a panicking attempt
// gets the failed state and the retry of any other failure (CON-001); its stack goes to the event.
func (s *ResticRepositoryService) attemptInitialization(ctx context.Context, namespace, name string) (resticRepository *model.ResticRepository, err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			wideevent.FromContext(ctx).String("repository.panic_stack", string(debug.Stack()))
			err = fmt.Errorf("initialize %w: %v", errPanicked, recovered)
		}
	}()
	return s.ensureInitialized(ctx, namespace, name)
}

// userinfo is the user[:password]@ part of a URL.
var userinfo = regexp.MustCompile(`([a-zA-Z][a-zA-Z0-9+.-]*://)[^/@\s]+@`)

// lastErrorMaxBytes bounds the error a repository read answers; restic's stderr can be long.
const lastErrorMaxBytes = 1 << 10

// shownSettings are the entries of a repository's environment the API shows anyway (its URL, host and
// region); every other value counts as a credential.
var shownSettings = map[string]bool{"RESTIC_REPOSITORY": true, "BASE_URL": true, "AWS_DEFAULT_REGION": true, "HOST_REF": true, "PATH": true}

// redact is redactCredentials keeping at most lastErrorMaxBytes, from the start.
func redact(message string, credentials map[string]string) string {
	message = redactCredentials(message, credentials)
	if len(message) > lastErrorMaxBytes {
		message = strings.ToValidUTF8(message[:lastErrorMaxBytes], "") + " ..."
	}
	return message
}

// redactCredentials removes from message what the API must not show: the value of every credential
// restic ran with and the userinfo of URLs.
func redactCredentials(message string, credentials map[string]string) string {
	for key, value := range credentials {
		if !shownSettings[key] && len(value) >= 4 { // shorter values would redact ordinary words
			message = strings.ReplaceAll(message, value, "[redacted]")
		}
	}
	return userinfo.ReplaceAllString(message, "${1}[redacted]@")
}

// redactedError is an error whose text went through redactCredentials; errors.Is and errors.As still
// see the error it redacts.
type redactedError struct {
	error
	message string
}

func (e *redactedError) Error() string { return e.message }
func (e *redactedError) Unwrap() error { return e.error }

// redactError is err with redactCredentials applied to its text, for a wide event or an answer.
func redactError(err error, credentials map[string]string) error {
	return &redactedError{error: err, message: redactCredentials(err.Error(), credentials)}
}

// scheduleRetry starts the next attempt under ctx after a delay that doubles with every attempt, and
// answers the delay.
func (s *ResticRepositoryService) scheduleRetry(ctx context.Context, namespace, name string, attempt int) time.Duration {
	delay := backoff(s.retryDelay, maximumInitializeRetryDelay, attempt)
	s.mutex.Lock()
	defer s.mutex.Unlock()
	key := namespace + "/" + name
	if pending := s.retries[key]; pending != nil {
		pending.Stop()
	}
	s.retries[key] = time.AfterFunc(delay, func() { s.initialize(ctx, namespace, name, attempt) })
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
// is there, and answers the repository it resolved (nil when it could not), whose URL the state holds for
// and whose credentials the caller redacts. It never runs restic check: that loads the whole index and ran
// the controller out of memory on large repositories.
func (s *ResticRepositoryService) ensureInitialized(ctx context.Context, namespace, name string) (*model.ResticRepository, error) {
	resticRepository, err := s.repositories.Get(ctx, namespace, name)
	if err != nil {
		return nil, fmt.Errorf("resolve repository: %w", err)
	}
	probe, err := s.restic.Probe(ctx, resticRepository)
	if err != nil {
		return resticRepository, err
	}
	wideevent.FromContext(ctx).String("restic.probe", string(probe))
	switch probe {
	case restic.ProbeMissing:
		return resticRepository, s.restic.Init(ctx, resticRepository)
	case restic.ProbeWrongPassword:
		return resticRepository, errors.New("a repository exists at the URL, but its password does not open it")
	default:
		return resticRepository, nil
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
