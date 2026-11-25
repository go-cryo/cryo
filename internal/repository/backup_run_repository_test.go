package repository

import (
	"slices"
	"testing"
	"time"

	cryokubernetes "github.com/go-cryo/cryo/internal/kubernetes"
	"github.com/go-cryo/cryo/internal/model"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
)

func TestBackupRunRepositorySetAndGetActive(t *testing.T) {
	backupRuns := newTestBackupRuns(t)

	run := &model.BackupRun{
		JobName:   "my-backup",
		Namespace: "default",
		Name:      "my-backup-12345",
		Status:    model.BackupRunStatusRunning,
	}

	backupRuns.SetActive(run)
	got := backupRuns.GetActive("default", "my-backup")
	if got == nil {
		t.Fatal("expected active run, got nil")
	}
	if got.Name != "my-backup-12345" {
		t.Errorf("Name = %q, want %q", got.Name, "my-backup-12345")
	}
	if got.Status != model.BackupRunStatusRunning {
		t.Errorf("Status = %q, want %q", got.Status, model.BackupRunStatusRunning)
	}
}

func TestBackupRunRepositoryGetActiveNotFound(t *testing.T) {
	backupRuns := newTestBackupRuns(t)

	got := backupRuns.GetActive("default", "nonexistent")
	if got != nil {
		t.Errorf("expected nil for nonexistent active run, got %v", got)
	}
}

func TestBackupRunRepositoryClearActive(t *testing.T) {
	backupRuns := newTestBackupRuns(t)

	run := &model.BackupRun{
		JobName:   "my-backup",
		Namespace: "default",
		Name:      "my-backup-12345",
		Status:    model.BackupRunStatusRunning,
	}

	backupRuns.SetActive(run)
	backupRuns.ClearActive("default", "my-backup", "my-backup-00000")
	if got := backupRuns.GetActive("default", "my-backup"); got != run {
		t.Errorf("ClearActive of another run cleared %v", run)
	}
	backupRuns.ClearActive("default", "my-backup", "my-backup-12345")

	got := backupRuns.GetActive("default", "my-backup")
	if got != nil {
		t.Errorf("expected nil after ClearActive, got %v", got)
	}
}

func TestBackupRunRepositoryClearActiveNonexistent(t *testing.T) {
	backupRuns := newTestBackupRuns(t)

	// Should not panic
	backupRuns.ClearActive("default", "nonexistent", "nonexistent-1")
}

func TestBackupRunRepositorySetActiveRefusesASecondRun(t *testing.T) {
	backupRuns := newTestBackupRuns(t)
	first := &model.BackupRun{JobName: "my-backup", Namespace: "default", Name: "my-backup-11111", Status: model.BackupRunStatusRunning}
	second := &model.BackupRun{JobName: "my-backup", Namespace: "default", Name: "my-backup-22222", Status: model.BackupRunStatusRunning}

	if !backupRuns.SetActive(first) {
		t.Fatal("SetActive of the first run = false")
	}
	if backupRuns.SetActive(second) {
		t.Error("SetActive of a second run while the first is active = true")
	}
	if got := backupRuns.GetActive("default", "my-backup"); got != first {
		t.Errorf("active run = %+v, want the first", got)
	}
	again := *first
	if backupRuns.SetActive(&again) {
		t.Error("SetActive of the same run name while it executes = true")
	}
	backupRuns.ClearActive("default", "my-backup", first.Name)
	if !backupRuns.SetActive(second) {
		t.Error("SetActive after the first run ended = false")
	}
}

func TestBackupRunRepositoryAClaimedRunIsTakenOverOnce(t *testing.T) {
	backupRuns := newTestBackupRuns(t)
	claimed := &model.BackupRun{JobName: "my-backup", Namespace: "default", Name: "my-backup-11111", Status: model.BackupRunStatusRunning}

	if !backupRuns.Claim(claimed) {
		t.Fatal("Claim without an active run = false")
	}
	sameSecond := *claimed // a second trigger in the same second names the same run
	if backupRuns.Claim(&sameSecond) {
		t.Error("Claim while a run is claimed = true")
	}
	execution := *claimed
	if !backupRuns.SetActive(&execution) || backupRuns.GetActive("default", "my-backup") != &execution {
		t.Error("the claimed run's execution did not take it over")
	}
	if backupRuns.SetActive(&sameSecond) {
		t.Error("a second execution of the claimed run started")
	}
}

