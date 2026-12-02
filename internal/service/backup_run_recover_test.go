package service

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/go-cryo/cryo/internal/model"
	wideevent "github.com/govengers/wide-event-logger"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	fakediscovery "k8s.io/client-go/discovery/fake"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"
)

// leftJob stores the worker Job of run name of backup job ops/bucket as a controller before a restart
// left it: started at started, with final as its final condition (none: still running) and with or
// without the deadline v1 sets.
func (f *runFixture) leftJob(t *testing.T, name string, started time.Time, final batchv1.JobConditionType, withDeadline bool) {
	t.Helper()
	job := &batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "ops", Labels: map[string]string{
			"go-cryo.github.com/backup-job": "bucket", "go-cryo.github.com/backup-job-namespace": "ops",
		}},
		Status: batchv1.JobStatus{StartTime: new(metav1.NewTime(started))},
	}
	if final != "" {
		job.Status.Conditions = []batchv1.JobCondition{{Type: final, Status: corev1.ConditionTrue, Message: "BackoffLimitExceeded"}}
	}
	if withDeadline {
		job.Spec.ActiveDeadlineSeconds = new(model.DefaultJobDeadlineSeconds)
	}
	f.add(t, job)
}

func (f *runFixture) add(t *testing.T, objects ...runtime.Object) {
	t.Helper()
	for _, object := range objects {
		if err := f.clientSet.Tracker().Add(object); err != nil {
			t.Fatal(err)
		}
	}
}

// finishJob gives the worker Job its final condition, as the Job controller does.
func (f *runFixture) finishJob(t *testing.T, name string, final batchv1.JobConditionType) {
	t.Helper()
	job, err := f.clientSet.BatchV1().Jobs("ops").Get(context.Background(), name, metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	job.Status.Conditions = []batchv1.JobCondition{{Type: final, Status: corev1.ConditionTrue, Message: "BackoffLimitExceeded"}}
	if _, err := f.clientSet.BatchV1().Jobs("ops").UpdateStatus(context.Background(), job, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
}

func (f *runFixture) createBackupJob(t *testing.T, input *model.CreateBackupJobInput) *model.BackupJob {
	t.Helper()
	job, err := f.backupJobs.Create(context.Background(), input)
	if err != nil {
		t.Fatal(err)
	}
	return job
}

func eventually(t *testing.T, what string, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !condition() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(time.Millisecond)
	}
}

func claimExists(t *testing.T, fixture *runFixture, name string) bool {
	t.Helper()
	_, err := fixture.clientSet.CoreV1().PersistentVolumeClaims("ops").Get(context.Background(), name, metav1.GetOptions{})
	return err == nil
}

func TestRecoverAdoptsARunningWorkerJob(t *testing.T) {
	fixture := newRunFixture(t, batchv1.JobComplete)
	ctx := context.Background()
	job := fixture.createBackupJob(t, testJobInput)
	fixture.leftJob(t, "cryo-s3-bucket-1", time.Now().Add(-time.Hour), "", true)
	fixture.add(t, &corev1.PersistentVolumeClaim{ObjectMeta: metav1.ObjectMeta{Name: "cryo-s3-bucket-1-staging", Namespace: "ops"}})

	if err := fixture.service.recoverOnce(ctx, "ops"); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the adopted run active", func() bool {
		active := fixture.runs.GetActive("ops", "bucket")
		return active != nil && active.Name == "cryo-s3-bucket-1"
	})
	if _, err := fixture.service.Execute(ctx, job, "cryo-s3-bucket-2"); !errors.Is(err, model.ErrInProgress) {
		t.Fatalf("Execute beside the adopted run = %v, want ErrInProgress", err)
	}

	fixture.finishJob(t, "cryo-s3-bucket-1", batchv1.JobComplete)
	eventually(t, "the adopted run's end", func() bool { return fixture.runs.GetActive("ops", "bucket") == nil })
	eventually(t, "the staging PVC deleted", func() bool { return !claimExists(t, fixture, "cryo-s3-bucket-1-staging") })
	if _, err := fixture.clientSet.BatchV1().Jobs("ops").Get(ctx, "cryo-s3-bucket-2", metav1.GetOptions{}); err == nil {
		t.Error("a second worker Job ran beside the adopted run")
	}
	fields := fixture.events.last(t)
	if fields[wideevent.KeyName] != "backup.run" || fields["backup"].(map[string]any)["adopted"] != true || fields[wideevent.KeyOutcome] != wideevent.OutcomeSuccess {
		t.Errorf("event %v, want the adopted run's success", fields)
	}
	if got := len(fixture.failed()); got != 0 {
		t.Errorf("OnRunFailed got %d runs for a successful one", got)
	}
}

