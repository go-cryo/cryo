package scheduler

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/go-cryo/cryo/internal/model"
	"github.com/go-cryo/cryo/internal/service"
	"github.com/robfig/cron/v3"
	"github.com/rs/zerolog/log"
)

// BackupJobReader reads the backup jobs to schedule.
type BackupJobReader interface {
	List(ctx context.Context) ([]*model.BackupJob, error)
	Get(ctx context.Context, namespace, name string) (*model.BackupJob, error)
}

type Executor interface {
	Execute(ctx context.Context, job *model.BackupJob, runName string) (*model.BackupRun, error)
}

type Scheduler struct {
	cron     *cron.Cron
	mu       sync.RWMutex
	entries  map[string]cron.EntryID
	provider BackupJobReader
	executor Executor
}

func NewScheduler(provider BackupJobReader, executor Executor) *Scheduler {
	return &Scheduler{
		cron:     cron.New(),
		entries:  make(map[string]cron.EntryID),
		provider: provider,
		executor: executor,
	}
}

func (s *Scheduler) SyncAll(ctx context.Context) error {
	jobs, err := s.provider.List(ctx)
	if err != nil {
		return err
	}

	s.mu.Lock()
	for key, entryID := range s.entries {
		s.cron.Remove(entryID)
		delete(s.entries, key)
	}
	s.mu.Unlock()

	for _, job := range jobs {
		if job.Suspend {
			log.Debug().Str("job", job.Namespace+"/"+job.Name).Msg("skipping suspended backup job")
			continue
		}
		s.scheduleJob(job)
	}

	return nil
}

func (s *Scheduler) SyncJob(ctx context.Context, namespace, name string) {
	key := namespace + "/" + name

	job, err := s.provider.Get(ctx, namespace, name)
	if errors.Is(err, model.ErrNotFound) {
		s.RemoveJob(namespace, name)
		return
	}
	if err != nil {
		// Transient apiserver errors must not unschedule a job: that silently
		// skipped nightly backups until the next informer re-list.
		log.Warn().Err(err).Str("job", key).Msg("failed to get backup job for sync, keeping current schedule")
		return
	}

	s.mu.Lock()
	if entryID, ok := s.entries[key]; ok {
		s.cron.Remove(entryID)
		delete(s.entries, key)
	}
	s.mu.Unlock()

	if !job.Suspend {
		s.scheduleJob(job)
	}
}

func (s *Scheduler) RemoveJob(namespace, name string) {
	key := namespace + "/" + name
	s.mu.Lock()
	defer s.mu.Unlock()
	if entryID, ok := s.entries[key]; ok {
		s.cron.Remove(entryID)
		delete(s.entries, key)
		log.Debug().Str("job", key).Msg("removed backup job from scheduler")
	}
}

func (s *Scheduler) TriggerNow(ctx context.Context, namespace, name string) error {
	job, err := s.provider.Get(ctx, namespace, name)
	if err != nil {
		return err
	}

	go func() {
		_, err := s.executor.Execute(context.Background(), job, service.RunName(job, time.Now()))
		if err != nil {
			log.Error().Err(err).Str("job", namespace+"/"+name).Msg("manual trigger execution failed")
		}
	}()

	return nil
}

func (s *Scheduler) Start() {
	s.cron.Start()
	log.Info().Msg("backup job scheduler started")
}

func (s *Scheduler) Stop() {
	s.cron.Stop()
	log.Info().Msg("backup job scheduler stopped")
}

func (s *Scheduler) NextRun(namespace, name string) *time.Time {
	key := namespace + "/" + name
	s.mu.RLock()
	defer s.mu.RUnlock()
	entryID, ok := s.entries[key]
	if !ok {
		return nil
	}
	entry := s.cron.Entry(entryID)
	if entry.ID == 0 {
		return nil
	}
	next := entry.Next
	if next.IsZero() {
		return nil
	}
	return &next
}

func (s *Scheduler) scheduleJob(job *model.BackupJob) {
	key := job.Namespace + "/" + job.Name
	jobCopy := *job

	entryID, err := s.cron.AddFunc(job.Schedule, func() {
		log.Info().Str("job", key).Msg("executing scheduled backup job")
		_, err := s.executor.Execute(context.Background(), &jobCopy, service.RunName(&jobCopy, time.Now()))
		if err != nil {
			log.Error().Err(err).Str("job", key).Msg("scheduled backup job execution failed")
		}
	})
	if err != nil {
		log.Error().Err(err).Str("job", key).Str("schedule", job.Schedule).Msg("failed to schedule backup job")
		return
	}

	s.mu.Lock()
	s.entries[key] = entryID
	s.mu.Unlock()

	log.Info().Str("job", key).Str("schedule", job.Schedule).Msg("scheduled backup job")
}
