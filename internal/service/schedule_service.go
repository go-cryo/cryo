package service

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"runtime/debug"
	"sync"
	"time"

	"github.com/go-cryo/cryo/internal/model"
	wideevent "github.com/govengers/wide-event-logger"
	"github.com/robfig/cron/v3"
)

const (
	// reconcileInterval is how often Run brings the whole schedule in step with the backup jobs: the
	// informers report a change once, and a change whose read failed is not reported again.
	reconcileInterval = 5 * time.Minute
	// firstSyncRetryDelay is the wait before a job whose read failed is synced again; it doubles up to
	// reconcileInterval.
	firstSyncRetryDelay = 5 * time.Second
)

// ScheduleServiceOptions configures a ScheduleService.
type ScheduleServiceOptions struct {
	BackupJobs backupJobReader   // required
	Runner     backupRunner      // required, executes the scheduled runs
	Emitter    wideevent.Emitter // required, receives one schedule.sync event per sync
}

// ScheduleService runs every backup job that is not suspended on its cron schedule, in this single
// controller replica.
type ScheduleService struct {
	cron    *cron.Cron
	mutex   sync.RWMutex
	entries map[string]cronEntry   // namespace/name -> the job's cron entry
	retries map[string]*time.Timer // namespace/name -> the pending sync of a job whose read failed
	// decisions counts, per namespace/name, the single-job decisions applied (SyncJob, a retry,
	// RemoveJob). A reconcile or a retry that read the job before the count moved holds an older view
	// than that decision and leaves the job alone.
	decisions  map[string]uint64
	retryDelay time.Duration // before the first retry; it doubles up to reconcileInterval
	backupJobs backupJobReader
	runner     backupRunner
	emitter    wideevent.Emitter
}

// cronEntry is a cron entry and the job as it was scheduled.
type cronEntry struct {
	id  cron.EntryID
	job model.BackupJob
}

// NewScheduleService builds the service from options; Start starts the schedule.
func NewScheduleService(options *ScheduleServiceOptions) (*ScheduleService, error) {
	if options == nil || options.BackupJobs == nil || options.Runner == nil || options.Emitter == nil {
		return nil, errors.New("schedule service: BackupJobs, Runner and Emitter are required")
	}
	schedule := &ScheduleService{
		entries:    make(map[string]cronEntry),
		retries:    make(map[string]*time.Timer),
		decisions:  make(map[string]uint64),
		retryDelay: firstSyncRetryDelay,
		backupJobs: options.BackupJobs,
		runner:     options.Runner,
		emitter:    options.Emitter,
	}
	schedule.cron = cron.New(cron.WithChain(schedule.recoverPanics))
	return schedule, nil
}

// recoverPanics keeps a panic in a cron entry from taking the controller and every schedule down
// (CON-001); Execute recovers the run's own, this guards the rest of the entry.
func (s *ScheduleService) recoverPanics(job cron.Job) cron.Job {
	return cron.FuncJob(func() {
		defer func() {
			if recovered := recover(); recovered != nil {
				wideevent.Begin(s.emitter, "schedule.run").Failure(fmt.Errorf("scheduled run panicked: %v\n%s", recovered, debug.Stack())).Emit()
			}
		}()
		job.Run()
	})
}

// Start runs the scheduled jobs from now on.
func (s *ScheduleService) Start() {
	s.cron.Start()
}

// Stop ends the schedule and its pending retries. Runs that already started keep going: their
// Kubernetes Jobs do not depend on the controller.
func (s *ScheduleService) Stop() {
	s.cron.Stop()
	s.mutex.Lock()
	defer s.mutex.Unlock()
	for key, retry := range s.retries {
		retry.Stop()
		delete(s.retries, key)
	}
}

