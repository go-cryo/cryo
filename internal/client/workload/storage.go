package workload

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	cryokubernetes "github.com/go-cryo/cryo/internal/kubernetes"
	wideevent "github.com/govengers/wide-event-logger"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// StagingClaim is an empty ReadWriteOnce PVC a worker writes its dump to before restic reads it.
type StagingClaim struct {
	Namespace        string
	Name             string
	Size             string // a Kubernetes quantity, such as 1Gi
	StorageClassName string // empty uses the cluster default
}

func (c *Client) CreateStagingClaim(ctx context.Context, claim *StagingClaim) error {
	quantity, err := resource.ParseQuantity(claim.Size)
	if err != nil {
		return fmt.Errorf("parsing staging size %q: %w", claim.Size, err)
	}
	persistentVolumeClaim := &corev1.PersistentVolumeClaim{
		ObjectMeta: metav1.ObjectMeta{
			Name:      claim.Name,
			Namespace: claim.Namespace,
			Labels:    map[string]string{cryokubernetes.LabelStaging: "true"},
		},
		Spec: corev1.PersistentVolumeClaimSpec{
			AccessModes: []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce},
			Resources: corev1.VolumeResourceRequirements{
				Requests: corev1.ResourceList{corev1.ResourceStorage: quantity},
			},
		},
	}
	if claim.StorageClassName != "" {
		persistentVolumeClaim.Spec.StorageClassName = &claim.StorageClassName
	}
	if _, err := c.clientSet.CoreV1().PersistentVolumeClaims(claim.Namespace).Create(ctx, persistentVolumeClaim, metav1.CreateOptions{}); err != nil {
		return fmt.Errorf("creating staging PVC %s/%s: %w", claim.Namespace, claim.Name, err)
	}
	return nil
}

// DeleteClaim removes a PVC the run created; one that is gone already is no failure. It is best effort:
// a failure is recorded on the wide event, the run's outcome does not depend on it.
func (c *Client) DeleteClaim(ctx context.Context, namespace, name string) {
	if err := c.clientSet.CoreV1().PersistentVolumeClaims(namespace).Delete(ctx, name, metav1.DeleteOptions{}); err != nil && !apierrors.IsNotFound(err) {
		wideevent.FromContext(ctx).Err("workload.claim_cleanup_error", err)
	}
}

// DeleteSnapshotClaim deletes the PVC namespace/name only when it was restored from the VolumeSnapshot
// snapshotName, the shape of a run's temporary PVC, and answers whether it deleted it. A PVC of that name
// restored from anything else is not cryo's and stays, recorded on the wide event; one that is gone
// already is no failure. The delete is bound to the PVC it checked, so a PVC created in between stays too.
func (c *Client) DeleteSnapshotClaim(ctx context.Context, namespace, name, snapshotName string) (bool, error) {
	claims := c.clientSet.CoreV1().PersistentVolumeClaims(namespace)
	claim, err := claims.Get(ctx, name, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("getting PVC %s/%s: %w", namespace, name, err)
	}
	if source := claim.Spec.DataSource; source == nil || source.Kind != "VolumeSnapshot" || source.Name != snapshotName {
		wideevent.FromContext(ctx).String("workload.claim_kept", namespace+"/"+name)
		return false, nil
	}
	err = claims.Delete(ctx, name, metav1.DeleteOptions{Preconditions: &metav1.Preconditions{UID: &claim.UID}})
	if apierrors.IsNotFound(err) || apierrors.IsConflict(err) {
		return false, nil // gone, or replaced by a PVC this check did not see
	}
	if err != nil {
		return false, fmt.Errorf("deleting PVC %s/%s: %w", namespace, name, err)
	}
	return true, nil
}

// GetClaim returns a PVC, such as the source of a snapshot.
func (c *Client) GetClaim(ctx context.Context, namespace, name string) (*corev1.PersistentVolumeClaim, error) {
	claim, err := c.clientSet.CoreV1().PersistentVolumeClaims(namespace).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return nil, fmt.Errorf("getting PVC %s/%s: %w", namespace, name, err)
	}
	return claim, nil
}

// SnapshotClaim is a PVC restored from a VolumeSnapshot for the worker to read.
type SnapshotClaim struct {
	Namespace        string
	Name             string
	BackupJobName    string // labels the PVC as the job's
	SnapshotName     string
	AccessMode       corev1.PersistentVolumeAccessMode
	Size             resource.Quantity
	StorageClassName *string // nil uses the cluster default
}

// CreateSnapshotClaim creates the PVC; it binds when the worker pod is scheduled.
func (c *Client) CreateSnapshotClaim(ctx context.Context, claim *SnapshotClaim) error {
	apiGroup := volumeSnapshotResource.Group
	persistentVolumeClaim := &corev1.PersistentVolumeClaim{
		ObjectMeta: metav1.ObjectMeta{
			Name:      claim.Name,
			Namespace: claim.Namespace,
			Labels:    map[string]string{cryokubernetes.LabelBackupJob: claim.BackupJobName, cryokubernetes.LabelBackupJobNamespace: claim.Namespace},
		},
		Spec: corev1.PersistentVolumeClaimSpec{
			AccessModes: []corev1.PersistentVolumeAccessMode{claim.AccessMode},
			Resources: corev1.VolumeResourceRequirements{
				Requests: corev1.ResourceList{corev1.ResourceStorage: claim.Size},
			},
			DataSource: &corev1.TypedLocalObjectReference{
				APIGroup: &apiGroup,
				Kind:     "VolumeSnapshot",
				Name:     claim.SnapshotName,
			},
			StorageClassName: claim.StorageClassName,
		},
	}
	if _, err := c.clientSet.CoreV1().PersistentVolumeClaims(claim.Namespace).Create(ctx, persistentVolumeClaim, metav1.CreateOptions{}); err != nil {
		return fmt.Errorf("creating temp PVC %s: %w", claim.Name, err)
	}
	return nil
}

