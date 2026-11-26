package service

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/robfig/cron/v3"

	"github.com/go-cryo/cryo/internal/model"
	wideevent "github.com/govengers/wide-event-logger"
)

// BackupJobServiceOptions configures a BackupJobService.
type BackupJobServiceOptions struct {
	BackupJobs backupJobStore   // required
	Runs       backupRunStore   // required
	Schedule   jobSchedule      // required
	Runner     backupRunner     // required, executes triggered runs
	Now        func() time.Time // the clock nextRun is computed from; default time.Now
}

// BackupJobService manages the backup jobs, keeps the schedule in step with their changes and triggers
// runs on request.
type BackupJobService struct {
	backupJobs backupJobStore
	runs       backupRunStore
	schedule   jobSchedule
	runner     backupRunner
	now        func() time.Time
}

// NewBackupJobService builds the service from options.
func NewBackupJobService(options *BackupJobServiceOptions) (*BackupJobService, error) {
	if options == nil || options.BackupJobs == nil || options.Runs == nil || options.Schedule == nil || options.Runner == nil {
		return nil, errors.New("backup job service: BackupJobs, Runs, Schedule and Runner are required")
	}
	now := options.Now
	if now == nil {
		now = time.Now
	}
	return &BackupJobService{backupJobs: options.BackupJobs, runs: options.Runs, schedule: options.Schedule, runner: options.Runner, now: now}, nil
}

// List returns every backup job with its last run, its next scheduled run and its warnings. The runs
// come from one list of the worker Jobs per namespace, not one per backup job.
func (s *BackupJobService) List(ctx context.Context) ([]*model.BackupJob, error) {
	jobs, err := s.backupJobs.List(ctx)
	if err != nil {
		return nil, err
	}
	attachSharedGroupWarnings(sharedSnapshotGroups(jobs), jobs)
	runs, unlisted := runsByJob(ctx, s.runs, jobs)
	if err := firstListError(unlisted); err != nil {
		return nil, err
	}
	for _, job := range jobs {
		s.withRuns(job, runs[job.Namespace+"/"+job.Name])
	}
	return jobs, nil
}

// runsByJob lists the runs of the jobs' namespaces, one list per namespace, by namespace/job name. A
// namespace whose list failed is in unlisted with its error; its jobs have no runs in byJob.
func runsByJob(ctx context.Context, runs namespaceRunLister, jobs []*model.BackupJob) (byJob map[string][]*model.BackupRun, unlisted map[string]error) {
	byJob, unlisted = map[string][]*model.BackupRun{}, map[string]error{}
	listed := map[string]bool{}
	for _, job := range jobs {
		if listed[job.Namespace] {
			continue
		}
		listed[job.Namespace] = true
		namespaceRuns, err := runs.ListNamespace(ctx, job.Namespace)
		if err != nil {
			unlisted[job.Namespace] = fmt.Errorf("list the runs in %s: %w", job.Namespace, err)
			continue
		}
		for _, run := range namespaceRuns {
			key := run.Namespace + "/" + run.JobName
			byJob[key] = append(byJob[key], run)
		}
	}
	return byJob, unlisted
}

// firstListError is the error of the first namespace in unlisted by name, nil when every list succeeded.
func firstListError(unlisted map[string]error) error {
	namespaces := slices.Sorted(maps.Keys(unlisted))
	if len(namespaces) == 0 {
		return nil
	}
	return unlisted[namespaces[0]]
}

// Get returns one backup job with its last run, its next scheduled run and its warnings.
func (s *BackupJobService) Get(ctx context.Context, namespace, name string) (*model.BackupJob, error) {
	job, err := s.backupJobs.Get(ctx, namespace, name)
	if err != nil {
		return nil, err
	}
	return s.withListedRuns(ctx, job)
}

// Create stores a new backup job and schedules it. An invalid schedule, deadline or staging settings are a
// *model.FieldError.
func (s *BackupJobService) Create(ctx context.Context, input *model.CreateBackupJobInput) (*model.BackupJob, error) {
	jobErrors := (&model.BackupJob{DeadlineSeconds: input.DeadlineSeconds, Postgres: input.Postgres, S3: input.S3}).Validate()
	if err := errors.Join(model.ValidateSchedule(input.Schedule), jobErrors); err != nil {
		return nil, err
	}
	job, err := s.backupJobs.Create(ctx, input)
	if err != nil {
		return nil, err
	}
	s.schedule.SyncJob(ctx, job.Namespace, job.Name)
	return s.withListedRuns(ctx, job)
}

