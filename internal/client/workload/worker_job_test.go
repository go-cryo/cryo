package workload

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	wideevent "github.com/govengers/wide-event-logger"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"
)

func jobWithCondition(conditionType batchv1.JobConditionType, message string) *batchv1.Job {
	return &batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: "run", Namespace: "ops"},
		Status: batchv1.JobStatus{Conditions: []batchv1.JobCondition{
			{Type: conditionType, Status: corev1.ConditionTrue, Message: message},
		}},
	}
}

// newTestClient polls every millisecond against fake clients.
func newTestClient(t *testing.T, clientSet *fake.Clientset) *Client {
	t.Helper()
	client, err := New(&Options{
		ClientSet:            clientSet,
		DynamicClient:        dynamicfake.NewSimpleDynamicClient(runtime.NewScheme()),
		JobPollInterval:      time.Millisecond,
		SnapshotPollInterval: time.Millisecond,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return client
}

func TestWaitForJob(t *testing.T) {
	t.Run("complete", func(t *testing.T) {
		clientSet := fake.NewClientset(jobWithCondition(batchv1.JobComplete, ""))
		if err := newTestClient(t, clientSet).waitForJob(context.Background(), "ops", "run", ""); err != nil {
			t.Fatalf("want nil, got %v", err)
		}
	})

	t.Run("counts the attempts", func(t *testing.T) {
		job := jobWithCondition(batchv1.JobComplete, "")
		job.Status.Failed, job.Status.Succeeded = 1, 1
		event := wideevent.Begin(nil, "backup.run")
		ctx := wideevent.NewContext(context.Background(), event)
		if err := newTestClient(t, fake.NewClientset(job)).waitForJob(ctx, "ops", "run", ""); err != nil {
			t.Fatal(err)
		}
		if got := event.FieldsMap()["workload"].(map[string]any)["attempts"]; got != 2 {
			t.Errorf("workload.attempts = %v, want 2", got)
		}
	})

	t.Run("failed", func(t *testing.T) {
		clientSet := fake.NewClientset(jobWithCondition(batchv1.JobFailed, "BackoffLimitExceeded"))
		err := newTestClient(t, clientSet).waitForJob(context.Background(), "ops", "run", "")
		if !errors.Is(err, ErrJobFailed) || !strings.Contains(err.Error(), "BackoffLimitExceeded") {
			t.Fatalf("want ErrJobFailed with the Job controller's message, got %v", err)
		}
	})

	t.Run("past its deadline", func(t *testing.T) {
		job := jobWithCondition(batchv1.JobFailed, "Job was active longer than specified deadline")
		job.Status.Conditions[0].Reason = batchv1.JobReasonDeadlineExceeded
		deadline := int64(172800)
		job.Spec.ActiveDeadlineSeconds = &deadline
		err := newTestClient(t, fake.NewClientset(job)).waitForJob(context.Background(), "ops", "run", "")
		if err == nil || !strings.Contains(err.Error(), "ran longer than its deadline of 48h0m0s") {
			t.Fatalf("want the deadline named, got %v", err)
		}
	})

	t.Run("deleted", func(t *testing.T) {
		clientSet := fake.NewClientset()
		if err := newTestClient(t, clientSet).waitForJob(context.Background(), "ops", "run", ""); err == nil {
			t.Fatal("want error for a vanished job")
		}
	})

	t.Run("survives transient errors", func(t *testing.T) {
		clientSet := fake.NewClientset(jobWithCondition(batchv1.JobComplete, ""))
		failures := 3
		clientSet.PrependReactor("get", "jobs", func(k8stesting.Action) (bool, runtime.Object, error) {
			if failures > 0 {
				failures--
				return true, nil, errors.New("net/http: TLS handshake timeout")
			}
			return false, nil, nil
		})
		if err := newTestClient(t, clientSet).waitForJob(context.Background(), "ops", "run", ""); err != nil {
			t.Fatalf("want nil after transient errors, got %v", err)
		}
	})
}

func failedPod(name string, created time.Time) *corev1.Pod {
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:              name,
			Namespace:         "ops",
			Labels:            map[string]string{"job-name": "run"},
			CreationTimestamp: metav1.NewTime(created),
		},
		Status: corev1.PodStatus{Phase: corev1.PodFailed},
	}
}

