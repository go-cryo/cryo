package workload

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	cryokubernetes "github.com/go-cryo/cryo/internal/kubernetes"
	wideevent "github.com/govengers/wide-event-logger"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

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

// workerContainerName is the container of the worker pod whose logs a failure carries.
const workerContainerName = "backup"

// ErrStagingLimitExceeded is a worker pod the kubelet evicted because its WorkerJob.SizeLimitedVolume
// grew past the volume's sizeLimit.
var ErrStagingLimitExceeded = errors.New("pod evicted")

// ErrJobFailed is a worker Job the Job controller marked failed; ErrJobDeadlineExceeded one it stopped
// at its activeDeadlineSeconds. Their texts are part of the run's message.
var (
	ErrJobFailed           = errors.New("failed")
	ErrJobDeadlineExceeded = errors.New("ran longer than its deadline")
)

// WorkerJob is the backup worker Job of one run.
type WorkerJob struct {
	Namespace     string
	Name          string // the run name
	BackupJobName string // labels the Job, so the run is found by its backup job
	Image         string
	TTLSeconds    int32 // keeps the finished Job, and with it the run history
	Env           []corev1.EnvVar
	Volumes       []corev1.Volume
	VolumeMounts  []corev1.VolumeMount
	Resources     corev1.ResourceRequirements // of the worker container, such as an ephemeral-storage request
	// DeadlineSeconds bounds the Job, retries included; past it the Job fails and so does the run.
	DeadlineSeconds int64
	// SizeLimitedVolume, if set, is an emptyDir with a sizeLimit. An eviction for exceeding it ends the
	// run at once with ErrStagingLimitExceeded and fails the Job: a retry would stage the same data and
	// hit the same limit. Any other eviction keeps the retry.
	SizeLimitedVolume string
	// ReadsAnyOwner keeps CAP_DAC_OVERRIDE, the worker's only capability, so it reads files of every owner
	// and mode (a PVC's data).
	ReadsAnyOwner bool
}

// RunWorkerJob runs the worker Job to completion and deletes its pods, as
// AwaitWorkerJob does.
func (c *Client) RunWorkerJob(ctx context.Context, worker *WorkerJob) error {
	if _, err := c.clientSet.BatchV1().Jobs(worker.Namespace).Create(ctx, newWorkerJob(worker), metav1.CreateOptions{}); err != nil {
		return fmt.Errorf("creating kubernetes job %s/%s: %w", worker.Namespace, worker.Name, err)
	}
	return c.AwaitWorkerJob(ctx, worker.Namespace, worker.Name, worker.SizeLimitedVolume)
}

// AwaitWorkerJob waits until the worker Job finished and deletes its pods; a
// finished Job answers at once. On failure the log tail of the newest failed
// pod is wrapped into the error first: deleting the pods takes the real error
// with it. sizeLimitedVolume is the WorkerJob's SizeLimitedVolume. The Job, how
// long the wait took and its result go on the wide event.
func (c *Client) AwaitWorkerJob(ctx context.Context, namespace, name, sizeLimitedVolume string) error {
	started := time.Now()
	err := c.waitForJob(ctx, namespace, name, sizeLimitedVolume)
	wideevent.FromContext(ctx).
		String("workload.job", namespace+"/"+name).
		Duration("workload.job_wait_duration", time.Since(started)).
		String("workload.job_result", resultOf(err))
	if err != nil {
		err = c.withFailedPodLogs(ctx, namespace, name, err)
	}
	if errors.Is(err, ErrStagingLimitExceeded) {
		c.LimitWorkerJob(ctx, namespace, name, 1) // stops the retry pod, or keeps it from starting
	}
	c.deleteJobPods(ctx, namespace, name)
	return err
}

// resultOf names how a wait ended, for the wide event.
func resultOf(err error) string {
	switch {
	case err == nil:
		return "succeeded"
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return "cancelled"
	default:
		return "failed"
	}
}

