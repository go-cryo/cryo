package service

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/go-cryo/cryo/internal/client/workload"
	"github.com/go-cryo/cryo/internal/model"
	"github.com/go-cryo/cryo/internal/repository"
	wideevent "github.com/govengers/wide-event-logger"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"
)

var testResticRepository = &model.ResticRepository{Name: "nightly", Namespace: "ops", URL: "s3:http://storage:9000/nightly", HostSecretName: "storage"}

// envByName indexes env by name.
func envByName(env []corev1.EnvVar) map[string]corev1.EnvVar {
	byName := make(map[string]corev1.EnvVar, len(env))
	for _, variable := range env {
		byName[variable.Name] = variable
	}
	return byName
}

func TestPostgresWorker(t *testing.T) {
	job := &model.BackupJob{
		Name: "db", Namespace: "ops", Type: model.BackupJobTypePostgres,
		Retention: &model.RetentionPolicy{KeepDaily: 7},
		Postgres:  &model.PostgresConfig{CredentialSecretRef: "db-psql-credentials", StagingSize: "5Gi"},
	}
	staged, err := postgresWorker(job, testResticRepository, "psql:test")
	if err != nil {
		t.Fatal(err)
	}
	env := envByName(staged.env)
	if env["RESTIC_REPOSITORY"].Value != testResticRepository.URL {
		t.Errorf("RESTIC_REPOSITORY = %q", env["RESTIC_REPOSITORY"].Value)
	}
	if reference := env["POSTGRES_PASSWORD"].ValueFrom.SecretKeyRef; reference.Name != "db-psql-credentials" || reference.Key != "password" {
		t.Errorf("POSTGRES_PASSWORD from %s/%s, want db-psql-credentials/password", reference.Name, reference.Key)
	}
	if reference := env["AWS_ACCESS_KEY_ID"].ValueFrom.SecretKeyRef; reference.Name != "storage" {
		t.Errorf("AWS_ACCESS_KEY_ID from Secret %s, want the host Secret", reference.Name)
	}
	if env["KEEP_DAILY"].Value != "7" || staged.size != "5Gi" || staged.tempDirectory != "/staging/psql-backup" {
		t.Errorf("staged run %+v", staged)
	}

	job.Postgres.CredentialSecretRef = ""
	if _, err := postgresWorker(job, testResticRepository, "psql:test"); err == nil {
		t.Error("a psql job without credentialSecretRef got a worker")
	}
	if _, err := postgresWorker(&model.BackupJob{Type: model.BackupJobTypePostgres}, testResticRepository, "psql:test"); err == nil {
		t.Error("a psql job without psql config got a worker")
	}
}

func TestS3Worker(t *testing.T) {
	job := &model.BackupJob{
		Name: "bucket", Namespace: "ops", Type: model.BackupJobTypeS3,
		S3: &model.S3Config{
			Endpoint: "http://s3:9000", Bucket: "data",
			CredentialsSecretRef: &model.S3CredentialRef{Name: "keys", AccessKeyKey: "id", SecretKeyKey: "secret"},
		},
	}
	staged, err := s3Worker(job, testResticRepository, "s3:test")
	if err != nil {
		t.Fatal(err)
	}
	env := envByName(staged.env)
	if env["S3_BUCKET"].Value != "data" || env["S3_ENDPOINT"].Value != "http://s3:9000" {
		t.Errorf("bucket env %v", env)
	}
	if reference := env["S3_SECRET_KEY"].ValueFrom.SecretKeyRef; reference.Name != "keys" || reference.Key != "secret" {
		t.Errorf("S3_SECRET_KEY from %s/%s, want keys/secret", reference.Name, reference.Key)
	}
	if _, found := env["KEEP_LAST"]; found {
		t.Error("a job without retention set KEEP_LAST")
	}
}

func TestStagingClaim(t *testing.T) {
	job := &model.BackupJob{Name: "db", Namespace: "ops"}
	settings := &model.Settings{DefaultStorageClassName: "standard"}

	claim := stagingClaim(job, "run", &stagedRun{}, settings)
	if claim.Name != "run-staging" || claim.Size != defaultStagingSize || claim.StorageClassName != "standard" {
		t.Errorf("default staging claim %+v", claim)
	}
	claim = stagingClaim(job, "run", &stagedRun{size: "20Gi", storageClassName: "fast"}, settings)
	if claim.Size != "20Gi" || claim.StorageClassName != "fast" {
		t.Errorf("configured staging claim %+v", claim)
	}
}

