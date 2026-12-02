package service

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/go-cryo/cryo/internal/client/workload"
	"github.com/go-cryo/cryo/internal/model"
	wideevent "github.com/govengers/wide-event-logger"
	"github.com/prometheus/client_golang/prometheus"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
)

// The staging volume of a psql or s3 worker: its name in the pod and its size without stagingSize.
const (
	stagingVolumeName  = "staging"
	defaultStagingSize = "1Gi"
)

// BackupRunServiceOptions configures a BackupRunService.
type BackupRunServiceOptions struct {
	BackupJobs          backupJobReader        // required, for the runs Recover adopts
	Repositories        resticRepositoryReader // required
	Runs                activeRuns             // required
	Workloads           workloads              // required
	Settings            settingsReader         // optional; without it the defaults apply
	Emitter             wideevent.Emitter      // required, receives one backup.run event per run
	MetricsRegisterer   prometheus.Registerer  // required, receives the run metrics
	PostgresBackupImage string
	S3BackupImage       string
	PVCBackupImage      string
	// OnRunFailed, if set, is called after every failed run, scheduled or triggered.
	OnRunFailed func(ctx context.Context, job *model.BackupJob, run *model.BackupRun)
}

// BackupRunService executes one backup of a job: it decides what the worker needs per backup type and
// has the workload client run it.
type BackupRunService struct {
	backupJobs          backupJobReader
	repositories        resticRepositoryReader
	runs                activeRuns
	workloads           workloads
	settings            settingsReader
	emitter             wideevent.Emitter
	metrics             *backupRunMetrics
	postgresBackupImage string
	s3BackupImage       string
	pvcBackupImage      string
	onRunFailed         func(ctx context.Context, job *model.BackupJob, run *model.BackupRun)
}

// NewBackupRunService builds the service from options and registers its metrics.
func NewBackupRunService(options *BackupRunServiceOptions) (*BackupRunService, error) {
	if options == nil || options.BackupJobs == nil || options.Repositories == nil || options.Runs == nil || options.Workloads == nil ||
		options.Emitter == nil || options.MetricsRegisterer == nil {
		return nil, errors.New("backup run service: BackupJobs, Repositories, Runs, Workloads, Emitter and MetricsRegisterer are required")
	}
	metrics, err := newBackupRunMetrics(options.MetricsRegisterer)
	if err != nil {
		return nil, err
	}
	return &BackupRunService{
		backupJobs:          options.BackupJobs,
		repositories:        options.Repositories,
		runs:                options.Runs,
		workloads:           options.Workloads,
		settings:            options.Settings,
		emitter:             options.Emitter,
		metrics:             metrics,
		postgresBackupImage: options.PostgresBackupImage,
		s3BackupImage:       options.S3BackupImage,
		pvcBackupImage:      options.PVCBackupImage,
		onRunFailed:         options.OnRunFailed,
	}, nil
}

// errPanicked is a run whose unit of work panicked; the panic's value follows it in the message.
var errPanicked = errors.New("panicked")

// RunName names a run, and with it the run's worker Job, after the backup type, the job and the start
// second.
func RunName(job *model.BackupJob, started time.Time) string {
	return fmt.Sprintf("cryo-%s-%s-%s", job.Type, job.Name, started.Format("20060102-150405"))
}

