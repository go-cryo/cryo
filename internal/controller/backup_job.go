package controller

import (
	"context"
	"net/http"
	"time"

	"github.com/govengers/auth/authorization"
	"github.com/govengers/livewire"

	"github.com/go-cryo/cryo/internal/model"
)

// BackupJobService is what the backup job declarations call.
type BackupJobService interface {
	List(ctx context.Context) ([]*model.BackupJob, error)
	Get(ctx context.Context, namespace, name string) (*model.BackupJob, error)
	Create(ctx context.Context, input *model.CreateBackupJobInput) (*model.BackupJob, error)
	Update(ctx context.Context, namespace, name string, input *model.UpdateBackupJobInput) (*model.BackupJob, error)
	Delete(ctx context.Context, namespace, name string) error
	Trigger(ctx context.Context, namespace, name string) (*model.BackupRun, error)
	Runs(ctx context.Context, namespace, name string) ([]*model.BackupRun, error)
}

// BackupJobItem is a backup job as the API answers it, with its last run (the one in progress, else the
// newest whose worker Job still exists) and its next scheduled run; the config block matches Type.
// Passwords and keys never leave the server.
type BackupJobItem struct {
	ID            string              `json:"id"` // namespace/name
	Name          string              `json:"name"`
	Namespace     string              `json:"namespace"`
	Type          model.BackupJobType `json:"type"`
	Schedule      string              `json:"schedule"`
	Suspend       bool                `json:"suspend"`
	RepositoryRef string              `json:"repositoryRef"`
	Image         string              `json:"image,omitempty"`
	Retention     *Retention          `json:"retention,omitempty"`
	// EffectiveRetention is the policy the worker forgets with: retention's intervals above zero, every
	// other one at its default. Read only; an interval absent from retention is a default.
	EffectiveRetention Retention `json:"effectiveRetention"`
	// DeadlineSeconds overrides the settings' jobDeadlineSeconds for this job's worker; absent uses it.
	DeadlineSeconds *int64              `json:"deadlineSeconds,omitempty"`
	Postgres        *PostgresConfigItem `json:"psql,omitempty"`
	S3              *S3ConfigItem       `json:"s3,omitempty"`
	PVC             *PVCConfig          `json:"pvc,omitempty"`
	CreatedAt       time.Time           `json:"createdAt"`
	LastRun         *BackupRunItem      `json:"lastRun,omitempty"`
	NextRun         *time.Time          `json:"nextRun,omitempty"`
	// ConfigError says why the job's stored config is invalid (a GitOps ConfigMap that breaks a rule); the
	// other fields hold what of it parsed. Such a job is not scheduled, cannot be triggered and is alerted
	// until its config is fixed. Absent on a valid job.
	ConfigError string `json:"configError,omitempty"`
	// ConfigErrorCode classifies configError: unparsable YAML is fixed only by editing the ConfigMap (an
	// update answers 409), an invalid config also by an update. Absent on a valid job.
	ConfigErrorCode model.ConfigErrorCode `json:"configErrorCode,omitempty"`
	// Warnings are problems of a job that still runs, such as a snapshot group it shares with other jobs.
	Warnings []BackupJobWarning `json:"warnings,omitempty"`
}

// BackupJobWarning is one problem of a backup job that does not stop it from running. Code
// shared_snapshot_group: the job writes into the same restic snapshot group (the database, bucket or
// claim name) of the same repository as the jobs named, so each run's retention prunes their snapshots
// too.
type BackupJobWarning struct {
	Code    string   `json:"code"`
	Message string   `json:"message"`
	Jobs    []string `json:"jobs,omitempty"` // the other backup jobs involved, namespace/name
}

// Retention is restic's forget policy as a job stores it; an absent or zero interval takes the default
// (keep last 1, daily 7, weekly 4, monthly 12), so no retention at all means exactly those defaults.
type Retention struct {
	KeepLast    int `json:"keepLast,omitempty" check:"gte=0"`
	KeepDaily   int `json:"keepDaily,omitempty" check:"gte=0"`
	KeepWeekly  int `json:"keepWeekly,omitempty" check:"gte=0"`
	KeepMonthly int `json:"keepMonthly,omitempty" check:"gte=0"`
}

