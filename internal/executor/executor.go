package executor

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/go-cryo/cryo/internal/client/workload"
	"github.com/go-cryo/cryo/internal/event"
	"github.com/go-cryo/cryo/internal/model"
	wideevent "github.com/govengers/wide-event-logger"
	"github.com/rs/zerolog/log"
	corev1 "k8s.io/api/core/v1"
)

// defaultStagingSize is the staging PVC of a psql or s3 job without stagingSize.
const defaultStagingSize = "1Gi"

// Options configures an Executor.
type Options struct {
	Repositories        resticRepositoryReader // required
	Runs                activeRuns             // required
	Workloads           *workload.Client       // required
	Settings            settingsReader         // optional; without it the defaults apply
	PostgresBackupImage string
	S3BackupImage       string
	PVCBackupImage      string
}

// Executor runs one backup of a job: it decides what the worker needs per backup type and has the
// workload client run it.
type Executor struct {
	repositories        resticRepositoryReader
	runs                activeRuns
	workloads           *workload.Client
	settings            settingsReader
	postgresBackupImage string
	s3BackupImage       string
	pvcBackupImage      string

	// OnRunFailed, if set, is called after every failed run (scheduled or manual).
	OnRunFailed func(job *model.BackupJob, run *model.BackupRun)
}

// New builds an executor from options.
func New(options *Options) (*Executor, error) {
	if options == nil || options.Repositories == nil || options.Runs == nil || options.Workloads == nil {
		return nil, errors.New("executor: Repositories, Runs and Workloads are required")
	}
	return &Executor{
		repositories:        options.Repositories,
		runs:                options.Runs,
		workloads:           options.Workloads,
		settings:            options.Settings,
		postgresBackupImage: options.PostgresBackupImage,
		s3BackupImage:       options.S3BackupImage,
		pvcBackupImage:      options.PVCBackupImage,
	}, nil
}

func (e *Executor) Execute(ctx context.Context, job *model.BackupJob) (*model.BackupRun, error) {
	key := job.Namespace + "/" + job.Name
	log.Info().Str("job", key).Str("type", string(job.Type)).Msg("executing backup job")

	now := time.Now()
	run := &model.BackupRun{
		JobName:   job.Name,
		Namespace: job.Namespace,
		Status:    model.BackupRunStatusRunning,
		StartTime: &now,
	}
	e.runs.SetActive(run)

	event.BroadcastEvent(&event.Event{
		Object: event.EventObjectBackupRun,
		Action: event.EventActionCreate,
	})

	var err error
	switch job.Type {
	case model.BackupJobTypePostgres:
		err = e.executePostgres(ctx, job, run)
	case model.BackupJobTypeS3:
		err = e.executeS3(ctx, job, run)
	case model.BackupJobTypePVC:
		err = e.executePVC(ctx, job, run)
	default:
		err = fmt.Errorf("unknown backup job type: %s", job.Type)
	}

	endTime := time.Now()
	run.EndTime = &endTime
	if err != nil {
		run.Status = model.BackupRunStatusFailed
		run.Message = err.Error()
		log.Error().Err(err).Str("job", key).Msg("backup job execution failed")
		if e.OnRunFailed != nil {
			e.OnRunFailed(job, run)
		}
	} else {
		run.Status = model.BackupRunStatusSucceeded
		log.Info().Str("job", key).Msg("backup job execution completed")
	}

	e.runs.ClearActive(job.Namespace, job.Name)

	event.BroadcastEvent(&event.Event{
		Object: event.EventObjectBackupRun,
		Action: event.EventActionUpdate,
	})

	return run, err
}