// Execute runs one backup of job as the run runName and returns the finished run. It is the unit of
// work of the run (LOG-001): one backup.run event, the run metrics and, on failure, OnRunFailed. While
// another run of the job is active it runs nothing and answers model.ErrInProgress. A panic anywhere in
// the run becomes its error (CON-001).
func (s *BackupRunService) Execute(ctx context.Context, job *model.BackupJob, runName string) (run *model.BackupRun, err error) {
	started := time.Now()
	we := s.beginRun(job.Namespace, job.Name, runName).String("backup.type", string(job.Type))
	defer we.Emit()
	defer s.recoverRun(we, job.Namespace, job.Name, runName, &err)
	ctx = wideevent.NewContext(ctx, we)

	// The active run is never changed after SetActive: readers may hold it while the run goes on. One run
	// per job at a time, as the CronJob's concurrencyPolicy Forbid that cryo replaces: a schedule that
	// fires while the previous run goes on skips, also beside the worker Job of a run a controller before a
	// restart started. The skip is a decision, not a failure (LOG-011): no failure outcome, no mail. A
	// stuck active run fails at its worker deadline and alerts then.
	active := &model.BackupRun{JobName: job.Name, Namespace: job.Namespace, Name: runName, Status: model.BackupRunStatusRunning, StartTime: &started}
	if !s.runs.SetActive(active) {
		we.String("backup.skipped", "run_in_progress").Success()
		return nil, fmt.Errorf("backup job %s/%s has a run in progress: %w", job.Namespace, job.Name, model.ErrInProgress)
	}
	if live := s.liveWorkerJob(ctx, job, runName); live != "" {
		s.runs.ClearActive(job.Namespace, job.Name, runName)
		we.String("backup.skipped", "run_in_progress").String("backup.live_run", live).Success()
		return nil, fmt.Errorf("backup job %s/%s has the run %s in progress: %w", job.Namespace, job.Name, live, model.ErrInProgress)
	}
	resticRepository, err := s.resolveRepository(ctx, job)
	if err == nil {
		err = s.execute(ctx, job, runName, resticRepository)
	}
	return s.finish(ctx, job, active, err, credentials(resticRepository))
}

// beginRun starts the backup.run event of one run.
func (s *BackupRunService) beginRun(namespace, jobName, runName string) *wideevent.Event {
	return wideevent.Begin(s.emitter, "backup.run").String("backup.job", namespace+"/"+jobName).String("backup.run", runName)
}

// recoverRun turns a panic of a run's unit of work into its error and frees the job's active slot when
// the run holds it: a panic must neither take the controller and every schedule down nor skip the job's
// runs for good (CON-001). Defer it directly.
func (s *BackupRunService) recoverRun(we *wideevent.Event, namespace, jobName, runName string, err *error) {
	if recovered := recover(); recovered != nil {
		s.runs.ClearActive(namespace, jobName, runName)
		*err = fmt.Errorf("backup run %w: %v", errPanicked, recovered)
		we.Failure(*err)
	}
}

// liveWorkerJob names a run of the job other than runName whose worker Job is still within its deadline,
// such as one a controller before a restart started and nothing adopted yet; empty when there is none. A
// failed list is recorded and names none: the run goes ahead rather than being lost.
func (s *BackupRunService) liveWorkerJob(ctx context.Context, job *model.BackupJob, runName string) string {
	runs, err := s.runs.List(ctx, job.Namespace, job.Name)
	if err != nil {
		wideevent.FromContext(ctx).Err("backup.run_list_error", err)
		return ""
	}
	settings, now := s.currentSettings(ctx), time.Now()
	for _, run := range runs {
		if run.Name != runName && liveRun(run, job, settings, now) {
			return run.Name
		}
	}
	return ""
}

// finish records the outcome of the active run that ended with err: a failure goes onto the run's
// worker Job (or into memory without one), the job's active slot is freed, the run is counted and a
// failure alerted. credentials are what restic ran with, redacted from the message.
func (s *BackupRunService) finish(ctx context.Context, job *model.BackupJob, active *model.BackupRun, err error, credentials map[string]string) (*model.BackupRun, error) {
	ended := time.Now()
	runName, started := active.Name, *active.StartTime
	run := &model.BackupRun{
		JobName: job.Name, Namespace: job.Namespace, Name: runName, Status: model.BackupRunStatusSucceeded,
		StartTime: &started, EndTime: &ended,
	}
	if err != nil {
		run.Status = model.BackupRunStatusFailed
		// The message goes onto the Job, into the API and into the alert mail; the pod log tail in it can
		// echo a repository URL with its password.
		run.Message = redactCredentials(err.Error(), credentials)
		// Before the run stops being active: the run history shows an active run's failed Job as running
		// until its error is on the Job, so it never shows the Job controller's generic reason first. A run
		// no Job carries is kept in memory, so it stays in the history as Failed.
		if s.workloads.RecordJobFailure(ctx, job.Namespace, runName, run.Message) != nil {
			s.runs.KeepFailed(run)
		}
	}
	s.runs.ClearActive(job.Namespace, job.Name, runName)

	s.metrics.observe(job.Type, err, ended.Sub(started))
	we := wideevent.FromContext(ctx)
	if err != nil {
		we.Failure(errors.New(run.Message)).Int("backup.message_bytes", len(run.Message))
		if s.onRunFailed != nil {
			s.onRunFailed(ctx, job, run)
		}
		return run, err
	}
	we.Success()
	return run, nil
}

