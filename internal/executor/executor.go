package executor

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/go-cryo/cryo/internal/event"
	"github.com/go-cryo/cryo/internal/model"
	"github.com/rs/zerolog/log"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
)

type ExecutorOptions struct {
	PSQLBackupImage string
	S3BackupImage   string
	PVCBackupImage  string
}

type Executor struct {
	clientSet        kubernetes.Interface
	repoProvider     resticRepositoryReader
	runStore         activeRuns
	orchestrator     *PVCOrchestrator
	options          *ExecutorOptions
	settingsProvider settingsReader

	// OnRunFailed, if set, is called after every failed run (scheduled or manual).
	OnRunFailed func(job *model.BackupJob, run *model.BackupRun)
}

func NewExecutor(clientSet kubernetes.Interface, repoProvider resticRepositoryReader, runStore activeRuns, orchestrator *PVCOrchestrator, options *ExecutorOptions, settingsProvider settingsReader) *Executor {
	return &Executor{
		clientSet:        clientSet,
		repoProvider:     repoProvider,
		runStore:         runStore,
		orchestrator:     orchestrator,
		options:          options,
		settingsProvider: settingsProvider,
	}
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
	e.runStore.SetActive(run)

	event.BroadcastEvent(&event.Event{
		Object: event.EventObjectBackupRun,
		Action: event.EventActionCreate,
	})

	var err error
	switch job.Type {
	case model.BackupJobTypePostgres:
		err = e.executePSQL(ctx, job, run)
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

	e.runStore.ClearActive(job.Namespace, job.Name)

	event.BroadcastEvent(&event.Event{
		Object: event.EventObjectBackupRun,
		Action: event.EventActionUpdate,
	})

	return run, err
}

func (e *Executor) executePSQL(ctx context.Context, job *model.BackupJob, run *model.BackupRun) error {
	if job.Postgres == nil {
		return fmt.Errorf("psql config is required for psql backup job")
	}

	repoParts := strings.SplitN(job.RepositoryRef, "/", 2)
	if len(repoParts) != 2 {
		return fmt.Errorf("invalid repositoryRef format: %s", job.RepositoryRef)
	}

	repo, err := e.repoProvider.Get(ctx, repoParts[0], repoParts[1])
	if err != nil {
		return fmt.Errorf("resolving repository %s: %w", job.RepositoryRef, err)
	}

	image := job.Image
	if image == "" {
		image = e.options.PSQLBackupImage
	}

	timestamp := time.Now().Format("20060102-150405")
	jobName := fmt.Sprintf("cryo-psql-%s-%s", job.Name, timestamp)
	run.Name = jobName

	envVars := repoSecretEnvVars(repo)

	if job.Postgres.CredentialSecretRef == "" {
		return fmt.Errorf("psql credentialSecretRef is required")
	}

	psqlSecretName := job.Postgres.CredentialSecretRef
	optional := true
	envVars = append(envVars,
		corev1.EnvVar{
			Name: "POSTGRES_HOSTNAME",
			ValueFrom: &corev1.EnvVarSource{
				SecretKeyRef: &corev1.SecretKeySelector{
					LocalObjectReference: corev1.LocalObjectReference{Name: psqlSecretName},
					Key:                  "hostname",
				},
			},
		},
		corev1.EnvVar{
			Name: "POSTGRES_USERNAME",
			ValueFrom: &corev1.EnvVarSource{
				SecretKeyRef: &corev1.SecretKeySelector{
					LocalObjectReference: corev1.LocalObjectReference{Name: psqlSecretName},
					Key:                  "username",
				},
			},
		},
		corev1.EnvVar{
			Name: "POSTGRES_DATABASE",
			ValueFrom: &corev1.EnvVarSource{
				SecretKeyRef: &corev1.SecretKeySelector{
					LocalObjectReference: corev1.LocalObjectReference{Name: psqlSecretName},
					Key:                  "database",
				},
			},
		},
		corev1.EnvVar{
			Name: "POSTGRES_PASSWORD",
			ValueFrom: &corev1.EnvVarSource{
				SecretKeyRef: &corev1.SecretKeySelector{
					LocalObjectReference: corev1.LocalObjectReference{Name: psqlSecretName},
					Key:                  "password",
				},
			},
		},
		corev1.EnvVar{
			Name: "POSTGRES_PORT",
			ValueFrom: &corev1.EnvVarSource{
				SecretKeyRef: &corev1.SecretKeySelector{
					LocalObjectReference: corev1.LocalObjectReference{Name: psqlSecretName},
					Key:                  "port",
					Optional:             &optional,
				},
			},
		},
	)

	envVars = append(envVars, retentionEnvVars(job.Retention)...)

	// Staging PVC
	stagingSize := "1Gi"
	stagingStorageClass := ""
	if job.Postgres.StagingSize != "" {
		stagingSize = job.Postgres.StagingSize
	}
	if job.Postgres.StagingStorageClassName != "" {
		stagingStorageClass = job.Postgres.StagingStorageClassName
	} else if e.settingsProvider != nil {
		s, err := e.settingsProvider.Get(ctx)
		if err == nil && s.DefaultStorageClassName != "" {
			stagingStorageClass = s.DefaultStorageClassName
		}
	}

	stagingPVCName := jobName + "-staging"
	if err := e.createStagingPVC(ctx, job.Namespace, stagingPVCName, stagingSize, stagingStorageClass); err != nil {
		return fmt.Errorf("creating staging PVC: %w", err)
	}
	defer e.cleanupStagingPVC(ctx, job.Namespace, stagingPVCName)

	envVars = append(envVars, corev1.EnvVar{Name: "TEMP_DIR", Value: "/staging/psql-backup"})

	volumes := []corev1.Volume{
		{
			Name: "staging",
			VolumeSource: corev1.VolumeSource{
				PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{
					ClaimName: stagingPVCName,
				},
			},
		},
	}
	volumeMounts := []corev1.VolumeMount{
		{
			Name:      "staging",
			MountPath: "/staging",
		},
	}

	return runWorkerJob(ctx, e.clientSet, e.settingsProvider, job.Namespace, jobName, job.Name, image, envVars, volumes, volumeMounts)
}

func (e *Executor) executeS3(ctx context.Context, job *model.BackupJob, run *model.BackupRun) error {
	if job.S3 == nil {
		return fmt.Errorf("s3 config is required for s3 backup job")
	}

	repoParts := strings.SplitN(job.RepositoryRef, "/", 2)
	if len(repoParts) != 2 {
		return fmt.Errorf("invalid repositoryRef format: %s", job.RepositoryRef)
	}

	repo, err := e.repoProvider.Get(ctx, repoParts[0], repoParts[1])
	if err != nil {
		return fmt.Errorf("resolving repository %s: %w", job.RepositoryRef, err)
	}

	image := job.Image
	if image == "" {
		image = e.options.S3BackupImage
	}

	timestamp := time.Now().Format("20060102-150405")
	jobName := fmt.Sprintf("cryo-s3-%s-%s", job.Name, timestamp)
	run.Name = jobName

	envVars := repoSecretEnvVars(repo)
	envVars = append(envVars,
		corev1.EnvVar{Name: "S3_ENDPOINT", Value: job.S3.Endpoint},
		corev1.EnvVar{Name: "S3_BUCKET", Value: job.S3.Bucket},
	)

	if job.S3.CredentialsSecretRef != nil {
		envVars = append(envVars,
			corev1.EnvVar{
				Name: "S3_ACCESS_KEY",
				ValueFrom: &corev1.EnvVarSource{
					SecretKeyRef: &corev1.SecretKeySelector{
						LocalObjectReference: corev1.LocalObjectReference{Name: job.S3.CredentialsSecretRef.Name},
						Key:                  job.S3.CredentialsSecretRef.AccessKeyKey,
					},
				},
			},
			corev1.EnvVar{
				Name: "S3_SECRET_KEY",
				ValueFrom: &corev1.EnvVarSource{
					SecretKeyRef: &corev1.SecretKeySelector{
						LocalObjectReference: corev1.LocalObjectReference{Name: job.S3.CredentialsSecretRef.Name},
						Key:                  job.S3.CredentialsSecretRef.SecretKeyKey,
					},
				},
			},
		)
	}

	envVars = append(envVars, retentionEnvVars(job.Retention)...)

	// Staging PVC
	stagingSize := "1Gi"
	stagingStorageClass := ""
	if job.S3.StagingSize != "" {
		stagingSize = job.S3.StagingSize
	}
	if job.S3.StagingStorageClassName != "" {
		stagingStorageClass = job.S3.StagingStorageClassName
	} else if e.settingsProvider != nil {
		s, err := e.settingsProvider.Get(ctx)
		if err == nil && s.DefaultStorageClassName != "" {
			stagingStorageClass = s.DefaultStorageClassName
		}
	}

	stagingPVCName := jobName + "-staging"
	if err := e.createStagingPVC(ctx, job.Namespace, stagingPVCName, stagingSize, stagingStorageClass); err != nil {
		return fmt.Errorf("creating staging PVC: %w", err)
	}
	defer e.cleanupStagingPVC(ctx, job.Namespace, stagingPVCName)

	envVars = append(envVars, corev1.EnvVar{Name: "TEMP_DIR", Value: "/staging/s3-backup"})

	volumes := []corev1.Volume{
		{
			Name: "staging",
			VolumeSource: corev1.VolumeSource{
				PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{
					ClaimName: stagingPVCName,
				},
			},
		},
	}
	volumeMounts := []corev1.VolumeMount{
		{
			Name:      "staging",
			MountPath: "/staging",
		},
	}

	return runWorkerJob(ctx, e.clientSet, e.settingsProvider, job.Namespace, jobName, job.Name, image, envVars, volumes, volumeMounts)
}

func (e *Executor) executePVC(ctx context.Context, job *model.BackupJob, run *model.BackupRun) error {
	if job.PVC == nil {
		return fmt.Errorf("pvc config is required for pvc backup job")
	}

	timestamp := time.Now().Format("20060102-150405")
	jobName := fmt.Sprintf("cryo-pvc-%s-%s", job.Name, timestamp)
	run.Name = jobName

	return e.orchestrator.Run(ctx, job, jobName)
}

// workerBackoffLimit lets Kubernetes retry a failed worker pod once, so one
// transient error (pg_dump racing a DROP, a flaky S3 endpoint) does not cost the
// whole night. The retry reuses the run's staging or temp PVC.
const workerBackoffLimit int32 = 1

// Log tail of the failed worker pod that goes into the run error and the alert
// mail. TailLines bounds the read, containerd splits log lines at 16 KiB.
const (
	failedLogTailLines int64 = 40
	failedLogMaxBytes        = 4 << 10
)

// runWorkerJob runs the backup worker Job of every backup type to completion
// and deletes its pods. On failure the log tail of the newest failed pod is
// wrapped into the error first: deleting the pods takes the real error with it.
func runWorkerJob(ctx context.Context, clientSet kubernetes.Interface, settingsProvider settingsReader, namespace, jobName, backupJobName, image string, envVars []corev1.EnvVar, volumes []corev1.Volume, volumeMounts []corev1.VolumeMount) error {
	backoffLimit := workerBackoffLimit
	ttl := int32(604800) // 7 days default
	if settingsProvider != nil {
		if s, err := settingsProvider.Get(ctx); err == nil && s.JobTTLSeconds > 0 {
			ttl = s.JobTTLSeconds
		}
	}

	k8sJob := &batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{
			Name:      jobName,
			Namespace: namespace,
			Labels: map[string]string{
				"go-cryo.github.com/backup-job":           backupJobName,
				"go-cryo.github.com/backup-job-namespace": namespace,
			},
		},
		Spec: batchv1.JobSpec{
			BackoffLimit:            &backoffLimit,
			TTLSecondsAfterFinished: &ttl,
			Template: corev1.PodTemplateSpec{
				Spec: corev1.PodSpec{
					RestartPolicy: corev1.RestartPolicyNever,
					Containers: []corev1.Container{
						{
							Name:            "backup",
							Image:           image,
							ImagePullPolicy: corev1.PullAlways,
							Env:             envVars,
							VolumeMounts:    volumeMounts,
						},
					},
					Volumes: volumes,
				},
			},
		},
	}

	created, err := clientSet.BatchV1().Jobs(namespace).Create(ctx, k8sJob, metav1.CreateOptions{})
	if err != nil {
		return fmt.Errorf("creating kubernetes job %s/%s: %w", namespace, jobName, err)
	}

	log.Info().Str("job", created.Namespace+"/"+created.Name).Msg("created kubernetes backup job")

	err = waitForJob(ctx, clientSet, namespace, jobName)
	if err != nil {
		err = withFailedPodLogs(ctx, clientSet, namespace, jobName, err)
	}
	cleanupJobPods(ctx, clientSet, namespace, jobName)
	return err
}

