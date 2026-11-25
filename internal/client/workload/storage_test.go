package workload

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	wideevent "github.com/govengers/wide-event-logger"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"
)

// newStorageClient answers VolumeSnapshots from a fake dynamic client seeded with snapshots.
func newStorageClient(t *testing.T, clientSet *fake.Clientset, snapshots ...runtime.Object) (*Client, *dynamicfake.FakeDynamicClient) {
	t.Helper()
	dynamicClient := dynamicfake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(),
		map[schema.GroupVersionResource]string{volumeSnapshotResource: "VolumeSnapshotList"}, snapshots...)
	client, err := New(&Options{
		ClientSet: clientSet, DynamicClient: dynamicClient,
		SnapshotPollInterval: time.Millisecond, SnapshotTimeout: 200 * time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	return client, dynamicClient
}

func volumeSnapshot(name string, created time.Time, ready bool) *unstructured.Unstructured {
	object := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "snapshot.storage.k8s.io/v1",
		"kind":       "VolumeSnapshot",
		"metadata": map[string]any{
			"name": name, "namespace": "ops",
			"labels": map[string]any{"go-cryo.github.com/backup-job": "volume"},
		},
		"status": map[string]any{"readyToUse": ready},
	}}
	object.SetCreationTimestamp(metav1.NewTime(created))
	return object
}

// eventContext is a context carrying a fresh wide event, for the best-effort paths that record on it.
func eventContext() (context.Context, *wideevent.Event) {
	event := wideevent.Begin(nil, "backup.run")
	return wideevent.NewContext(context.Background(), event), event
}

func workloadFields(event *wideevent.Event) map[string]any {
	fields, _ := event.FieldsMap()["workload"].(map[string]any)
	return fields
}

func TestCreateStagingClaim(t *testing.T) {
	clientSet := fake.NewClientset()
	client, _ := newStorageClient(t, clientSet)
	ctx := context.Background()

	if err := client.CreateStagingClaim(ctx, &StagingClaim{Namespace: "ops", Name: "run-staging", Size: "20Gi", StorageClassName: "fast"}); err != nil {
		t.Fatal(err)
	}
	claim, err := client.GetClaim(ctx, "ops", "run-staging")
	if err != nil {
		t.Fatal(err)
	}
	if claim.Labels["go-cryo.github.com/staging"] != "true" || claim.Spec.AccessModes[0] != corev1.ReadWriteOnce ||
		claim.Spec.Resources.Requests.Storage().String() != "20Gi" || claim.Spec.StorageClassName == nil || *claim.Spec.StorageClassName != "fast" {
		t.Errorf("staging claim %+v, want a labelled 20Gi ReadWriteOnce PVC of class fast", claim)
	}

	if err := client.CreateStagingClaim(ctx, &StagingClaim{Namespace: "ops", Name: "default-class", Size: "1Gi"}); err != nil {
		t.Fatal(err)
	}
	claim, err = client.GetClaim(ctx, "ops", "default-class")
	if err != nil {
		t.Fatal(err)
	}
	if claim.Spec.StorageClassName != nil {
		t.Errorf("storage class %q, want none so the cluster default applies", *claim.Spec.StorageClassName)
	}
	if err := client.CreateStagingClaim(ctx, &StagingClaim{Namespace: "ops", Name: "bad", Size: "lots"}); err == nil || !strings.Contains(err.Error(), `"lots"`) {
		t.Errorf("CreateStagingClaim with a bad size = %v, want the size named", err)
	}
	if err := client.CreateStagingClaim(ctx, &StagingClaim{Namespace: "ops", Name: "run-staging", Size: "1Gi"}); err == nil {
		t.Error("CreateStagingClaim of an existing name = nil, want the conflict")
	}
	if _, err := client.GetClaim(ctx, "ops", "gone"); !apierrors.IsNotFound(err) || !strings.Contains(err.Error(), "ops/gone") {
		t.Errorf("GetClaim of a missing PVC = %v, want it named", err)
	}
}

func TestDeleteClaimIsBestEffort(t *testing.T) {
	clientSet := fake.NewClientset(&corev1.PersistentVolumeClaim{ObjectMeta: metav1.ObjectMeta{Name: "run-staging", Namespace: "ops"}})
	client, _ := newStorageClient(t, clientSet)

	ctx, event := eventContext()
	client.DeleteClaim(ctx, "ops", "run-staging")
	if _, err := client.GetClaim(ctx, "ops", "run-staging"); err == nil {
		t.Error("the staging PVC is still there")
	}
	if fields := workloadFields(event); fields["claim_cleanup_error"] != nil {
		t.Errorf("event %v records an error for a clean delete", fields)
	}

	client.DeleteClaim(ctx, "ops", "run-staging") // already gone, as for a run seen through after a restart
	if fields := workloadFields(event); fields["claim_cleanup_error"] != nil {
		t.Errorf("event %v records an error for a PVC that is gone", fields)
	}

	clientSet.PrependReactor("delete", "persistentvolumeclaims", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, errors.New("etcd timeout")
	})
	client.DeleteClaim(ctx, "ops", "run-staging")
	if fields := workloadFields(event); fields["claim_cleanup_error"] == nil {
		t.Errorf("event %v, want the failed cleanup recorded", fields)
	}
}

