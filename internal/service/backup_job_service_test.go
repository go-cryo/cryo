package service

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-cryo/cryo/internal/model"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// fakeSchedule records the schedule changes.
type fakeSchedule struct {
	mutex   sync.Mutex
	changes []string
}

func (f *fakeSchedule) SyncJob(_ context.Context, namespace, name string) {
	f.record("sync " + namespace + "/" + name)
}

func (f *fakeSchedule) RemoveJob(namespace, name string) {
	f.record("remove " + namespace + "/" + name)
}

func (f *fakeSchedule) record(change string) {
	f.mutex.Lock()
	defer f.mutex.Unlock()
	f.changes = append(f.changes, change)
}

// fakeRunner hands every run name it executes to names.
type fakeRunner struct {
	names chan string
}

func (f *fakeRunner) Execute(_ context.Context, job *model.BackupJob, runName string) (*model.BackupRun, error) {
	f.names <- runName
	return &model.BackupRun{JobName: job.Name, Name: runName, Status: model.BackupRunStatusSucceeded}, nil
}

var testJobInput = &model.CreateBackupJobInput{
	Name: "bucket", Namespace: "ops", Type: model.BackupJobTypeS3, Schedule: "40 3 * * *", RepositoryRef: "ops/nightly",
	S3: &model.S3Config{Endpoint: "http://s3:9000", Bucket: "data"},
}

func newTestBackupJobService(t *testing.T, repositories *testRepositories, schedule jobSchedule, runner backupRunner) *BackupJobService {
	t.Helper()
	backupJobs, err := NewBackupJobService(&BackupJobServiceOptions{
		BackupJobs: repositories.backupJobs, Runs: repositories.backupRuns, Schedule: schedule, Runner: runner,
	})
	if err != nil {
		t.Fatal(err)
	}
	return backupJobs
}

func TestBackupJobServiceKeepsTheScheduleInStep(t *testing.T) {
	schedule := &fakeSchedule{}
	backupJobs := newTestBackupJobService(t, newTestRepositories(t), schedule, &fakeRunner{})
	ctx := context.Background()

	if _, err := backupJobs.Create(ctx, testJobInput); err != nil {
		t.Fatal(err)
	}
	suspend := true
	if _, err := backupJobs.Update(ctx, "ops", "bucket", &model.UpdateBackupJobInput{Suspend: &suspend}); err != nil {
		t.Fatal(err)
	}
	if err := backupJobs.Delete(ctx, "ops", "bucket"); err != nil {
		t.Fatal(err)
	}
	want := []string{"sync ops/bucket", "sync ops/bucket", "remove ops/bucket"}
	if !slices.Equal(schedule.changes, want) {
		t.Errorf("schedule changes %v, want %v", schedule.changes, want)
	}
	if _, err := backupJobs.Get(ctx, "ops", "bucket"); !errors.Is(err, model.ErrNotFound) {
		t.Errorf("Get after Delete = %v, want ErrNotFound", err)
	}
}