// PostgresConfigItem is the database a psql job dumps.
type PostgresConfigItem struct {
	Hostname                string              `json:"hostname"`
	Port                    int                 `json:"port,omitempty"`
	Username                string              `json:"username"`
	Database                string              `json:"database"`
	CredentialSecretRef     string              `json:"credentialSecretRef,omitempty"`
	StagingVolume           model.StagingVolume `json:"stagingVolume,omitempty"`
	StagingSize             string              `json:"stagingSize,omitempty"`
	StagingStorageClassName string              `json:"stagingStorageClassName,omitempty"`
}

// PostgresConfigPayload is the psql block of a create or update. Password goes into the job's
// credential Secret; stagingVolume pvc (default) or emptyDir, stagingSize the PVC size or the emptyDir
// sizeLimit (default 1Gi), stagingStorageClassName only with pvc.
type PostgresConfigPayload struct {
	Hostname                string              `json:"hostname,omitempty"`
	Port                    int                 `json:"port,omitempty" check:"gte=0,lte=65535"`
	Username                string              `json:"username,omitempty"`
	Database                string              `json:"database,omitempty"`
	Password                string              `json:"password,omitempty"`
	CredentialSecretRef     string              `json:"credentialSecretRef,omitempty"`
	StagingVolume           model.StagingVolume `json:"stagingVolume,omitempty" check:"omitempty,oneof=pvc emptyDir"`
	StagingSize             string              `json:"stagingSize,omitempty"`
	StagingStorageClassName string              `json:"stagingStorageClassName,omitempty"`
}

// S3ConfigItem is the bucket an s3 job copies.
type S3ConfigItem struct {
	Endpoint                string                  `json:"endpoint"`
	Bucket                  string                  `json:"bucket"`
	CredentialsSecretRef    *S3CredentialsSecretRef `json:"credentialsSecretRef,omitempty"`
	StagingVolume           model.StagingVolume     `json:"stagingVolume,omitempty"`
	StagingSize             string                  `json:"stagingSize,omitempty"`
	StagingStorageClassName string                  `json:"stagingStorageClassName,omitempty"`
}

// S3ConfigPayload is the s3 block of a create or update: the bucket credentials as accessKey and
// secretKey (written into the job's credential Secret) or a reference to an existing Secret; the
// staging fields as in PostgresConfigPayload.
type S3ConfigPayload struct {
	Endpoint                string                  `json:"endpoint,omitempty"`
	Bucket                  string                  `json:"bucket,omitempty"`
	CredentialsSecretRef    *S3CredentialsSecretRef `json:"credentialsSecretRef,omitempty"`
	AccessKey               string                  `json:"accessKey,omitempty"`
	SecretKey               string                  `json:"secretKey,omitempty"`
	StagingVolume           model.StagingVolume     `json:"stagingVolume,omitempty" check:"omitempty,oneof=pvc emptyDir"`
	StagingSize             string                  `json:"stagingSize,omitempty"`
	StagingStorageClassName string                  `json:"stagingStorageClassName,omitempty"`
}

// S3CredentialsSecretRef names the Secret and its keys that hold the bucket credentials.
type S3CredentialsSecretRef struct {
	Name         string `json:"name" check:"required"`
	AccessKeyKey string `json:"accessKeyKey" check:"required"`
	SecretKeyKey string `json:"secretKeyKey" check:"required"`
}

// PVCConfig is the claim a pvc job snapshots and backs up, in reads and writes alike.
// StagingAccessMode is the access mode of the claim restored from the snapshot (default
// ReadWriteOnce); ReadOnlyMany lets a CSI driver that supports it mount the snapshot without a clone.
type PVCConfig struct {
	ClaimName               string `json:"claimName"`
	VolumeSnapshotClassName string `json:"volumeSnapshotClassName,omitempty"`
	SnapshotRetention       int    `json:"snapshotRetention,omitempty" check:"gte=0"`
	StagingStorageClassName string `json:"stagingStorageClassName,omitempty"`
	StagingAccessMode       string `json:"stagingAccessMode,omitempty"`
}