// withFailedPodLogs appends the log tail of the Job's newest failed pod to err.
// Capture is best effort: if it fails, err comes back unchanged.
func withFailedPodLogs(ctx context.Context, clientSet kubernetes.Interface, namespace, jobName string, err error) error {
	podName, logs, logErr := failedPodLogs(ctx, clientSet, namespace, jobName)
	if logErr != nil {
		log.Warn().Err(logErr).Str("job", namespace+"/"+jobName).Msg("failed to capture logs of failed backup pod")
		return err
	}
	return fmt.Errorf("%w\n\nlast log lines of pod %s:\n%s", err, podName, logs)
}

func failedPodLogs(ctx context.Context, clientSet kubernetes.Interface, namespace, jobName string) (podName, logs string, err error) {
	pods, err := clientSet.CoreV1().Pods(namespace).List(ctx, metav1.ListOptions{LabelSelector: "job-name=" + jobName})
	if err != nil {
		return "", "", fmt.Errorf("listing pods: %w", err)
	}
	var newest *corev1.Pod
	for i := range pods.Items {
		pod := &pods.Items[i]
		if pod.Status.Phase == corev1.PodFailed && (newest == nil || newest.CreationTimestamp.Before(&pod.CreationTimestamp)) {
			newest = pod
		}
	}
	if newest == nil {
		return "", "", fmt.Errorf("no failed pod found")
	}

	tail := failedLogTailLines
	raw, err := clientSet.CoreV1().Pods(namespace).GetLogs(newest.Name, &corev1.PodLogOptions{Container: "backup", TailLines: &tail}).DoRaw(ctx)
	if err != nil {
		return "", "", fmt.Errorf("getting logs of pod %s: %w", newest.Name, err)
	}
	return newest.Name, tailBytes(strings.TrimSpace(string(raw)), failedLogMaxBytes), nil
}

