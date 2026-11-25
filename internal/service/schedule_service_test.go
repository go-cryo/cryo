package service

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-cryo/cryo/internal/model"
	wideevent "github.com/govengers/wide-event-logger"
)

// fakeBackupJobs serves jobs from memory; getError, when set, fails every Get.
type fakeBackupJobs struct {
	mutex    sync.Mutex
	jobs     map[string]*model.BackupJob
	getError error
}

func newFakeBackupJobs(jobs ...*model.BackupJob) *fakeBackupJobs {
	fake := &fakeBackupJobs{jobs: make(map[string]*model.BackupJob)}
	for _, job := range jobs {
		fake.put(job)
	}
	return fake
}

func (f *fakeBackupJobs) put(job *model.BackupJob) {
	f.mutex.Lock()
	defer f.mutex.Unlock()
	f.jobs[job.Namespace+"/"+job.Name] = job
}

func (f *fakeBackupJobs) remove(namespace, name string) {
	f.mutex.Lock()
	defer f.mutex.Unlock()
	delete(f.jobs, namespace+"/"+name)
}

func (f *fakeBackupJobs) List(_ context.Context) ([]*model.BackupJob, error) {
	f.mutex.Lock()
	defer f.mutex.Unlock()
	jobs := make([]*model.BackupJob, 0, len(f.jobs))
	for _, job := range f.jobs {
		jobs = append(jobs, job)
	}
	return jobs, nil
}

func (f *fakeBackupJobs) Get(_ context.Context, namespace, name string) (*model.BackupJob, error) {
	f.mutex.Lock()
	defer f.mutex.Unlock()
	if f.getError != nil {
		return nil, f.getError
	}
	job, ok := f.jobs[namespace+"/"+name]
	if !ok {
		return nil, fmt.Errorf("backup job %s/%s: %w", namespace, name, model.ErrNotFound)
	}
	return job, nil
}

func scheduledJob(name, schedule string, suspend bool) *model.BackupJob {
	return &model.BackupJob{Name: name, Namespace: "ops", Type: model.BackupJobTypeS3, Schedule: schedule, Suspend: suspend}
}

func newTestScheduleService(t *testing.T, backupJobs *fakeBackupJobs, events *eventRecorder) *ScheduleService {
	t.Helper()
	schedule, err := NewScheduleService(&ScheduleServiceOptions{
		BackupJobs: backupJobs, Runner: &fakeRunner{names: make(chan string, 10)}, Emitter: events,
	})
	if err != nil {
		t.Fatal(err)
	}
	schedule.Start()
	t.Cleanup(schedule.Stop)
	return schedule
}

func TestScheduleServiceSyncAll(t *testing.T) {
	backupJobs := newFakeBackupJobs(scheduledJob("active", "*/5 * * * *", false), scheduledJob("paused", "*/5 * * * *", true))
	events := &eventRecorder{}
	schedule := newTestScheduleService(t, backupJobs, events)

	if err := schedule.SyncAll(context.Background()); err != nil {
		t.Fatal(err)
	}
	if schedule.NextRun("ops", "active") == nil {
		t.Error("the active job is not scheduled")
	}
	if next := schedule.NextRun("ops", "paused"); next != nil {
		t.Errorf("the suspended job runs next at %v", next)
	}
	fields := events.only(t)
	if fields["schedule"].(map[string]any)["scheduled"] != 1 || fields["schedule"].(map[string]any)["suspended"] != 1 {
		t.Errorf("event %v, want one scheduled and one suspended", fields)
	}
}

func TestScheduleServiceSyncJob(t *testing.T) {
	ctx := context.Background()
	backupJobs := newFakeBackupJobs(scheduledJob("nightly", "*/5 * * * *", false))
	schedule := newTestScheduleService(t, backupJobs, &eventRecorder{})

	schedule.SyncJob(ctx, "ops", "nightly")
	if !schedule.NextRun("ops", "nightly").After(time.Now()) {
		t.Fatal("a synced job does not run in the future")
	}

	backupJobs.put(scheduledJob("nightly", "*/5 * * * *", true))
	schedule.SyncJob(ctx, "ops", "nightly")
	if next := schedule.NextRun("ops", "nightly"); next != nil {
		t.Errorf("a suspended job still runs at %v", next)
	}

	backupJobs.put(scheduledJob("nightly", "*/15 * * * *", false))
	schedule.SyncJob(ctx, "ops", "nightly")
	backupJobs.remove("ops", "nightly")
	schedule.SyncJob(ctx, "ops", "nightly")
	if next := schedule.NextRun("ops", "nightly"); next != nil {
		t.Errorf("a deleted job still runs at %v", next)
	}
}

func TestScheduleServiceSyncJobKeepsScheduleOnTransientError(t *testing.T) {
	backupJobs := newFakeBackupJobs(scheduledJob("flaky", "*/5 * * * *", false))
	events := &eventRecorder{}
	schedule := newTestScheduleService(t, backupJobs, events)
	schedule.SyncJob(context.Background(), "ops", "flaky")

	backupJobs.getError = errors.New("net/http: TLS handshake timeout")
	schedule.SyncJob(context.Background(), "ops", "flaky")

	if schedule.NextRun("ops", "flaky") == nil {
		t.Error("a transient apiserver error unscheduled the job")
	}
	if last := events.last(t); last[wideevent.KeyOutcome] != wideevent.OutcomeFailure {
		t.Errorf("event %v, want the failed read recorded", last)
	}
}