// CreateBackupJobPayload creates a backup job; the config block matches type. Without a namespace it
// goes into the controller's namespace.
type CreateBackupJobPayload struct {
	Name            string                 `json:"name" check:"required"`
	Namespace       string                 `json:"namespace,omitempty"`
	Type            model.BackupJobType    `json:"type" check:"required,oneof=psql s3 pvc"`
	Schedule        string                 `json:"schedule" check:"required"`
	Suspend         bool                   `json:"suspend,omitempty"`
	RepositoryRef   string                 `json:"repositoryRef" check:"required"`
	Image           string                 `json:"image,omitempty"`
	Retention       *Retention             `json:"retention,omitempty"`
	DeadlineSeconds *int64                 `json:"deadlineSeconds,omitempty"`
	Postgres        *PostgresConfigPayload `json:"psql,omitempty"`
	S3              *S3ConfigPayload       `json:"s3,omitempty"`
	PVC             *PVCConfig             `json:"pvc,omitempty"`
}

// UpdateBackupJobPayload changes a backup job; an absent or empty value keeps the current one, a given
// config block replaces the stored one. clearImage, clearRetention and clearDeadlineSeconds remove the
// job's override, so the controller's default image, the default retention (keep last 1, daily 7,
// weekly 4, monthly 12; the settings' defaultRetention only prefills new jobs) or the settings'
// jobDeadlineSeconds apply again; a clear flag and a value for the same field are refused.
type UpdateBackupJobPayload struct {
	// Type repairs a job whose stored config misses its type or names an unknown one; the type of a valid
	// job cannot be changed.
	Type                 model.BackupJobType    `json:"type,omitempty" check:"omitempty,oneof=psql s3 pvc"`
	Schedule             string                 `json:"schedule,omitempty"`
	Suspend              *bool                  `json:"suspend,omitempty"`
	RepositoryRef        string                 `json:"repositoryRef,omitempty"`
	Image                string                 `json:"image,omitempty"`
	Retention            *Retention             `json:"retention,omitempty"`
	DeadlineSeconds      *int64                 `json:"deadlineSeconds,omitempty"`
	Postgres             *PostgresConfigPayload `json:"psql,omitempty"`
	S3                   *S3ConfigPayload       `json:"s3,omitempty"`
	PVC                  *PVCConfig             `json:"pvc,omitempty"`
	ClearImage           bool                   `json:"clearImage,omitempty"`
	ClearRetention       bool                   `json:"clearRetention,omitempty"`
	ClearDeadlineSeconds bool                   `json:"clearDeadlineSeconds,omitempty"`
}

// BackupRunItem is one run of a backup job, backed by its worker Job; Name is the worker Job's name
// and Message the error of a failed run.
type BackupRunItem struct {
	ID        string                `json:"id"` // namespace/name of the worker Job
	JobName   string                `json:"jobName"`
	Namespace string                `json:"namespace"`
	Name      string                `json:"name"`
	Status    model.BackupRunStatus `json:"status"`
	StartTime *time.Time            `json:"startTime,omitempty"`
	EndTime   *time.Time            `json:"endTime,omitempty"`
	Message   string                `json:"message,omitempty"`
}

// backupJobController translates the backup job declarations into BackupJobService calls.
type backupJobController struct {
	backupJobs BackupJobService
}