func TestRecoverReportsARunThatFailedWhileNoControllerWatched(t *testing.T) {
	fixture := newRunFixture(t, batchv1.JobComplete)
	ctx := context.Background()
	fixture.createBackupJob(t, testJobInput)
	fixture.leftJob(t, "cryo-s3-bucket-1", time.Now().Add(-time.Hour), batchv1.JobFailed, true)
	fixture.add(t, &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "cryo-s3-bucket-1-x", Namespace: "ops", Labels: map[string]string{"job-name": "cryo-s3-bucket-1"}},
		Status:     corev1.PodStatus{Phase: corev1.PodFailed},
	})

	if err := fixture.service.recoverOnce(ctx, "ops"); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the failure mail", func() bool { return len(fixture.failed()) == 1 })
	message := fixture.failed()[0].Message
	if !strings.Contains(message, "before a controller restart") || !strings.Contains(message, "BackoffLimitExceeded") || !strings.Contains(message, "last log lines") {
		t.Errorf("mailed error %q, want the Job's failure, the restart and the pod's log tail", message)
	}
	worker, err := fixture.clientSet.BatchV1().Jobs("ops").Get(ctx, "cryo-s3-bucket-1", metav1.GetOptions{})
	if err != nil || worker.Annotations["go-cryo.github.com/run-error"] != message {
		t.Errorf("run error on the Job = %v, %v; want the mailed error", worker.Annotations, err)
	}
	if pods, err := fixture.clientSet.CoreV1().Pods("ops").List(ctx, metav1.ListOptions{}); err != nil || len(pods.Items) != 0 {
		t.Errorf("pods left (%v), want the failed run's pods deleted", err)
	}

	// Seen through, the run is no left run on the next start: no second mail.
	if err := fixture.service.recoverOnce(ctx, "ops"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(20 * time.Millisecond)
	if got := len(fixture.failed()); got != 1 {
		t.Errorf("OnRunFailed got %d runs after a second start, want the one", got)
	}
}

func TestRecoverBoundsAWorkerJobWithoutDeadline(t *testing.T) {
	fixture := newRunFixture(t, batchv1.JobComplete)
	fixture.createBackupJob(t, testJobInput)
	fixture.leftJob(t, "cryo-s3-bucket-v0", time.Now().Add(-72*time.Hour), "", false) // stuck Pending since

	if err := fixture.service.recoverOnce(context.Background(), "ops"); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the deadline set", func() bool {
		worker, err := fixture.clientSet.BatchV1().Jobs("ops").Get(context.Background(), "cryo-s3-bucket-v0", metav1.GetOptions{})
		return err == nil && worker.Spec.ActiveDeadlineSeconds != nil && *worker.Spec.ActiveDeadlineSeconds == model.DefaultJobDeadlineSeconds
	})
	fixture.finishJob(t, "cryo-s3-bucket-v0", batchv1.JobFailed) // the Job controller stops it at once
	eventually(t, "the failure mail", func() bool { return len(fixture.failed()) == 1 })
}