func TestSnapshotClaim(t *testing.T) {
	sourceClass := "retain"
	source := &corev1.PersistentVolumeClaim{Spec: corev1.PersistentVolumeClaimSpec{
		StorageClassName: &sourceClass,
		Resources:        corev1.VolumeResourceRequirements{Requests: corev1.ResourceList{corev1.ResourceStorage: resource.MustParse("2Ti")}},
	}}
	job := &model.BackupJob{Name: "data", Namespace: "ops", PVC: &model.PVCConfig{ClaimName: "data"}}

	claim := snapshotClaim(job, "run", "run-snap", source, corev1.ReadOnlyMany)
	if *claim.StorageClassName != "retain" || claim.Size.String() != "2Ti" || claim.Name != "run-tmp" || claim.AccessMode != corev1.ReadOnlyMany {
		t.Errorf("snapshot claim %+v", claim)
	}
	job.PVC.StagingStorageClassName = "delete"
	if claim := snapshotClaim(job, "run", "run-snap", source, corev1.ReadWriteOnce); *claim.StorageClassName != "delete" {
		t.Errorf("stagingStorageClassName ignored: %s", *claim.StorageClassName)
	}
}

func TestStagingAccessMode(t *testing.T) {
	tests := []struct {
		input     string
		want      corev1.PersistentVolumeAccessMode
		wantError bool
	}{
		{"", corev1.ReadWriteOnce, false},
		{"ReadOnlyMany", corev1.ReadOnlyMany, false},
		{"ReadWriteMany", corev1.ReadWriteMany, false},
		{"readonlymany", "", true},
	}
	for _, test := range tests {
		got, err := stagingAccessMode(&model.PVCConfig{StagingAccessMode: test.input})
		if (err != nil) != test.wantError || got != test.want {
			t.Errorf("stagingAccessMode(%q) = %q, %v; want %q, err=%v", test.input, got, err, test.want, test.wantError)
		}
	}
}

func TestRunName(t *testing.T) {
	job := &model.BackupJob{Name: "db", Type: model.BackupJobTypePostgres}
	if got := RunName(job, time.Date(2026, 11, 24, 3, 40, 5, 0, time.UTC)); got != "cryo-psql-db-20261124-034005" {
		t.Errorf("RunName = %q", got)
	}
}

// runFixture is a BackupRunService on fake clients whose worker Jobs finish as soon as they are created.
type runFixture struct {
	service      *BackupRunService
	clientSet    *fake.Clientset
	backupJobs   *repository.BackupJobRepository
	runs         *repository.BackupRunRepository
	events       *eventRecorder
	registry     *prometheus.Registry
	failedRuns   []*model.BackupRun
	activeDuring *model.BackupRun // the active run seen when the worker Job was created
}