func (c *backupJobController) declarations() []livewire.Declaration {
	// A job item carries its last run, so a worker Job's change re-runs the job reads.
	tables := []string{tableBackupJobs, tableBackupRuns}
	return []livewire.Declaration{
		livewire.NewList("backupJobs", "/backupjobs", &livewire.ListOptions[BackupJobItem, livewire.NoParameters]{
			Description: "The backup jobs with their last run (in progress, else the newest) and next scheduled run.",
			Tables:      tables, Read: authorization.IsUser(), Load: c.list,
		}),
		livewire.NewObject("backupJob", "/backupjobs/{namespace}/{name}", &livewire.ObjectOptions[BackupJobItem, ObjectParameters]{
			Description: "One backup job with its last run (in progress, else the newest) and next scheduled run.",
			Tables:      tables, Read: authorization.IsUser(), Load: c.get,
		}),
		livewire.NewList("backupRuns", "/backupjobs/{namespace}/{name}/runs", &livewire.ListOptions[BackupRunItem, ObjectParameters]{
			Description: "The runs of a backup job whose worker Jobs still exist, first the run in progress before its worker Job exists.",
			Tables:      []string{tableBackupRuns}, Read: authorization.IsUser(), Load: c.runs,
		}),
		livewire.NewMutation("createBackupJob", http.MethodPost, "/backupjobs", &livewire.MutationOptions[livewire.NoParameters, CreateBackupJobPayload, BackupJobItem]{
			Description: "Creates a backup job and schedules it.",
			Check:       authorization.IsUser(), Status: http.StatusCreated, Effect: livewire.Upserts("backupJobs"),
			Handle: validated(c.create),
		}),
		livewire.NewMutation("updateBackupJob", http.MethodPut, "/backupjobs/{namespace}/{name}", &livewire.MutationOptions[ObjectParameters, UpdateBackupJobPayload, BackupJobItem]{
			Description: "Changes the values of a backup job that the body carries and reschedules it; an absent or empty value keeps the current one, clearImage, clearRetention and clearDeadlineSeconds remove that override, so the default image, the default retention (keep last 1, daily 7, weekly 4, monthly 12) or the settings' jobDeadlineSeconds apply.",
			Check:       authorization.IsUser(), Effect: livewire.Upserts("backupJobs"),
			Handle: validated(c.update),
		}),
		livewire.NewMutation("deleteBackupJob", http.MethodDelete, "/backupjobs/{namespace}/{name}", &livewire.MutationOptions[ObjectParameters, livewire.NoBody, livewire.NoContent]{
			Description: "Deletes a backup job and its schedule; its finished runs stay until their TTL.",
			Check:       authorization.IsUser(),
			Handle:      c.delete,
		}),
		livewire.NewMutation("triggerBackupJob", http.MethodPost, "/backupjobs/{namespace}/{name}/trigger", &livewire.MutationOptions[ObjectParameters, livewire.NoBody, BackupRunItem]{
			Description: "Starts a run of the backup job now and answers it as it starts, under the name its worker Job carries; in_progress while a run of the job goes on.",
			Check:       authorization.IsUser(), Status: http.StatusAccepted,
			Handle: c.trigger,
		}),
	}
}

func (c *backupJobController) list(ctx context.Context, _ *livewire.NoParameters) ([]BackupJobItem, error) {
	jobs, err := c.backupJobs.List(ctx)
	if err != nil {
		return nil, responseError(err)
	}
	return mapItems(jobs, toBackupJobItem), nil
}

func (c *backupJobController) get(ctx context.Context, parameters *ObjectParameters) (*BackupJobItem, error) {
	job, err := c.backupJobs.Get(ctx, parameters.Namespace, parameters.Name)
	if err != nil {
		return nil, responseError(err)
	}
	return new(toBackupJobItem(job)), nil
}

func (c *backupJobController) runs(ctx context.Context, parameters *ObjectParameters) ([]BackupRunItem, error) {
	runs, err := c.backupJobs.Runs(ctx, parameters.Namespace, parameters.Name)
	if err != nil {
		return nil, responseError(err)
	}
	return mapItems(runs, toBackupRunItem), nil
}