func (e *Executor) executePostgres(ctx context.Context, job *model.BackupJob, run *model.BackupRun) error {
	postgres := job.Postgres
	if postgres == nil {
		return errors.New("psql config is required for psql backup job")
	}
	resticRepository, err := e.resolveRepository(ctx, job)
	if err != nil {
		return err
	}
	run.Name = runName("psql", job.Name)
	if postgres.CredentialSecretRef == "" {
		return errors.New("psql credentialSecretRef is required")
	}
	env := repositoryEnv(resticRepository)
	env = append(env, postgresEnv(postgres.CredentialSecretRef)...)
	env = append(env, retentionEnv(job.Retention)...)
	return e.runStaged(ctx, job, &stagedRun{
		name:             run.Name,
		image:            cmp.Or(job.Image, e.postgresBackupImage),
		env:              env,
		size:             postgres.StagingSize,
		storageClassName: postgres.StagingStorageClassName,
		tempDirectory:    "/staging/psql-backup",
	})
}

func (e *Executor) executeS3(ctx context.Context, job *model.BackupJob, run *model.BackupRun) error {
	bucket := job.S3
	if bucket == nil {
		return errors.New("s3 config is required for s3 backup job")
	}
	resticRepository, err := e.resolveRepository(ctx, job)
	if err != nil {
		return err
	}
	run.Name = runName("s3", job.Name)
	env := repositoryEnv(resticRepository)
	env = append(env,
		corev1.EnvVar{Name: "S3_ENDPOINT", Value: bucket.Endpoint},
		corev1.EnvVar{Name: "S3_BUCKET", Value: bucket.Bucket},
	)
	if credentials := bucket.CredentialsSecretRef; credentials != nil {
		env = append(env,
			secretEnv("S3_ACCESS_KEY", credentials.Name, credentials.AccessKeyKey, false),
			secretEnv("S3_SECRET_KEY", credentials.Name, credentials.SecretKeyKey, false),
		)
	}
	env = append(env, retentionEnv(job.Retention)...)
	return e.runStaged(ctx, job, &stagedRun{
		name:             run.Name,
		image:            cmp.Or(job.Image, e.s3BackupImage),
		env:              env,
		size:             bucket.StagingSize,
		storageClassName: bucket.StagingStorageClassName,
		tempDirectory:    "/staging/s3-backup",
	})
}

// stagedRun is a worker that writes its dump to a staging PVC before restic reads it.
type stagedRun struct {
	name             string
	image            string
	env              []corev1.EnvVar
	size             string // empty means defaultStagingSize
	storageClassName string // empty means the settings' default storage class
	tempDirectory    string // under /staging, passed as TEMP_DIR
}

// runStaged creates the staging PVC, runs the worker on it and deletes the PVC whatever the outcome.
func (e *Executor) runStaged(ctx context.Context, job *model.BackupJob, staged *stagedRun) error {
	settings := e.currentSettings(ctx)
	claim := &workload.StagingClaim{
		Namespace:        job.Namespace,
		Name:             staged.name + "-staging",
		Size:             cmp.Or(staged.size, defaultStagingSize),
		StorageClassName: cmp.Or(staged.storageClassName, settings.DefaultStorageClassName),
	}
	if err := e.workloads.CreateStagingClaim(ctx, claim); err != nil {
		return fmt.Errorf("creating staging PVC: %w", err)
	}
	defer e.workloads.DeleteClaim(ctx, claim.Namespace, claim.Name)

	return e.workloads.RunWorkerJob(ctx, &workload.WorkerJob{
		Namespace:     job.Namespace,
		Name:          staged.name,
		BackupJobName: job.Name,
		Image:         staged.image,
		TTLSeconds:    settings.JobTTLSeconds,
		Env:           append(staged.env, corev1.EnvVar{Name: "TEMP_DIR", Value: staged.tempDirectory}),
		Volumes: []corev1.Volume{{
			Name:         "staging",
			VolumeSource: corev1.VolumeSource{PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: claim.Name}},
		}},
		VolumeMounts: []corev1.VolumeMount{{Name: "staging", MountPath: "/staging"}},
	})
}

func (e *Executor) resolveRepository(ctx context.Context, job *model.BackupJob) (*model.ResticRepository, error) {
	namespace, name, found := strings.Cut(job.RepositoryRef, "/")
	if !found {
		return nil, fmt.Errorf("invalid repositoryRef format: %s", job.RepositoryRef)
	}
	resticRepository, err := e.repositories.Get(ctx, namespace, name)
	if err != nil {
		return nil, fmt.Errorf("resolving repository %s: %w", job.RepositoryRef, err)
	}
	return resticRepository, nil
}