// execute runs the backup of the job's type. A panic becomes the run's error, so the run is recorded
// and alerted like any other failure (CON-001).
func (s *BackupRunService) execute(ctx context.Context, job *model.BackupJob, runName string, resticRepository *model.ResticRepository) (err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			err = fmt.Errorf("backup run %w: %v", errPanicked, recovered)
		}
	}()
	switch job.Type {
	case model.BackupJobTypePostgres, model.BackupJobTypeS3:
		return s.runStaged(ctx, job, runName, resticRepository)
	case model.BackupJobTypePVC:
		return s.backupClaim(ctx, job, runName, resticRepository)
	default:
		return fmt.Errorf("unknown backup job type: %s", job.Type)
	}
}

// runStaged runs the worker on its staging volume. A PVC is created first and deleted whatever the
// outcome; an emptyDir goes with the worker's pod.
func (s *BackupRunService) runStaged(ctx context.Context, job *model.BackupJob, runName string, resticRepository *model.ResticRepository) error {
	staged, err := s.stagedWorker(job, resticRepository)
	if err != nil {
		return err
	}
	settings := s.currentSettings(ctx)
	we := wideevent.FromContext(ctx).String("backup.staging_volume", string(staged.volume)).String("backup.staging_size", staged.size.String())
	if staged.volume == model.StagingVolumeEmptyDir {
		err := s.workloads.RunWorkerJob(ctx, stagedWorkerJob(job, runName, staged, "", settings))
		if errors.Is(err, workload.ErrStagingLimitExceeded) {
			we.String("backup.failure", "staging_limit_exceeded")
			return fmt.Errorf("staging volume exceeded sizeLimit %s: %w", staged.size.String(), err)
		}
		return err
	}

	claim := stagingClaim(job, runName, staged, settings)
	we.String("backup.staging_storage_class", claim.StorageClassName)
	if err := s.workloads.CreateStagingClaim(ctx, claim); err != nil {
		return fmt.Errorf("creating staging PVC: %w", err)
	}
	defer s.workloads.DeleteClaim(ctx, claim.Namespace, claim.Name)
	return s.workloads.RunWorkerJob(ctx, stagedWorkerJob(job, runName, staged, claim.Name, settings))
}

// stagedWorker picks the worker of a psql or s3 job.
func (s *BackupRunService) stagedWorker(job *model.BackupJob, resticRepository *model.ResticRepository) (*stagedRun, error) {
	if job.Type == model.BackupJobTypePostgres {
		return postgresWorker(job, resticRepository, cmp.Or(job.Image, s.postgresBackupImage))
	}
	return s3Worker(job, resticRepository, cmp.Or(job.Image, s.s3BackupImage))
}

// credentials is the environment restic runs with for the repository, nil without one.
func credentials(resticRepository *model.ResticRepository) map[string]string {
	if resticRepository == nil {
		return nil
	}
	return resticRepository.Credentials
}

func (s *BackupRunService) resolveRepository(ctx context.Context, job *model.BackupJob) (*model.ResticRepository, error) {
	namespace, name, found := strings.Cut(job.RepositoryRef, "/")
	if !found {
		return nil, fmt.Errorf("invalid repositoryRef format: %s", job.RepositoryRef)
	}
	resticRepository, err := s.repositories.Get(ctx, namespace, name)
	if err != nil {
		return nil, fmt.Errorf("resolving repository %s: %w", job.RepositoryRef, err)
	}
	return resticRepository, nil
}

// currentSettings reads the settings once per run. Without them, or when the read fails, the defaults
// apply; a failed read is recorded on the wide event.
func (s *BackupRunService) currentSettings(ctx context.Context) *model.Settings {
	if s.settings == nil {
		return model.DefaultSettings()
	}
	settings, err := s.settings.Get(ctx)
	if err != nil {
		wideevent.FromContext(ctx).Err("backup.settings_error", err)
		return model.DefaultSettings()
	}
	if settings.JobTTLSeconds <= 0 {
		settings.JobTTLSeconds = model.DefaultJobTTLSeconds
	}
	return settings
}