func TestBackupJobServiceTriggerAnswersTheRunItStarts(t *testing.T) {
	repositories := newTestRepositories(t)
	runner := &fakeRunner{names: make(chan string, 1)}
	backupJobs := newTestBackupJobService(t, repositories, &fakeSchedule{}, runner)
	if _, err := repositories.backupJobs.Create(context.Background(), testJobInput); err != nil {
		t.Fatal(err)
	}

	run, err := backupJobs.Trigger(context.Background(), "ops", "bucket")
	if err != nil {
		t.Fatal(err)
	}
	if run.Status != model.BackupRunStatusRunning || run.StartTime == nil || run.JobName != "bucket" {
		t.Errorf("triggered run %+v", run)
	}
	select {
	case executed := <-runner.names:
		if executed != run.Name {
			t.Errorf("executed run %q, Trigger answered %q", executed, run.Name)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the triggered run never started")
	}
	// The fake runner never ends the run, so it is still active: a second trigger is refused at once
	if _, err := backupJobs.Trigger(context.Background(), "ops", "bucket"); !errors.Is(err, model.ErrInProgress) {
		t.Errorf("Trigger while a run is active = %v, want ErrInProgress", err)
	}
	if _, err := backupJobs.Trigger(context.Background(), "ops", "gone"); !errors.Is(err, model.ErrNotFound) {
		t.Errorf("Trigger of an unknown job = %v, want ErrNotFound", err)
	}
}

func TestBackupJobServiceTriggeredRunNamesTheWorkerJob(t *testing.T) {
	fixture := newRunFixture(t, batchv1.JobComplete)
	backupJobs, err := NewBackupJobService(&BackupJobServiceOptions{
		BackupJobs: fixture.backupJobs, Runs: fixture.runs, Schedule: &fakeSchedule{}, Runner: fixture.service,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fixture.backupJobs.Create(context.Background(), testJobInput); err != nil {
		t.Fatal(err)
	}

	run, err := backupJobs.Trigger(context.Background(), "ops", "bucket")
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		_, err := fixture.clientSet.BatchV1().Jobs("ops").Get(context.Background(), run.Name, metav1.GetOptions{})
		if err == nil {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("no worker Job named %q: %v", run.Name, err)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestBackupJobServiceRefusesInvalidStaging(t *testing.T) {
	repositories := newTestRepositories(t)
	schedule := &fakeSchedule{}
	backupJobs := newTestBackupJobService(t, repositories, schedule, &fakeRunner{})
	input := *testJobInput
	input.S3 = &model.S3Config{Endpoint: "http://s3:9000", Bucket: "data", StagingVolume: model.StagingVolumeEmptyDir, StagingStorageClassName: "fast"}

	_, err := backupJobs.Create(context.Background(), &input)
	var fieldError *model.FieldError
	if !errors.As(err, &fieldError) || fieldError.Field != "s3.stagingStorageClassName" {
		t.Fatalf("Create = %v, want the FieldError for s3.stagingStorageClassName", err)
	}
	if _, err := backupJobs.Update(context.Background(), "ops", "bucket", &model.UpdateBackupJobInput{S3: input.S3}); !errors.As(err, &fieldError) {
		t.Fatalf("Update = %v, want a FieldError", err)
	}
	if jobs, err := repositories.backupJobs.List(context.Background()); err != nil || len(jobs) != 0 || len(schedule.changes) != 0 {
		t.Errorf("an invalid job was stored (%d) or scheduled (%v), or the list failed: %v", len(jobs), schedule.changes, err)
	}
}

func TestBackupJobServiceRefusesAScheduleCronCannotParse(t *testing.T) {
	backupJobs := newTestBackupJobService(t, newTestRepositories(t), &fakeSchedule{}, &fakeRunner{})
	ctx := context.Background()
	input := *testJobInput
	input.Schedule = "every night"
	var fieldError *model.FieldError
	if _, err := backupJobs.Create(ctx, &input); !errors.As(err, &fieldError) || fieldError.Field != "schedule" {
		t.Fatalf("Create with an invalid schedule = %v, want a FieldError on schedule", err)
	}
	if _, err := backupJobs.Create(ctx, testJobInput); err != nil {
		t.Fatal(err)
	}
	if _, err := backupJobs.Update(ctx, "ops", "bucket", &model.UpdateBackupJobInput{Schedule: "61 * * * *"}); !errors.As(err, &fieldError) || fieldError.Field != "schedule" {
		t.Fatalf("Update with an invalid schedule = %v, want a FieldError on schedule", err)
	}
	if _, err := backupJobs.Update(ctx, "ops", "bucket", &model.UpdateBackupJobInput{Schedule: "@daily"}); err != nil {
		t.Fatalf("Update with a descriptor schedule: %v", err)
	}
}

// nextRun follows the stored schedule at once, before the scheduler registered the change, and every read
// at one instant answers the same.
func TestBackupJobServiceNextRunComesFromTheStoredSchedule(t *testing.T) {
	now := time.Date(2026, 11, 25, 1, 0, 0, 0, time.Local)
	repositories := newTestRepositories(t)
	backupJobs, err := NewBackupJobService(&BackupJobServiceOptions{
		BackupJobs: repositories.backupJobs, Runs: repositories.backupRuns, Schedule: &fakeSchedule{}, Runner: &fakeRunner{},
		Now: func() time.Time { return now },
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	created, err := backupJobs.Create(ctx, testJobInput) // 40 3 * * *
	if err != nil {
		t.Fatal(err)
	}
	if want := time.Date(2026, 11, 25, 3, 40, 0, 0, time.Local); created.NextRun == nil || !created.NextRun.Equal(want) {
		t.Errorf("NextRun = %v, want %v", created.NextRun, want)
	}
	if _, err := backupJobs.Update(ctx, "ops", "bucket", &model.UpdateBackupJobInput{Schedule: "0 2 * * *"}); err != nil {
		t.Fatal(err)
	}
	read, err := backupJobs.Get(ctx, "ops", "bucket")
	if err != nil {
		t.Fatal(err)
	}
	if want := time.Date(2026, 11, 25, 2, 0, 0, 0, time.Local); read.NextRun == nil || !read.NextRun.Equal(want) {
		t.Errorf("NextRun after the schedule change = %v, want %v", read.NextRun, want)
	}
	suspend := true
	suspended, err := backupJobs.Update(ctx, "ops", "bucket", &model.UpdateBackupJobInput{Suspend: &suspend})
	if err != nil {
		t.Fatal(err)
	}
	if suspended.NextRun != nil {
		t.Errorf("NextRun of a suspended job = %v, want none", suspended.NextRun)
	}
}

func TestBackupJobServiceUpdateClearsOverrides(t *testing.T) {
	backupJobs := newTestBackupJobService(t, newTestRepositories(t), &fakeSchedule{}, &fakeRunner{})
	ctx := context.Background()
	input := *testJobInput
	deadline := int64(3600)
	input.Image, input.DeadlineSeconds, input.Retention = "registry.example.com/s3:custom", &deadline, &model.RetentionPolicy{KeepDaily: 7}
	if _, err := backupJobs.Create(ctx, &input); err != nil {
		t.Fatal(err)
	}

	var fieldError *model.FieldError
	if _, err := backupJobs.Update(ctx, "ops", "bucket", &model.UpdateBackupJobInput{Image: "other", ClearImage: true}); !errors.As(err, &fieldError) || fieldError.Field != "clearImage" {
		t.Fatalf("a value and its clear flag = %v, want a FieldError on clearImage", err)
	}
	cleared, err := backupJobs.Update(ctx, "ops", "bucket", &model.UpdateBackupJobInput{ClearImage: true, ClearDeadlineSeconds: true, ClearRetention: true})
	if err != nil {
		t.Fatal(err)
	}
	if cleared.Image != "" || cleared.DeadlineSeconds != nil || cleared.Retention != nil {
		t.Errorf("after clearing: image %q, deadline %v, retention %v; want none", cleared.Image, cleared.DeadlineSeconds, cleared.Retention)
	}
	if cleared.Schedule != testJobInput.Schedule {
		t.Errorf("schedule %q changed by a clear", cleared.Schedule)
	}
}

func TestBackupJobServiceAnInvalidJobIsVisibleButNeitherScheduledNorTriggered(t *testing.T) {
	repositories := newTestRepositories(t)
	if err := repositories.clientSet.Tracker().Add(&corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Name: "bucket", Namespace: "ops", Labels: map[string]string{"go-cryo.github.com/config": "true"}},
		Data:       map[string]string{"config": "type: s3\nschedule: \"40 3 * * *\"\nrepositoryRef: ops/nightly\ns3:\n  endpoint: s3\n  bucket: data\n  stagingVolume: tmpfs\n"},
	}); err != nil {
		t.Fatal(err)
	}
	backupJobs := newTestBackupJobService(t, repositories, &fakeSchedule{}, &fakeRunner{names: make(chan string, 1)})

	jobs, err := backupJobs.List(context.Background())
	if err != nil || len(jobs) != 1 || !strings.Contains(jobs[0].ConfigError, "s3.stagingVolume") || jobs[0].NextRun != nil {
		t.Fatalf("List = %+v, %v; want the job with its config error and no next run", jobs, err)
	}
	if _, err := backupJobs.Trigger(context.Background(), "ops", "bucket"); !errors.Is(err, model.ErrConflict) {
		t.Errorf("Trigger = %v, want ErrConflict for an invalid config", err)
	}
}
