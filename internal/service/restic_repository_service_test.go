package service

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-cryo/cryo/internal/client/restic"
	"github.com/go-cryo/cryo/internal/model"
	wideevent "github.com/govengers/wide-event-logger"
	"github.com/stretchr/testify/require"
)

// fakeRestic answers Probe with probe (or probeError), Snapshots and Browse with readError when it is
// set, and counts the other commands.
type fakeRestic struct {
	probe      restic.ProbeResult
	probeError error
	initError  error
	readError  error
	inits      int
	checks     int
	checkError string   // restic check's stderr; empty is a passing check
	opened     []string // the URLs restic was run against
}

func (f *fakeRestic) Probe(_ context.Context, repository *model.ResticRepository) (restic.ProbeResult, error) {
	f.opened = append(f.opened, repository.URL)
	return f.probe, f.probeError
}

func (f *fakeRestic) Init(_ context.Context, repository *model.ResticRepository) error {
	f.opened = append(f.opened, repository.URL)
	f.inits++
	return f.initError
}

func (f *fakeRestic) Check(_ context.Context, repository *model.ResticRepository) (*model.RepositoryStatus, error) {
	f.opened = append(f.opened, repository.URL)
	f.checks++
	if f.checkError != "" {
		return &model.RepositoryStatus{OK: false, Message: f.checkError}, nil
	}
	return &model.RepositoryStatus{OK: true}, nil
}

func (f *fakeRestic) Snapshots(_ context.Context, repository *model.ResticRepository) ([]*model.Snapshot, error) {
	f.opened = append(f.opened, repository.URL)
	if f.readError != nil {
		return nil, f.readError
	}
	return []*model.Snapshot{{ID: "abc"}}, nil
}

func (f *fakeRestic) Browse(_ context.Context, repository *model.ResticRepository, snapshotID, directory string) (*model.SnapshotDirectory, error) {
	f.opened = append(f.opened, repository.URL)
	if f.readError != nil {
		return nil, f.readError
	}
	return &model.SnapshotDirectory{SnapshotID: snapshotID, Path: directory}, nil
}

// eventRecorder keeps every emitted wide event.
type eventRecorder struct {
	mutex  sync.Mutex
	events []*wideevent.Event
}

func (r *eventRecorder) Emit(event *wideevent.Event) {
	r.mutex.Lock()
	defer r.mutex.Unlock()
	r.events = append(r.events, event)
}

// emitted reports whether an event whose fields match was emitted.
func (r *eventRecorder) emitted(match func(fields map[string]any) bool) bool {
	r.mutex.Lock()
	defer r.mutex.Unlock()
	return slices.ContainsFunc(r.events, func(event *wideevent.Event) bool { return match(event.FieldsMap()) })
}

// only returns the fields of the one emitted event, failing the test when there is not exactly one.
func (r *eventRecorder) only(t *testing.T) map[string]any {
	t.Helper()
	r.mutex.Lock()
	defer r.mutex.Unlock()
	if len(r.events) != 1 {
		t.Fatalf("got %d events, want 1", len(r.events))
	}
	return r.events[0].FieldsMap()
}

// last returns the fields of the newest emitted event.
func (r *eventRecorder) last(t *testing.T) map[string]any {
	t.Helper()
	r.mutex.Lock()
	defer r.mutex.Unlock()
	if len(r.events) == 0 {
		t.Fatal("no event emitted")
	}
	return r.events[len(r.events)-1].FieldsMap()
}

func newTestResticRepositoryService(t *testing.T, repositories *testRepositories, client *fakeRestic, events *eventRecorder) *ResticRepositoryService {
	t.Helper()
	resticRepositories, err := NewResticRepositoryService(&ResticRepositoryServiceOptions{
		Repositories: repositories.resticRepositories, Restic: client, Emitter: events,
	})
	if err != nil {
		t.Fatal(err)
	}
	return resticRepositories
}

