package repository

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"sync"

	cryokubernetes "github.com/go-cryo/cryo/internal/kubernetes"
	"github.com/go-cryo/cryo/internal/model"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
)

// BackupRunRepositoryOptions configures a BackupRunRepository.
type BackupRunRepositoryOptions struct {
	ClientSet kubernetes.Interface // required
	// OnActiveChange is told of every run that became or stopped being active, by its namespace and
	// name: the active run is no Kubernetes object, so no informer reports it. Optional.
	OnActiveChange func(namespace, runName string)
}

// BackupRunRepository reads backup runs from the worker Jobs their executions created, and keeps in
// memory the run each backup job is executing right now and the failed runs no worker Job carries.
type BackupRunRepository struct {
	clientSet      kubernetes.Interface
	onActiveChange func(namespace, runName string)
	mutex          sync.RWMutex
	active         map[string]*model.BackupRun // namespace/job name -> the run in progress
	claimed        map[string]bool             // namespace/job name -> its active run is claimed, not started
	failed         map[string]*model.BackupRun // namespace/job name -> its newest failed run no Job carries
}

func NewBackupRunRepository(options *BackupRunRepositoryOptions) (*BackupRunRepository, error) {
	if options == nil || options.ClientSet == nil {
		return nil, errors.New("backup run repository: ClientSet is required")
	}
	onActiveChange := options.OnActiveChange
	if onActiveChange == nil {
		onActiveChange = func(string, string) {}
	}
	return &BackupRunRepository{clientSet: options.ClientSet, onActiveChange: onActiveChange, active: make(map[string]*model.BackupRun), claimed: make(map[string]bool), failed: make(map[string]*model.BackupRun)}, nil
}

// Claim records run as the run its job is about to execute and answers true, unless a run of the job is
// active: then it answers false and changes nothing. The run's execution then takes it over with
// SetActive; a trigger claims, so a second trigger is refused before its run would start.
func (r *BackupRunRepository) Claim(run *model.BackupRun) bool {
	key := run.Namespace + "/" + run.JobName
	r.mutex.Lock()
	if r.active[key] != nil {
		r.mutex.Unlock()
		return false
	}
	r.active[key], r.claimed[key] = run, true
	r.mutex.Unlock()
	r.onActiveChange(run.Namespace, run.Name)
	return true
}

// SetActive records run as the run its job is executing and answers true, unless another run of the job
// is active: then it answers false and changes nothing. A run its trigger claimed is taken over once, so
// two executions of one run name never both start.
func (r *BackupRunRepository) SetActive(run *model.BackupRun) bool {
	key := run.Namespace + "/" + run.JobName
	r.mutex.Lock()
	if active := r.active[key]; active != nil && (!r.claimed[key] || active.Name != run.Name) {
		r.mutex.Unlock()
		return false
	}
	r.active[key] = run
	delete(r.claimed, key)
	r.mutex.Unlock()
	r.onActiveChange(run.Namespace, run.Name)
	return true
}

// ClearActive forgets the run runName of a job when it is the job's active run; another run, such as the
// one a trigger claimed while a left-over run was adopted, stays active.
func (r *BackupRunRepository) ClearActive(namespace, jobName, runName string) {
	key := namespace + "/" + jobName
	r.mutex.Lock()
	run := r.active[key]
	if run == nil || run.Name != runName {
		r.mutex.Unlock()
		return
	}
	delete(r.active, key)
	delete(r.claimed, key)
	r.mutex.Unlock()
	r.onActiveChange(namespace, run.Name)
}

// KeepFailed records a failed run whose worker Job does not carry the outcome: the Job never existed (a
// pvc run that failed in its snapshot phase) or the controller could not write the error onto it. The run
// history shows it from memory; call it before ClearActive, so the run never leaves the history.
// shortcut: the newest such run per backup job, lost on a restart (its failure mail went out); give these
// runs an object of their own when operators need their full history.
func (r *BackupRunRepository) KeepFailed(run *model.BackupRun) {
	r.mutex.Lock()
	r.failed[run.Namespace+"/"+run.JobName] = run
	r.mutex.Unlock()
}

// GetActive returns the run in progress of a job, or nil.
func (r *BackupRunRepository) GetActive(namespace, jobName string) *model.BackupRun {
	r.mutex.RLock()
	defer r.mutex.RUnlock()
	return r.active[namespace+"/"+jobName]
}