func TestRecoverPrunesTheSnapshotsOfAPVCRunThatEndedWhileNoControllerWatched(t *testing.T) {
	fixture := newRunFixture(t, batchv1.JobComplete)
	fixture.createBackupJob(t, &model.CreateBackupJobInput{
		Name: "bucket", Namespace: "ops", Type: model.BackupJobTypePVC, Schedule: "40 3 * * *", RepositoryRef: "ops/nightly",
		PVC: &model.PVCConfig{ClaimName: "data", SnapshotRetention: 1},
	})
	for index, name := range []string{"cryo-pvc-bucket-0-snap", "cryo-pvc-bucket-1-snap"} {
		snapshot := &unstructured.Unstructured{Object: map[string]any{
			"apiVersion": "snapshot.storage.k8s.io/v1", "kind": "VolumeSnapshot",
			"metadata": map[string]any{
				"name": name, "namespace": "ops", "labels": map[string]any{"go-cryo.github.com/backup-job": "bucket"},
				"creationTimestamp": time.Now().Add(time.Duration(index) * time.Hour).UTC().Format(time.RFC3339),
			},
		}}
		if err := fixture.snapshots.Tracker().Add(snapshot); err != nil {
			t.Fatal(err)
		}
	}
	fixture.leftJob(t, "cryo-pvc-bucket-1", time.Now().Add(-time.Hour), batchv1.JobComplete, true)
	fixture.add(t,
		&corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "cryo-pvc-bucket-1-x", Namespace: "ops", Labels: map[string]string{"job-name": "cryo-pvc-bucket-1"}}},
		&corev1.PersistentVolumeClaim{ObjectMeta: metav1.ObjectMeta{Name: "cryo-pvc-bucket-1-tmp", Namespace: "ops"}},
	)

	if err := fixture.service.recoverOnce(context.Background(), "ops"); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the temporary PVC deleted", func() bool { return !claimExists(t, fixture, "cryo-pvc-bucket-1-tmp") })
	snapshots := fixture.snapshots.Resource(schema.GroupVersionResource{Group: "snapshot.storage.k8s.io", Version: "v1", Resource: "volumesnapshots"}).Namespace("ops")
	eventually(t, "the older snapshot pruned", func() bool {
		list, err := snapshots.List(context.Background(), metav1.ListOptions{})
		return err == nil && len(list.Items) == 1 && list.Items[0].GetName() == "cryo-pvc-bucket-1-snap"
	})
}

func TestExecuteSkipsBesideALiveWorkerJobItDoesNotHold(t *testing.T) {
	fixture := newRunFixture(t, batchv1.JobComplete)
	ctx := context.Background()
	fixture.leftJob(t, "cryo-s3-bucket-0", time.Now().Add(-time.Hour), "", true)

	if _, err := fixture.service.Execute(ctx, testS3Job, "cryo-s3-bucket-1"); !errors.Is(err, model.ErrInProgress) {
		t.Fatalf("Execute = %v, want ErrInProgress beside the live worker Job", err)
	}
	if _, err := fixture.clientSet.BatchV1().Jobs("ops").Get(ctx, "cryo-s3-bucket-1", metav1.GetOptions{}); err == nil {
		t.Error("a second worker Job was created")
	}
	if active := fixture.runs.GetActive("ops", "bucket"); active != nil {
		t.Errorf("active run after the skip: %+v", active)
	}
	if fields := fixture.events.only(t); fields["backup"].(map[string]any)["live_run"] != "cryo-s3-bucket-0" || fields[wideevent.KeyOutcome] != wideevent.OutcomeSuccess {
		t.Errorf("event %v, want the skip naming the live run", fields)
	}
}

func TestExecuteRunsBesideAWorkerJobPastItsDeadline(t *testing.T) {
	fixture := newRunFixture(t, batchv1.JobComplete)
	fixture.leftJob(t, "cryo-s3-bucket-v0", time.Now().Add(-72*time.Hour), "", false)

	if _, err := fixture.service.Execute(context.Background(), testS3Job, "cryo-s3-bucket-1"); err != nil {
		t.Fatalf("Execute = %v, want the run beside a Job stuck for three days", err)
	}
}