func TestResticRepositoryServiceInitialize(t *testing.T) {
	tests := []struct {
		name        string
		restic      *fakeRestic
		wantInits   int
		wantOutcome string
	}{
		{"ready repository is left alone", &fakeRestic{probe: restic.ProbeReady}, 0, wideevent.OutcomeSuccess},
		{"missing repository is initialized", &fakeRestic{probe: restic.ProbeMissing}, 1, wideevent.OutcomeSuccess},
		{"failed init fails the event", &fakeRestic{probe: restic.ProbeMissing, initError: errors.New("denied")}, 1, wideevent.OutcomeFailure},
		{"wrong password fails without init", &fakeRestic{probe: restic.ProbeWrongPassword}, 0, wideevent.OutcomeFailure},
		{"unreachable backend fails without init", &fakeRestic{probeError: errors.New("dial tcp: timeout")}, 0, wideevent.OutcomeFailure},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			repositories := newTestRepositories(t)
			repositories.createHostAndRepository(t)
			events := &eventRecorder{}

			newTestResticRepositoryService(t, repositories, test.restic, events).Initialize(context.Background(), "ops", "nightly")

			fields := events.only(t)
			if fields[wideevent.KeyName] != "repository.initialize" || fields[wideevent.KeyOutcome] != test.wantOutcome {
				t.Errorf("event %v, want repository.initialize with outcome %s", fields, test.wantOutcome)
			}
			if test.restic.inits != test.wantInits || test.restic.checks != 0 {
				t.Errorf("inits = %d, checks = %d; want %d inits and never a check", test.restic.inits, test.restic.checks, test.wantInits)
			}
		})
	}
}

func TestResticRepositoryServiceInitializeUnknownRepository(t *testing.T) {
	events := &eventRecorder{}
	client := &fakeRestic{probe: restic.ProbeMissing}
	newTestResticRepositoryService(t, newTestRepositories(t), client, events).Initialize(context.Background(), "ops", "gone")

	if fields := events.only(t); fields[wideevent.KeyOutcome] != wideevent.OutcomeFailure {
		t.Errorf("event %v, want a failure", fields)
	}
	if len(client.opened) != 0 {
		t.Errorf("restic ran against %v for a repository that does not exist", client.opened)
	}
}

func TestResticRepositoryServiceRunsResticOnTheResolvedRepository(t *testing.T) {
	repositories := newTestRepositories(t)
	repositories.createHostAndRepository(t)
	client := &fakeRestic{}
	resticRepositories := newTestResticRepositoryService(t, repositories, client, &eventRecorder{})
	ctx := context.Background()

	if status, err := resticRepositories.Check(ctx, "ops", "nightly"); err != nil || !status.OK {
		t.Fatalf("Check = %v, %v", status, err)
	}
	if snapshots, err := resticRepositories.Snapshots(ctx, "ops", "nightly"); err != nil || len(snapshots) != 1 {
		t.Fatalf("Snapshots = %v, %v", snapshots, err)
	}
	if directory, err := resticRepositories.Browse(ctx, "ops", "nightly", "abc", "/etc"); err != nil || directory.Path != "/etc" {
		t.Fatalf("Browse = %v, %v", directory, err)
	}
	for _, url := range client.opened {
		if url != "s3:http://storage:9000/nightly" {
			t.Errorf("restic ran against %q, want the host URL plus the repository path", url)
		}
	}
	if _, err := resticRepositories.Check(ctx, "ops", "gone"); !errors.Is(err, model.ErrNotFound) {
		t.Errorf("Check of an unknown repository = %v, want ErrNotFound", err)
	}
}

