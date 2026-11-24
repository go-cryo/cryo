package service

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"

	"github.com/go-cryo/cryo/internal/client/restic"
	"github.com/go-cryo/cryo/internal/model"
	wideevent "github.com/govengers/wide-event-logger"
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
