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
	mutex     sync.Mutex
	jobs      map[string]*model.BackupJob
	getError  error
	listError error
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
	if f.listError != nil {
		return nil, f.listError
	}
	jobs := make([]*model.BackupJob, 0, len(f.jobs))
	for _, job := range f.jobs {
		jobs = append(jobs, job)
	}
	return jobs, nil
}

func (f *fakeBackupJobs) failGets(err error) {
	f.mutex.Lock()
	defer f.mutex.Unlock()
	f.getError = err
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
	if !schedule.scheduled("ops", "active") {
		t.Error("the active job is not scheduled")
	}
	if schedule.scheduled("ops", "paused") {
		t.Error("the suspended job is scheduled")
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
	if !schedule.scheduled("ops", "nightly") {
		t.Fatal("a synced job is not scheduled")
	}

	backupJobs.put(scheduledJob("nightly", "*/5 * * * *", true))
	schedule.SyncJob(ctx, "ops", "nightly")
	if schedule.scheduled("ops", "nightly") {
		t.Error("a suspended job is still scheduled")
	}

	backupJobs.put(scheduledJob("nightly", "*/15 * * * *", false))
	schedule.SyncJob(ctx, "ops", "nightly")
	backupJobs.remove("ops", "nightly")
	schedule.SyncJob(ctx, "ops", "nightly")
	if schedule.scheduled("ops", "nightly") {
		t.Error("a deleted job is still scheduled")
	}
}

func TestScheduleServiceSyncJobKeepsScheduleOnTransientError(t *testing.T) {
	backupJobs := newFakeBackupJobs(scheduledJob("flaky", "*/5 * * * *", false))
	events := &eventRecorder{}
	schedule := newTestScheduleService(t, backupJobs, events)
	schedule.SyncJob(context.Background(), "ops", "flaky")

	backupJobs.failGets(errors.New("net/http: TLS handshake timeout"))
	schedule.SyncJob(context.Background(), "ops", "flaky")

	if !schedule.scheduled("ops", "flaky") {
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

	if schedule.scheduled("ops", "broken") {
		t.Error("a job with an invalid schedule is scheduled")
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

	if schedule.scheduled("ops", "nightly") {
		t.Error("a removed job is still scheduled")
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

// The informer reports a job once: a first read that fails must not leave it unscheduled for good.
func TestScheduleServiceSyncJobRetriesAFailedFirstRead(t *testing.T) {
	backupJobs := newFakeBackupJobs(scheduledJob("nightly", "40 3 * * *", false))
	events := &eventRecorder{}
	schedule := newTestScheduleService(t, backupJobs, events)
	schedule.retryDelay = time.Millisecond
	backupJobs.failGets(errors.New("net/http: TLS handshake timeout"))

	schedule.SyncJob(context.Background(), "ops", "nightly")
	if schedule.scheduled("ops", "nightly") {
		t.Fatal("scheduled from a failed read")
	}
	if fields := events.last(t); fields[wideevent.KeyOutcome] != wideevent.OutcomeFailure || fields["schedule"].(map[string]any)["retry_in"] == nil {
		t.Errorf("event %v, want the failed read with its retry", fields)
	}
	backupJobs.failGets(nil)

	deadline := time.Now().Add(5 * time.Second)
	for !schedule.scheduled("ops", "nightly") {
		if time.Now().After(deadline) {
			t.Fatal("the job was never scheduled after its read recovered")
		}
		time.Sleep(time.Millisecond)
	}
}

func TestScheduleServiceSyncAllReconciles(t *testing.T) {
	ctx := context.Background()
	backupJobs := newFakeBackupJobs(scheduledJob("kept", "40 3 * * *", false), scheduledJob("changed", "40 3 * * *", false), scheduledJob("gone", "40 3 * * *", false))
	schedule := newTestScheduleService(t, backupJobs, &eventRecorder{})
	for _, name := range []string{"kept", "changed", "gone"} {
		schedule.SyncJob(ctx, "ops", name)
	}
	kept, changed := schedule.entries["ops/kept"].id, schedule.entries["ops/changed"].id
	backupJobs.put(scheduledJob("changed", "50 3 * * *", false))
	backupJobs.put(scheduledJob("missed", "40 3 * * *", false)) // its informer event's read failed
	backupJobs.remove("ops", "gone")

	if err := schedule.SyncAll(ctx); err != nil {
		t.Fatal(err)
	}
	if schedule.entries["ops/kept"].id != kept {
		t.Error("an unchanged job got a new entry; a reconcile must not move a run about to fire")
	}
	if entry := schedule.entries["ops/changed"]; entry.id == changed || entry.job.Schedule != "50 3 * * *" {
		t.Errorf("changed job entry %+v, want a new entry on the new schedule", entry)
	}
	if !schedule.scheduled("ops", "missed") || schedule.scheduled("ops", "gone") {
		t.Error("want the missed job scheduled and the gone job removed")
	}
	if entries := len(schedule.cron.Entries()); entries != 3 {
		t.Errorf("got %d cron entries, want 3", entries)
	}
}

func TestScheduleServiceSyncAllAnswersAFailedList(t *testing.T) {
	backupJobs := newFakeBackupJobs(scheduledJob("nightly", "40 3 * * *", false))
	schedule := newTestScheduleService(t, backupJobs, &eventRecorder{})
	schedule.SyncJob(context.Background(), "ops", "nightly")
	backupJobs.listError = errors.New("net/http: TLS handshake timeout")

	if err := schedule.SyncAll(context.Background()); err == nil {
		t.Fatal("SyncAll = nil, want the failed list")
	}
	if !schedule.scheduled("ops", "nightly") {
		t.Error("a failed list unscheduled the job")
	}
}

// pausingReads holds every List and Get after it read until resume is closed, and says on read that it
// read, so a test can change the schedule between a read and its use.
type pausingReads struct {
	*fakeBackupJobs
	read   chan struct{}
	resume chan struct{}
}

func newPausingReads(backupJobs *fakeBackupJobs) *pausingReads {
	return &pausingReads{fakeBackupJobs: backupJobs, read: make(chan struct{}, 1), resume: make(chan struct{})}
}

func (p *pausingReads) List(ctx context.Context) ([]*model.BackupJob, error) {
	jobs, err := p.fakeBackupJobs.List(ctx)
	p.read <- struct{}{}
	<-p.resume
	return jobs, err
}

func (p *pausingReads) Get(ctx context.Context, namespace, name string) (*model.BackupJob, error) {
	job, err := p.fakeBackupJobs.Get(ctx, namespace, name)
	p.read <- struct{}{}
	<-p.resume
	return job, err
}

// newPausedScheduleService schedules from backupJobs directly, the paused reads only where a test asks.
func newPausedScheduleService(t *testing.T, backupJobs *fakeBackupJobs) (*ScheduleService, *pausingReads) {
	t.Helper()
	schedule := newTestScheduleService(t, backupJobs, &eventRecorder{})
	return schedule, newPausingReads(backupJobs)
}

// syncAllPaused starts a reconcile through paused and answers once its list read; done closes when it
// returns, a failed reconcile fails the test.
func syncAllPaused(t *testing.T, schedule *ScheduleService, paused *pausingReads) (done chan struct{}) {
	t.Helper()
	done = make(chan struct{})
	direct := schedule.backupJobs
	schedule.backupJobs = paused
	go func() {
		defer close(done)
		if err := schedule.SyncAll(context.Background()); err != nil {
			t.Errorf("paused SyncAll: %v", err)
		}
	}()
	<-paused.read
	schedule.backupJobs = direct // the single-job syncs read directly
	return done
}

func TestScheduleServiceSyncAllKeepsAJobCreatedWhileItListed(t *testing.T) {
	backupJobs := newFakeBackupJobs()
	schedule, paused := newPausedScheduleService(t, backupJobs)
	done := syncAllPaused(t, schedule, paused)

	backupJobs.put(scheduledJob("new", "40 3 * * *", false))
	schedule.SyncJob(context.Background(), "ops", "new") // the informer's add
	close(paused.resume)
	<-done
	if !schedule.scheduled("ops", "new") {
		t.Error("a reconcile that listed before the create unscheduled the new job")
	}
}

func TestScheduleServiceSyncAllKeepsAJobRemovedWhileItListed(t *testing.T) {
	backupJobs := newFakeBackupJobs(scheduledJob("gone", "40 3 * * *", false))
	schedule, paused := newPausedScheduleService(t, backupJobs)
	done := syncAllPaused(t, schedule, paused)

	backupJobs.remove("ops", "gone")
	schedule.RemoveJob("ops", "gone") // the informer's delete
	close(paused.resume)
	<-done
	if schedule.scheduled("ops", "gone") {
		t.Error("a reconcile that listed before the delete scheduled the deleted job again")
	}
}

func TestScheduleServiceSyncAllKeepsAnEditMadeWhileItListed(t *testing.T) {
	backupJobs := newFakeBackupJobs(scheduledJob("edited", "40 3 * * *", false))
	schedule, paused := newPausedScheduleService(t, backupJobs)
	schedule.SyncJob(context.Background(), "ops", "edited")
	done := syncAllPaused(t, schedule, paused)

	backupJobs.put(scheduledJob("edited", "50 4 * * *", false))
	schedule.SyncJob(context.Background(), "ops", "edited") // the informer's update
	close(paused.resume)
	<-done
	if got := schedule.entries["ops/edited"].job.Schedule; got != "50 4 * * *" {
		t.Errorf("schedule %q after the reconcile, want the edit's 50 4 * * *", got)
	}
}

func TestScheduleServiceRetryLeavesAJobRemovedWhileItRead(t *testing.T) {
	backupJobs := newFakeBackupJobs(scheduledJob("gone", "40 3 * * *", false))
	schedule, paused := newPausedScheduleService(t, backupJobs)
	schedule.backupJobs = paused
	done := make(chan struct{})
	go func() {
		defer close(done)
		schedule.syncJob(context.Background(), "ops", "gone", 1) // a retry whose read returns the job
	}()
	<-paused.read

	backupJobs.remove("ops", "gone")
	schedule.RemoveJob("ops", "gone")
	close(paused.resume)
	<-done
	if schedule.scheduled("ops", "gone") {
		t.Error("a retry that read before the delete scheduled the deleted job again")
	}
}