func TestRunWorkerJobFailure(t *testing.T) {
	// The fake clientset has no Job controller: every created Job fails at once.
	failOnCreate := func(clientSet *fake.Clientset) {
		clientSet.PrependReactor("create", "jobs", func(action k8stesting.Action) (bool, runtime.Object, error) {
			job := action.(k8stesting.CreateAction).GetObject().(*batchv1.Job)
			job.Status.Conditions = []batchv1.JobCondition{
				{Type: batchv1.JobFailed, Status: corev1.ConditionTrue, Message: "BackoffLimitExceeded"},
			}
			return false, nil, nil
		})
	}

	t.Run("error carries logs of the newest failed pod", func(t *testing.T) {
		now := time.Now()
		clientSet := fake.NewClientset(failedPod("run-first", now.Add(-time.Minute)), failedPod("run-retry", now))
		failOnCreate(clientSet)

		err := newTestClient(t, clientSet).RunWorkerJob(context.Background(), &WorkerJob{
			Namespace: "ops", Name: "run", BackupJobName: "nightly", Image: "img", TTLSeconds: 60, DeadlineSeconds: 86400,
		})
		if !errors.Is(err, ErrJobFailed) || !strings.Contains(err.Error(), "pod run-retry") || !strings.Contains(err.Error(), "fake logs") {
			t.Fatalf("want job failure with the retry pod's logs, got %v", err)
		}

		job, getErr := clientSet.BatchV1().Jobs("ops").Get(context.Background(), "run", metav1.GetOptions{})
		if getErr != nil {
			t.Fatal(getErr)
		}
		if job.Spec.BackoffLimit == nil || *job.Spec.BackoffLimit != 1 {
			t.Errorf("BackoffLimit = %v, want 1", job.Spec.BackoffLimit)
		}
		if deadline := job.Spec.ActiveDeadlineSeconds; deadline == nil || *deadline != 86400 {
			t.Errorf("ActiveDeadlineSeconds = %v, want 24 h", deadline)
		}
	})

	t.Run("log capture failure keeps the original error", func(t *testing.T) {
		clientSet := fake.NewClientset()
		failOnCreate(clientSet)
		ctx, event := eventContext()

		err := newTestClient(t, clientSet).RunWorkerJob(ctx, &WorkerJob{Namespace: "ops", Name: "run", BackupJobName: "nightly", Image: "img", TTLSeconds: 60})
		if !errors.Is(err, ErrJobFailed) || strings.Contains(err.Error(), "logs") {
			t.Fatalf("want the job error without a log section, got %v", err)
		}
		fields := workloadFields(event)
		if fields["job"] != "ops/run" || fields["job_result"] != "failed" {
			t.Errorf("workload fields %v, want the job and its failed result", fields)
		}
		if _, timed := fields["job_wait_duration"].(time.Duration); !timed {
			t.Errorf("workload.job_wait_duration = %v, want a duration", fields["job_wait_duration"])
		}
	})
}

func TestTailBytes(t *testing.T) {
	tests := []struct {
		input string
		limit int
		want  string
	}{
		{"short", 10, "short"},
		{"aaaa\nbbbb\ncc", 6, "cc"},
		{"aaaa\nbbbb\ncc", 7, "bbbb\ncc"},
		{"aaaa\nbbbb\ncc", 8, "bbbb\ncc"},
		{"abcdefghij", 4, "ghij"},
	}
	for _, test := range tests {
		if got := tailBytes(test.input, test.limit); got != test.want {
			t.Errorf("tailBytes(%q, %d) = %q, want %q", test.input, test.limit, got, test.want)
		}
	}
}

// evictedPod is a failed worker pod of Job "run" the kubelet evicted with message.
func evictedPod(name, message string) *corev1.Pod {
	pod := failedPod(name, time.Now())
	pod.Status.Reason = "Evicted"
	pod.Status.Message = message
	return pod
}

// The kubelet's messages, as its eviction manager writes them.
const (
	stagingEvictionMessage = `Usage of EmptyDir volume "staging" exceeds the limit "1Gi". `
	drainEvictionMessage   = "The node was low on resource: ephemeral-storage. Threshold quantity: 1Gi, available: 512Mi. "
)

func TestRunWorkerJobFailsFastWhenTheStagingVolumeOverflows(t *testing.T) {
	clientSet := fake.NewClientset(evictedPod("run-first", stagingEvictionMessage))

	err := newTestClient(t, clientSet).RunWorkerJob(context.Background(), &WorkerJob{
		Namespace: "ops", Name: "run", BackupJobName: "nightly", Image: "img", SizeLimitedVolume: "staging",
	})

	if !errors.Is(err, ErrStagingLimitExceeded) || !strings.Contains(err.Error(), `EmptyDir volume "staging" exceeds the limit "1Gi"`) {
		t.Fatalf("RunWorkerJob = %v, want ErrStagingLimitExceeded with the kubelet's message", err)
	}
	if !strings.Contains(err.Error(), "fake logs") {
		t.Errorf("error %q lacks the log tail of the evicted pod", err)
	}
	job, getErr := clientSet.BatchV1().Jobs("ops").Get(context.Background(), "run", metav1.GetOptions{})
	if getErr != nil {
		t.Fatalf("the Job is gone, and with it the run history: %v", getErr)
	}
	if deadline := job.Spec.ActiveDeadlineSeconds; deadline == nil || *deadline != 1 {
		t.Errorf("activeDeadlineSeconds = %v, want 1 so the Job controller fails it and starts no retry", deadline)
	}
}