// VolumeSnapshot is a CSI snapshot of a backup job's PVC.
type VolumeSnapshot struct {
	Namespace     string
	Name          string
	ClaimName     string // the PVC to snapshot
	ClassName     string // empty uses the default VolumeSnapshotClass
	BackupJobName string // labels the snapshot, so pruning finds the job's snapshots
}

func (c *Client) CreateVolumeSnapshot(ctx context.Context, snapshot *VolumeSnapshot) error {
	spec := map[string]any{
		"source": map[string]any{"persistentVolumeClaimName": snapshot.ClaimName},
	}
	if snapshot.ClassName != "" {
		spec["volumeSnapshotClassName"] = snapshot.ClassName
	}
	object := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": volumeSnapshotResource.Group + "/" + volumeSnapshotResource.Version,
		"kind":       "VolumeSnapshot",
		"metadata": map[string]any{
			"name":      snapshot.Name,
			"namespace": snapshot.Namespace,
			"labels": map[string]any{
				cryokubernetes.LabelBackupJob:          snapshot.BackupJobName,
				cryokubernetes.LabelBackupJobNamespace: snapshot.Namespace,
			},
		},
		"spec": spec,
	}}
	if _, err := c.dynamicClient.Resource(volumeSnapshotResource).Namespace(snapshot.Namespace).Create(ctx, object, metav1.CreateOptions{}); err != nil {
		return fmt.Errorf("creating volume snapshot %s: %w", snapshot.Name, err)
	}
	return nil
}

// ErrSnapshotTimeout is a VolumeSnapshot that did not become ready within the snapshot timeout.
var ErrSnapshotTimeout = errors.New("timeout")

// WaitForVolumeSnapshot polls until the snapshot is ready to use, up to the snapshot timeout. Read
// errors and a missing status are retried; how long the wait took, its result and the read errors go on
// the wide event.
func (c *Client) WaitForVolumeSnapshot(ctx context.Context, namespace, name string) (err error) {
	started := time.Now()
	pollErrors, firstPollError, statusError := 0, error(nil), error(nil)
	defer func() {
		we := wideevent.FromContext(ctx).
			String("workload.snapshot", namespace+"/"+name).
			Duration("workload.snapshot_wait_duration", time.Since(started)).
			String("workload.snapshot_result", resultOf(err))
		if pollErrors > 0 {
			we.Int("workload.snapshot_poll_errors", pollErrors).Err("workload.snapshot_poll_error", firstPollError)
		}
		if statusError != nil { // a driver that writes readyToUse other than as a bool reads as never ready
			we.Err("workload.snapshot_status_error", statusError)
		}
	}()
	timeout := time.After(c.snapshotTimeout)
	ticker := time.NewTicker(c.snapshotPollInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timeout:
			return fmt.Errorf("%w waiting for volume snapshot %s to be ready", ErrSnapshotTimeout, name)
		case <-ticker.C:
			snapshot, err := c.dynamicClient.Resource(volumeSnapshotResource).Namespace(namespace).Get(ctx, name, metav1.GetOptions{})
			if err != nil {
				pollErrors++
				firstPollError = cmp.Or(firstPollError, err)
				continue
			}
			ready, found, err := unstructured.NestedBool(snapshot.Object, "status", "readyToUse")
			if err != nil {
				statusError = err
				continue
			}
			if found && ready {
				return nil
			}
		}
	}
}

// PruneVolumeSnapshots keeps the newest keep snapshots of a backup job and deletes the rest. It is best
// effort: failures are counted on the wide event.
func (c *Client) PruneVolumeSnapshots(ctx context.Context, namespace, backupJobName string, keep int) {
	we := wideevent.FromContext(ctx)
	snapshots := c.dynamicClient.Resource(volumeSnapshotResource).Namespace(namespace)
	list, err := snapshots.List(ctx, metav1.ListOptions{LabelSelector: cryokubernetes.LabelBackupJob + "=" + backupJobName})
	if err != nil {
		we.Err("workload.snapshot_prune_error", err)
		return
	}
	if len(list.Items) <= keep {
		return
	}
	pruned, failed, firstError := 0, 0, error(nil)
	for _, name := range oldest(list.Items, keep) {
		if err := snapshots.Delete(ctx, name, metav1.DeleteOptions{}); err != nil {
			failed++
			firstError = cmp.Or(firstError, err)
			continue
		}
		pruned++
	}
	we.Int("workload.snapshots_pruned", pruned)
	if failed > 0 {
		we.Int("workload.snapshot_prune_failures", failed).Err("workload.snapshot_prune_error", firstError)
	}
}

// oldest names the objects beyond the newest keep, by creation time.
func oldest(objects []unstructured.Unstructured, keep int) []string {
	sorted := slices.Clone(objects)
	slices.SortFunc(sorted, func(first, second unstructured.Unstructured) int { // newest first
		return second.GetCreationTimestamp().Compare(first.GetCreationTimestamp().Time)
	})
	names := make([]string, 0, max(len(sorted)-keep, 0))
	for _, object := range sorted[min(keep, len(sorted)):] {
		names = append(names, object.GetName())
	}
	return names
}