// snapshot stores the VolumeSnapshot of run runName of backup job ops/bucket, taken at created.
func (f *runFixture) snapshot(t *testing.T, runName string, created time.Time) {
	t.Helper()
	if err := f.snapshots.Tracker().Add(&unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "snapshot.storage.k8s.io/v1", "kind": "VolumeSnapshot",
		"metadata": map[string]any{
			"name": runName + "-snap", "namespace": "ops", "labels": map[string]any{"go-cryo.github.com/backup-job": "bucket"},
			"creationTimestamp": created.UTC().Format(time.RFC3339),
		},
	}}); err != nil {
		t.Fatal(err)
	}
}

// restoredClaim is the temporary PVC of run runName as cryo creates it: restored from the run's snapshot.
func restoredClaim(runName string) *corev1.PersistentVolumeClaim {
	return &corev1.PersistentVolumeClaim{
		ObjectMeta: metav1.ObjectMeta{Name: runName + "-tmp", Namespace: "ops"},
		Spec:       corev1.PersistentVolumeClaimSpec{DataSource: &corev1.TypedLocalObjectReference{Kind: "VolumeSnapshot", Name: runName + "-snap"}},
	}
}

// pvcDeletes counts the PVC deletes the fixture's clientset saw.
func (f *runFixture) pvcDeletes() int {
	deletes := 0
	for _, action := range f.clientSet.Actions() {
		if action.GetVerb() == "delete" && action.GetResource().Resource == "persistentvolumeclaims" {
			deletes++
		}
	}
	return deletes
}

func TestCleanupDeletesTheTemporaryPVCOfARunLostInItsSnapshotPhase(t *testing.T) {
	fixture := newRunFixture(t, batchv1.JobComplete)
	ctx := context.Background()
	now := time.Now()
	runs := map[string]string{
		"lost": "cryo-pvc-bucket-20261125-010000", "done": "cryo-pvc-bucket-20261125-000000",
		"fresh": "cryo-pvc-bucket-20261125-030000", "active": "cryo-pvc-bucket-20261125-020000",
	}
	fixture.snapshot(t, runs["lost"], now.Add(-2*time.Hour)) // no worker Job: lost before it
	fixture.snapshot(t, runs["done"], now.Add(-3*time.Hour))
	fixture.leftJob(t, runs["done"], now.Add(-3*time.Hour), batchv1.JobComplete, true)
	fixture.snapshot(t, runs["fresh"], now.Add(-time.Minute)) // a run restoring its snapshot right now
	fixture.snapshot(t, runs["active"], now.Add(-2*time.Hour))
	started := now.Add(-2 * time.Hour)
	fixture.runs.SetActive(&model.BackupRun{JobName: "bucket", Namespace: "ops", Name: runs["active"], StartTime: &started})
	for _, run := range runs {
		fixture.add(t, restoredClaim(run))
	}
	state := &cleanupState{cleaned: map[string]bool{}}

	fixture.service.cleanAbandonedClaims(ctx, "ops", state, now)
	fixture.service.cleanAbandonedClaims(ctx, "ops", state, now)

	for run, want := range map[string]bool{"lost": false, "done": true, "fresh": true, "active": true} {
		if got := claimExists(t, fixture, runs[run]+"-tmp"); got != want {
			t.Errorf("temporary PVC of run %s exists = %v, want %v", run, got, want)
		}
	}
	if fields := fixture.events.last(t); fields["backup"].(map[string]any)["abandoned_claims"] != 0 {
		t.Errorf("event %v, want nothing deleted by the second pass", fields)
	}
	if deletes := fixture.pvcDeletes(); deletes != 1 {
		t.Errorf("%d PVC deletes, want one: a run is cleaned once per process", deletes)
	}
}