func TestCreateSnapshotClaim(t *testing.T) {
	clientSet := fake.NewClientset()
	client, _ := newStorageClient(t, clientSet)
	class := "ceph-fs"
	ctx := context.Background()

	err := client.CreateSnapshotClaim(ctx, &SnapshotClaim{
		Namespace: "ops", Name: "run-source", BackupJobName: "volume", SnapshotName: "run-snap",
		AccessMode: corev1.ReadOnlyMany, Size: resource.MustParse("5Gi"), StorageClassName: &class,
	})
	if err != nil {
		t.Fatal(err)
	}
	claim, err := client.GetClaim(ctx, "ops", "run-source")
	if err != nil {
		t.Fatal(err)
	}
	if claim.Labels["go-cryo.github.com/backup-job"] != "volume" || claim.Labels["go-cryo.github.com/backup-job-namespace"] != "ops" {
		t.Errorf("snapshot claim labels %v, want the backup job's", claim.Labels)
	}
	source := claim.Spec.DataSource
	if source == nil || source.Kind != "VolumeSnapshot" || source.Name != "run-snap" || *source.APIGroup != "snapshot.storage.k8s.io" ||
		claim.Spec.AccessModes[0] != corev1.ReadOnlyMany || claim.Spec.Resources.Requests.Storage().String() != "5Gi" || *claim.Spec.StorageClassName != class {
		t.Errorf("snapshot claim %+v, want a 5Gi ReadOnlyMany PVC restored from run-snap", claim.Spec)
	}
	if err := client.CreateSnapshotClaim(ctx, &SnapshotClaim{Namespace: "ops", Name: "run-source", Size: resource.MustParse("1Gi")}); err == nil {
		t.Error("CreateSnapshotClaim of an existing name = nil, want the conflict")
	}
}