func TestToBackupRunSucceeded(t *testing.T) {
	now := time.Now()
	startTime := metav1.NewTime(now.Add(-5 * time.Minute))
	endTime := metav1.NewTime(now)

	job := &batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "backup-job-12345",
			Namespace: "default",
			Labels: map[string]string{
				"go-cryo.github.com/backup-job": "my-backup",
			},
		},
		Status: batchv1.JobStatus{
			StartTime: &startTime,
			Conditions: []batchv1.JobCondition{
				{
					Type:               batchv1.JobComplete,
					Status:             corev1.ConditionTrue,
					LastTransitionTime: endTime,
				},
			},
		},
	}

	run := toBackupRun(job)
	if run.Status != model.BackupRunStatusSucceeded {
		t.Errorf("Status = %q, want %q", run.Status, model.BackupRunStatusSucceeded)
	}
	if run.JobName != "my-backup" {
		t.Errorf("JobName = %q, want %q", run.JobName, "my-backup")
	}
	if run.Namespace != "default" {
		t.Errorf("Namespace = %q, want %q", run.Namespace, "default")
	}
	if run.Name != "backup-job-12345" {
		t.Errorf("Name = %q, want %q", run.Name, "backup-job-12345")
	}
	if run.StartTime == nil {
		t.Fatal("StartTime should not be nil")
	}
	if run.EndTime == nil {
		t.Fatal("EndTime should not be nil")
	}
}

func TestToBackupRunFailed(t *testing.T) {
	now := time.Now()
	startTime := metav1.NewTime(now.Add(-5 * time.Minute))
	endTime := metav1.NewTime(now)

	job := &batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "backup-job-12345",
			Namespace: "default",
			Labels: map[string]string{
				"go-cryo.github.com/backup-job": "my-backup",
			},
		},
		Status: batchv1.JobStatus{
			StartTime: &startTime,
			Conditions: []batchv1.JobCondition{
				{
					Type:               batchv1.JobFailed,
					Status:             corev1.ConditionTrue,
					LastTransitionTime: endTime,
					Message:            "BackoffLimitExceeded",
				},
			},
		},
	}

	run := toBackupRun(job)
	if run.Status != model.BackupRunStatusFailed {
		t.Errorf("Status = %q, want %q", run.Status, model.BackupRunStatusFailed)
	}
	if run.Message != "BackoffLimitExceeded" {
		t.Errorf("Message = %q, want %q", run.Message, "BackoffLimitExceeded")
	}
	if run.EndTime == nil {
		t.Fatal("EndTime should not be nil for failed job")
	}

	job.Annotations = map[string]string{"go-cryo.github.com/run-error": "staging volume exceeded sizeLimit 1Gi: pod evicted"}
	if run := toBackupRun(job); run.Message != "staging volume exceeded sizeLimit 1Gi: pod evicted" {
		t.Errorf("Message = %q, want the controller's error from the Job annotation", run.Message)
	}
}

func TestToBackupRunRunning(t *testing.T) {
	now := time.Now()
	startTime := metav1.NewTime(now.Add(-1 * time.Minute))

	job := &batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "backup-job-12345",
			Namespace: "default",
			Labels: map[string]string{
				"go-cryo.github.com/backup-job": "my-backup",
			},
		},
		Status: batchv1.JobStatus{
			StartTime: &startTime,
		},
	}

	run := toBackupRun(job)
	if run.Status != model.BackupRunStatusRunning {
		t.Errorf("Status = %q, want %q", run.Status, model.BackupRunStatusRunning)
	}
	if run.StartTime == nil {
		t.Fatal("StartTime should not be nil")
	}
	if run.EndTime != nil {
		t.Errorf("EndTime should be nil for running job, got %v", run.EndTime)
	}
}

func TestToBackupRunNoStartTime(t *testing.T) {
	job := &batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "backup-job-12345",
			Namespace: "default",
			Labels: map[string]string{
				"go-cryo.github.com/backup-job": "my-backup",
			},
		},
		Status: batchv1.JobStatus{},
	}

	run := toBackupRun(job)
	if run.Status != model.BackupRunStatusRunning {
		t.Errorf("Status = %q, want %q", run.Status, model.BackupRunStatusRunning)
	}
	if run.StartTime != nil {
		t.Errorf("StartTime should be nil, got %v", run.StartTime)
	}
}

func newTestBackupRuns(t *testing.T) *BackupRunRepository {
	t.Helper()
	backupRuns, err := NewBackupRunRepository(&BackupRunRepositoryOptions{ClientSet: fake.NewClientset()})
	if err != nil {
		t.Fatalf("NewBackupRunRepository: %v", err)
	}
	return backupRuns
}

func TestBackupRunRepositoryReportsActiveRunChanges(t *testing.T) {
	var reported []string
	runs, err := NewBackupRunRepository(&BackupRunRepositoryOptions{
		ClientSet:      fake.NewClientset(),
		OnActiveChange: func(namespace, runName string) { reported = append(reported, namespace+"/"+runName) },
	})
	if err != nil {
		t.Fatal(err)
	}
	runs.SetActive(&model.BackupRun{JobName: "nightly", Namespace: "ops", Name: "cryo-pvc-nightly-1"})
	runs.ClearActive("ops", "nightly", "cryo-pvc-nightly-1")
	runs.ClearActive("ops", "nightly", "cryo-pvc-nightly-1") // nothing active: nothing to report
	if want := []string{"ops/cryo-pvc-nightly-1", "ops/cryo-pvc-nightly-1"}; !slices.Equal(reported, want) {
		t.Errorf("reported %v, want %v", reported, want)
	}
}

