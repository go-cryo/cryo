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
	backupRuns.ClearActive("default", "my-backup")

	got := backupRuns.GetActive("default", "my-backup")
	if got != nil {
		t.Errorf("expected nil after ClearActive, got %v", got)
	}
}

func TestBackupRunRepositoryClearActiveNonexistent(t *testing.T) {
	backupRuns := newTestBackupRuns(t)

	// Should not panic
	backupRuns.ClearActive("default", "nonexistent")
}

func TestBackupRunRepositoryOverwriteActive(t *testing.T) {
	backupRuns := newTestBackupRuns(t)

	firstRun := &model.BackupRun{
		JobName:   "my-backup",
		Namespace: "default",
		Name:      "my-backup-11111",
		Status:    model.BackupRunStatusRunning,
	}
	secondRun := &model.BackupRun{
		JobName:   "my-backup",
		Namespace: "default",
		Name:      "my-backup-22222",
		Status:    model.BackupRunStatusRunning,
	}

	backupRuns.SetActive(firstRun)
	backupRuns.SetActive(secondRun)

	got := backupRuns.GetActive("default", "my-backup")
	if got == nil {
		t.Fatal("expected active run, got nil")
	}
	if got.Name != "my-backup-22222" {
		t.Errorf("Name = %q, want %q (should be overwritten)", got.Name, "my-backup-22222")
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
	runs.ClearActive("ops", "nightly")
	runs.ClearActive("ops", "nightly") // nothing active: nothing to report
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
	runs.ClearActive("ops", "nightly")
	failed.Annotations = nil
	if _, err := clientSet.BatchV1().Jobs("ops").Update(ctx, failed, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	if got, message := status(); got != model.BackupRunStatusFailed || message != "Job has reached the specified backoff limit" {
		t.Errorf("a run no longer active without a recorded error = %s %q, want Failed with the Job's reason", got, message)
	}
}