// Update changes a backup job and reschedules it. A given schedule and deadline are validated; a given psql or s3 block
// replaces the stored one, so its staging settings are validated as given.
func (s *BackupJobService) Update(ctx context.Context, namespace, name string, input *model.UpdateBackupJobInput) (*model.BackupJob, error) {
	var invalidSchedule error
	if input.Schedule != "" { // empty keeps the stored schedule
		invalidSchedule = model.ValidateSchedule(input.Schedule)
	}
	jobErrors := (&model.BackupJob{DeadlineSeconds: input.DeadlineSeconds, Postgres: input.Postgres, S3: input.S3}).Validate()
	if err := errors.Join(invalidSchedule, jobErrors, input.ValidateClears()); err != nil {
		return nil, err
	}
	job, err := s.backupJobs.Update(ctx, namespace, name, input)
	if err != nil {
		return nil, err
	}
	s.schedule.SyncJob(ctx, job.Namespace, job.Name)
	return s.withListedRuns(ctx, job)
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
// Job will carry. The run goes on after the caller's request ends. While a run of the job is active it
// answers model.ErrInProgress, for a job with an invalid config model.ErrConflict.
func (s *BackupJobService) Trigger(ctx context.Context, namespace, name string) (*model.BackupRun, error) {
	job, err := s.backupJobs.Get(ctx, namespace, name)
	if err != nil {
		return nil, err
	}
	if job.ConfigError != "" {
		return nil, fmt.Errorf("backup job %s/%s has an invalid config: %s: %w", namespace, name, job.ConfigError, model.ErrConflict)
	}
	started := time.Now()
	run := &model.BackupRun{
		JobName:   job.Name,
		Namespace: job.Namespace,
		Name:      RunName(job, started),
		Status:    model.BackupRunStatusRunning,
		StartTime: &started,
	}
	// Claimed here, so a second trigger answers in progress instead of a run that never starts
	if !s.runs.Claim(run) {
		return nil, fmt.Errorf("backup job %s/%s has a run in progress: %w", namespace, name, model.ErrInProgress)
	}
	// The run outlives the request; Execute records and alerts its own outcome and recovers its panics.
	runContext := context.WithoutCancel(ctx)
	go func() { _, _ = s.runner.Execute(runContext, job, run.Name) }()
	return run, nil
}

// Runs returns the runs of a backup job whose worker Jobs still exist, and first the run this controller
// is executing while it has no worker Job yet (a pvc run during its snapshot, a staged run creating its
// staging volume).
func (s *BackupJobService) Runs(ctx context.Context, namespace, name string) ([]*model.BackupRun, error) {
	runs, err := s.runs.List(ctx, namespace, name)
	if err != nil {
		return nil, err
	}
	active := s.runs.GetActive(namespace, name)
	if active == nil || slices.ContainsFunc(runs, func(run *model.BackupRun) bool { return run.Name == active.Name }) {
		return runs, nil
	}
	return append([]*model.BackupRun{active}, runs...), nil
}

// nextRun is when the job runs next after now, from its own schedule: a pure function of the stored job,
// so every read of one job version answers the same, whether the scheduler registered the change yet or
// not. A suspended job, an invalid one or a schedule cron cannot parse has none.
func nextRun(job *model.BackupJob, now time.Time) *time.Time {
	if job.Suspend || job.ConfigError != "" {
		return nil
	}
	schedule, err := cron.ParseStandard(job.Schedule)
	if err != nil {
		return nil
	}
	return new(schedule.Next(now))
}

// withListedRuns fills the job's last run from its worker Jobs, its next scheduled run and its warnings.
func (s *BackupJobService) withListedRuns(ctx context.Context, job *model.BackupJob) (*model.BackupJob, error) {
	runs, err := s.runs.List(ctx, job.Namespace, job.Name)
	if err != nil {
		return nil, err
	}
	s.withWarnings(ctx, job)
	return s.withRuns(job, runs), nil
}

// withWarnings fills the job's warnings, which compare it with every other job. A failed list leaves
// them out, recorded on the wide event: the job itself was read.
func (s *BackupJobService) withWarnings(ctx context.Context, job *model.BackupJob) {
	jobs, err := s.backupJobs.List(ctx)
	if err != nil {
		wideevent.FromContext(ctx).Err("backup_job.warnings_error", err)
		return
	}
	jobs = slices.DeleteFunc(jobs, func(listed *model.BackupJob) bool {
		return listed.Namespace == job.Namespace && listed.Name == job.Name
	})
	attachSharedGroupWarnings(sharedSnapshotGroups(append(jobs, job)), []*model.BackupJob{job})
}

// withRuns fills the job's last run, from its runs, and its next scheduled run.
func (s *BackupJobService) withRuns(job *model.BackupJob, runs []*model.BackupRun) *model.BackupJob {
	job.NextRun = nextRun(job, s.now())
	job.LastRun = lastRun(s.runs.GetActive(job.Namespace, job.Name), runs)
	return job
}

// lastRun is the run in progress this controller executes, or else the newest of runs by start time (a
// run without one has just been created and counts as the newest); nil without any. The worker Jobs
// outlive a restart, so the last run does too, until the job TTL removes its Job.
func lastRun(active *model.BackupRun, runs []*model.BackupRun) *model.BackupRun {
	if active != nil {
		return active
	}
	var newest *model.BackupRun
	for _, run := range runs {
		if newest == nil || startedLater(run, newest) {
			newest = run
		}
	}
	return newest
}

func startedLater(run, other *model.BackupRun) bool {
	switch {
	case run.StartTime == nil:
		return other.StartTime != nil
	case other.StartTime == nil:
		return false
	default:
		return run.StartTime.After(*other.StartTime)
	}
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

// namespaceRunLister lists the runs of every backup job of a namespace.
type namespaceRunLister interface {
	ListNamespace(ctx context.Context, namespace string) ([]*model.BackupRun, error)
}

// backupRunStore reads the runs of the backup jobs.
type backupRunStore interface {
	backupRunLister
	namespaceRunLister
	GetActive(namespace, jobName string) *model.BackupRun
	Claim(run *model.BackupRun) bool
}

// jobSchedule is the cron schedule of the backup jobs.
type jobSchedule interface {
	SyncJob(ctx context.Context, namespace, name string)
	RemoveJob(namespace, name string)
}

// backupRunner executes one run of a backup job.
type backupRunner interface {
	Execute(ctx context.Context, job *model.BackupJob, runName string) (*model.BackupRun, error)
}