func TestBackupRunRepositoryHoldsAFailedRunUntilItsErrorIsRecorded(t *testing.T) {
	ctx := t.Context()
	clientSet := fake.NewClientset()
	runs, err := NewBackupRunRepository(&BackupRunRepositoryOptions{ClientSet: clientSet})
	if err != nil {
		t.Fatal(err)
	}
	failed := &batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: "cryo-s3-nightly-1", Namespace: "ops", Labels: map[string]string{
			cryokubernetes.LabelBackupJob: "nightly", cryokubernetes.LabelBackupJobNamespace: "ops",
		}},
		Status: batchv1.JobStatus{Conditions: []batchv1.JobCondition{{Type: batchv1.JobFailed, Status: corev1.ConditionTrue, Message: "Job has reached the specified backoff limit"}}},
	}
	if _, err := clientSet.BatchV1().Jobs("ops").Create(ctx, failed, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	status := func() (model.BackupRunStatus, string) {
		t.Helper()
		listed, err := runs.List(ctx, "ops", "nightly")
		if err != nil || len(listed) != 1 {
			t.Fatalf("List = %v, %v", listed, err)
		}
		return listed[0].Status, listed[0].Message
	}

	runs.SetActive(&model.BackupRun{JobName: "nightly", Namespace: "ops", Name: "cryo-s3-nightly-1"})
	if got, message := status(); got != model.BackupRunStatusRunning || message != "" {
		t.Errorf("an active run whose Job failed = %s %q, want Running until its error is recorded", got, message)
	}
	failed.Annotations = map[string]string{cryokubernetes.AnnotationRunError: "pg_dump: connection refused"}
	if _, err := clientSet.BatchV1().Jobs("ops").Update(ctx, failed, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	if got, message := status(); got != model.BackupRunStatusFailed || message != "pg_dump: connection refused" {
		t.Errorf("with its error recorded = %s %q, want Failed with the error", got, message)
	}
	runs.ClearActive("ops", "nightly", "cryo-s3-nightly-1")
	failed.Annotations = nil
	if _, err := clientSet.BatchV1().Jobs("ops").Update(ctx, failed, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	if got, message := status(); got != model.BackupRunStatusFailed || message != "Job has reached the specified backoff limit" {
		t.Errorf("a run no longer active without a recorded error = %s %q, want Failed with the Job's reason", got, message)
	}
}

func TestBackupRunRepositoryShowsKeptFailedRunsNoJobCarries(t *testing.T) {
	ctx := t.Context()
	clientSet := fake.NewClientset()
	runs, err := NewBackupRunRepository(&BackupRunRepositoryOptions{ClientSet: clientSet})
	if err != nil {
		t.Fatal(err)
	}
	labels := map[string]string{cryokubernetes.LabelBackupJob: "nightly", cryokubernetes.LabelBackupJobNamespace: "ops"}
	running := &batchv1.Job{ObjectMeta: metav1.ObjectMeta{Name: "cryo-s3-nightly-2", Namespace: "ops", Labels: labels}}
	if _, err := clientSet.BatchV1().Jobs("ops").Create(ctx, running, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}

	// A pvc run that failed in its snapshot phase has no Job at all
	runs.KeepFailed(&model.BackupRun{JobName: "volume", Namespace: "ops", Name: "cryo-pvc-volume-1", Status: model.BackupRunStatusFailed, Message: "snapshot not ready"})
	listed, err := runs.List(ctx, "ops", "volume")
	if err != nil || len(listed) != 1 || listed[0].Status != model.BackupRunStatusFailed || listed[0].Message != "snapshot not ready" {
		t.Errorf("List of the jobless run = %+v, %v", listed, err)
	}
	if listed, err := runs.List(ctx, "ops", "nightly"); err != nil || len(listed) != 1 || listed[0].Name != "cryo-s3-nightly-2" {
		t.Errorf("List of another job = %+v, %v, want only its own Job", listed, err)
	}
	if listed, err := runs.ListNamespace(ctx, "ops"); err != nil || len(listed) != 2 {
		t.Errorf("ListNamespace = %+v, %v, want the Job and the kept run", listed, err)
	}
	if listed, err := runs.ListNamespace(ctx, "other"); err != nil || len(listed) != 0 {
		t.Errorf("ListNamespace of another namespace = %+v, %v, want none", listed, err)
	}

	// A Job the controller could not annotate keeps running in Kubernetes; the kept run wins
	runs.KeepFailed(&model.BackupRun{JobName: "nightly", Namespace: "ops", Name: "cryo-s3-nightly-2", Status: model.BackupRunStatusFailed, Message: "staging volume exceeded sizeLimit 1Gi"})
	listed, err = runs.List(ctx, "ops", "nightly")
	if err != nil || len(listed) != 1 || listed[0].Status != model.BackupRunStatusFailed || listed[0].Message != "staging volume exceeded sizeLimit 1Gi" {
		t.Errorf("List with a kept run over its Job = %+v, want the kept run once", listed)
	}
}