// A labeled snapshot outside cryo's run names, or a PVC of the temporary name that was not restored from
// the run's snapshot, is not cryo's: the janitor deletes neither PVC.
func TestCleanupKeepsAPVCThatIsNotARunsTemporaryPVC(t *testing.T) {
	fixture := newRunFixture(t, batchv1.JobComplete)
	ctx := context.Background()
	now := time.Now()
	fixture.snapshot(t, "production", now.Add(-2*time.Hour)) // a copied label on a name of its own
	fixture.add(t, &corev1.PersistentVolumeClaim{ObjectMeta: metav1.ObjectMeta{Name: "production-tmp", Namespace: "ops"}})
	replaced := "cryo-pvc-bucket-20261125-010000"
	fixture.snapshot(t, replaced, now.Add(-2*time.Hour))
	fixture.add(t, &corev1.PersistentVolumeClaim{ // an application PVC that took the name
		ObjectMeta: metav1.ObjectMeta{Name: replaced + "-tmp", Namespace: "ops"},
		Spec:       corev1.PersistentVolumeClaimSpec{DataSource: &corev1.TypedLocalObjectReference{Kind: "VolumeSnapshot", Name: "app-golden"}},
	})

	fixture.service.cleanAbandonedClaims(ctx, "ops", &cleanupState{cleaned: map[string]bool{}}, now)

	if !claimExists(t, fixture, "production-tmp") || !claimExists(t, fixture, replaced+"-tmp") {
		t.Error("the janitor deleted a PVC cryo did not create")
	}
	if deletes := fixture.pvcDeletes(); deletes != 0 {
		t.Errorf("%d PVC deletes, want none", deletes)
	}
}

// A delete that failed is tried again on the next pass instead of leaking the volume clone.
func TestCleanupRetriesAFailedDelete(t *testing.T) {
	fixture := newRunFixture(t, batchv1.JobComplete)
	ctx := context.Background()
	now := time.Now()
	lost := "cryo-pvc-bucket-20261125-010000"
	fixture.snapshot(t, lost, now.Add(-2*time.Hour))
	fixture.add(t, restoredClaim(lost))
	failures := 1
	fixture.clientSet.PrependReactor("delete", "persistentvolumeclaims", func(k8stesting.Action) (bool, runtime.Object, error) {
		if failures > 0 {
			failures--
			return true, nil, apierrors.NewServiceUnavailable("etcd leader changed")
		}
		return false, nil, nil
	})
	state := &cleanupState{cleaned: map[string]bool{}}

	fixture.service.cleanAbandonedClaims(ctx, "ops", state, now)
	if fields := fixture.events.last(t); fields[wideevent.KeyOutcome] != wideevent.OutcomeFailure {
		t.Errorf("event %v, want the failed delete as the pass's failure", fields)
	}
	fixture.service.cleanAbandonedClaims(ctx, "ops", state, now)
	if claimExists(t, fixture, lost+"-tmp") {
		t.Error("the second pass did not delete the PVC whose first delete failed")
	}
}

// serveSnapshotAPI makes the discovery of clientSet answer snapshot.storage.k8s.io/v1 volumesnapshots as
// served or not served.
func serveSnapshotAPI(clientSet *fake.Clientset, served bool) {
	discovery := clientSet.Discovery().(*fakediscovery.FakeDiscovery)
	discovery.Resources = nil
	if served {
		discovery.Resources = []*metav1.APIResourceList{{
			GroupVersion: "snapshot.storage.k8s.io/v1",
			APIResources: []metav1.APIResource{{Name: "volumesnapshots", Namespaced: true, Kind: "VolumeSnapshot"}},
		}}
	}
}

// snapshotLists counts the VolumeSnapshot lists the fixture's dynamic client saw.
func (f *runFixture) snapshotLists() int {
	lists := 0
	for _, action := range f.snapshots.Actions() {
		if action.GetVerb() == "list" && action.GetResource().Resource == "volumesnapshots" {
			lists++
		}
	}
	return lists
}

// cleanupEvents returns the fields of the backup.cleanup events emitted so far.
func (f *runFixture) cleanupEvents() []map[string]any {
	f.events.mutex.Lock()
	defer f.events.mutex.Unlock()
	var events []map[string]any
	for _, event := range f.events.events {
		if fields := event.FieldsMap(); fields[wideevent.KeyName] == "backup.cleanup" {
			events = append(events, fields)
		}
	}
	return events
}