func (c *backupJobController) create(ctx context.Context, _ *livewire.NoParameters, body *CreateBackupJobPayload) (*BackupJobItem, error) {
	job, err := c.backupJobs.Create(ctx, &model.CreateBackupJobInput{
		Name:            body.Name,
		Namespace:       body.Namespace,
		Type:            body.Type,
		Schedule:        body.Schedule,
		Suspend:         body.Suspend,
		RepositoryRef:   body.RepositoryRef,
		Image:           body.Image,
		Retention:       toRetentionPolicy(body.Retention),
		DeadlineSeconds: body.DeadlineSeconds,
		Postgres:        toPostgresConfig(body.Postgres),
		S3:              toS3Config(body.S3),
		PVC:             toPVCConfig(body.PVC),
	})
	if err != nil {
		return nil, responseError(err)
	}
	return new(toBackupJobItem(job)), nil
}

func (c *backupJobController) update(ctx context.Context, parameters *ObjectParameters, body *UpdateBackupJobPayload) (*BackupJobItem, error) {
	job, err := c.backupJobs.Update(ctx, parameters.Namespace, parameters.Name, &model.UpdateBackupJobInput{
		Type:                 body.Type,
		Schedule:             body.Schedule,
		Suspend:              body.Suspend,
		RepositoryRef:        body.RepositoryRef,
		Image:                body.Image,
		Retention:            toRetentionPolicy(body.Retention),
		DeadlineSeconds:      body.DeadlineSeconds,
		Postgres:             toPostgresConfig(body.Postgres),
		S3:                   toS3Config(body.S3),
		PVC:                  toPVCConfig(body.PVC),
		ClearImage:           body.ClearImage,
		ClearRetention:       body.ClearRetention,
		ClearDeadlineSeconds: body.ClearDeadlineSeconds,
	})
	if err != nil {
		return nil, responseError(err)
	}
	return new(toBackupJobItem(job)), nil
}

func (c *backupJobController) delete(ctx context.Context, parameters *ObjectParameters, _ *livewire.NoBody) (*livewire.NoContent, error) {
	if err := c.backupJobs.Delete(ctx, parameters.Namespace, parameters.Name); err != nil {
		return nil, responseError(err)
	}
	return &livewire.NoContent{}, nil
}

func (c *backupJobController) trigger(ctx context.Context, parameters *ObjectParameters, _ *livewire.NoBody) (*BackupRunItem, error) {
	run, err := c.backupJobs.Trigger(ctx, parameters.Namespace, parameters.Name)
	if err != nil {
		return nil, responseError(err)
	}
	return new(toBackupRunItem(run)), nil
}

func toBackupJobItem(job *model.BackupJob) BackupJobItem {
	item := BackupJobItem{
		ID:              objectID(job.Namespace, job.Name),
		Name:            job.Name,
		Namespace:       job.Namespace,
		Type:            job.Type,
		Schedule:        job.Schedule,
		Suspend:         job.Suspend,
		RepositoryRef:   job.RepositoryRef,
		Image:           job.Image,
		Retention:       toRetention(job.Retention),
		DeadlineSeconds: job.DeadlineSeconds,
		CreatedAt:       job.CreatedAt,
		NextRun:         job.NextRun,
		ConfigError:     job.ConfigError,
		ConfigErrorCode: job.ConfigErrorCode,
	}
	for _, warning := range job.Warnings {
		item.Warnings = append(item.Warnings, BackupJobWarning{Code: warning.Code, Message: warning.Message, Jobs: warning.Jobs})
	}
	effective := job.Retention.Effective()
	item.EffectiveRetention = *toRetention(&effective)
	if job.Postgres != nil {
		item.Postgres = &PostgresConfigItem{
			Hostname:                job.Postgres.Hostname,
			Port:                    job.Postgres.Port,
			Username:                job.Postgres.Username,
			Database:                job.Postgres.Database,
			CredentialSecretRef:     job.Postgres.CredentialSecretRef,
			StagingVolume:           job.Postgres.StagingVolume,
			StagingSize:             job.Postgres.StagingSize,
			StagingStorageClassName: job.Postgres.StagingStorageClassName,
		}
	}
	if job.S3 != nil {
		item.S3 = &S3ConfigItem{
			Endpoint:                job.S3.Endpoint,
			Bucket:                  job.S3.Bucket,
			CredentialsSecretRef:    toS3CredentialsSecretRef(job.S3.CredentialsSecretRef),
			StagingVolume:           job.S3.StagingVolume,
			StagingSize:             job.S3.StagingSize,
			StagingStorageClassName: job.S3.StagingStorageClassName,
		}
	}
	if job.PVC != nil {
		item.PVC = &PVCConfig{
			ClaimName:               job.PVC.ClaimName,
			VolumeSnapshotClassName: job.PVC.VolumeSnapshotClassName,
			SnapshotRetention:       job.PVC.SnapshotRetention,
			StagingStorageClassName: job.PVC.StagingStorageClassName,
			StagingAccessMode:       job.PVC.StagingAccessMode,
		}
	}
	if job.LastRun != nil {
		item.LastRun = new(toBackupRunItem(job.LastRun))
	}
	return item
}