func TestResticRepositoryServiceMapsWhatResticReported(t *testing.T) {
	failed := errors.New("exit status 1; stderr: Fatal: unable to open config file: connection refused")
	tests := []struct {
		name        string
		readError   error
		initialized bool
		want        error
	}{
		{"unknown snapshot", fmt.Errorf("%w: exit status 1", restic.ErrSnapshotNotFound), true, model.ErrNotFound},
		{"missing before initialization", fmt.Errorf("%w: exit status 10", restic.ErrRepositoryMissing), false, model.ErrInProgress},
		{"missing after initialization", fmt.Errorf("%w: exit status 10", restic.ErrRepositoryMissing), true, model.ErrConflict},
		{"wrong password", fmt.Errorf("%w: exit status 12", restic.ErrWrongPassword), true, model.ErrConflict},
		{"other failure", failed, true, failed},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			repositories := newTestRepositories(t)
			repositories.createHostAndRepository(t)
			client := &fakeRestic{probe: restic.ProbeReady}
			resticRepositories := newTestResticRepositoryService(t, repositories, client, &eventRecorder{})
			if test.initialized {
				resticRepositories.Initialize(context.Background(), "ops", "nightly")
			}
			client.readError = test.readError
			event := wideevent.Begin(wideevent.EmitterFunc(func(*wideevent.Event) {}), "http.request")
			ctx := wideevent.NewContext(context.Background(), event)

			_, snapshotsError := resticRepositories.Snapshots(ctx, "ops", "nightly")
			_, browseError := resticRepositories.Browse(ctx, "ops", "nightly", "abc", "/")
			for _, err := range []error{snapshotsError, browseError} {
				if !errors.Is(err, test.want) || !errors.Is(err, test.readError) {
					t.Errorf("error %v, want %v wrapping restic's %v", err, test.want, test.readError)
				}
			}
			if !errors.Is(test.want, failed) && event.FieldsMap()["restic"] == nil {
				t.Errorf("event %v lacks the restic failure", event.FieldsMap())
			}
		})
	}
}

func TestResticRepositoryServiceUpdateWaitsForTheNextInitialization(t *testing.T) {
	repositories := newTestRepositories(t)
	repositories.createHostAndRepository(t)
	client := &fakeRestic{probe: restic.ProbeReady}
	resticRepositories := newTestResticRepositoryService(t, repositories, client, &eventRecorder{})
	ctx := context.Background()
	resticRepositories.Initialize(ctx, "ops", "nightly")
	if _, err := resticRepositories.Update(ctx, "ops", "nightly", &model.UpdateResticRepositoryInput{Path: "/moved"}); err != nil {
		t.Fatal(err)
	}
	client.readError = fmt.Errorf("%w: exit status 10", restic.ErrRepositoryMissing)
	if _, err := resticRepositories.Snapshots(ctx, "ops", "nightly"); !errors.Is(err, model.ErrInProgress) {
		t.Errorf("Snapshots at the new path before its initialization = %v, want ErrInProgress", err)
	}
}

// blockingRestic blocks every probe until its context ends, as restic does against an unreachable
// backend, for the first blocked probes; later probes find the repository ready.
type blockingRestic struct {
	fakeRestic
	mutex   sync.Mutex
	blocked int
}

func (b *blockingRestic) Probe(ctx context.Context, repository *model.ResticRepository) (restic.ProbeResult, error) {
	b.mutex.Lock()
	block := b.blocked > 0
	b.blocked--
	b.mutex.Unlock()
	if !block {
		return restic.ProbeReady, nil
	}
	<-ctx.Done()
	return "", fmt.Errorf("restic cat config: signal: killed: %w", ctx.Err())
}

func TestResticRepositoryServiceInitializeTimesOutAndRetries(t *testing.T) {
	repositories := newTestRepositories(t)
	repositories.createHostAndRepository(t)
	events := &eventRecorder{}
	client := &blockingRestic{blocked: 2}
	resticRepositories, err := NewResticRepositoryService(&ResticRepositoryServiceOptions{
		Repositories: repositories.resticRepositories, Restic: client, Emitter: events,
	})
	if err != nil {
		t.Fatal(err)
	}
	resticRepositories.timeout = 20 * time.Millisecond
	resticRepositories.retryDelay = 10 * time.Millisecond

	started := time.Now()
	resticRepositories.Initialize(context.Background(), "ops", "nightly")
	if elapsed := time.Since(started); elapsed > 5*time.Second {
		t.Fatalf("Initialize took %v against a backend that never answers", elapsed)
	}
	first := events.last(t)
	if first[wideevent.KeyOutcome] != wideevent.OutcomeFailure || first["repository"].(map[string]any)["timeout"] == nil {
		t.Errorf("first attempt %v, want a failure that records the timeout", first)
	}

	require.Eventually(t, func() bool {
		return resticRepositories.storedState("ops", "nightly").State == model.InitializationReady
	},
		5*time.Second, 5*time.Millisecond, "the repository was never initialized after the backend came back")
	events.mutex.Lock()
	attempts := len(events.events)
	events.mutex.Unlock()
	if attempts != 3 {
		t.Errorf("%d attempts, want 2 that timed out and 1 that succeeded", attempts)
	}
}

