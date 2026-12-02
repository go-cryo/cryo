package service

import (
	"context"
	"testing"
	"time"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	cryokubernetes "github.com/go-cryo/cryo/internal/kubernetes"
	"github.com/go-cryo/cryo/internal/model"
)

// createWorkerJob stores a worker Job of the backup job ops/<jobName> that started at started and,
// with a final condition, ended.
func (r *testRepositories) createWorkerJob(t *testing.T, jobName, name string, started time.Time, final batchv1.JobConditionType) {
	t.Helper()
	worker := &batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "ops", Labels: map[string]string{
			cryokubernetes.LabelBackupJob: jobName, cryokubernetes.LabelBackupJobNamespace: "ops",
		}},
		Status: batchv1.JobStatus{StartTime: &metav1.Time{Time: started}},
	}
	if final != "" {
		worker.Status.Conditions = []batchv1.JobCondition{{Type: final, Status: corev1.ConditionTrue, LastTransitionTime: metav1.Time{Time: started.Add(time.Minute)}}}
	}
	if _, err := r.clientSet.BatchV1().Jobs("ops").Create(context.Background(), worker, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
}

func TestBackupJobLastRun(t *testing.T) {
	ctx := context.Background()
	earlier := time.Date(2026, 11, 24, 3, 40, 0, 0, time.UTC)
	later := earlier.Add(24 * time.Hour)
	other := &model.CreateBackupJobInput{
		Name: "database", Namespace: "ops", Type: model.BackupJobTypeS3, Schedule: "0 2 * * *", RepositoryRef: "ops/nightly",
		S3: &model.S3Config{Endpoint: "http://s3:9000", Bucket: "db"},
	}
	repositories := newTestRepositories(t)
	for _, input := range []*model.CreateBackupJobInput{testJobInput, other} {
		if _, err := repositories.backupJobs.Create(ctx, input); err != nil {
			t.Fatal(err)
		}
	}
	repositories.createWorkerJob(t, "bucket", "cryo-s3-bucket-earlier", earlier, batchv1.JobComplete)
	repositories.createWorkerJob(t, "bucket", "cryo-s3-bucket-later", later, batchv1.JobFailed)
	// a fresh service on the same cluster: a restart forgot every active run, the worker Jobs remain
	backupJobs := newTestBackupJobService(t, repositories, &fakeSchedule{}, &fakeRunner{})

	jobs, err := backupJobs.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	lastRuns := map[string]*model.BackupRun{}
	for _, job := range jobs {
		lastRuns[job.Name] = job.LastRun
	}
	if run := lastRuns["bucket"]; run == nil || run.Name != "cryo-s3-bucket-later" || run.Status != model.BackupRunStatusFailed {
		t.Errorf("last run of bucket = %+v, want the newest, failed one", run)
	}
	if run := lastRuns["database"]; run != nil {
		t.Errorf("last run of a job without runs = %+v, want none", run)
	}
	got, err := backupJobs.Get(ctx, "ops", "bucket")
	if err != nil {
		t.Fatal(err)
	}
	if got.LastRun == nil || got.LastRun.Name != "cryo-s3-bucket-later" {
		t.Errorf("Get: last run = %+v, want the newest", got.LastRun)
	}

	active := &model.BackupRun{JobName: "bucket", Namespace: "ops", Name: "cryo-s3-bucket-now", Status: model.BackupRunStatusRunning}
	repositories.backupRuns.SetActive(active)
	got, err = backupJobs.Get(ctx, "ops", "bucket")
	if err != nil {
		t.Fatal(err)
	}
	if got.LastRun != active {
		t.Errorf("last run while one runs = %+v, want the active one", got.LastRun)
	}
}

func TestLastRunCountsARunWithoutStartTimeAsTheNewest(t *testing.T) {
	started := time.Date(2026, 11, 24, 3, 40, 0, 0, time.UTC)
	finished := &model.BackupRun{Name: "finished", StartTime: &started}
	created := &model.BackupRun{Name: "created"}
	for _, runs := range [][]*model.BackupRun{{finished, created}, {created, finished}} {
		if got := lastRun(nil, runs); got != created {
			t.Errorf("lastRun(%v) = %v, want the run that has not started yet", runs, got)
		}
	}
	if got := lastRun(nil, nil); got != nil {
		t.Errorf("lastRun without runs = %v, want nil", got)
	}
}

func TestBackupJobRunsShowTheActiveRunUntilItsJobExists(t *testing.T) {
	ctx := context.Background()
	started := time.Date(2026, 11, 24, 3, 40, 0, 0, time.UTC)
	repositories := newTestRepositories(t)
	if _, err := repositories.backupJobs.Create(ctx, testJobInput); err != nil {
		t.Fatal(err)
	}
	repositories.createWorkerJob(t, "bucket", "cryo-s3-bucket-earlier", started.Add(-24*time.Hour), batchv1.JobComplete)
	backupJobs := newTestBackupJobService(t, repositories, &fakeSchedule{}, &fakeRunner{})
	active := &model.BackupRun{JobName: "bucket", Namespace: "ops", Name: "cryo-s3-bucket-now", Status: model.BackupRunStatusRunning, StartTime: &started}
	repositories.backupRuns.SetActive(active)

	runs, err := backupJobs.Runs(ctx, "ops", "bucket")
	if err != nil {
		t.Fatal(err)
	}
	if len(runs) != 2 || runs[0] != active {
		t.Fatalf("runs = %v, want the active run first, then the earlier one", runs)
	}

	repositories.createWorkerJob(t, "bucket", "cryo-s3-bucket-now", started, "")
	runs, err = backupJobs.Runs(ctx, "ops", "bucket")
	if err != nil {
		t.Fatal(err)
	}
	if len(runs) != 2 {
		t.Fatalf("runs = %v, want the active run once its Job exists, not twice", runs)
	}
}