// workerDeadlineSeconds is the job's deadlineSeconds, else the settings' jobDeadlineSeconds, else the
// default.
func workerDeadlineSeconds(job *model.BackupJob, settings *model.Settings) int64 {
	switch {
	case job.DeadlineSeconds != nil && *job.DeadlineSeconds > 0:
		return *job.DeadlineSeconds
	case settings.JobDeadlineSeconds > 0:
		return settings.JobDeadlineSeconds
	default:
		return model.DefaultJobDeadlineSeconds
	}
}

// liveRunGrace is how long past its worker deadline a run may still read as running: the deadline counts
// from the worker Job's start, a pvc run snapshots first, and the Job controller marks the end late.
const liveRunGrace = 30 * time.Minute

// liveRun reports whether run is in progress and still within the job's worker deadline. A run past it
// is dead: Kubernetes stopped the worker or, for a Job of a version that set no deadline, it hangs.
func liveRun(run *model.BackupRun, job *model.BackupJob, settings *model.Settings, now time.Time) bool {
	if run.Status != model.BackupRunStatusRunning {
		return false
	}
	deadline := time.Duration(workerDeadlineSeconds(job, settings))*time.Second + liveRunGrace
	return run.StartTime == nil || now.Sub(*run.StartTime) <= deadline
}

// stagedRun is a worker that writes its dump to a staging volume before restic reads it.
type stagedRun struct {
	image            string
	environment      []corev1.EnvVar
	volume           model.StagingVolume // never empty
	size             resource.Quantity   // the PVC's size or the emptyDir's sizeLimit
	storageClassName string              // of the PVC; empty means the settings' default storage class
	tempDirectory    string              // under /staging, passed as TEMP_DIR
}

// stagingSize is the job's stagingSize, else defaultStagingSize.
func stagingSize(size string) (resource.Quantity, error) {
	quantity, err := resource.ParseQuantity(cmp.Or(size, defaultStagingSize))
	if err != nil {
		return resource.Quantity{}, fmt.Errorf("parsing stagingSize %q: %w", size, err)
	}
	return quantity, nil
}

// postgresWorker is the worker of a psql job: pg_dump into the staging volume, then restic.
func postgresWorker(job *model.BackupJob, resticRepository *model.ResticRepository, image string) (*stagedRun, error) {
	postgres := job.Postgres
	if postgres == nil {
		return nil, errors.New("psql config is required for psql backup job")
	}
	if postgres.CredentialSecretRef == "" {
		return nil, errors.New("psql credentialSecretRef is required")
	}
	size, err := stagingSize(postgres.StagingSize)
	if err != nil {
		return nil, err
	}
	environment := repositoryEnvironment(resticRepository)
	environment = append(environment, postgresEnvironment(postgres.CredentialSecretRef)...)
	environment = append(environment, retentionEnvironment(job.Retention)...)
	return &stagedRun{
		image:            image,
		environment:      environment,
		volume:           postgres.StagingVolume.OrDefault(),
		size:             size,
		storageClassName: postgres.StagingStorageClassName,
		tempDirectory:    "/staging/psql-backup",
	}, nil
}

// s3Worker is the worker of an s3 job: mirror the bucket into the staging volume, then restic.
func s3Worker(job *model.BackupJob, resticRepository *model.ResticRepository, image string) (*stagedRun, error) {
	bucket := job.S3
	if bucket == nil {
		return nil, errors.New("s3 config is required for s3 backup job")
	}
	size, err := stagingSize(bucket.StagingSize)
	if err != nil {
		return nil, err
	}
	environment := repositoryEnvironment(resticRepository)
	environment = append(environment,
		corev1.EnvVar{Name: "S3_ENDPOINT", Value: bucket.Endpoint},
		corev1.EnvVar{Name: "S3_BUCKET", Value: bucket.Bucket},
	)
	if credentials := bucket.CredentialsSecretRef; credentials != nil {
		environment = append(environment,
			secretVariable("S3_ACCESS_KEY", credentials.Name, credentials.AccessKeyKey, false),
			secretVariable("S3_SECRET_KEY", credentials.Name, credentials.SecretKeyKey, false),
		)
	}
	environment = append(environment, retentionEnvironment(job.Retention)...)
	return &stagedRun{
		image:            image,
		environment:      environment,
		volume:           bucket.StagingVolume.OrDefault(),
		size:             size,
		storageClassName: bucket.StagingStorageClassName,
		tempDirectory:    "/staging/s3-backup",
	}, nil
}