func newWorkerJob(worker *WorkerJob) *batchv1.Job {
	backoffLimit := workerBackoffLimit
	ttl := worker.TTLSeconds
	job := &batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{
			Name:      worker.Name,
			Namespace: worker.Namespace,
			Labels: map[string]string{
				cryokubernetes.LabelBackupJob:          worker.BackupJobName,
				cryokubernetes.LabelBackupJobNamespace: worker.Namespace,
			},
		},
		Spec: batchv1.JobSpec{
			BackoffLimit:            &backoffLimit,
			TTLSecondsAfterFinished: &ttl,
			Template: corev1.PodTemplateSpec{
				Spec: corev1.PodSpec{
					RestartPolicy:                corev1.RestartPolicyNever,
					AutomountServiceAccountToken: new(false), // the worker never calls the Kubernetes API
					SecurityContext:              &corev1.PodSecurityContext{SeccompProfile: &corev1.SeccompProfile{Type: corev1.SeccompProfileTypeRuntimeDefault}},
					Containers: []corev1.Container{{
						Name:            workerContainerName,
						Image:           worker.Image,
						ImagePullPolicy: corev1.PullAlways,
						Env:             worker.Env,
						VolumeMounts:    worker.VolumeMounts,
						Resources:       worker.Resources,
						SecurityContext: workerContainerSecurity(worker.ReadsAnyOwner),
					}},
					Volumes: worker.Volumes,
				},
			},
		},
	}
	if worker.DeadlineSeconds > 0 {
		deadline := worker.DeadlineSeconds
		job.Spec.ActiveDeadlineSeconds = &deadline
	}
	return job
}

// workerContainerSecurity runs the worker as root without capabilities or privilege escalation: root, so it
// owns the staging volume whatever fsGroup support its CSI driver has. A worker that reads files of any
// owner keeps CAP_DAC_OVERRIDE: CAP_DAC_READ_SEARCH would do, but Pod Security's baseline level refuses
// it, and the volume it reads is mounted read-only.
func workerContainerSecurity(readsAnyOwner bool) *corev1.SecurityContext {
	security := &corev1.SecurityContext{
		RunAsUser:                new(int64(0)),
		RunAsNonRoot:             new(false),
		AllowPrivilegeEscalation: new(false),
		Capabilities:             &corev1.Capabilities{Drop: []corev1.Capability{"ALL"}},
	}
	if readsAnyOwner {
		security.Capabilities.Add = []corev1.Capability{"DAC_OVERRIDE"}
	}
	return security
}