// List returns the runs of a backup job whose worker Jobs still exist (the job TTL bounds the history).
func (r *BackupRunRepository) List(ctx context.Context, namespace, jobName string) ([]*model.BackupRun, error) {
	selector := fmt.Sprintf("%s=%s,%s=%s", cryokubernetes.LabelBackupJob, jobName, cryokubernetes.LabelBackupJobNamespace, namespace)
	jobs, err := r.clientSet.BatchV1().Jobs(namespace).List(ctx, metav1.ListOptions{LabelSelector: selector})
	if err != nil {
		return nil, fmt.Errorf("listing jobs for backup job %s/%s: %w", namespace, jobName, mapError(err))
	}
	return r.toBackupRuns(jobs.Items, func(run *model.BackupRun) bool {
		return run.Namespace == namespace && run.JobName == jobName
	}), nil
}

// ListNamespace returns the runs of every backup job in namespace whose worker Jobs still exist, in one
// list call.
func (r *BackupRunRepository) ListNamespace(ctx context.Context, namespace string) ([]*model.BackupRun, error) {
	selector := fmt.Sprintf("%s,%s=%s", cryokubernetes.LabelBackupJob, cryokubernetes.LabelBackupJobNamespace, namespace)
	jobs, err := r.clientSet.BatchV1().Jobs(namespace).List(ctx, metav1.ListOptions{LabelSelector: selector})
	if err != nil {
		return nil, fmt.Errorf("listing the backup run jobs of namespace %s: %w", namespace, mapError(err))
	}
	return r.toBackupRuns(jobs.Items, func(run *model.BackupRun) bool { return run.Namespace == namespace }), nil
}

// toBackupRuns reads the runs of worker Jobs, plus the kept failed runs that listed selects. A Job that
// failed while its run is still active is still running: the controller is collecting its error and
// writes it onto the Job before the run ends, so the run never shows the Job controller's generic reason
// first. A kept failed run replaces its Job's view.
func (r *BackupRunRepository) toBackupRuns(jobs []batchv1.Job, listed func(run *model.BackupRun) bool) []*model.BackupRun {
	r.mutex.RLock()
	defer r.mutex.RUnlock()
	runs := make([]*model.BackupRun, 0, len(jobs))
	seen := make(map[string]bool, len(jobs))
	for index := range jobs {
		run := toBackupRun(&jobs[index])
		key := run.Namespace + "/" + run.JobName
		seen[run.Namespace+"/"+run.Name] = true
		active := r.active[key]
		if kept := r.failed[key]; kept != nil && kept.Name == run.Name {
			run = new(*kept)
		} else if failedBeforeItsError(run, &jobs[index], active) {
			run.Status, run.EndTime, run.Message = model.BackupRunStatusRunning, nil, ""
		}
		runs = append(runs, run)
	}
	for _, kept := range r.failed {
		if listed(kept) && !seen[kept.Namespace+"/"+kept.Name] {
			runs = append(runs, new(*kept))
		}
	}
	return runs
}

// toBackupRun reads the run's state from the Job's conditions; a Job without a final condition is
// running.
func toBackupRun(job *batchv1.Job) *model.BackupRun {
	run := &model.BackupRun{
		JobName:   job.Labels[cryokubernetes.LabelBackupJob],
		Namespace: job.Namespace,
		Name:      job.Name,
		Status:    model.BackupRunStatusRunning,
	}
	if job.Status.StartTime != nil {
		startTime := job.Status.StartTime.Time
		run.StartTime = &startTime
	}
	for _, condition := range job.Status.Conditions {
		if condition.Status != corev1.ConditionTrue {
			continue
		}
		switch condition.Type {
		case batchv1.JobComplete:
			run.Status = model.BackupRunStatusSucceeded
		case batchv1.JobFailed:
			run.Status = model.BackupRunStatusFailed
			// The controller's error, log tail included, says more than the Job controller's reason.
			run.Message = cmp.Or(job.Annotations[cryokubernetes.AnnotationRunError], condition.Message)
		default:
			continue
		}
		endTime := condition.LastTransitionTime.Time
		run.EndTime = &endTime
		return run
	}
	return run
}

// failedBeforeItsError reports a failed worker Job of the active run that does not carry the run's error
// yet: the run is still finishing, so the history shows it running instead of the Job controller's
// generic reason.
func failedBeforeItsError(run *model.BackupRun, job *batchv1.Job, active *model.BackupRun) bool {
	return run.Status == model.BackupRunStatusFailed && active != nil && active.Name == run.Name &&
		job.Annotations[cryokubernetes.AnnotationRunError] == ""
}