// stagingClaim is the staging PVC of a run: the job's class, else the settings' default.
func stagingClaim(job *model.BackupJob, runName string, staged *stagedRun, settings *model.Settings) *workload.StagingClaim {
	return &workload.StagingClaim{
		Namespace:        job.Namespace,
		Name:             runName + "-staging",
		Size:             staged.size.String(),
		StorageClassName: cmp.Or(staged.storageClassName, settings.DefaultStorageClassName),
	}
}

// stagedWorkerJob is the worker Job of a staged run with its staging volume mounted at /staging: the
// PVC claimName, or an emptyDir with the size as its sizeLimit. For the emptyDir the container requests
// that much ephemeral storage, so the pod only lands on a node with the room; the sizeLimit is the
// bound, there is no ephemeral-storage limit.
func stagedWorkerJob(job *model.BackupJob, runName string, staged *stagedRun, claimName string, settings *model.Settings) *workload.WorkerJob {
	source := corev1.VolumeSource{PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: claimName}}
	var resources corev1.ResourceRequirements
	sizeLimitedVolume := ""
	if staged.volume == model.StagingVolumeEmptyDir {
		sizeLimit := staged.size
		source = corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{SizeLimit: &sizeLimit}}
		resources.Requests = corev1.ResourceList{corev1.ResourceEphemeralStorage: staged.size}
		sizeLimitedVolume = stagingVolumeName
	}
	return &workload.WorkerJob{
		Namespace:       job.Namespace,
		Name:            runName,
		BackupJobName:   job.Name,
		Image:           staged.image,
		TTLSeconds:      settings.JobTTLSeconds,
		DeadlineSeconds: workerDeadlineSeconds(job, settings),
		Env:             append(staged.environment, corev1.EnvVar{Name: "TEMP_DIR", Value: staged.tempDirectory}),
		Volumes:         []corev1.Volume{{Name: stagingVolumeName, VolumeSource: source}},
		VolumeMounts:    []corev1.VolumeMount{{Name: stagingVolumeName, MountPath: "/staging"}},
		Resources:       resources,
		// An overflowing emptyDir fails the run at once: its retry would stage the same data.
		SizeLimitedVolume: sizeLimitedVolume,
	}
}

func secretVariable(name, secretName, key string, optional bool) corev1.EnvVar {
	selector := &corev1.SecretKeySelector{LocalObjectReference: corev1.LocalObjectReference{Name: secretName}, Key: key}
	if optional {
		selector.Optional = &optional
	}
	return corev1.EnvVar{Name: name, ValueFrom: &corev1.EnvVarSource{SecretKeyRef: selector}}
}

func postgresEnvironment(secretName string) []corev1.EnvVar {
	return []corev1.EnvVar{
		secretVariable("POSTGRES_HOSTNAME", secretName, "hostname", false),
		secretVariable("POSTGRES_USERNAME", secretName, "username", false),
		secretVariable("POSTGRES_DATABASE", secretName, "database", false),
		secretVariable("POSTGRES_PASSWORD", secretName, "password", false),
		secretVariable("POSTGRES_PORT", secretName, "port", true),
	}
}

// repositoryEnvironment points the worker at the restic repository. The AWS credentials come from the host
// Secret, or from the repository Secret in the legacy format.
func repositoryEnvironment(resticRepository *model.ResticRepository) []corev1.EnvVar {
	credentialSecret := cmp.Or(resticRepository.HostSecretName, resticRepository.Name)
	return []corev1.EnvVar{
		{Name: "RESTIC_REPOSITORY", Value: resticRepository.URL},
		secretVariable("RESTIC_PASSWORD", resticRepository.Name, "RESTIC_PASSWORD", false),
		secretVariable("AWS_ACCESS_KEY_ID", credentialSecret, "AWS_ACCESS_KEY_ID", true),
		secretVariable("AWS_SECRET_ACCESS_KEY", credentialSecret, "AWS_SECRET_ACCESS_KEY", true),
		secretVariable("AWS_DEFAULT_REGION", credentialSecret, "AWS_DEFAULT_REGION", true),
	}
}