// tailBytes keeps at most the last n bytes of s, starting at a line boundary.
func tailBytes(s string, n int) string {
	if len(s) <= n {
		return s
	}
	start := len(s) - n
	if i := strings.IndexByte(s[start-1:], '\n'); i >= 0 {
		start += i
	}
	return s[start:]
}

// jobPollInterval is a var so tests can shorten it.
var jobPollInterval = 10 * time.Second

// waitForJob polls the Job instead of watching it: the apiserver closes every
// watch after its request timeout (30-60 min), which marked each long-running
// backup failed while it was still running.
func waitForJob(ctx context.Context, clientSet kubernetes.Interface, namespace, jobName string) error {
	ticker := time.NewTicker(jobPollInterval)
	defer ticker.Stop()

	for {
		job, err := clientSet.BatchV1().Jobs(namespace).Get(ctx, jobName, metav1.GetOptions{})
		switch {
		case apierrors.IsNotFound(err):
			return fmt.Errorf("job %s/%s disappeared before completion", namespace, jobName)
		case err != nil:
			log.Warn().Err(err).Str("job", namespace+"/"+jobName).Msg("failed to poll backup job, retrying")
		default:
			for _, condition := range job.Status.Conditions {
				if condition.Status != corev1.ConditionTrue {
					continue
				}
				if condition.Type == batchv1.JobComplete {
					return nil
				}
				if condition.Type == batchv1.JobFailed {
					return fmt.Errorf("job %s/%s failed: %s", namespace, jobName, condition.Message)
				}
			}
		}

		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

func cleanupJobPods(ctx context.Context, clientSet kubernetes.Interface, namespace, jobName string) {
	labelSelector := fmt.Sprintf("job-name=%s", jobName)
	err := clientSet.CoreV1().Pods(namespace).DeleteCollection(ctx, metav1.DeleteOptions{}, metav1.ListOptions{
		LabelSelector: labelSelector,
	})
	if err != nil {
		log.Warn().Err(err).Str("job", jobName).Msg("failed to cleanup job pods")
	} else {
		log.Debug().Str("job", jobName).Msg("cleaned up job pods")
	}
}

func (e *Executor) createStagingPVC(ctx context.Context, namespace, name, size, storageClass string) error {
	quantity, err := resource.ParseQuantity(size)
	if err != nil {
		return fmt.Errorf("parsing staging size %q: %w", size, err)
	}

	pvc := &corev1.PersistentVolumeClaim{
		ObjectMeta: metav1.ObjectMeta{
			Name:      name,
			Namespace: namespace,
			Labels: map[string]string{
				"go-cryo.github.com/staging": "true",
			},
		},
		Spec: corev1.PersistentVolumeClaimSpec{
			AccessModes: []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce},
			Resources: corev1.VolumeResourceRequirements{
				Requests: corev1.ResourceList{
					corev1.ResourceStorage: quantity,
				},
			},
		},
	}

	if storageClass != "" {
		pvc.Spec.StorageClassName = &storageClass
	}

	_, err = e.clientSet.CoreV1().PersistentVolumeClaims(namespace).Create(ctx, pvc, metav1.CreateOptions{})
	if err != nil {
		return fmt.Errorf("creating staging PVC %s/%s: %w", namespace, name, err)
	}

	log.Info().Str("pvc", name).Str("size", size).Msg("created staging PVC")
	return nil
}

func (e *Executor) cleanupStagingPVC(ctx context.Context, namespace, name string) {
	err := e.clientSet.CoreV1().PersistentVolumeClaims(namespace).Delete(ctx, name, metav1.DeleteOptions{})
	if err != nil {
		log.Warn().Err(err).Str("pvc", name).Msg("failed to cleanup staging PVC")
	} else {
		log.Info().Str("pvc", name).Msg("cleaned up staging PVC")
	}
}

func repoSecretEnvVars(repo *model.ResticRepository) []corev1.EnvVar {
	optional := true

	envVars := []corev1.EnvVar{
		{Name: "RESTIC_REPOSITORY", Value: repo.URL},
		{
			Name: "RESTIC_PASSWORD",
			ValueFrom: &corev1.EnvVarSource{
				SecretKeyRef: &corev1.SecretKeySelector{
					LocalObjectReference: corev1.LocalObjectReference{Name: repo.Name},
					Key:                  "RESTIC_PASSWORD",
				},
			},
		},
	}

	// AWS credentials: from host secret (modern) or repo secret (legacy)
	awsSecretName := repo.Name
	if repo.HostSecretName != "" {
		awsSecretName = repo.HostSecretName
	}

	envVars = append(envVars,
		corev1.EnvVar{
			Name: "AWS_ACCESS_KEY_ID",
			ValueFrom: &corev1.EnvVarSource{
				SecretKeyRef: &corev1.SecretKeySelector{
					LocalObjectReference: corev1.LocalObjectReference{Name: awsSecretName},
					Key:                  "AWS_ACCESS_KEY_ID",
					Optional:             &optional,
				},
			},
		},
		corev1.EnvVar{
			Name: "AWS_SECRET_ACCESS_KEY",
			ValueFrom: &corev1.EnvVarSource{
				SecretKeyRef: &corev1.SecretKeySelector{
					LocalObjectReference: corev1.LocalObjectReference{Name: awsSecretName},
					Key:                  "AWS_SECRET_ACCESS_KEY",
					Optional:             &optional,
				},
			},
		},
		corev1.EnvVar{
			Name: "AWS_DEFAULT_REGION",
			ValueFrom: &corev1.EnvVarSource{
				SecretKeyRef: &corev1.SecretKeySelector{
					LocalObjectReference: corev1.LocalObjectReference{Name: awsSecretName},
					Key:                  "AWS_DEFAULT_REGION",
					Optional:             &optional,
				},
			},
		},
	)

	return envVars
}

func retentionEnvVars(retention *model.RetentionPolicy) []corev1.EnvVar {
	if retention == nil {
		return nil
	}

	var envVars []corev1.EnvVar
	if retention.KeepLast > 0 {
		envVars = append(envVars, corev1.EnvVar{Name: "KEEP_LAST", Value: strconv.Itoa(retention.KeepLast)})
	}
	if retention.KeepDaily > 0 {
		envVars = append(envVars, corev1.EnvVar{Name: "KEEP_DAILY", Value: strconv.Itoa(retention.KeepDaily)})
	}
	if retention.KeepWeekly > 0 {
		envVars = append(envVars, corev1.EnvVar{Name: "KEEP_WEEKLY", Value: strconv.Itoa(retention.KeepWeekly)})
	}
	if retention.KeepMonthly > 0 {
		envVars = append(envVars, corev1.EnvVar{Name: "KEEP_MONTHLY", Value: strconv.Itoa(retention.KeepMonthly)})
	}
	return envVars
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