// A cluster without the VolumeSnapshot API has no pvc run to clean up: the janitor lists no
// VolumeSnapshots (a role without a volumesnapshots rule answers that list 403), records the skip once,
// not as a failure, and picks the cleanup up once the API is installed.
func TestCleanupSkipsWithoutTheSnapshotAPI(t *testing.T) {
	fixture := newRunFixture(t, batchv1.JobComplete)
	serveSnapshotAPI(fixture.clientSet, false)
	ctx := context.Background()
	now := time.Now()
	lost := "cryo-pvc-bucket-20261125-010000"
	fixture.snapshot(t, lost, now.Add(-2*time.Hour))
	fixture.add(t, restoredClaim(lost))
	state := &cleanupState{cleaned: map[string]bool{}}

	fixture.service.cleanAbandonedClaims(ctx, "ops", state, now)
	fixture.service.cleanAbandonedClaims(ctx, "ops", state, now)

	events := fixture.cleanupEvents()
	if len(events) != 1 {
		t.Fatalf("%d backup.cleanup events, want the skip recorded once: %v", len(events), events)
	}
	if events[0][wideevent.KeyOutcome] != wideevent.OutcomeSuccess || events[0]["backup"].(map[string]any)["cleanup_skipped"] != "snapshot_api_not_served" {
		t.Errorf("event %v, want a success that names the missing snapshot API", events[0])
	}
	if lists := fixture.snapshotLists(); lists != 0 {
		t.Errorf("%d VolumeSnapshot lists, want none without the API", lists)
	}

	serveSnapshotAPI(fixture.clientSet, true)
	fixture.service.cleanAbandonedClaims(ctx, "ops", state, now)
	if claimExists(t, fixture, lost+"-tmp") {
		t.Error("the janitor did not clean up once the snapshot API was served")
	}
}

// A served VolumeSnapshot API whose list the role forbids records a hint once instead of a failure on
// every pass, and the cleanup works once the permission is granted.
func TestCleanupHintsAtAForbiddenSnapshotList(t *testing.T) {
	fixture := newRunFixture(t, batchv1.JobComplete)
	ctx := context.Background()
	now := time.Now()
	lost := "cryo-pvc-bucket-20261125-010000"
	fixture.snapshot(t, lost, now.Add(-2*time.Hour))
	fixture.add(t, restoredClaim(lost))
	forbidden := true
	fixture.snapshots.PrependReactor("list", "volumesnapshots", func(k8stesting.Action) (bool, runtime.Object, error) {
		if forbidden {
			return true, nil, apierrors.NewForbidden(schema.GroupResource{Group: "snapshot.storage.k8s.io", Resource: "volumesnapshots"}, "", errors.New("RBAC: access denied"))
		}
		return false, nil, nil
	})
	state := &cleanupState{cleaned: map[string]bool{}}

	fixture.service.cleanAbandonedClaims(ctx, "ops", state, now)
	fixture.service.cleanAbandonedClaims(ctx, "ops", state, now)

	events := fixture.cleanupEvents()
	if len(events) != 1 {
		t.Fatalf("%d backup.cleanup events, want the hint recorded once: %v", len(events), events)
	}
	backup := events[0]["backup"].(map[string]any)
	if events[0][wideevent.KeyOutcome] != wideevent.OutcomeSuccess || backup["cleanup_skipped"] != "snapshot_list_forbidden" || backup["hint"] != snapshotListHint {
		t.Errorf("event %v, want a success with the missing permission as its hint", events[0])
	}

	forbidden = false
	fixture.service.cleanAbandonedClaims(ctx, "ops", state, now)
	if claimExists(t, fixture, lost+"-tmp") {
		t.Error("the janitor did not clean up once the list was allowed")
	}
}