// retentionEnvironment passes the job's effective policy, every interval, so the worker never falls back
// to defaults of its own: what the API shows as the effective retention is what the worker applies.
func retentionEnvironment(retention *model.RetentionPolicy) []corev1.EnvVar {
	effective := retention.Effective()
	return []corev1.EnvVar{
		{Name: "KEEP_LAST", Value: strconv.Itoa(effective.KeepLast)},
		{Name: "KEEP_DAILY", Value: strconv.Itoa(effective.KeepDaily)},
		{Name: "KEEP_WEEKLY", Value: strconv.Itoa(effective.KeepWeekly)},
		{Name: "KEEP_MONTHLY", Value: strconv.Itoa(effective.KeepMonthly)},
	}
}

// backupRunMetrics count the runs per type and outcome and time them (MET-006).
type backupRunMetrics struct {
	runs     *prometheus.CounterVec
	duration *prometheus.HistogramVec
}

func newBackupRunMetrics(registerer prometheus.Registerer) (*backupRunMetrics, error) {
	metrics := &backupRunMetrics{
		runs: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "cryo_backup_runs_total",
			Help: "Backup runs by backup type and outcome (success, failure).",
		}, []string{"type", "outcome"}),
		duration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:    "cryo_backup_run_duration_seconds",
			Help:    "Duration of backup runs by backup type, from start to the worker's end.",
			Buckets: prometheus.ExponentialBuckets(30, 2, 12), // 30 s to about 17 h
		}, []string{"type"}),
	}
	for _, collector := range []prometheus.Collector{metrics.runs, metrics.duration} {
		if err := registerer.Register(collector); err != nil {
			return nil, fmt.Errorf("register backup run metrics: %w", err)
		}
	}
	return metrics, nil
}

func (m *backupRunMetrics) observe(backupType model.BackupJobType, err error, duration time.Duration) {
	outcome := wideevent.OutcomeSuccess
	if err != nil {
		outcome = wideevent.OutcomeFailure
	}
	m.runs.WithLabelValues(string(backupType), outcome).Inc()
	m.duration.WithLabelValues(string(backupType)).Observe(duration.Seconds())
}

// activeRuns tracks the run each backup job is executing, keeps the failed runs no Job carries and lists
// a job's runs.
type activeRuns interface {
	backupRunLister
	SetActive(run *model.BackupRun) bool
	GetActive(namespace, jobName string) *model.BackupRun
	KeepFailed(run *model.BackupRun)
	ClearActive(namespace, jobName, runName string)
}

// workloads runs the Kubernetes side of a backup.
type workloads interface {
	CreateStagingClaim(ctx context.Context, claim *workload.StagingClaim) error
	DeleteClaim(ctx context.Context, namespace, name string)
	DeleteSnapshotClaim(ctx context.Context, namespace, name, snapshotName string) (bool, error)
	GetClaim(ctx context.Context, namespace, name string) (*corev1.PersistentVolumeClaim, error)
	CreateSnapshotClaim(ctx context.Context, claim *workload.SnapshotClaim) error
	CreateVolumeSnapshot(ctx context.Context, snapshot *workload.VolumeSnapshot) error
	WaitForVolumeSnapshot(ctx context.Context, namespace, name string) error
	PruneVolumeSnapshots(ctx context.Context, namespace, backupJobName string, keep int)
	RunWorkerJob(ctx context.Context, worker *workload.WorkerJob) error
	RecordJobFailure(ctx context.Context, namespace, name, message string) error
	LeftRuns(ctx context.Context, namespace string) ([]workload.LeftRun, error)
	AwaitWorkerJob(ctx context.Context, namespace, name, sizeLimitedVolume string) error
	LimitWorkerJob(ctx context.Context, namespace, name string, deadlineSeconds int64)
	SnapshotAPIServed() (bool, error)
	AbandonedSnapshotRuns(ctx context.Context, namespace string, cutoff time.Time) ([]workload.SnapshotRun, error)
}
