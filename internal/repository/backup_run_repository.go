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

// BackupRunRepository reads backup runs from the worker Jobs their executions created, and keeps the
// run each backup job is executing right now in memory.
type BackupRunRepository struct {
	clientSet      kubernetes.Interface
	onActiveChange func(namespace, runName string)
	mutex          sync.RWMutex
	active         map[string]*model.BackupRun // namespace/job name -> the run in progress
}

// NewBackupRunRepository builds the repository from options.
func NewBackupRunRepository(options *BackupRunRepositoryOptions) (*BackupRunRepository, error) {
	if options == nil || options.ClientSet == nil {
		return nil, errors.New("backup run repository: ClientSet is required")
	}
	onActiveChange := options.OnActiveChange
	if onActiveChange == nil {
		onActiveChange = func(string, string) {}
	}
	return &BackupRunRepository{clientSet: options.ClientSet, onActiveChange: onActiveChange, active: make(map[string]*model.BackupRun)}, nil
}

// SetActive records run as the run its job is executing.
func (r *BackupRunRepository) SetActive(run *model.BackupRun) {
	r.mutex.Lock()
	r.active[run.Namespace+"/"+run.JobName] = run
	r.mutex.Unlock()
	r.onActiveChange(run.Namespace, run.Name)
}

// ClearActive forgets the run in progress of a job.
func (r *BackupRunRepository) ClearActive(namespace, jobName string) {
	r.mutex.Lock()
	run := r.active[namespace+"/"+jobName]
	delete(r.active, namespace+"/"+jobName)
	r.mutex.Unlock()
	if run != nil {
		r.onActiveChange(namespace, run.Name)
	}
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
	return r.toBackupRuns(jobs.Items), nil
}

// ListNamespace returns the runs of every backup job in namespace whose worker Jobs still exist, in one
// list call.
func (r *BackupRunRepository) ListNamespace(ctx context.Context, namespace string) ([]*model.BackupRun, error) {
	selector := fmt.Sprintf("%s,%s=%s", cryokubernetes.LabelBackupJob, cryokubernetes.LabelBackupJobNamespace, namespace)
	jobs, err := r.clientSet.BatchV1().Jobs(namespace).List(ctx, metav1.ListOptions{LabelSelector: selector})
	if err != nil {
		return nil, fmt.Errorf("listing the backup run jobs of namespace %s: %w", namespace, mapError(err))
	}
	return r.toBackupRuns(jobs.Items), nil
}

// toBackupRuns reads the runs of worker Jobs. A Job that failed while its run is still active is still
// running: the controller is collecting its error and writes it onto the Job before the run ends, so the
// run never shows the Job controller's generic reason first.
func (r *BackupRunRepository) toBackupRuns(jobs []batchv1.Job) []*model.BackupRun {
	r.mutex.RLock()
	defer r.mutex.RUnlock()
	runs := make([]*model.BackupRun, 0, len(jobs))
	for index := range jobs {
		run := toBackupRun(&jobs[index])
		active := r.active[run.Namespace+"/"+run.JobName]
		if run.Status == model.BackupRunStatusFailed && active != nil && active.Name == run.Name &&
			jobs[index].Annotations[cryokubernetes.AnnotationRunError] == "" {
			run.Status, run.EndTime, run.Message = model.BackupRunStatusRunning, nil, ""
		}
		runs = append(runs, run)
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