func newRunFixture(t *testing.T, finalCondition batchv1.JobConditionType) *runFixture {
	t.Helper()
	repositories := newTestRepositories(t)
	repositories.createHostAndRepository(t)
	runs, err := repository.NewBackupRunRepository(&repository.BackupRunRepositoryOptions{ClientSet: repositories.clientSet})
	if err != nil {
		t.Fatal(err)
	}
	fixture := &runFixture{clientSet: repositories.clientSet, backupJobs: repositories.backupJobs, runs: runs, events: &eventRecorder{}, registry: prometheus.NewRegistry()}
	repositories.clientSet.PrependReactor("create", "jobs", func(action k8stesting.Action) (bool, runtime.Object, error) {
		job := action.(k8stesting.CreateAction).GetObject().(*batchv1.Job)
		fixture.activeDuring = runs.GetActive("ops", job.Labels["go-cryo.github.com/backup-job"])
		job.Status.Conditions = []batchv1.JobCondition{{Type: finalCondition, Status: corev1.ConditionTrue, Message: "BackoffLimitExceeded"}}
		return false, nil, nil
	})
	workloads, err := workload.New(&workload.Options{
		ClientSet:       repositories.clientSet,
		DynamicClient:   dynamicfake.NewSimpleDynamicClient(runtime.NewScheme()),
		JobPollInterval: time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	fixture.service, err = NewBackupRunService(&BackupRunServiceOptions{
		Repositories:      repositories.resticRepositories,
		Runs:              runs,
		Workloads:         workloads,
		Emitter:           fixture.events,
		MetricsRegisterer: fixture.registry,
		S3BackupImage:     "s3:test",
		OnRunFailed:       func(_ *model.BackupJob, run *model.BackupRun) { fixture.failedRuns = append(fixture.failedRuns, run) },
	})
	if err != nil {
		t.Fatal(err)
	}
	return fixture
}

var testS3Job = &model.BackupJob{
	Name: "bucket", Namespace: "ops", Type: model.BackupJobTypeS3, RepositoryRef: "ops/nightly",
	S3: &model.S3Config{Endpoint: "http://s3:9000", Bucket: "data"},
}

func TestBackupRunServiceExecuteSucceeds(t *testing.T) {
	fixture := newRunFixture(t, batchv1.JobComplete)
	ctx := context.Background()

	run, err := fixture.service.Execute(ctx, testS3Job, "cryo-s3-bucket-1")
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if run.Name != "cryo-s3-bucket-1" || run.Status != model.BackupRunStatusSucceeded || run.EndTime == nil {
		t.Errorf("run %+v", run)
	}
	if fixture.activeDuring == nil || fixture.activeDuring.Name != "cryo-s3-bucket-1" {
		t.Errorf("active run while the worker ran = %+v, want the run by its name", fixture.activeDuring)
	}
	if active := fixture.runs.GetActive("ops", "bucket"); active != nil {
		t.Errorf("active run after the run ended: %+v", active)
	}
	if _, err := fixture.clientSet.BatchV1().Jobs("ops").Get(ctx, "cryo-s3-bucket-1", metav1.GetOptions{}); err != nil {
		t.Errorf("worker Job named after the run: %v", err)
	}
	claims, _ := fixture.clientSet.CoreV1().PersistentVolumeClaims("ops").List(ctx, metav1.ListOptions{})
	if len(claims.Items) != 0 {
		t.Errorf("staging PVCs left behind: %d", len(claims.Items))
	}
	fields := fixture.events.only(t)
	if fields[wideevent.KeyName] != "backup.run" || fields[wideevent.KeyOutcome] != wideevent.OutcomeSuccess {
		t.Errorf("event %v", fields)
	}
	if got := testutil.ToFloat64(fixture.service.metrics.runs.WithLabelValues("s3", "success")); got != 1 {
		t.Errorf("cryo_backup_runs_total{type=s3,outcome=success} = %v, want 1", got)
	}
	if problems, err := testutil.CollectAndLint(fixture.service.metrics.duration); err != nil || len(problems) > 0 {
		t.Errorf("metric lint: %v %v", problems, err)
	}
	if len(fixture.failedRuns) != 0 {
		t.Errorf("OnRunFailed called for a successful run")
	}
}

func TestBackupRunServiceExecuteFails(t *testing.T) {
	fixture := newRunFixture(t, batchv1.JobFailed)

	run, err := fixture.service.Execute(context.Background(), testS3Job, "cryo-s3-bucket-1")
	if err == nil || run.Status != model.BackupRunStatusFailed || !strings.Contains(run.Message, "BackoffLimitExceeded") {
		t.Fatalf("Execute = %+v, %v; want a failed run with the Job's message", run, err)
	}
	if len(fixture.failedRuns) != 1 || fixture.failedRuns[0].Name != "cryo-s3-bucket-1" {
		t.Errorf("OnRunFailed got %v", fixture.failedRuns)
	}
	if fields := fixture.events.only(t); fields[wideevent.KeyOutcome] != wideevent.OutcomeFailure {
		t.Errorf("event %v, want a failure", fields)
	}
	if got := testutil.ToFloat64(fixture.service.metrics.runs.WithLabelValues("s3", "failure")); got != 1 {
		t.Errorf("cryo_backup_runs_total{type=s3,outcome=failure} = %v, want 1", got)
	}
}

func TestBackupRunServiceExecuteUnknownRepository(t *testing.T) {
	fixture := newRunFixture(t, batchv1.JobComplete)
	job := *testS3Job
	job.RepositoryRef = "ops/gone"

	if _, err := fixture.service.Execute(context.Background(), &job, "run"); !errors.Is(err, model.ErrNotFound) {
		t.Fatalf("Execute = %v, want ErrNotFound", err)
	}
	if jobs, _ := fixture.clientSet.BatchV1().Jobs("ops").List(context.Background(), metav1.ListOptions{}); len(jobs.Items) != 0 {
		t.Errorf("a worker Job was created without a repository")
	}
}
