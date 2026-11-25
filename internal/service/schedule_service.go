package service

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"runtime/debug"
	"sync"
	"time"

	"github.com/go-cryo/cryo/internal/model"
	wideevent "github.com/govengers/wide-event-logger"
	"github.com/robfig/cron/v3"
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
	cron       *cron.Cron
	mutex      sync.RWMutex
	entries    map[string]cron.EntryID // namespace/name -> the job's cron entry
	backupJobs backupJobReader
	runner     backupRunner
	emitter    wideevent.Emitter
}

// NewScheduleService builds the service from options; Start starts the schedule.
func NewScheduleService(options *ScheduleServiceOptions) (*ScheduleService, error) {
	if options == nil || options.BackupJobs == nil || options.Runner == nil || options.Emitter == nil {
		return nil, errors.New("schedule service: BackupJobs, Runner and Emitter are required")
	}
	schedule := &ScheduleService{
		entries:    make(map[string]cron.EntryID),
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

// Stop ends the schedule. Runs that already started keep going: their Kubernetes Jobs do not depend on
// the controller.
func (s *ScheduleService) Stop() {
	s.cron.Stop()
}

// SyncAll replaces the whole schedule with the backup jobs as they are now.
func (s *ScheduleService) SyncAll(ctx context.Context) error {
	event := wideevent.Begin(s.emitter, "schedule.sync").String("schedule.scope", "all")
	defer event.Emit()
	jobs, err := s.backupJobs.List(wideevent.NewContext(ctx, event))
	if err != nil {
		event.Failure(err)
		return err
	}

	// One lock across removing and adding, so no concurrent sync adds a second entry in between.
	s.mutex.Lock()
	defer s.mutex.Unlock()
	for key, entryID := range s.entries {
		s.cron.Remove(entryID)
		delete(s.entries, key)
	}

	scheduled, suspended, failed, firstError := 0, 0, 0, error(nil)
	for _, job := range jobs {
		if job.ConfigError != "" {
			failed++
			firstError = cmp.Or(firstError, errors.New(job.ConfigError))
			continue
		}
		if job.Suspend {
			suspended++
			continue
		}
		if err := s.scheduleLocked(job); err != nil {
			failed++
			if firstError == nil {
				firstError = err
			}
			continue
		}
		scheduled++
	}
	event.Int("schedule.scheduled", scheduled).Int("schedule.suspended", suspended).Int("schedule.failed", failed)
	if firstError != nil {
		event.Failure(firstError)
		return nil
	}
	event.Success()
	return nil
}

// SyncJob brings one job's schedule in step with its ConfigMap: scheduled, unscheduled when suspended,
// invalid or gone. A read error keeps the current schedule: a transient apiserver error must not silently skip
// nightly backups until the next informer event.
func (s *ScheduleService) SyncJob(ctx context.Context, namespace, name string) {
	event := wideevent.Begin(s.emitter, "schedule.sync").String("schedule.job", namespace+"/"+name)
	defer event.Emit()

	job, err := s.backupJobs.Get(wideevent.NewContext(ctx, event), namespace, name)
	if errors.Is(err, model.ErrNotFound) {
		s.remove(namespace, name)
		event.String("schedule.action", "removed").Success()
		return
	}
	if err != nil {
		event.String("schedule.action", "kept").Failure(err)
		return
	}

	// One lock across removing and adding: two syncs that both removed first and then both added left
	// two entries, and the job ran twice.
	s.mutex.Lock()
	defer s.mutex.Unlock()
	s.removeLocked(namespace, name)
	if job.ConfigError != "" {
		event.String("schedule.action", "invalid").Failure(errors.New(job.ConfigError))
		return
	}
	if job.Suspend {
		event.String("schedule.action", "suspended").Success()
		return
	}
	if err := s.scheduleLocked(job); err != nil {
		event.String("schedule.action", "removed").Failure(err)
		return
	}
	event.String("schedule.action", "scheduled").String("schedule.cron", job.Schedule).Success()
}

// RemoveJob unschedules a job whose ConfigMap is gone.
func (s *ScheduleService) RemoveJob(namespace, name string) {
	s.remove(namespace, name)
	wideevent.Begin(s.emitter, "schedule.sync").
		String("schedule.job", namespace+"/"+name).
		String("schedule.action", "removed").
		Success().
		Emit()
}

// NextRun returns when the job runs next, or nil when it is not scheduled.
func (s *ScheduleService) NextRun(namespace, name string) *time.Time {
	s.mutex.RLock()
	defer s.mutex.RUnlock()
	entryID, ok := s.entries[namespace+"/"+name]
	if !ok {
		return nil
	}
	next := s.cron.Entry(entryID).Next
	if next.IsZero() {
		return nil
	}
	return &next
}

func (s *ScheduleService) remove(namespace, name string) {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	s.removeLocked(namespace, name)
}

// removeLocked drops the job's cron entry; the caller holds the lock.
func (s *ScheduleService) removeLocked(namespace, name string) {
	key := namespace + "/" + name
	if entryID, ok := s.entries[key]; ok {
		s.cron.Remove(entryID)
		delete(s.entries, key)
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
	s.entries[job.Namespace+"/"+job.Name] = entryID
	return nil
}