// panickingRestic panics on the first panics probes, then answers ready.
type panickingRestic struct {
	fakeRestic
	mutex  sync.Mutex
	panics int
}

func (p *panickingRestic) Probe(context.Context, *model.ResticRepository) (restic.ProbeResult, error) {
	p.mutex.Lock()
	panicking := p.panics > 0
	p.panics--
	p.mutex.Unlock()
	if panicking {
		panic("probe")
	}
	return restic.ProbeReady, nil
}

// A panicking attempt is a failure like any other: the failed state is set and the retry is armed.
func TestResticRepositoryServiceAPanickingInitializationFailsAndRetries(t *testing.T) {
	repositories := newTestRepositories(t)
	repositories.createHostAndRepository(t)
	events := &eventRecorder{}
	resticRepositories, err := NewResticRepositoryService(&ResticRepositoryServiceOptions{
		Repositories: repositories.resticRepositories, Restic: &panickingRestic{panics: 1}, Emitter: events,
	})
	if err != nil {
		t.Fatal(err)
	}
	resticRepositories.retryDelay = 10 * time.Millisecond

	resticRepositories.Initialize(context.Background(), "ops", "nightly")
	first := events.last(t)
	if first[wideevent.KeyOutcome] != wideevent.OutcomeFailure || first["repository"].(map[string]any)["retry_in"] == nil {
		t.Errorf("panicking attempt %v, want a failure that arms the retry", first)
	}
	require.Eventually(t, func() bool {
		return resticRepositories.storedState("ops", "nightly").State == model.InitializationReady
	}, 5*time.Second, 5*time.Millisecond, "the retry after the panic never initialized the repository")
}

func TestResticRepositoryServiceDoesNotRetryAGoneRepository(t *testing.T) {
	events := &eventRecorder{}
	resticRepositories := newTestResticRepositoryService(t, newTestRepositories(t), &fakeRestic{probe: restic.ProbeReady}, events)
	resticRepositories.retryDelay = time.Millisecond
	resticRepositories.Initialize(context.Background(), "ops", "gone")
	if fields := events.only(t); fields["repository"].(map[string]any)["retry_in"] != nil {
		t.Errorf("event %v schedules a retry for a repository that does not exist", fields)
	}
	resticRepositories.mutex.Lock()
	defer resticRepositories.mutex.Unlock()
	if pending := len(resticRepositories.retries); pending != 0 {
		t.Errorf("%d retries pending for a repository that does not exist", pending)
	}
}