func TestRunWorkerJobRetriesAfterOtherEvictions(t *testing.T) {
	for name, pod := range map[string]*corev1.Pod{
		"node pressure":         evictedPod("run-first", drainEvictionMessage),
		"other volume":          evictedPod("run-first", `Usage of EmptyDir volume "cache" exceeds the limit "1Gi". `),
		"staging without limit": evictedPod("run-first", stagingEvictionMessage),
	} {
		t.Run(name, func(t *testing.T) {
			clientSet := fake.NewClientset(pod)
			polls := 0
			clientSet.PrependReactor("get", "jobs", func(k8stesting.Action) (bool, runtime.Object, error) {
				if polls++; polls < 3 {
					return false, nil, nil // still running: the Job controller started the retry pod
				}
				return true, jobWithCondition(batchv1.JobComplete, ""), nil
			})
			volume := "staging"
			if name == "staging without limit" {
				volume = "" // a PVC-staged run has no size-limited volume
			}

			err := newTestClient(t, clientSet).RunWorkerJob(context.Background(), &WorkerJob{
				Namespace: "ops", Name: "run", BackupJobName: "nightly", Image: "img", SizeLimitedVolume: volume,
			})
			if err != nil {
				t.Fatalf("RunWorkerJob = %v, want the retry to complete the run", err)
			}
			for _, action := range clientSet.Actions() {
				if action.GetVerb() == "patch" && action.GetResource().Resource == "jobs" {
					t.Error("the Job was stopped, which ends its retry")
				}
			}
		})
	}
}

func TestRecordJobFailure(t *testing.T) {
	clientSet := fake.NewClientset(jobWithCondition(batchv1.JobFailed, "DeadlineExceeded"))
	client := newTestClient(t, clientSet)

	if err := client.RecordJobFailure(context.Background(), "ops", "run", "staging volume exceeded sizeLimit 1Gi"); err != nil {
		t.Errorf("RecordJobFailure on the Job = %v", err)
	}
	if err := client.RecordJobFailure(context.Background(), "ops", "never-created", "resolving repository: not found"); !apierrors.IsNotFound(err) {
		t.Errorf("RecordJobFailure without a Job = %v, want NotFound", err)
	}

	job, err := clientSet.BatchV1().Jobs("ops").Get(context.Background(), "run", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if got := job.Annotations["go-cryo.github.com/run-error"]; got != "staging volume exceeded sizeLimit 1Gi" {
		t.Errorf("run error annotation = %q", got)
	}
}

func TestWorkerPodsRunAsRootWithoutPrivileges(t *testing.T) {
	for _, readsAnyOwner := range []bool{false, true} {
		pod := newWorkerJob(&WorkerJob{Namespace: "ops", Name: "run", ReadsAnyOwner: readsAnyOwner}).Spec.Template.Spec
		container := pod.Containers[0].SecurityContext
		if pod.AutomountServiceAccountToken == nil || *pod.AutomountServiceAccountToken {
			t.Errorf("readsAnyOwner %v: the service account token is mounted", readsAnyOwner)
		}
		if pod.SecurityContext.SeccompProfile == nil || pod.SecurityContext.SeccompProfile.Type != corev1.SeccompProfileTypeRuntimeDefault {
			t.Errorf("readsAnyOwner %v: seccomp profile %+v, want RuntimeDefault", readsAnyOwner, pod.SecurityContext.SeccompProfile)
		}
		if *container.RunAsUser != 0 || *container.RunAsNonRoot || *container.AllowPrivilegeEscalation || !slices.Equal(container.Capabilities.Drop, []corev1.Capability{"ALL"}) {
			t.Errorf("readsAnyOwner %v: container security %+v, want root without escalation and every capability dropped", readsAnyOwner, container)
		}
		// CHOWN, FOWNER and the rest stay dropped: only the reader of foreign files keeps one capability.
		wantAdded := []corev1.Capability(nil)
		if readsAnyOwner {
			wantAdded = []corev1.Capability{"DAC_OVERRIDE"}
		}
		if !slices.Equal(container.Capabilities.Add, wantAdded) {
			t.Errorf("readsAnyOwner %v: added capabilities %v, want %v", readsAnyOwner, container.Capabilities.Add, wantAdded)
		}
	}
}
