package service

import (
	"cmp"
	"context"
	"errors"
	"fmt"

	"github.com/go-cryo/cryo/internal/client/workload"
	"github.com/go-cryo/cryo/internal/model"
	wideevent "github.com/govengers/wide-event-logger"
	corev1 "k8s.io/api/core/v1"
)

// backupClaim snapshots the job's PVC, restores the snapshot into a temporary PVC, has the worker back
// it up read-only, drops the temporary PVC whatever the outcome and prunes old snapshots on success.
func (s *BackupRunService) backupClaim(ctx context.Context, job *model.BackupJob, runName string, resticRepository *model.ResticRepository) error {
	if job.PVC == nil {
		return errors.New("pvc config is required for pvc backup job")
	}
	claimName, err := s.restoreSnapshot(ctx, job, runName)
	if err != nil {
		return err
	}
	err = s.workloads.RunWorkerJob(ctx, s.pvcWorkerJob(job, runName, resticRepository, claimName, s.currentSettings(ctx)))
	s.workloads.DeleteClaim(ctx, job.Namespace, claimName)
	if err != nil {
		return err
	}
	if job.PVC.SnapshotRetention > 0 {
		s.workloads.PruneVolumeSnapshots(ctx, job.Namespace, job.Name, job.PVC.SnapshotRetention)
	}
	return nil
}

// restoreSnapshot creates a VolumeSnapshot of the job's PVC, waits until it is ready and creates the
// temporary PVC from it. It returns the temporary PVC's name.
func (s *BackupRunService) restoreSnapshot(ctx context.Context, job *model.BackupJob, runName string) (string, error) {
	config := job.PVC
	accessMode, err := stagingAccessMode(config)
	if err != nil {
		return "", err
	}
	snapshot := &workload.VolumeSnapshot{
		Namespace:     job.Namespace,
		Name:          runName + "-snap",
		ClaimName:     config.ClaimName,
		ClassName:     config.VolumeSnapshotClassName,
		BackupJobName: job.Name,
	}
	wideevent.FromContext(ctx).String("backup.snapshot", snapshot.Name)
	if err := s.workloads.CreateVolumeSnapshot(ctx, snapshot); err != nil {
		return "", fmt.Errorf("snapshot phase: %w", err)
	}
	if err := s.workloads.WaitForVolumeSnapshot(ctx, job.Namespace, snapshot.Name); err != nil {
		return "", fmt.Errorf("waiting for volume snapshot ready: %w", err)
	}
	source, err := s.workloads.GetClaim(ctx, job.Namespace, config.ClaimName)
	if err != nil {
		return "", fmt.Errorf("getting source PVC: %w", err)
	}
	claim := snapshotClaim(job, runName, snapshot.Name, source, accessMode)
	if err := s.workloads.CreateSnapshotClaim(ctx, claim); err != nil {
		return "", fmt.Errorf("restoring the snapshot: %w", err)
	}
	return claim.Name, nil
}

// snapshotClaim is the temporary PVC restored from the run's snapshot, as large as the source.
//
// It defaults to the source PVC's storage class so the correct CSI driver provisions the volume from
// the snapshot. stagingStorageClassName overrides this: a source on a Retain-policy class would leak a
// Released PV (and its full volume clone) on every run, so staging typically wants the Delete-policy
// sibling class of the same driver.
func snapshotClaim(job *model.BackupJob, runName, snapshotName string, source *corev1.PersistentVolumeClaim, accessMode corev1.PersistentVolumeAccessMode) *workload.SnapshotClaim {
	storageClassName := source.Spec.StorageClassName
	if job.PVC.StagingStorageClassName != "" {
		storageClassName = &job.PVC.StagingStorageClassName
	}
	return &workload.SnapshotClaim{
		Namespace:        job.Namespace,
		Name:             runName + "-tmp",
		BackupJobName:    job.Name,
		SnapshotName:     snapshotName,
		AccessMode:       accessMode,
		Size:             source.Spec.Resources.Requests[corev1.ResourceStorage],
		StorageClassName: storageClassName,
	}
}

// pvcWorkerJob is the worker Job of a pvc run with the restored PVC mounted read-only at /data.
func (s *BackupRunService) pvcWorkerJob(job *model.BackupJob, runName string, resticRepository *model.ResticRepository, claimName string, settings *model.Settings) *workload.WorkerJob {
	environment := repositoryEnvironment(resticRepository)
	environment = append(environment, retentionEnvironment(job.Retention)...)
	environment = append(environment, corev1.EnvVar{Name: "BACKUP_HOST", Value: job.PVC.ClaimName + "-backup"})
	return &workload.WorkerJob{
		Namespace:       job.Namespace,
		Name:            runName,
		BackupJobName:   job.Name,
		Image:           cmp.Or(job.Image, s.pvcBackupImage),
		TTLSeconds:      settings.JobTTLSeconds,
		DeadlineSeconds: workerDeadlineSeconds(job, settings),
		Env:             environment,
		Volumes: []corev1.Volume{{
			Name: "data",
			VolumeSource: corev1.VolumeSource{
				PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: claimName, ReadOnly: true},
			},
		}},
		VolumeMounts:  []corev1.VolumeMount{{Name: "data", MountPath: "/data", ReadOnly: true}},
		ReadsAnyOwner: true, // the PVC holds files of the application's users, any mode
	}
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
