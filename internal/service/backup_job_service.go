package service

import (
	"context"
	"errors"
	"time"

	"github.com/go-cryo/cryo/internal/model"
)

// BackupJobServiceOptions configures a BackupJobService.
type BackupJobServiceOptions struct {
	BackupJobs backupJobStore // required
	Runs       backupRunStore // required
	Schedule   jobSchedule    // required
	Runner     backupRunner   // required, executes triggered runs
}

// BackupJobService manages the backup jobs, keeps the schedule in step with their changes and triggers
// runs on request.
type BackupJobService struct {
	backupJobs backupJobStore
	runs       backupRunStore
	schedule   jobSchedule
	runner     backupRunner
}

// NewBackupJobService builds the service from options.
func NewBackupJobService(options *BackupJobServiceOptions) (*BackupJobService, error) {
	if options == nil || options.BackupJobs == nil || options.Runs == nil || options.Schedule == nil || options.Runner == nil {
		return nil, errors.New("backup job service: BackupJobs, Runs, Schedule and Runner are required")
	}
	return &BackupJobService{backupJobs: options.BackupJobs, runs: options.Runs, schedule: options.Schedule, runner: options.Runner}, nil
}

// List returns every backup job with its run in progress and its next scheduled run.
func (s *BackupJobService) List(ctx context.Context) ([]*model.BackupJob, error) {
	jobs, err := s.backupJobs.List(ctx)
	if err != nil {
		return nil, err
	}
	for _, job := range jobs {
		s.withRuns(job)
	}
	return jobs, nil
}

// Get returns one backup job with its run in progress and its next scheduled run.
func (s *BackupJobService) Get(ctx context.Context, namespace, name string) (*model.BackupJob, error) {
	job, err := s.backupJobs.Get(ctx, namespace, name)
	if err != nil {
		return nil, err
	}
	return s.withRuns(job), nil
}

// Create stores a new backup job and schedules it. An invalid deadline or staging settings are a
// *model.FieldError.
func (s *BackupJobService) Create(ctx context.Context, input *model.CreateBackupJobInput) (*model.BackupJob, error) {
	if err := (&model.BackupJob{DeadlineSeconds: input.DeadlineSeconds, Postgres: input.Postgres, S3: input.S3}).Validate(); err != nil {
		return nil, err
	}
	job, err := s.backupJobs.Create(ctx, input)
	if err != nil {
		return nil, err
	}
	s.schedule.SyncJob(ctx, job.Namespace, job.Name)
	return s.withRuns(job), nil
}

// Update changes a backup job and reschedules it. A given deadline is validated; a given psql or s3 block
// replaces the stored one, so its staging settings are validated as given.
func (s *BackupJobService) Update(ctx context.Context, namespace, name string, input *model.UpdateBackupJobInput) (*model.BackupJob, error) {
	if err := (&model.BackupJob{DeadlineSeconds: input.DeadlineSeconds, Postgres: input.Postgres, S3: input.S3}).Validate(); err != nil {
		return nil, err
	}
	job, err := s.backupJobs.Update(ctx, namespace, name, input)
	if err != nil {
		return nil, err
	}
	s.schedule.SyncJob(ctx, job.Namespace, job.Name)
	return s.withRuns(job), nil
}

// Delete removes a backup job and its schedule. Its finished runs stay until their TTL.
func (s *BackupJobService) Delete(ctx context.Context, namespace, name string) error {
	if err := s.backupJobs.Delete(ctx, namespace, name); err != nil {
		return err
	}
	s.schedule.RemoveJob(namespace, name)
	return nil
}

// Trigger starts a run of the job now and returns it as it starts: running, under the name its worker
// Job will carry. The run goes on after the caller's request ends.
func (s *BackupJobService) Trigger(ctx context.Context, namespace, name string) (*model.BackupRun, error) {
	job, err := s.backupJobs.Get(ctx, namespace, name)
	if err != nil {
		return nil, err
	}
	started := time.Now()
	run := &model.BackupRun{
		JobName:   job.Name,
		Namespace: job.Namespace,
		Name:      RunName(job, started),
		Status:    model.BackupRunStatusRunning,
		StartTime: &started,
	}
	// The run outlives the request; Execute records and alerts its own outcome and recovers its panics.
	runContext := context.WithoutCancel(ctx)
	go func() { _, _ = s.runner.Execute(runContext, job, run.Name) }()
	return run, nil
}

// Runs returns the runs of a backup job whose worker Jobs still exist.
func (s *BackupJobService) Runs(ctx context.Context, namespace, name string) ([]*model.BackupRun, error) {
	return s.runs.List(ctx, namespace, name)
}

// withRuns fills the job's run in progress and next scheduled run.
func (s *BackupJobService) withRuns(job *model.BackupJob) *model.BackupJob {
	job.NextRun = s.schedule.NextRun(job.Namespace, job.Name)
	job.LastRun = s.runs.GetActive(job.Namespace, job.Name)
	return job
}

// backupJobReader reads the backup jobs.
type backupJobReader interface {
	backupJobLister
	Get(ctx context.Context, namespace, name string) (*model.BackupJob, error)
}

// backupJobStore keeps the backup jobs.
type backupJobStore interface {
	backupJobReader
	Create(ctx context.Context, input *model.CreateBackupJobInput) (*model.BackupJob, error)
	Update(ctx context.Context, namespace, name string, input *model.UpdateBackupJobInput) (*model.BackupJob, error)
	Delete(ctx context.Context, namespace, name string) error
}

// backupRunLister lists the runs of a backup job.
type backupRunLister interface {
	List(ctx context.Context, namespace, jobName string) ([]*model.BackupRun, error)
}

// backupRunStore reads the runs of the backup jobs.
type backupRunStore interface {
	backupRunLister
	GetActive(namespace, jobName string) *model.BackupRun
}

// jobSchedule is the cron schedule of the backup jobs.
type jobSchedule interface {
	SyncJob(ctx context.Context, namespace, name string)
	RemoveJob(namespace, name string)
	NextRun(namespace, name string) *time.Time
}

// backupRunner executes one run of a backup job.
type backupRunner interface {
	Execute(ctx context.Context, job *model.BackupJob, runName string) (*model.BackupRun, error)
}