func TestResticRepositoryServiceAFailedInitializationIsReadableAndRedacted(t *testing.T) {
	repositories := newTestRepositories(t)
	repositories.createHostAndRepository(t)
	stored, err := repositories.resticRepositories.Get(context.Background(), "ops", "nightly")
	if err != nil {
		t.Fatal(err)
	}
	password := stored.Credentials["RESTIC_PASSWORD"]
	client := &fakeRestic{probe: restic.ProbeMissing, initError: errors.New("Fatal: create repository at s3:http://admin:hunter22@storage:9000/nightly failed: key " + password + " refused")}
	var changes []string
	resticRepositories, err := NewResticRepositoryService(&ResticRepositoryServiceOptions{
		Repositories: repositories.resticRepositories, Restic: client, Emitter: &eventRecorder{},
		OnInitializationChange: func(namespace, name string) { changes = append(changes, namespace+"/"+name) },
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if got, err := resticRepositories.Get(ctx, "ops", "nightly"); err != nil || got.Initialization.State != model.InitializationPending {
		t.Fatalf("state before the first attempt = %+v, %v, want pending", got, err)
	}

	resticRepositories.Initialize(ctx, "ops", "nightly")
	resticRepositories.cancelRetry("ops", "nightly")

	listed, err := resticRepositories.List(ctx)
	if err != nil || len(listed) != 1 {
		t.Fatalf("List = %v, %v", listed, err)
	}
	state := listed[0].Initialization
	if state.State != model.InitializationFailed || state.LastAttempt == nil || state.NextAttempt == nil || !state.NextAttempt.After(*state.LastAttempt) {
		t.Errorf("state %+v, want failed with its last and next attempt", state)
	}
	if strings.Contains(state.LastError, "hunter22") || strings.Contains(state.LastError, password) || !strings.Contains(state.LastError, "s3:http://[redacted]@storage:9000/nightly") {
		t.Errorf("lastError %q, want the URL userinfo and the password redacted", state.LastError)
	}
	if len(changes) == 0 || changes[len(changes)-1] != "ops/nightly" {
		t.Errorf("changes reported %v, want the repository", changes)
	}
	client.readError = fmt.Errorf("%w: exit status 10", restic.ErrRepositoryMissing)
	if _, err := resticRepositories.Snapshots(ctx, "ops", "nightly"); !errors.Is(err, model.ErrConflict) {
		t.Errorf("Snapshots of a repository whose initialization failed = %v, want ErrConflict, not in progress", err)
	}
	if _, err := resticRepositories.Update(ctx, "ops", "nightly", &model.UpdateResticRepositoryInput{Path: "/moved"}); err != nil {
		t.Fatal(err)
	}
	if got, err := resticRepositories.Get(ctx, "ops", "nightly"); err != nil || got.Initialization.State != model.InitializationPending {
		t.Errorf("state after a path change = %+v, %v, want pending", got, err)
	}
}

func TestRedactBoundsTheMessage(t *testing.T) {
	message := redact(strings.Repeat("x", 3*lastErrorMaxBytes), map[string]string{"SHORT": "ab"})
	if len(message) > lastErrorMaxBytes+4 || !strings.HasSuffix(message, " ...") {
		t.Errorf("redacted message of %d bytes, want at most %d plus the ellipsis", len(message), lastErrorMaxBytes)
	}
	if got := redact("ab and abc", map[string]string{"SHORT": "ab"}); got != "ab and abc" {
		t.Errorf("redact = %q, want values under 4 bytes kept", got)
	}
	if got := redact("mkdir /srv/restic/daily: denied", map[string]string{"RESTIC_REPOSITORY": "/srv/restic/daily", "BASE_URL": "/srv/restic"}); got != "mkdir /srv/restic/daily: denied" {
		t.Errorf("redact = %q, want the repository URL kept", got)
	}
}

func TestResticRepositoryServiceCheckRecordsAFailedCheck(t *testing.T) {
	repositories := newTestRepositories(t)
	repositories.createHostAndRepository(t)
	client := &fakeRestic{checkError: "Fatal: repository contains errors, password secret"}
	events := &eventRecorder{}
	event := wideevent.Begin(events, "request")

	status, err := newTestResticRepositoryService(t, repositories, client, events).Check(wideevent.NewContext(context.Background(), event), "ops", "nightly")
	event.Success().Emit()

	if err != nil || status.OK || status.Message != "Fatal: repository contains errors, password [redacted]" {
		t.Fatalf("Check = %+v, %v; want the failed check with the password redacted", status, err)
	}
	resticFields, _ := events.only(t)["restic"].(map[string]any)
	if resticFields["failure"] != "check_failed" || resticFields["error"] != status.Message {
		t.Errorf("event restic fields %v, want the failed check and its redacted diagnostic", resticFields)
	}
}

func TestResticRepositoryServiceKeepsTheStateOfAWriteThatChangesNothing(t *testing.T) {
	repositories := newTestRepositories(t)
	repositories.createHostAndRepository(t)
	client := &fakeRestic{probeError: errors.New("dial tcp: timeout")}
	resticRepositories := newTestResticRepositoryService(t, repositories, client, &eventRecorder{})
	resticRepositories.retryDelay = time.Hour
	ctx := context.Background()
	resticRepositories.Initialize(ctx, "ops", "nightly")

	if _, err := resticRepositories.Update(ctx, "ops", "nightly", &model.UpdateResticRepositoryInput{}); err != nil {
		t.Fatal(err)
	}
	if _, err := resticRepositories.Update(ctx, "ops", "gone", &model.UpdateResticRepositoryInput{Path: "/x"}); err == nil {
		t.Fatal("Update of an unknown repository succeeded")
	}
	if err := resticRepositories.Delete(ctx, "ops", "gone"); err == nil {
		t.Fatal("Delete of an unknown repository succeeded")
	}
	if state := resticRepositories.storedState("ops", "nightly"); state.State != model.InitializationFailed || !strings.Contains(state.LastError, "timeout") {
		t.Errorf("state after writes that brought no event = %+v, want still failed with its error", state)
	}

	if err := resticRepositories.Delete(ctx, "ops", "nightly"); err != nil {
		t.Fatal(err)
	}
	if state := resticRepositories.storedState("ops", "nightly"); state.State != model.InitializationPending || state.LastError != "" {
		t.Errorf("state after the delete = %+v, want none", state)
	}
}

// A repository applied before its host (GitOps ordering) initializes once the host appears.
func TestResticRepositoryServiceARepositoryWaitsForItsHost(t *testing.T) {
	repositories := newTestRepositories(t)
	repositories.createHostAndRepository(t)
	ctx := context.Background()
	if err := repositories.hosts.Delete(ctx, "ops", "storage"); err != nil {
		t.Fatal(err)
	}
	client := &fakeRestic{probe: restic.ProbeReady}
	resticRepositories := newTestResticRepositoryService(t, repositories, client, &eventRecorder{})
	resticRepositories.retryDelay = time.Hour

	resticRepositories.Initialize(ctx, "ops", "nightly")
	if state := resticRepositories.storedState("ops", "nightly"); state.State != model.InitializationFailed || !strings.Contains(state.LastError, "host is missing") || state.NextAttempt == nil {
		t.Fatalf("state without the host = %+v, want failed, naming the host, with a retry", state)
	}

	if _, err := repositories.hosts.Create(ctx, &model.CreateHostInput{Name: "storage", Namespace: "ops", BaseURL: "s3:http://storage:9000"}); err != nil {
		t.Fatal(err)
	}
	resticRepositories.InitializeWaitingRepositories(ctx, "ops", "storage")
	if state := resticRepositories.storedState("ops", "nightly"); state.State != model.InitializationReady {
		t.Errorf("state once the host appeared = %+v, want ready", state)
	}
	resticRepositories.InitializeWaitingRepositories(ctx, "ops", "storage")
	if len(client.opened) != 1 {
		t.Errorf("restic opened %v, want one probe: a ready repository does not wait", client.opened)
	}
}

func TestResticRepositoryServiceAChangedHostProbesItsRepositoriesAgain(t *testing.T) {
	repositories := newTestRepositories(t)
	repositories.createHostAndRepository(t)
	client := &fakeRestic{probe: restic.ProbeReady}
	resticRepositories := newTestResticRepositoryService(t, repositories, client, &eventRecorder{})
	ctx := context.Background()
	resticRepositories.Initialize(ctx, "ops", "nightly")
	if _, err := repositories.hosts.Update(ctx, "ops", "storage", &model.UpdateHostInput{BaseURL: "s3:http://archive:9000"}); err != nil {
		t.Fatal(err)
	}
	if got, err := resticRepositories.Get(ctx, "ops", "nightly"); err != nil || got.Initialization.State != model.InitializationPending {
		t.Errorf("state at the new host URL before its probe = %+v, %v; want pending, not the old URL's ready", got, err)
	}
	client.probe = restic.ProbeWrongPassword // the new host URL holds another repository

	resticRepositories.InitializeHostRepositories(ctx, "ops", "storage")
	resticRepositories.InitializeHostRepositories(ctx, "ops", "other")

	if state := resticRepositories.storedState("ops", "nightly"); state.State != model.InitializationFailed {
		t.Errorf("state after the host change = %+v, want the new probe's failure", state)
	}
	if len(client.opened) != 2 {
		t.Errorf("restic opened %v, want the repository probed again once, for its own host only", client.opened)
	}
	resticRepositories.cancelRetry("ops", "nightly")
}

// storedState is the repository's recorded initialization state, whatever URL it holds for.
func (s *ResticRepositoryService) storedState(namespace, name string) model.Initialization {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	if stored, found := s.states[namespace+"/"+name]; found {
		return stored.state
	}
	return model.Initialization{State: model.InitializationPending}
}

func TestResticRepositoryServiceDoesNotRetryOnceItsContextEnded(t *testing.T) {
	repositories := newTestRepositories(t)
	repositories.createHostAndRepository(t)
	resticRepositories := newTestResticRepositoryService(t, repositories, &fakeRestic{probeError: errors.New("connection refused")}, &eventRecorder{})
	ctx, cancel := context.WithCancel(context.Background())
	cancel() // the informers stopped

	resticRepositories.Initialize(ctx, "ops", "nightly")

	resticRepositories.mutex.Lock()
	defer resticRepositories.mutex.Unlock()
	if pending := len(resticRepositories.retries); pending != 0 {
		t.Errorf("%d retries pending after the context ended, want none", pending)
	}
}

// restic's stderr can echo the repository URL with its password: the repository.initialize event and the
// request event of a failed snapshot read or browse carry it redacted (LOG-009), and the answered error
// still matches what restic reported.
func TestResticRepositoryServiceRedactsResticErrorsOnItsEvents(t *testing.T) {
	repositories := newTestRepositories(t)
	repositories.createHostAndRepository(t)
	stored, err := repositories.resticRepositories.Get(context.Background(), "ops", "nightly")
	if err != nil {
		t.Fatal(err)
	}
	password := stored.Credentials["RESTIC_PASSWORD"]
	stderr := "Fatal: rest:https://admin:hunter22@storage/nightly: key " + password + " refused"
	client := &fakeRestic{probeError: errors.New(stderr)}
	events := &eventRecorder{}
	resticRepositories := newTestResticRepositoryService(t, repositories, client, events)
	ctx := context.Background()

	resticRepositories.Initialize(ctx, "ops", "nightly")
	resticRepositories.cancelRetry("ops", "nightly")
	if text := fmt.Sprint(events.last(t)); strings.Contains(text, "hunter22") || strings.Contains(text, password) {
		t.Errorf("repository.initialize event %s carries a credential", text)
	}

	for name, readError := range map[string]error{
		"any failure":      errors.New(stderr),
		"unknown snapshot": fmt.Errorf("%w; stderr: %s", restic.ErrSnapshotNotFound, stderr),
	} {
		client.readError = readError
		for read, call := range map[string]func(context.Context) error{
			"snapshots": func(ctx context.Context) error {
				_, err := resticRepositories.Snapshots(ctx, "ops", "nightly")
				return err
			},
			"browse": func(ctx context.Context) error {
				_, err := resticRepositories.Browse(ctx, "ops", "nightly", "abc", "/")
				return err
			},
		} {
			request := wideevent.Begin(events, "request")
			err := call(wideevent.NewContext(ctx, request))
			request.Failure(err).Emit()
			if text := fmt.Sprint(events.last(t)); strings.Contains(text, "hunter22") || strings.Contains(text, password) {
				t.Errorf("%s, %s: request event %s carries a credential", name, read, text)
			}
			if !errors.Is(err, readError) {
				t.Errorf("%s, %s: error %v no longer matches restic's", name, read, err)
			}
		}
	}
}
