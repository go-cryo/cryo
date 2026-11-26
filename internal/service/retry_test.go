package service

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-cryo/cryo/internal/client/restic"
	"github.com/go-cryo/cryo/internal/model"
	wideevent "github.com/govengers/wide-event-logger"
)

func TestBackoffDoublesUpToTheMaximum(t *testing.T) {
	for attempt, want := range map[int]time.Duration{1: 5 * time.Second, 2: 10 * time.Second, 4: 40 * time.Second, 7: time.Minute, 1000: time.Minute} {
		if got := backoff(5*time.Second, time.Minute, attempt); got != want {
			t.Errorf("backoff of attempt %d = %s, want %s", attempt, got, want)
		}
	}
}

// panickingProbe panics on every probe after the first.
type panickingProbe struct {
	fakeRestic
	probes int
}

func (p *panickingProbe) Probe(ctx context.Context, repository *model.ResticRepository) (restic.ProbeResult, error) {
	p.probes++
	if p.probes > 1 {
		panic("probe on a nil client")
	}
	return restic.ProbeMissing, context.DeadlineExceeded
}

// unitEvents are the fields of the emitted events named message whose group field equals value.
func (r *eventRecorder) unitEvents(message, group, field string, value any) []map[string]any {
	r.mutex.Lock()
	defer r.mutex.Unlock()
	var found []map[string]any
	for _, event := range r.events {
		fields := event.FieldsMap()
		if values, _ := fields[group].(map[string]any); fields[wideevent.KeyName] == message && values[field] == value {
			found = append(found, fields)
		}
	}
	return found
}

// A panic in a retried initialization becomes the failure of that attempt's one repository.initialize
// event instead of taking the controller down.
func TestAPanickingInitializeRetryIsRecorded(t *testing.T) {
	repositories := newTestRepositories(t)
	repositories.createHostAndRepository(t)
	events := &eventRecorder{}
	resticRepositories := newTestResticRepositoryService(t, repositories, &fakeRestic{}, events)
	resticRepositories.restic = &panickingProbe{}
	resticRepositories.retryDelay = time.Millisecond

	resticRepositories.Initialize(context.Background(), "ops", "nightly")

	eventually(t, "the panic recorded", func() bool {
		return events.emitted(func(fields map[string]any) bool {
			message, _ := fields[wideevent.KeyError].(string)
			return fields[wideevent.KeyOutcome] == wideevent.OutcomeFailure && strings.Contains(message, "probe on a nil client")
		})
	})
	attempt := events.unitEvents("repository.initialize", "repository", "attempt", 2)
	if len(attempt) != 1 || attempt[0][wideevent.KeyOutcome] != wideevent.OutcomeFailure {
		t.Errorf("events of the panicking attempt %v, want one failure", attempt)
	}
}

// panickingGets answers its first read with a transient error and panics on every later one.
type panickingGets struct {
	*fakeBackupJobs
	reads atomic.Int32
}

func (p *panickingGets) Get(context.Context, string, string) (*model.BackupJob, error) {
	if p.reads.Add(1) == 1 {
		return nil, errors.New("apiserver unavailable")
	}
	panic("read on a nil client")
}

// A panic in a retried schedule sync becomes the failure of that retry's one schedule.sync event.
func TestAPanickingScheduleRetryIsRecorded(t *testing.T) {
	events := &eventRecorder{}
	schedule := newTestScheduleService(t, newFakeBackupJobs(), events)
	schedule.backupJobs = &panickingGets{fakeBackupJobs: newFakeBackupJobs()}
	schedule.retryDelay = time.Millisecond

	schedule.SyncJob(context.Background(), "ops", "nightly")

	eventually(t, "the panic recorded", func() bool { return len(events.unitEvents("schedule.sync", "schedule", "attempt", 2)) > 0 })
	retry := events.unitEvents("schedule.sync", "schedule", "attempt", 2)
	if message, _ := retry[0][wideevent.KeyError].(string); len(retry) != 1 || retry[0][wideevent.KeyOutcome] != wideevent.OutcomeFailure ||
		!strings.Contains(message, "read on a nil client") || !strings.Contains(message, errPanicked.Error()) {
		t.Errorf("events of the panicking retry %v, want one failure carrying the panic", retry)
	}
}