func TestScheduleServiceSyncJobWithInvalidSchedule(t *testing.T) {
	events := &eventRecorder{}
	schedule := newTestScheduleService(t, newFakeBackupJobs(scheduledJob("broken", "every night", false)), events)

	schedule.SyncJob(context.Background(), "ops", "broken")

	if next := schedule.NextRun("ops", "broken"); next != nil {
		t.Errorf("a job with an invalid schedule runs at %v", next)
	}
	if fields := events.only(t); fields[wideevent.KeyOutcome] != wideevent.OutcomeFailure {
		t.Errorf("event %v, want a failure", fields)
	}
}

func TestScheduleServiceRemoveJob(t *testing.T) {
	schedule := newTestScheduleService(t, newFakeBackupJobs(scheduledJob("nightly", "*/5 * * * *", false)), &eventRecorder{})
	schedule.SyncJob(context.Background(), "ops", "nightly")

	schedule.RemoveJob("ops", "nightly")
	schedule.RemoveJob("ops", "unknown")

	if next := schedule.NextRun("ops", "nightly"); next != nil {
		t.Errorf("a removed job still runs at %v", next)
	}
}

func TestScheduleServiceRunsTheScheduledJob(t *testing.T) {
	runner := &fakeRunner{names: make(chan string, 1)}
	schedule, err := NewScheduleService(&ScheduleServiceOptions{
		BackupJobs: newFakeBackupJobs(), Runner: runner, Emitter: &eventRecorder{},
	})
	if err != nil {
		t.Fatal(err)
	}
	job := scheduledJob("nightly", "@every 1s", false)
	if err := schedule.scheduleLocked(job); err != nil {
		t.Fatal(err)
	}
	schedule.Start()
	defer schedule.Stop()

	select {
	case name := <-runner.names:
		if !strings.HasPrefix(name, "cryo-s3-nightly-") {
			t.Errorf("scheduled run named %q", name)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the scheduled job never ran")
	}
}

// Concurrent syncs of one job, as the informer's add event and the API's create send them, leave
// exactly one cron entry: a second entry ran the job twice and mailed a false failure.
func TestScheduleServiceConcurrentSyncJobRegistersOnce(t *testing.T) {
	schedule := newTestScheduleService(t, newFakeBackupJobs(scheduledJob("nightly", "40 3 * * *", false)), &eventRecorder{})

	var group sync.WaitGroup
	for range 50 {
		group.Go(func() { schedule.SyncJob(context.Background(), "ops", "nightly") })
	}
	group.Wait()

	if entries := len(schedule.cron.Entries()); entries != 1 {
		t.Fatalf("got %d cron entries for one job, want 1", entries)
	}
}

// panickingRunner panics on every run.
type panickingRunner struct{}

func (panickingRunner) Execute(context.Context, *model.BackupJob, string) (*model.BackupRun, error) {
	panic("nil map in the run")
}

func TestScheduleServiceRecoversAPanickingRun(t *testing.T) {
	events := &eventRecorder{}
	schedule, err := NewScheduleService(&ScheduleServiceOptions{BackupJobs: newFakeBackupJobs(), Runner: panickingRunner{}, Emitter: events})
	if err != nil {
		t.Fatal(err)
	}
	if err := schedule.scheduleLocked(scheduledJob("nightly", "@every 1s", false)); err != nil {
		t.Fatal(err)
	}
	schedule.Start()
	defer schedule.Stop()

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		events.mutex.Lock()
		recorded := len(events.events)
		events.mutex.Unlock()
		if recorded > 0 {
			if fields := events.last(t); fields[wideevent.KeyName] != "schedule.run" || fields[wideevent.KeyOutcome] != wideevent.OutcomeFailure {
				t.Errorf("event %v, want the panic as a schedule.run failure", fields)
			}
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("the panicking run was not recorded")
}

func TestScheduleServiceUnschedulesAnInvalidJob(t *testing.T) {
	backupJobs := newFakeBackupJobs(scheduledJob("nightly", "*/5 * * * *", false))
	events := &eventRecorder{}
	schedule := newTestScheduleService(t, backupJobs, events)
	schedule.SyncJob(context.Background(), "ops", "nightly")

	invalid := scheduledJob("nightly", "*/5 * * * *", false)
	invalid.ConfigError = "s3.stagingStorageClassName: applies to pvc staging only"
	backupJobs.put(invalid)
	schedule.SyncJob(context.Background(), "ops", "nightly")

	if schedule.scheduled("ops", "nightly") {
		t.Error("a job with an invalid config is still scheduled")
	}
	last := events.last(t)
	if last["schedule"].(map[string]any)["action"] != "invalid" || last[wideevent.KeyOutcome] != wideevent.OutcomeFailure {
		t.Errorf("event %v, want the invalid config as a failure", last)
	}
}

// scheduled reports whether the job has a cron entry.
func (s *ScheduleService) scheduled(namespace, name string) bool {
	s.mutex.RLock()
	defer s.mutex.RUnlock()
	_, found := s.entries[namespace+"/"+name]
	return found
}
