package workload

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	cryokubernetes "github.com/go-cryo/cryo/internal/kubernetes"
	batchv1 "k8s.io/api/batch/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// LeftRun is the worker Job of a run no controller saw through to its end: it is still running, or it
// finished while the controller was down.
type LeftRun struct {
	Namespace     string
	Name          string // the run name
	BackupJobName string
	StartTime     time.Time
	Running       bool // the Job has no final condition yet
	// HasDeadline is false for the Jobs of versions before 1.0: Kubernetes never stops them.
	HasDeadline bool
	// Recorded is a failed Job that carries its run error already: its failure was mailed, only its pods
	// are left to clean up.
	Recorded bool
}

// LeftRuns lists the worker Jobs of namespace (empty is every namespace) whose run no controller saw
// through: the ones without a final condition, and the finished ones whose pods still exist (seeing a
// run through deletes them) or that failed under a deadline without the run error on them.
//
// shortcut: a Job the controller could not annotate (RBAC without patch) reads as left on every
// start and alerts again; the run error annotation is required anyway.
func (c *Client) LeftRuns(ctx context.Context, namespace string) ([]LeftRun, error) {
	jobs, err := c.clientSet.BatchV1().Jobs(namespace).List(ctx, metav1.ListOptions{LabelSelector: cryokubernetes.LabelBackupJob})
	if err != nil {
		return nil, fmt.Errorf("listing the worker jobs: %w", err)
	}
	withPods, err := c.jobsWithPods(ctx, jobs.Items)
	if err != nil {
		return nil, err
	}
	var left []LeftRun
	for index := range jobs.Items {
		job := &jobs.Items[index]
		finished, failure := jobFinished(job)
		hasDeadline := job.Spec.ActiveDeadlineSeconds != nil
		recorded := failure != nil && job.Annotations[cryokubernetes.AnnotationRunError] != ""
		unrecorded := failure != nil && hasDeadline && !recorded
		if finished && !withPods[job.Namespace+"/"+job.Name] && !unrecorded {
			continue
		}
		started := job.CreationTimestamp.Time
		if job.Status.StartTime != nil {
			started = job.Status.StartTime.Time
		}
		left = append(left, LeftRun{
			Namespace:     job.Namespace,
			Name:          job.Name,
			BackupJobName: job.Labels[cryokubernetes.LabelBackupJob],
			StartTime:     started,
			Running:       !finished,
			HasDeadline:   hasDeadline,
			Recorded:      recorded,
		})
	}
	return left, nil
}

// jobsWithPods answers which of jobs still have pods, by namespace/name, with one pod list per namespace.
func (c *Client) jobsWithPods(ctx context.Context, jobs []batchv1.Job) (map[string]bool, error) {
	withPods := map[string]bool{}
	listed := map[string]bool{}
	for index := range jobs {
		namespace := jobs[index].Namespace
		if listed[namespace] {
			continue
		}
		listed[namespace] = true
		pods, err := c.clientSet.CoreV1().Pods(namespace).List(ctx, metav1.ListOptions{LabelSelector: jobNameLabel})
		if err != nil {
			return nil, fmt.Errorf("listing the job pods of namespace %s: %w", namespace, err)
		}
		for _, pod := range pods.Items {
			withPods[namespace+"/"+pod.Labels[jobNameLabel]] = true
		}
	}
	return withPods, nil
}

// SnapshotRun is a pvc run known by its VolumeSnapshot.
type SnapshotRun struct {
	Namespace     string
	Name          string // the run name
	BackupJobName string
}

// ErrSnapshotListForbidden is the error of a VolumeSnapshot list the controller's role does not allow.
var ErrSnapshotListForbidden = errors.New("the controller's role lacks list on volumesnapshots")

// SnapshotAPIServed reports whether the cluster serves snapshot.storage.k8s.io/v1 volumesnapshots, by
// discovery, which every authenticated client may read. A list cannot tell: authorization comes first, so
// without a volumesnapshots rule in the role a cluster without the API answers it 403, not 404.
func (c *Client) SnapshotAPIServed() (bool, error) {
	resources, err := c.clientSet.Discovery().ServerResourcesForGroupVersion(volumeSnapshotResource.GroupVersion().String())
	if apierrors.IsNotFound(err) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("discovering the volume snapshot API: %w", err)
	}
	return slices.ContainsFunc(resources.APIResources, func(resource metav1.APIResource) bool {
		return resource.Name == volumeSnapshotResource.Resource
	}), nil
}

// AbandonedSnapshotRuns lists the pvc runs of namespace (empty is every namespace) whose VolumeSnapshot
// was taken before cutoff and that have no worker Job: a controller stopped while the run restored its
// snapshot, before the worker Job existed, so nothing deletes the run's temporary PVC. The snapshots of
// runs whose Job the TTL removed are listed too; their temporary PVCs are gone already. A cluster
// without the VolumeSnapshot API has none; a list the role forbids is ErrSnapshotListForbidden.
func (c *Client) AbandonedSnapshotRuns(ctx context.Context, namespace string, cutoff time.Time) ([]SnapshotRun, error) {
	snapshots, err := c.dynamicClient.Resource(volumeSnapshotResource).Namespace(namespace).List(ctx, metav1.ListOptions{LabelSelector: cryokubernetes.LabelBackupJob})
	if apierrors.IsNotFound(err) {
		return nil, nil
	}
	if apierrors.IsForbidden(err) {
		return nil, fmt.Errorf("listing the volume snapshots: %w: %w", ErrSnapshotListForbidden, err)
	}
	if err != nil {
		return nil, fmt.Errorf("listing the volume snapshots: %w", err)
	}
	jobs, err := c.clientSet.BatchV1().Jobs(namespace).List(ctx, metav1.ListOptions{LabelSelector: cryokubernetes.LabelBackupJob})
	if err != nil {
		return nil, fmt.Errorf("listing the worker jobs: %w", err)
	}
	withJob := make(map[string]bool, len(jobs.Items))
	for index := range jobs.Items {
		withJob[jobs.Items[index].Namespace+"/"+jobs.Items[index].Name] = true
	}
	var abandoned []SnapshotRun
	for _, snapshot := range snapshots.Items {
		backupJobName := snapshot.GetLabels()[cryokubernetes.LabelBackupJob]
		runName, isRunSnapshot := strings.CutSuffix(snapshot.GetName(), "-snap")
		// The label alone is no proof: GitOps or a hand-made snapshot may copy it onto a name of its own.
		isRunSnapshot = isRunSnapshot && isPVCRunName(runName, backupJobName)
		if !isRunSnapshot || !snapshot.GetCreationTimestamp().Time.Before(cutoff) || withJob[snapshot.GetNamespace()+"/"+runName] {
			continue
		}
		abandoned = append(abandoned, SnapshotRun{Namespace: snapshot.GetNamespace(), Name: runName, BackupJobName: backupJobName})
	}
	return abandoned, nil
}

// runTimeLayout is the start time at the end of a run name, cryo-<type>-<job>-<time> (service.RunName).
const runTimeLayout = "20060102-150405"

// isPVCRunName reports whether name is a name cryo gives the runs of the pvc job backupJobName.
func isPVCRunName(name, backupJobName string) bool {
	started, found := strings.CutPrefix(name, "cryo-pvc-"+backupJobName+"-")
	if !found {
		return false
	}
	_, err := time.Parse(runTimeLayout, started)
	return err == nil
}
