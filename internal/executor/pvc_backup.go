package executor

import (
	"cmp"
	"context"
	"errors"
	"fmt"

	"github.com/go-cryo/cryo/internal/client/workload"
	"github.com/go-cryo/cryo/internal/model"
	corev1 "k8s.io/api/core/v1"
)

func (e *Executor) executePVC(ctx context.Context, job *model.BackupJob, run *model.BackupRun) error {
	if job.PVC == nil {
		return errors.New("pvc config is required for pvc backup job")
	}
	run.Name = runName("pvc", job.Name)
	return e.backupClaim(ctx, job, run.Name)
}

// backupClaim snapshots the job's PVC, restores the snapshot into a temporary PVC, has the worker back
// it up read-only, drops the temporary PVC whatever the outcome and prunes old snapshots on success.
func (e *Executor) backupClaim(ctx context.Context, job *model.BackupJob, name string) error {
	resticRepository, err := e.resolveRepository(ctx, job)
	if err != nil {
		return err
	}
	claimName, err := e.restoreSnapshot(ctx, job, name)
	if err != nil {
		return err
	}

	env := repositoryEnv(resticRepository)
	env = append(env, retentionEnv(job.Retention)...)
	env = append(env, corev1.EnvVar{Name: "BACKUP_HOST", Value: job.PVC.ClaimName + "-backup"})
	err = e.workloads.RunWorkerJob(ctx, &workload.WorkerJob{
		Namespace:     job.Namespace,
		Name:          name,
		BackupJobName: job.Name,
		Image:         cmp.Or(job.Image, e.pvcBackupImage),
		TTLSeconds:    e.currentSettings(ctx).JobTTLSeconds,
		Env:           env,
		Volumes: []corev1.Volume{{
			Name: "data",
			VolumeSource: corev1.VolumeSource{
				PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: claimName, ReadOnly: true},
			},
		}},
		VolumeMounts: []corev1.VolumeMount{{Name: "data", MountPath: "/data", ReadOnly: true}},
	})
	e.workloads.DeleteClaim(ctx, job.Namespace, claimName)
	if err != nil {
		return err
	}
	if job.PVC.SnapshotRetention > 0 {
		e.workloads.PruneVolumeSnapshots(ctx, job.Namespace, job.Name, job.PVC.SnapshotRetention)
	}
	return nil
}

// restoreSnapshot creates a VolumeSnapshot of the job's PVC, waits until it is ready and creates the
// temporary PVC from it. It returns the temporary PVC's name.
func (e *Executor) restoreSnapshot(ctx context.Context, job *model.BackupJob, name string) (string, error) {
	config := job.PVC
	accessMode, err := stagingAccessMode(config)
	if err != nil {
		return "", err
	}
	snapshotName := name + "-snap"
	if err := e.workloads.CreateVolumeSnapshot(ctx, &workload.VolumeSnapshot{
		Namespace:     job.Namespace,
		Name:          snapshotName,
		ClaimName:     config.ClaimName,
		ClassName:     config.VolumeSnapshotClassName,
		BackupJobName: job.Name,
	}); err != nil {
		return "", err
	}
	if err := e.workloads.WaitForVolumeSnapshot(ctx, job.Namespace, snapshotName); err != nil {
		return "", fmt.Errorf("waiting for volume snapshot ready: %w", err)
	}
	source, err := e.workloads.GetClaim(ctx, job.Namespace, config.ClaimName)
	if err != nil {
		return "", fmt.Errorf("getting source PVC: %w", err)
	}

	// Default to the source PVC's storage class so the correct CSI driver
	// provisions the volume from the snapshot. stagingStorageClassName overrides
	// this: a source on a Retain-policy class would leak a Released PV (and its
	// full volume clone) on every run, so staging typically wants the Delete-policy
	// sibling class of the same driver.
	storageClassName := source.Spec.StorageClassName
	if config.StagingStorageClassName != "" {
		storageClassName = &config.StagingStorageClassName
	}
	claim := &workload.SnapshotClaim{
		Namespace:        job.Namespace,
		Name:             name + "-tmp",
		SnapshotName:     snapshotName,
		AccessMode:       accessMode,
		Size:             source.Spec.Resources.Requests[corev1.ResourceStorage],
		StorageClassName: storageClassName,
	}
	if err := e.workloads.CreateSnapshotClaim(ctx, claim); err != nil {
		return "", err
	}
	return claim.Name, nil
}

// stagingAccessMode returns the access mode for the staging PVC: ReadWriteOnce
// unless the config asks for another valid mode. ReadWriteOnce is the default
// because many provisioners do not support ReadOnlyMany; the pod mounts the
// volume read-only regardless.
func stagingAccessMode(config *model.PVCConfig) (corev1.PersistentVolumeAccessMode, error) {
	switch mode := corev1.PersistentVolumeAccessMode(config.StagingAccessMode); mode {
	case "":
		return corev1.ReadWriteOnce, nil
	case corev1.ReadWriteOnce, corev1.ReadOnlyMany, corev1.ReadWriteMany, corev1.ReadWriteOncePod:
		return mode, nil
	default:
		return "", fmt.Errorf("invalid pvc.stagingAccessMode %q", config.StagingAccessMode)
	}
}
