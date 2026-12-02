package service

import (
	"cmp"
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

const (
	// cleanupInterval is how often Run looks for the temporary PVCs of abandoned pvc runs.
	cleanupInterval = 5 * time.Minute
	// abandonedAfter is the age of a run's VolumeSnapshot past which a run without a worker Job is
	// abandoned: a live run waits at most the snapshot timeout (10 min) before it creates its Job.
	abandonedAfter = time.Hour
)

// Run adopts the runs a controller left behind (Recover), then deletes the temporary PVCs of abandoned
// pvc runs now and every cleanupInterval until ctx ends.
func (s *BackupRunService) Run(ctx context.Context, namespace string) {
	s.Recover(ctx, namespace)
	ticker := time.NewTicker(cleanupInterval)
	defer ticker.Stop()
	state := &cleanupState{cleaned: map[string]bool{}}
	for {
		s.cleanAbandonedClaims(ctx, namespace, state, time.Now())
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// cleanupSkip is why a cleanup pass skips its work, recorded on its backup.cleanup event.
type cleanupSkip string

const (
	cleanupSkipNone cleanupSkip = ""
	// cleanupSkipNoSnapshotAPI: the cluster serves no VolumeSnapshots, so no pvc run left a temporary PVC.
	cleanupSkipNoSnapshotAPI cleanupSkip = "snapshot_api_not_served"
	// cleanupSkipSnapshotListForbidden: the cluster serves VolumeSnapshots, the role does not allow listing them.
	cleanupSkipSnapshotListForbidden cleanupSkip = "snapshot_list_forbidden"
)

// snapshotListHint is the backup.hint of a pass whose VolumeSnapshot list the role forbids.
const snapshotListHint = "grant list on volumesnapshots (snapshot.storage.k8s.io) for the pvc cleanup"

// cleanupState is what the cleanup passes of one process keep between them.
type cleanupState struct {
	cleaned map[string]bool // namespace/run whose temporary PVC was deleted by this process
	// snapshotAPIServed is set once discovery found the VolumeSnapshot API; until then each pass asks
	// again (one discovery request), so installing the snapshot CRDs needs no restart.
	snapshotAPIServed bool
	skipped           cleanupSkip // why the previous pass skipped, so each skip is recorded once
}

// cleanAbandonedClaims is the unit of work backup.cleanup: it deletes the temporary PVC of every pvc run
// that took its VolumeSnapshot before now minus abandonedAfter but has no worker Job and is not this
// controller's active run, the PVC a run lost by a restart in its snapshot phase leaves behind; only a PVC
// restored from that run's snapshot counts as one. Each run is cleaned once per process (state.cleaned);
// a failed delete is tried again on the next pass. Its snapshot stays: it is one of the job's kept
// snapshots, which the next successful run prunes. A pass on a cluster without the VolumeSnapshot API,
// or whose role may not list VolumeSnapshots, skips; the first pass of such a skip records it (not as
// a failure), the passes after it emit no event until the skip ends or changes.
func (s *BackupRunService) cleanAbandonedClaims(ctx context.Context, namespace string, state *cleanupState, now time.Time) {
	we := wideevent.Begin(s.emitter, "backup.cleanup").String("backup.namespace", namespace)
	ctx = wideevent.NewContext(ctx, we)
	abandoned, skip, err := s.abandonedSnapshotRuns(ctx, namespace, state, now)
	if err == nil && skip != cleanupSkipNone && skip == state.skipped {
		return // recorded by an earlier pass; the event is dropped
	}
	defer we.Emit()
	if err != nil {
		we.Failure(err)
		return
	}
	state.skipped = skip
	if skip != cleanupSkipNone {
		we.String("backup.cleanup_skipped", string(skip))
		if skip == cleanupSkipSnapshotListForbidden {
			we.String("backup.hint", snapshotListHint)
		}
		we.Success()
		return
	}
	deleted, failed, firstError := 0, 0, error(nil)
	for _, run := range abandoned {
		key := run.Namespace + "/" + run.Name
		if active := s.runs.GetActive(run.Namespace, run.BackupJobName); state.cleaned[key] || (active != nil && active.Name == run.Name) {
			continue
		}
		claimDeleted, err := s.workloads.DeleteSnapshotClaim(ctx, run.Namespace, run.Name+"-tmp", run.Name+"-snap")
		if err != nil {
			failed++
			firstError = cmp.Or(firstError, err)
			continue
		}
		state.cleaned[key] = true
		if claimDeleted {
			deleted++
		}
	}
	we.Int("backup.abandoned_claims", deleted)
	if failed > 0 {
		we.Int("backup.abandoned_claim_failures", failed).Failure(firstError)
		return
	}
	we.Success()
}

// abandonedSnapshotRuns lists the pvc runs whose temporary PVC the pass deletes (AbandonedSnapshotRuns),
// or answers why the pass skips: the cluster does not serve the VolumeSnapshot API, or the role does not
// allow listing VolumeSnapshots.
func (s *BackupRunService) abandonedSnapshotRuns(ctx context.Context, namespace string, state *cleanupState, now time.Time) ([]workload.SnapshotRun, cleanupSkip, error) {
	if !state.snapshotAPIServed {
		served, err := s.workloads.SnapshotAPIServed()
		if err != nil {
			return nil, cleanupSkipNone, err
		}
		if !served {
			return nil, cleanupSkipNoSnapshotAPI, nil
		}
		state.snapshotAPIServed = true
	}
	abandoned, err := s.workloads.AbandonedSnapshotRuns(ctx, namespace, now.Add(-abandonedAfter))
	if errors.Is(err, workload.ErrSnapshotListForbidden) {
		return nil, cleanupSkipSnapshotListForbidden, nil
	}
	return abandoned, cleanupSkipNone, err
}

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
	we := wideevent.Begin(s.emitter, "backup.recover").String("backup.namespace", namespace)
	defer we.Emit()
	left, err := s.workloads.LeftRuns(wideevent.NewContext(ctx, we), namespace)
	if err != nil {
		we.Failure(err)
		return err
	}
	adopted := 0
	runContext := context.WithoutCancel(ctx) // like a triggered run, an adopted run outlives its caller
	for _, run := range left {
		if active := s.runs.GetActive(run.Namespace, run.BackupJobName); active != nil && active.Name == run.Name {
			continue // started by this controller since its start
		}
		// A running one takes the slot before Recover returns, so a trigger right after the start answers in
		// progress. A trigger may have claimed it since the start; its run then finds this worker Job live and
		// skips, and this run goes on without the slot. A finished one only needs its bookkeeping: holding
		// the slot, it would free it beside a newer live run of the job.
		active := &model.BackupRun{
			JobName: run.BackupJobName, Namespace: run.Namespace, Name: run.Name, Status: model.BackupRunStatusRunning, StartTime: &run.StartTime,
		}
		if run.Running {
			s.runs.SetActive(active)
		}
		adopted++
		go func() { _ = s.adopt(runContext, run, active) }() // adopt records and alerts its own outcome (its backup.run event)
	}
	we.Int("backup.left_runs", len(left)).Int("backup.adopted", adopted).Success()
	return nil
}

// adopt sees one left run through to its end as its own backup.run unit of work (LOG-001), with the
// metrics and the failure mail of any run. A panic becomes the run's error (CON-001).
func (s *BackupRunService) adopt(ctx context.Context, left workload.LeftRun, active *model.BackupRun) (err error) {
	we := s.beginRun(left.Namespace, left.BackupJobName, left.Name).Bool("backup.adopted", true)
	defer we.Emit()
	defer s.recoverRun(we, left.Namespace, left.BackupJobName, left.Name, &err)
	ctx = wideevent.NewContext(ctx, we)

	job := s.leftJob(ctx, left)
	we.String("backup.type", string(job.Type))
	err = s.awaitLeftRun(ctx, job, left)
	if left.Recorded {
		// Seen through and mailed before; only a failed pod cleanup brought it back, so no second mail.
		we.Bool("backup.cleanup_only", true).Success()
		return nil
	}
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