func toBackupRunItem(run *model.BackupRun) BackupRunItem {
	return BackupRunItem{
		ID:        objectID(run.Namespace, run.Name),
		JobName:   run.JobName,
		Namespace: run.Namespace,
		Name:      run.Name,
		Status:    run.Status,
		StartTime: run.StartTime,
		EndTime:   run.EndTime,
		Message:   run.Message,
	}
}

func toRetention(policy *model.RetentionPolicy) *Retention {
	if policy == nil {
		return nil
	}
	return &Retention{KeepLast: policy.KeepLast, KeepDaily: policy.KeepDaily, KeepWeekly: policy.KeepWeekly, KeepMonthly: policy.KeepMonthly}
}

func toRetentionPolicy(retention *Retention) *model.RetentionPolicy {
	if retention == nil {
		return nil
	}
	return &model.RetentionPolicy{KeepLast: retention.KeepLast, KeepDaily: retention.KeepDaily, KeepWeekly: retention.KeepWeekly, KeepMonthly: retention.KeepMonthly}
}

func toPostgresConfig(payload *PostgresConfigPayload) *model.PostgresConfig {
	if payload == nil {
		return nil
	}
	return &model.PostgresConfig{
		Hostname:                payload.Hostname,
		Port:                    payload.Port,
		Username:                payload.Username,
		Database:                payload.Database,
		Password:                payload.Password,
		CredentialSecretRef:     payload.CredentialSecretRef,
		StagingVolume:           payload.StagingVolume,
		StagingSize:             payload.StagingSize,
		StagingStorageClassName: payload.StagingStorageClassName,
	}
}

func toS3Config(payload *S3ConfigPayload) *model.S3Config {
	if payload == nil {
		return nil
	}
	config := &model.S3Config{
		Endpoint:                payload.Endpoint,
		Bucket:                  payload.Bucket,
		AccessKey:               payload.AccessKey,
		SecretKey:               payload.SecretKey,
		StagingVolume:           payload.StagingVolume,
		StagingSize:             payload.StagingSize,
		StagingStorageClassName: payload.StagingStorageClassName,
	}
	if reference := payload.CredentialsSecretRef; reference != nil {
		config.CredentialsSecretRef = &model.S3CredentialRef{Name: reference.Name, AccessKeyKey: reference.AccessKeyKey, SecretKeyKey: reference.SecretKeyKey}
	}
	return config
}

func toS3CredentialsSecretRef(reference *model.S3CredentialRef) *S3CredentialsSecretRef {
	if reference == nil {
		return nil
	}
	return &S3CredentialsSecretRef{Name: reference.Name, AccessKeyKey: reference.AccessKeyKey, SecretKeyKey: reference.SecretKeyKey}
}

func toPVCConfig(payload *PVCConfig) *model.PVCConfig {
	if payload == nil {
		return nil
	}
	return &model.PVCConfig{
		ClaimName:               payload.ClaimName,
		VolumeSnapshotClassName: payload.VolumeSnapshotClassName,
		SnapshotRetention:       payload.SnapshotRetention,
		StagingStorageClassName: payload.StagingStorageClassName,
		StagingAccessMode:       payload.StagingAccessMode,
	}
}