// With the API served and the list allowed, every pass records its outcome and asks discovery only once.
func TestCleanupWithTheSnapshotAPIServedAndAllowed(t *testing.T) {
	fixture := newRunFixture(t, batchv1.JobComplete)
	ctx := context.Background()
	now := time.Now()
	state := &cleanupState{cleaned: map[string]bool{}}

	fixture.service.cleanAbandonedClaims(ctx, "ops", state, now)
	fixture.service.cleanAbandonedClaims(ctx, "ops", state, now)

	events := fixture.cleanupEvents()
	if len(events) != 2 {
		t.Fatalf("%d backup.cleanup events, want one per pass", len(events))
	}
	for _, event := range events {
		backup := event["backup"].(map[string]any)
		if _, skipped := backup["cleanup_skipped"]; skipped || event[wideevent.KeyOutcome] != wideevent.OutcomeSuccess || backup["abandoned_claims"] != 0 {
			t.Errorf("event %v, want a success without a skip", event)
		}
	}
	discoveries := 0
	for _, action := range fixture.clientSet.Actions() {
		if action.GetVerb() == "get" && action.GetResource().Resource == "resource" { // the fake discovery's action
			discoveries++
		}
	}
	if discoveries != 1 || fixture.snapshotLists() != 2 {
		t.Errorf("%d discoveries and %d VolumeSnapshot lists, want 1 and 2: a served API is not asked again", discoveries, fixture.snapshotLists())
	}
}

// A finished left run of the job does its bookkeeping without the job's slot: holding it, it freed the
// slot beside the newer run that still runs, and a trigger then started beside that run.
func TestRecoverKeepsTheSlotOfTheLiveRunBesideAFinishedOne(t *testing.T) {
	fixture := newRunFixture(t, batchv1.JobComplete)
	fixture.createBackupJob(t, testJobInput)
	fixture.leftJob(t, "cryo-s3-bucket-0", time.Now().Add(-2*time.Hour), batchv1.JobComplete, true)
	fixture.add(t, &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "cryo-s3-bucket-0-x", Namespace: "ops", Labels: map[string]string{"job-name": "cryo-s3-bucket-0"}}})
	fixture.leftJob(t, "cryo-s3-bucket-1", time.Now().Add(-time.Hour), "", true)

	if err := fixture.service.recoverOnce(context.Background(), "ops"); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the finished run seen through", func() bool {
		return fixture.events.emitted(func(fields map[string]any) bool {
			run, _ := fields["backup"].(map[string]any)
			return run["run"] == "cryo-s3-bucket-0"
		})
	})
	if active := fixture.runs.GetActive("ops", "bucket"); active == nil || active.Name != "cryo-s3-bucket-1" {
		t.Fatalf("active run %+v, want the live cryo-s3-bucket-1", active)
	}
	if fixture.runs.Claim(&model.BackupRun{JobName: "bucket", Namespace: "ops", Name: "cryo-s3-bucket-2"}) {
		t.Error("a trigger claimed the slot beside the live run")
	}
}

// A failed Job that carries its run error was mailed; when its pod cleanup failed, every start takes it up
// again, and then cleans up without a second mail.
func TestRecoverDoesNotMailARecordedFailureAgain(t *testing.T) {
	fixture := newRunFixture(t, batchv1.JobComplete)
	fixture.createBackupJob(t, testJobInput)
	fixture.leftJob(t, "cryo-s3-bucket-0", time.Now().Add(-time.Hour), batchv1.JobFailed, true)
	job, err := fixture.clientSet.BatchV1().Jobs("ops").Get(context.Background(), "cryo-s3-bucket-0", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	job.Annotations = map[string]string{"go-cryo.github.com/run-error": "pg_dump: connection refused"}
	if _, err := fixture.clientSet.BatchV1().Jobs("ops").Update(context.Background(), job, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	fixture.add(t, &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "cryo-s3-bucket-0-x", Namespace: "ops", Labels: map[string]string{"job-name": "cryo-s3-bucket-0"}}})

	if err := fixture.service.recoverOnce(context.Background(), "ops"); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the cleanup", func() bool {
		return fixture.events.emitted(func(fields map[string]any) bool {
			run, _ := fields["backup"].(map[string]any)
			return run["run"] == "cryo-s3-bucket-0" && run["cleanup_only"] == true
		})
	})
	if failed := fixture.failed(); len(failed) != 0 {
		t.Errorf("mailed %d failures, want none: the run error is on the Job", len(failed))
	}
}
