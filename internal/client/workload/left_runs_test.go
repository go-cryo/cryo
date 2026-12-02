package workload

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	fakediscovery "k8s.io/client-go/discovery/fake"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"
)

// workerJob is a worker Job of backup job ops/nightly; final is its final condition, none while it runs.
func workerJob(name string, final batchv1.JobConditionType, withDeadline bool, runError string) *batchv1.Job {
	job := &batchv1.Job{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "ops", Labels: map[string]string{
		"go-cryo.github.com/backup-job": "nightly", "go-cryo.github.com/backup-job-namespace": "ops",
	}}}
	if final != "" {
		job.Status.Conditions = []batchv1.JobCondition{{Type: final, Status: corev1.ConditionTrue}}
	}
	if withDeadline {
		job.Spec.ActiveDeadlineSeconds = new(int64(86400))
	}
	if runError != "" {
		job.Annotations = map[string]string{"go-cryo.github.com/run-error": runError}
	}
	return job
}

func jobPod(jobName string) *corev1.Pod {
	return &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: jobName + "-x", Namespace: "ops", Labels: map[string]string{"job-name": jobName}}}
}

func TestLeftRuns(t *testing.T) {
	objects := []runtime.Object{
		workerJob("running", "", true, ""),
		workerJob("running-v0", "", false, ""),
		workerJob("done-with-pods", batchv1.JobComplete, true, ""), jobPod("done-with-pods"),
		workerJob("failed-v0-with-pods", batchv1.JobFailed, false, ""), jobPod("failed-v0-with-pods"),
		workerJob("failed-unrecorded", batchv1.JobFailed, true, ""),
		workerJob("failed-recorded", batchv1.JobFailed, true, "pg_dump: connection refused"),
		workerJob("failed-v0", batchv1.JobFailed, false, ""), // its controller mailed it
		workerJob("done", batchv1.JobComplete, true, ""),
		&batchv1.Job{ObjectMeta: metav1.ObjectMeta{Name: "foreign", Namespace: "ops"}},
	}
	client := newTestClient(t, fake.NewClientset(objects...))

	left, err := client.LeftRuns(context.Background(), "ops")
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, run := range left {
		names = append(names, run.Name)
		if run.BackupJobName != "nightly" || run.Namespace != "ops" {
			t.Errorf("left run %+v, want it of ops/nightly", run)
		}
		if run.Running != (run.Name == "running" || run.Name == "running-v0") || run.HasDeadline == (run.Name == "running-v0" || run.Name == "failed-v0-with-pods") {
			t.Errorf("left run %+v: wrong Running or HasDeadline", run)
		}
	}
	slices.Sort(names)
	if want := []string{"done-with-pods", "failed-unrecorded", "failed-v0-with-pods", "running", "running-v0"}; !slices.Equal(names, want) {
		t.Errorf("left runs %v, want %v", names, want)
	}
}

func TestLimitWorkerJobSetsTheDeadline(t *testing.T) {
	clientSet := fake.NewClientset(workerJob("running-v0", "", false, ""))
	client := newTestClient(t, clientSet)

	client.LimitWorkerJob(context.Background(), "ops", "running-v0", 3600)

	job, err := clientSet.BatchV1().Jobs("ops").Get(context.Background(), "running-v0", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if deadline := job.Spec.ActiveDeadlineSeconds; deadline == nil || *deadline != 3600 {
		t.Errorf("activeDeadlineSeconds = %v, want 3600", deadline)
	}
}

func TestAbandonedSnapshotRunsWithoutTheSnapshotAPI(t *testing.T) {
	client, dynamicClient := newStorageClient(t, fake.NewClientset())
	dynamicClient.PrependReactor("list", "volumesnapshots", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, apierrors.NewNotFound(volumeSnapshotResource.GroupResource(), "")
	})

	runs, err := client.AbandonedSnapshotRuns(context.Background(), "ops", time.Now())
	if err != nil || len(runs) != 0 {
		t.Errorf("AbandonedSnapshotRuns = %v, %v; want none and no error in a cluster without VolumeSnapshots", runs, err)
	}
}

func TestAbandonedSnapshotRunsForbidden(t *testing.T) {
	client, dynamicClient := newStorageClient(t, fake.NewClientset())
	dynamicClient.PrependReactor("list", "volumesnapshots", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, apierrors.NewForbidden(volumeSnapshotResource.GroupResource(), "", errors.New("RBAC: access denied"))
	})

	_, err := client.AbandonedSnapshotRuns(context.Background(), "ops", time.Now())
	if !errors.Is(err, ErrSnapshotListForbidden) {
		t.Errorf("AbandonedSnapshotRuns error = %v, want ErrSnapshotListForbidden", err)
	}
}

func TestSnapshotAPIServed(t *testing.T) {
	served := &metav1.APIResourceList{
		GroupVersion: "snapshot.storage.k8s.io/v1",
		APIResources: []metav1.APIResource{{Name: "volumesnapshotclasses"}, {Name: "volumesnapshots"}},
	}
	classesOnly := &metav1.APIResourceList{GroupVersion: "snapshot.storage.k8s.io/v1", APIResources: []metav1.APIResource{{Name: "volumesnapshotclasses"}}}
	tests := []struct {
		name      string
		resources []*metav1.APIResourceList
		want      bool
	}{
		{name: "served", resources: []*metav1.APIResourceList{served}, want: true},
		{name: "group version not served", resources: nil, want: false},
		{name: "group version without volumesnapshots", resources: []*metav1.APIResourceList{classesOnly}, want: false},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			clientSet := fake.NewClientset()
			clientSet.Discovery().(*fakediscovery.FakeDiscovery).Resources = test.resources

			got, err := newTestClient(t, clientSet).SnapshotAPIServed()
			if err != nil || got != test.want {
				t.Errorf("SnapshotAPIServed = %v, %v; want %v, nil", got, err, test.want)
			}
		})
	}
}

func TestSnapshotAPIServedDiscoveryFailure(t *testing.T) {
	clientSet := fake.NewClientset()
	clientSet.PrependReactor("get", "resource", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, apierrors.NewServiceUnavailable("apiserver restarting")
	})

	if served, err := newTestClient(t, clientSet).SnapshotAPIServed(); err == nil || served {
		t.Errorf("SnapshotAPIServed = %v, %v; want the discovery failure", served, err)
	}
}
