package service

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/go-cryo/cryo/internal/client/workload"
	"github.com/go-cryo/cryo/internal/model"
	wideevent "github.com/govengers/wide-event-logger"
)

// The delays between the attempts of Recover to list the runs a controller left behind.
const (
	firstRecoverRetryDelay   = 5 * time.Second
	maximumRecoverRetryDelay = 5 * time.Minute
)

// Recover adopts the runs a controller left behind in namespace (empty is every namespace) when it
// stopped: a run whose worker Job still runs becomes its job's active run, so no second run starts beside
// it, and is seen through to its end; a run that ended while no controller watched gets what its
// controller would have done: its error on the Job and the failure mail, its staging PVC deleted, the
// snapshots of a pvc job pruned. Call it once after start; a failed list is retried with a growing delay
// until it succeeds or ctx ends.
func (s *BackupRunService) Recover(ctx context.Context, namespace string) {
	for delay := firstRecoverRetryDelay; ; delay = min(2*delay, maximumRecoverRetryDelay) {
		if s.recoverOnce(ctx, namespace) == nil {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
		}
	}
}

// recoverOnce is the unit of work backup.recover: it lists the left runs and adopts each but the ones
// this controller executes itself.
func (s *BackupRunService) recoverOnce(ctx context.Context, namespace string) error {
	event := wideevent.Begin(s.emitter, "backup.recover").String("backup.namespace", namespace)
	defer event.Emit()
	left, err := s.workloads.LeftRuns(wideevent.NewContext(ctx, event), namespace)
	if err != nil {
		event.Failure(err)
		return err
	}
	adopted := 0
	runContext := context.WithoutCancel(ctx) // like a triggered run, an adopted run outlives its caller
	for _, run := range left {
		if active := s.runs.GetActive(run.Namespace, run.BackupJobName); active != nil && active.Name == run.Name {
			continue // started by this controller since its start
		}
		adopted++
		go func() { _ = s.adopt(runContext, run) }()
	}
	event.Int("backup.left_runs", len(left)).Int("backup.adopted", adopted).Success()
	return nil
}

// adopt sees one left run through to its end as its own backup.run unit of work (LOG-001), with the
// metrics and the failure mail of any run. A panic becomes the run's error (CON-001).
func (s *BackupRunService) adopt(ctx context.Context, left workload.LeftRun) (err error) {
	event := s.beginRun(left.Namespace, left.BackupJobName, left.Name).Bool("backup.adopted", true)
	defer event.Emit()
	defer s.recoverRun(event, left.Namespace, left.BackupJobName, left.Name, &err)
	ctx = wideevent.NewContext(ctx, event)

	job := s.leftJob(ctx, left)
	event.String("backup.type", string(job.Type))
	// A trigger may have claimed the slot since the start; its run then finds this worker Job live and
	// skips, so this run goes on without the slot.
	active := &model.BackupRun{JobName: job.Name, Namespace: job.Namespace, Name: left.Name, Status: model.BackupRunStatusRunning, StartTime: &left.StartTime}
	s.runs.SetActive(active)
	err = s.awaitLeftRun(ctx, job, left)
	var credentials map[string]string
	if resticRepository, resolveError := s.resolveRepository(ctx, job); resolveError == nil {
		credentials = resticRepository.Credentials
	}
	_, err = s.finish(ctx, job, active, err, credentials)
	return err
}

// leftJob reads the backup job of a left run; one that is gone or unreadable is known by its name only.
func (s *BackupRunService) leftJob(ctx context.Context, left workload.LeftRun) *model.BackupJob {
	job, err := s.backupJobs.Get(ctx, left.Namespace, left.BackupJobName)
	if err != nil {
		if !errors.Is(err, model.ErrNotFound) {
			wideevent.FromContext(ctx).Err("backup.job_read_error", err)
		}
		return &model.BackupJob{Name: left.BackupJobName, Namespace: left.Namespace}
	}
	return job
}

// awaitLeftRun waits for the left run's worker Job, bounding one that has no deadline (from a version
// before 1.0) by the job's, then does what the run's controller would have done after it: it deletes
// the run's staging PVC (psql, s3) or temporary PVC (pvc) and prunes the snapshots of a pvc job.
func (s *BackupRunService) awaitLeftRun(ctx context.Context, job *model.BackupJob, left workload.LeftRun) error {
	if left.Running && !left.HasDeadline {
		deadline := workerDeadlineSeconds(job, s.currentSettings(ctx))
		wideevent.FromContext(ctx).Int64("backup.deadline_seconds", deadline)
		s.workloads.LimitWorkerJob(ctx, left.Namespace, left.Name, deadline)
	}
	sizeLimitedVolume := ""
	if (job.Postgres != nil && job.Postgres.StagingVolume == model.StagingVolumeEmptyDir) ||
		(job.S3 != nil && job.S3.StagingVolume == model.StagingVolumeEmptyDir) {
		sizeLimitedVolume = stagingVolumeName
	}
	err := s.workloads.AwaitWorkerJob(ctx, left.Namespace, left.Name, sizeLimitedVolume)
	s.workloads.DeleteClaim(ctx, left.Namespace, left.Name+"-staging")
	s.workloads.DeleteClaim(ctx, left.Namespace, left.Name+"-tmp")
	if err != nil {
		return fmt.Errorf("run started before a controller restart: %w", err)
	}
	if job.PVC != nil && job.PVC.SnapshotRetention > 0 {
		s.workloads.PruneVolumeSnapshots(ctx, job.Namespace, job.Name, job.PVC.SnapshotRetention)
	}
	return nil
}