// waitForJob polls the Job instead of watching it: the apiserver closes every
// watch after its request timeout (30-60 min), which marked each long-running
// backup failed while it was still running. Poll errors are retried and counted
// on the wide event. With sizeLimitedVolume set, a pod evicted for exceeding it
// ends the wait with ErrStagingLimitExceeded.
func (c *Client) waitForJob(ctx context.Context, namespace, name, sizeLimitedVolume string) error {
	ticker := time.NewTicker(c.jobPollInterval)
	defer ticker.Stop()
	pollErrors, firstPollError := 0, error(nil)
	defer func() {
		if pollErrors > 0 {
			wideevent.FromContext(ctx).Int("workload.job_poll_errors", pollErrors).Err("workload.job_poll_error", firstPollError)
		}
	}()

	for {
		job, err := c.clientSet.BatchV1().Jobs(namespace).Get(ctx, name, metav1.GetOptions{})
		switch {
		case apierrors.IsNotFound(err):
			return fmt.Errorf("job %s/%s disappeared before completion", namespace, name)
		case err != nil:
			pollErrors++
			if firstPollError == nil {
				firstPollError = err
			}
		default:
			if done, err := c.jobEnded(ctx, job, sizeLimitedVolume); done {
				return err
			}
		}

		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

// jobEnded reports whether the run of the polled Job ended and with which error: the Job finished, or a
// pod of it was evicted for exceeding the sizeLimit of sizeLimitedVolume. A finished Job's attempts go on
// the wide event.
func (c *Client) jobEnded(ctx context.Context, job *batchv1.Job, sizeLimitedVolume string) (bool, error) {
	done, err := jobFinished(job)
	if done {
		// 2 is a run whose first pod failed and whose retry ran (workerBackoffLimit)
		wideevent.FromContext(ctx).Int("workload.attempts", int(job.Status.Failed+job.Status.Succeeded))
	}
	if done && err == nil {
		return true, nil
	}
	if evicted := c.sizeLimitEviction(ctx, job.Namespace, job.Name, sizeLimitedVolume); evicted != nil {
		return true, evicted
	}
	return done, err
}

// jobFinished reports whether the Job reached a final condition and, if it failed, why.
func jobFinished(job *batchv1.Job) (bool, error) {
	for _, condition := range job.Status.Conditions {
		if condition.Status != corev1.ConditionTrue {
			continue
		}
		switch condition.Type { //nolint:exhaustive // only the two final conditions end the wait
		case batchv1.JobComplete:
			return true, nil
		case batchv1.JobFailed:
			if condition.Reason == batchv1.JobReasonDeadlineExceeded && job.Spec.ActiveDeadlineSeconds != nil {
				deadline := time.Duration(*job.Spec.ActiveDeadlineSeconds) * time.Second
				return true, fmt.Errorf("job %s/%s %w of %s and was stopped", job.Namespace, job.Name, ErrJobDeadlineExceeded, deadline)
			}
			return true, fmt.Errorf("job %s/%s %w: %s", job.Namespace, job.Name, ErrJobFailed, condition.Message)
		}
	}
	return false, nil
}

// sizeLimitEviction returns ErrStagingLimitExceeded with the kubelet's message when a failed pod of the
// Job was evicted for exceeding the sizeLimit of volume. The message is free text; it is matched
// loosely, and a message that does not match counts as any other eviction. A failed pod list counts
// as no eviction: the next poll looks again.
func (c *Client) sizeLimitEviction(ctx context.Context, namespace, jobName, volume string) error {
	if volume == "" {
		return nil
	}
	pods, err := c.clientSet.CoreV1().Pods(namespace).List(ctx, metav1.ListOptions{LabelSelector: jobPodsSelector(jobName)})
	if err != nil {
		return nil //nolint:nilerr // the Job's own conditions still end the wait; the next poll looks again
	}
	for index := range pods.Items {
		status := &pods.Items[index].Status
		if status.Phase == corev1.PodFailed && status.Reason == "Evicted" && evictedForSizeLimit(status.Message, volume) {
			return fmt.Errorf("%w: %s", ErrStagingLimitExceeded, strings.TrimSpace(status.Message))
		}
	}
	return nil
}

// evictedForSizeLimit reports whether the kubelet's eviction message names the emptyDir volume, as in
// `Usage of EmptyDir volume "staging" exceeds the limit "1Gi".`
func evictedForSizeLimit(message, volume string) bool {
	lower := strings.ToLower(message)
	return strings.Contains(lower, "emptydir") && strings.Contains(lower, strconv.Quote(strings.ToLower(volume)))
}

// withFailedPodLogs appends the log tail of the Job's newest failed pod to err.
// Capture is best effort: if it fails, err comes back unchanged and the capture
// failure is recorded on the wide event.
func (c *Client) withFailedPodLogs(ctx context.Context, namespace, jobName string, err error) error {
	podName, logs, logError := c.failedPodLogs(ctx, namespace, jobName)
	if logError != nil {
		wideevent.FromContext(ctx).Err("workload.log_capture_error", logError)
		return err
	}
	return fmt.Errorf("%w\n\nlast log lines of pod %s:\n%s", err, podName, logs)
}

func (c *Client) failedPodLogs(ctx context.Context, namespace, jobName string) (podName, logs string, err error) {
	pods, err := c.clientSet.CoreV1().Pods(namespace).List(ctx, metav1.ListOptions{LabelSelector: jobPodsSelector(jobName)})
	if err != nil {
		return "", "", fmt.Errorf("listing pods: %w", err)
	}
	var newest *corev1.Pod
	for index := range pods.Items {
		pod := &pods.Items[index]
		if pod.Status.Phase == corev1.PodFailed && (newest == nil || newest.CreationTimestamp.Before(&pod.CreationTimestamp)) {
			newest = pod
		}
	}
	if newest == nil {
		return "", "", errors.New("no failed pod found")
	}

	tail := failedLogTailLines
	raw, err := c.clientSet.CoreV1().Pods(namespace).GetLogs(newest.Name, &corev1.PodLogOptions{Container: workerContainerName, TailLines: &tail}).DoRaw(ctx)
	if err != nil {
		return "", "", fmt.Errorf("getting logs of pod %s: %w", newest.Name, err)
	}
	return newest.Name, tailBytes(strings.TrimSpace(string(raw)), failedLogMaxBytes), nil
}

// tailBytes keeps at most the last limit bytes of text, starting at a line boundary.
func tailBytes(text string, limit int) string {
	if len(text) <= limit {
		return text
	}
	start := len(text) - limit
	if offset := strings.IndexByte(text[start-1:], '\n'); offset >= 0 {
		start += offset
	}
	return text[start:]
}

// RecordJobFailure writes a failed run's error onto its worker Job, where the run history reads it. It
// returns why the Job does not carry the error: it never existed (a run that failed before its Job), or
// the patch failed, recorded on the wide event.
func (c *Client) RecordJobFailure(ctx context.Context, namespace, name, message string) error {
	patch, err := json.Marshal(map[string]any{
		"metadata": map[string]any{"annotations": map[string]string{cryokubernetes.AnnotationRunError: message}},
	})
	if err == nil {
		_, err = c.clientSet.BatchV1().Jobs(namespace).Patch(ctx, name, types.MergePatchType, patch, metav1.PatchOptions{})
	}
	if err != nil && !apierrors.IsNotFound(err) {
		recordPatchError(ctx, "workload.run_error_record_error", namespace, err)
	}
	return err
}

// LimitWorkerJob sets the Job's deadline, counted from its start: a Job already past it fails at once
// (one second ends a running Job), the Job controller stops its pods and the Job stays as run history
// until its TTL. It is best effort: a failure is recorded on the wide event.
func (c *Client) LimitWorkerJob(ctx context.Context, namespace, name string, deadlineSeconds int64) {
	patch := fmt.Appendf(nil, `{"spec":{"activeDeadlineSeconds":%d}}`, deadlineSeconds)
	if _, err := c.clientSet.BatchV1().Jobs(namespace).Patch(ctx, name, types.MergePatchType, patch, metav1.PatchOptions{}); err != nil {
		recordPatchError(ctx, "workload.job_stop_error", namespace, err)
	}
}

// recordPatchError records a failed worker Job patch on the wide event; a refusal by RBAC also names
// the missing permission, which a chart upgrade grants.
func recordPatchError(ctx context.Context, key, namespace string, err error) {
	we := wideevent.FromContext(ctx).Err(key, err)
	if apierrors.IsForbidden(err) {
		we.String("workload.hint", "the controller's role lacks patch on batch/jobs in namespace "+namespace)
	}
}

// jobNameLabel is the label the Job controller sets on a Job's pods.
const jobNameLabel = "job-name"

// jobPodsSelector selects the pods of a Job.
func jobPodsSelector(jobName string) string {
	return jobNameLabel + "=" + jobName
}

// deleteJobPods removes the finished worker pods; the Job itself stays as run history until its TTL.
func (c *Client) deleteJobPods(ctx context.Context, namespace, jobName string) {
	err := c.clientSet.CoreV1().Pods(namespace).DeleteCollection(ctx, metav1.DeleteOptions{}, metav1.ListOptions{LabelSelector: jobPodsSelector(jobName)})
	if err != nil {
		wideevent.FromContext(ctx).Err("workload.pod_cleanup_error", err)
	}
}