// Run reconciles the whole schedule now and then every reconcileInterval until ctx ends. Call it once
// the informers delivered their first list: it catches every job whose informer event found no entry,
// for any reason.
func (s *ScheduleService) Run(ctx context.Context) {
	ticker := time.NewTicker(reconcileInterval)
	defer ticker.Stop()
	for {
		_ = s.SyncAll(ctx) // recorded on its schedule.sync event; the next tick tries again
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// SyncAll brings the whole schedule in step with the backup jobs as they are now: a job without its
// entry gets one, a changed job a new one, an unchanged job keeps its entry (so a reconcile never moves
// a run that is about to fire), and the entry of a job that is gone, suspended or invalid is removed.
// A job that a single-job sync or RemoveJob decided while the list was read keeps that newer decision.
// It answers the first error, also recorded on its schedule.sync event.
func (s *ScheduleService) SyncAll(ctx context.Context) error {
	we := wideevent.Begin(s.emitter, "schedule.sync").String("schedule.scope", "all")
	defer we.Emit()
	s.mutex.RLock()
	decided := maps.Clone(s.decisions)
	s.mutex.RUnlock()
	jobs, err := s.backupJobs.List(wideevent.NewContext(ctx, we))
	if err != nil {
		we.Failure(err)
		return err
	}

	// One lock across removing and adding, so no concurrent sync adds a second entry in between.
	s.mutex.Lock()
	defer s.mutex.Unlock()
	tally := s.reconcileLocked(jobs, decided)
	s.dropGoneLocked(jobs, decided)
	we.Int("schedule.scheduled", tally.scheduled).Int("schedule.suspended", tally.suspended).
		Int("schedule.invalid", tally.invalid).Int("schedule.failed", tally.failed)
	if tally.newer > 0 {
		we.Int("schedule.decided_meanwhile", tally.newer)
	}
	if tally.firstError != nil {
		we.Failure(tally.firstError)
		return tally.firstError
	}
	we.Success()
	return nil
}

// syncTally counts what a reconcile did with the listed jobs.
type syncTally struct {
	scheduled, suspended, invalid, failed int
	newer                                 int // decided by a single-job sync while the list was read
	firstError                            error
}

// reconcileLocked brings the entry of every listed job in step with it, except the jobs decided since
// decided was taken. The caller holds the lock.
func (s *ScheduleService) reconcileLocked(jobs []*model.BackupJob, decided map[string]uint64) syncTally {
	var tally syncTally
	for _, job := range jobs {
		key := job.Namespace + "/" + job.Name
		switch {
		case s.decisions[key] != decided[key]:
			tally.newer++
		case job.ConfigError != "":
			s.removeLocked(job.Namespace, job.Name)
			tally.invalid++
			tally.firstError = cmp.Or(tally.firstError, fmt.Errorf("backup job %s: %s", key, job.ConfigError))
		case job.Suspend:
			s.removeLocked(job.Namespace, job.Name)
			tally.suspended++
		case s.scheduledAsLocked(job):
			tally.scheduled++
		default:
			s.removeLocked(job.Namespace, job.Name)
			if err := s.scheduleLocked(job); err != nil {
				tally.failed++
				tally.firstError = cmp.Or(tally.firstError, err)
				continue
			}
			tally.scheduled++
		}
	}
	return tally
}

// scheduledAsLocked reports whether the job's entry runs the job exactly as listed, so a reconcile keeps
// it and never moves a run that is about to fire. The caller holds the lock.
func (s *ScheduleService) scheduledAsLocked(job *model.BackupJob) bool {
	entry, found := s.entries[job.Namespace+"/"+job.Name]
	return found && reflect.DeepEqual(entry.job, *job)
}

// dropGoneLocked removes the entry of every job the list no longer holds, unless a single-job sync decided
// the job since decided was taken. The caller holds the lock.
func (s *ScheduleService) dropGoneLocked(jobs []*model.BackupJob, decided map[string]uint64) {
	listed := make(map[string]bool, len(jobs))
	for _, job := range jobs {
		listed[job.Namespace+"/"+job.Name] = true
	}
	for key, entry := range s.entries {
		if !listed[key] && s.decisions[key] == decided[key] {
			s.removeLocked(entry.job.Namespace, entry.job.Name)
		}
	}
}

// SyncJob brings one job's schedule in step with its ConfigMap: scheduled, unscheduled when suspended,
// invalid or gone. A read error keeps the current schedule, as a transient apiserver error must not skip
// nightly backups, and syncs the job again after a growing delay: no informer event reports it again.
func (s *ScheduleService) SyncJob(ctx context.Context, namespace, name string) {
	s.syncJob(ctx, namespace, name, 0)
}

func (s *ScheduleService) syncJob(ctx context.Context, namespace, name string, attempt int) {
	we := wideevent.Begin(s.emitter, "schedule.sync").String("schedule.job", namespace+"/"+name)
	defer we.Emit()
	if attempt > 0 {
		we.Int("schedule.attempt", attempt+1)
	}
	key := namespace + "/" + name
	s.mutex.RLock()
	decided := s.decisions[key]
	s.mutex.RUnlock()

	job, err := s.backupJobs.Get(wideevent.NewContext(ctx, we), namespace, name)
	if err != nil && !errors.Is(err, model.ErrNotFound) {
		we.String("schedule.action", "kept").Duration("schedule.retry_in", s.retry(ctx, namespace, name, attempt+1)).Failure(err)
		return
	}

	// One lock across removing and adding: two syncs that both removed first and then both added left
	// two entries, and the job ran twice.
	s.mutex.Lock()
	defer s.mutex.Unlock()
	if attempt > 0 && s.decisions[key] != decided {
		// An informer event or the API decided the job while this retry read it: theirs is newer.
		we.String("schedule.action", "superseded").Success()
		return
	}
	s.decisions[key]++
	s.removeLocked(namespace, name)
	if err != nil {
		we.String("schedule.action", "removed").Success()
		return
	}
	if job.ConfigError != "" {
		we.String("schedule.action", "invalid").Failure(errors.New(job.ConfigError))
		return
	}
	if job.Suspend {
		we.String("schedule.action", "suspended").Success()
		return
	}
	if err := s.scheduleLocked(job); err != nil {
		we.String("schedule.action", "removed").Failure(err)
		return
	}
	we.String("schedule.action", "scheduled").String("schedule.cron", job.Schedule).Success()
}

// retry syncs the job again after a delay that doubles with every attempt up to reconcileInterval, and
// answers the delay. The retry outlives the caller, such as the API request that changed the job, and
// keeps its context's values (CON-003); Stop ends it.
func (s *ScheduleService) retry(ctx context.Context, namespace, name string, attempt int) time.Duration {
	detached := context.WithoutCancel(ctx)
	delay := backoff(s.retryDelay, reconcileInterval, attempt)
	s.mutex.Lock()
	defer s.mutex.Unlock()
	key := namespace + "/" + name
	if pending := s.retries[key]; pending != nil {
		pending.Stop()
	}
	s.retries[key] = afterFunc(delay, func() { s.syncJob(detached, namespace, name, attempt) }, func(err error) {
		wideevent.Begin(s.emitter, "schedule.sync").String("schedule.job", key).Failure(fmt.Errorf("sync %w", err)).Emit()
	})
	return delay
}

// RemoveJob unschedules a job whose ConfigMap is gone.
func (s *ScheduleService) RemoveJob(namespace, name string) {
	s.mutex.Lock()
	s.decisions[namespace+"/"+name]++
	s.removeLocked(namespace, name)
	s.mutex.Unlock()
	wideevent.Begin(s.emitter, "schedule.sync").
		String("schedule.job", namespace+"/"+name).
		String("schedule.action", "removed").
		Success().
		Emit()
}

// removeLocked drops the job's cron entry and its pending retry; the caller holds the lock.
func (s *ScheduleService) removeLocked(namespace, name string) {
	key := namespace + "/" + name
	if entry, ok := s.entries[key]; ok {
		s.cron.Remove(entry.id)
		delete(s.entries, key)
	}
	if pending := s.retries[key]; pending != nil {
		pending.Stop()
		delete(s.retries, key)
	}
}

// scheduleLocked adds the job's cron entry; every run executes the job as it was at this sync. The
// caller holds the lock.
func (s *ScheduleService) scheduleLocked(job *model.BackupJob) error {
	scheduled := *job
	entryID, err := s.cron.AddFunc(job.Schedule, func() {
		// Execute records and alerts its own outcome and recovers its panics.
		_, _ = s.runner.Execute(context.Background(), &scheduled, RunName(&scheduled, time.Now()))
	})
	if err != nil {
		return err
	}
	s.entries[job.Namespace+"/"+job.Name] = cronEntry{id: entryID, job: scheduled}
	return nil
}