func TestCreateVolumeSnapshot(t *testing.T) {
	client, dynamicClient := newStorageClient(t, fake.NewClientset())
	ctx := context.Background()

	if err := client.CreateVolumeSnapshot(ctx, &VolumeSnapshot{Namespace: "ops", Name: "run-snap", ClaimName: "data", ClassName: "csi-snap", BackupJobName: "volume"}); err != nil {
		t.Fatal(err)
	}
	created, err := dynamicClient.Resource(volumeSnapshotResource).Namespace("ops").Get(ctx, "run-snap", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	claim, _, _ := unstructured.NestedString(created.Object, "spec", "source", "persistentVolumeClaimName")
	class, _, _ := unstructured.NestedString(created.Object, "spec", "volumeSnapshotClassName")
	if claim != "data" || class != "csi-snap" || created.GetLabels()["go-cryo.github.com/backup-job"] != "volume" {
		t.Errorf("volume snapshot %v, want the source PVC, the class and the job label", created.Object)
	}

	if err := client.CreateVolumeSnapshot(ctx, &VolumeSnapshot{Namespace: "ops", Name: "default-class", ClaimName: "data"}); err != nil {
		t.Fatal(err)
	}
	created, err = dynamicClient.Resource(volumeSnapshotResource).Namespace("ops").Get(ctx, "default-class", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if _, found, _ := unstructured.NestedString(created.Object, "spec", "volumeSnapshotClassName"); found {
		t.Error("a snapshot without a class names one, want the default class to apply")
	}
	if err := client.CreateVolumeSnapshot(ctx, &VolumeSnapshot{Namespace: "ops", Name: "run-snap", ClaimName: "data"}); err == nil {
		t.Error("CreateVolumeSnapshot of an existing name = nil, want the conflict")
	}
}

func TestWaitForVolumeSnapshot(t *testing.T) {
	now := time.Now()
	t.Run("ready", func(t *testing.T) {
		client, _ := newStorageClient(t, fake.NewClientset(), volumeSnapshot("snap", now, true))
		if err := client.WaitForVolumeSnapshot(context.Background(), "ops", "snap"); err != nil {
			t.Fatalf("WaitForVolumeSnapshot = %v, want nil", err)
		}
	})
	t.Run("becomes ready after read errors", func(t *testing.T) {
		client, dynamicClient := newStorageClient(t, fake.NewClientset(), volumeSnapshot("snap", now, true))
		failures := 2
		dynamicClient.PrependReactor("get", "volumesnapshots", func(k8stesting.Action) (bool, runtime.Object, error) {
			if failures > 0 {
				failures--
				return true, nil, errors.New("etcdserver: request timed out")
			}
			return false, nil, nil
		})
		ctx, event := eventContext()
		if err := client.WaitForVolumeSnapshot(ctx, "ops", "snap"); err != nil {
			t.Fatalf("WaitForVolumeSnapshot = %v, want nil after transient errors", err)
		}
		fields := workloadFields(event)
		if fields["snapshot"] != "ops/snap" || fields["snapshot_result"] != "succeeded" || fields["snapshot_poll_errors"] != 2 ||
			fields["snapshot_poll_error"] != "etcdserver: request timed out" {
			t.Errorf("workload fields %v, want the snapshot, its result and the two read errors", fields)
		}
		if _, timed := fields["snapshot_wait_duration"].(time.Duration); !timed {
			t.Errorf("workload.snapshot_wait_duration = %v, want a duration", fields["snapshot_wait_duration"])
		}
	})
	t.Run("a readyToUse that is no bool is recorded", func(t *testing.T) {
		snapshot := volumeSnapshot("snap", now, false)
		snapshot.Object["status"] = map[string]any{"readyToUse": "true"}
		client, _ := newStorageClient(t, fake.NewClientset(), snapshot)
		ctx, event := eventContext()
		if err := client.WaitForVolumeSnapshot(ctx, "ops", "snap"); !errors.Is(err, ErrSnapshotTimeout) {
			t.Fatalf("WaitForVolumeSnapshot = %v, want a timeout", err)
		}
		if fields := workloadFields(event); fields["snapshot_status_error"] == nil {
			t.Errorf("workload fields %v, want the status type error", fields)
		}
	})
	t.Run("never ready times out", func(t *testing.T) {
		client, _ := newStorageClient(t, fake.NewClientset(), volumeSnapshot("snap", now, false))
		if err := client.WaitForVolumeSnapshot(context.Background(), "ops", "snap"); !errors.Is(err, ErrSnapshotTimeout) {
			t.Fatalf("WaitForVolumeSnapshot = %v, want a timeout", err)
		}
	})
	t.Run("cancelled", func(t *testing.T) {
		client, _ := newStorageClient(t, fake.NewClientset(), volumeSnapshot("snap", now, false))
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		if err := client.WaitForVolumeSnapshot(ctx, "ops", "snap"); !errors.Is(err, context.Canceled) {
			t.Fatalf("WaitForVolumeSnapshot = %v, want context.Canceled", err)
		}
	})
}

func TestPruneVolumeSnapshotsKeepsTheNewest(t *testing.T) {
	now := time.Now()
	client, dynamicClient := newStorageClient(t, fake.NewClientset(),
		volumeSnapshot("oldest", now.Add(-3*time.Hour), true),
		volumeSnapshot("newest", now, true),
		volumeSnapshot("middle", now.Add(-time.Hour), true),
	)
	ctx, event := eventContext()

	client.PruneVolumeSnapshots(ctx, "ops", "volume", 2)

	list, err := dynamicClient.Resource(volumeSnapshotResource).Namespace("ops").List(context.Background(), metav1.ListOptions{})
	if err != nil {
		t.Fatal(err)
	}
	var kept []string
	for _, item := range list.Items {
		kept = append(kept, item.GetName())
	}
	if len(kept) != 2 || strings.Contains(strings.Join(kept, ","), "oldest") {
		t.Errorf("kept %v, want newest and middle", kept)
	}
	if got := workloadFields(event)["snapshots_pruned"]; got != 1 {
		t.Errorf("workload.snapshots_pruned = %v, want 1", got)
	}

	client.PruneVolumeSnapshots(ctx, "ops", "volume", 5) // fewer than keep: nothing to do
	if got := workloadFields(event)["snapshots_pruned"]; got != 1 {
		t.Errorf("workload.snapshots_pruned = %v after a no-op prune, want it unchanged", got)
	}
}

func TestPruneVolumeSnapshotsRecordsFailures(t *testing.T) {
	now := time.Now()
	client, dynamicClient := newStorageClient(t, fake.NewClientset(), volumeSnapshot("old", now.Add(-time.Hour), true), volumeSnapshot("new", now, true))
	dynamicClient.PrependReactor("delete", "volumesnapshots", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, errors.New("forbidden")
	})
	ctx, event := eventContext()
	client.PruneVolumeSnapshots(ctx, "ops", "volume", 1)
	if fields := workloadFields(event); fields["snapshot_prune_failures"] != 1 || fields["snapshot_prune_error"] == nil {
		t.Errorf("event %v, want one failure and its error", fields)
	}

	dynamicClient.PrependReactor("list", "volumesnapshots", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, errors.New("list refused")
	})
	ctx, event = eventContext()
	client.PruneVolumeSnapshots(ctx, "ops", "volume", 1)
	if fields := workloadFields(event); fields["snapshot_prune_error"] == nil {
		t.Errorf("event %v, want the failed list recorded", fields)
	}
}