// currentSettings reads the settings once per run. Without them, or when the read fails, the defaults
// apply; a failed read is recorded on the wide event.
func (e *Executor) currentSettings(ctx context.Context) *model.Settings {
	if e.settings == nil {
		return model.DefaultSettings()
	}
	settings, err := e.settings.Get(ctx)
	if err != nil {
		wideevent.FromContext(ctx).Err("executor.settings_error", err)
		return model.DefaultSettings()
	}
	if settings.JobTTLSeconds <= 0 {
		settings.JobTTLSeconds = model.DefaultJobTTLSeconds
	}
	return settings
}

// runName names a run's worker Job after the backup type, the job and the start second.
func runName(backupType, jobName string) string {
	return fmt.Sprintf("cryo-%s-%s-%s", backupType, jobName, time.Now().Format("20060102-150405"))
}

func secretEnv(name, secretName, key string, optional bool) corev1.EnvVar {
	selector := &corev1.SecretKeySelector{LocalObjectReference: corev1.LocalObjectReference{Name: secretName}, Key: key}
	if optional {
		selector.Optional = &optional
	}
	return corev1.EnvVar{Name: name, ValueFrom: &corev1.EnvVarSource{SecretKeyRef: selector}}
}

func postgresEnv(secretName string) []corev1.EnvVar {
	return []corev1.EnvVar{
		secretEnv("POSTGRES_HOSTNAME", secretName, "hostname", false),
		secretEnv("POSTGRES_USERNAME", secretName, "username", false),
		secretEnv("POSTGRES_DATABASE", secretName, "database", false),
		secretEnv("POSTGRES_PASSWORD", secretName, "password", false),
		secretEnv("POSTGRES_PORT", secretName, "port", true),
	}
}

// repositoryEnv points the worker at the restic repository. The AWS credentials come from the host
// Secret, or from the repository Secret in the legacy format.
func repositoryEnv(resticRepository *model.ResticRepository) []corev1.EnvVar {
	credentialSecret := cmp.Or(resticRepository.HostSecretName, resticRepository.Name)
	return []corev1.EnvVar{
		{Name: "RESTIC_REPOSITORY", Value: resticRepository.URL},
		secretEnv("RESTIC_PASSWORD", resticRepository.Name, "RESTIC_PASSWORD", false),
		secretEnv("AWS_ACCESS_KEY_ID", credentialSecret, "AWS_ACCESS_KEY_ID", true),
		secretEnv("AWS_SECRET_ACCESS_KEY", credentialSecret, "AWS_SECRET_ACCESS_KEY", true),
		secretEnv("AWS_DEFAULT_REGION", credentialSecret, "AWS_DEFAULT_REGION", true),
	}
}

func retentionEnv(retention *model.RetentionPolicy) []corev1.EnvVar {
	if retention == nil {
		return nil
	}
	var env []corev1.EnvVar
	for _, keep := range []struct {
		name  string
		value int
	}{
		{"KEEP_LAST", retention.KeepLast},
		{"KEEP_DAILY", retention.KeepDaily},
		{"KEEP_WEEKLY", retention.KeepWeekly},
		{"KEEP_MONTHLY", retention.KeepMonthly},
	} {
		if keep.value > 0 {
			env = append(env, corev1.EnvVar{Name: keep.name, Value: strconv.Itoa(keep.value)})
		}
	}
	return env
}

// resticRepositoryReader resolves a job's repositoryRef.
type resticRepositoryReader interface {
	Get(ctx context.Context, namespace, name string) (*model.ResticRepository, error)
}

// activeRuns tracks the run each backup job is executing.
type activeRuns interface {
	SetActive(run *model.BackupRun)
	ClearActive(namespace, jobName string)
}

// settingsReader supplies the staging and job TTL defaults.
type settingsReader interface {
	Get(ctx context.Context) (*model.Settings, error)
}
