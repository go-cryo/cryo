package service

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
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
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"
)

var testResticRepository = &model.ResticRepository{Name: "nightly", Namespace: "ops", URL: "s3:http://storage:9000/nightly", HostSecretName: "storage"}

// variablesByName indexes environment by name.
func variablesByName(environment []corev1.EnvVar) map[string]corev1.EnvVar {
	byName := make(map[string]corev1.EnvVar, len(environment))
	for _, variable := range environment {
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
	environment := variablesByName(staged.environment)
	if environment["RESTIC_REPOSITORY"].Value != testResticRepository.URL {
		t.Errorf("RESTIC_REPOSITORY = %q", environment["RESTIC_REPOSITORY"].Value)
	}
	if reference := environment["POSTGRES_PASSWORD"].ValueFrom.SecretKeyRef; reference.Name != "db-psql-credentials" || reference.Key != "password" {
		t.Errorf("POSTGRES_PASSWORD from %s/%s, want db-psql-credentials/password", reference.Name, reference.Key)
	}
	if reference := environment["AWS_ACCESS_KEY_ID"].ValueFrom.SecretKeyRef; reference.Name != "storage" {
		t.Errorf("AWS_ACCESS_KEY_ID from Secret %s, want the host Secret", reference.Name)
	}
	if environment["KEEP_DAILY"].Value != "7" || staged.size.String() != "5Gi" || staged.tempDirectory != "/staging/psql-backup" {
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
	environment := variablesByName(staged.environment)
	if environment["S3_BUCKET"].Value != "data" || environment["S3_ENDPOINT"].Value != "http://s3:9000" {
		t.Errorf("bucket environment %v", environment)
	}
	if reference := environment["S3_SECRET_KEY"].ValueFrom.SecretKeyRef; reference.Name != "keys" || reference.Key != "secret" {
		t.Errorf("S3_SECRET_KEY from %s/%s, want keys/secret", reference.Name, reference.Key)
	}
	if environment["KEEP_LAST"].Value != "1" || environment["KEEP_MONTHLY"].Value != "12" {
		t.Errorf("a job without retention got KEEP_LAST %q, KEEP_MONTHLY %q, want the defaults 1 and 12", environment["KEEP_LAST"].Value, environment["KEEP_MONTHLY"].Value)
	}
	if staged.volume != model.StagingVolumePVC || staged.size.String() != defaultStagingSize {
		t.Errorf("staging %s %s, want a pvc of the default size", staged.volume, staged.size.String())
	}
}

func TestStagingClaim(t *testing.T) {
	job := &model.BackupJob{Name: "db", Namespace: "ops"}
	settings := &model.Settings{DefaultStorageClassName: "standard"}

	claim := stagingClaim(job, "run", &stagedRun{size: resource.MustParse("1Gi")}, settings)
	if claim.Name != "run-staging" || claim.Size != "1Gi" || claim.StorageClassName != "standard" {
		t.Errorf("default staging claim %+v", claim)
	}
	claim = stagingClaim(job, "run", &stagedRun{size: resource.MustParse("20Gi"), storageClassName: "fast"}, settings)
	if claim.Size != "20Gi" || claim.StorageClassName != "fast" {
		t.Errorf("configured staging claim %+v", claim)
	}
}

func TestStagedWorkerJob(t *testing.T) {
	job := &model.BackupJob{Name: "bucket", Namespace: "ops"}
	settings := model.DefaultSettings()

	worker := stagedWorkerJob(job, "run", &stagedRun{volume: model.StagingVolumePVC, size: resource.MustParse("20Gi")}, "run-staging", settings)
	if claim := worker.Volumes[0].PersistentVolumeClaim; claim == nil || claim.ClaimName != "run-staging" || len(worker.Resources.Requests) != 0 {
		t.Errorf("pvc staging: volume %+v, resources %+v", worker.Volumes[0], worker.Resources)
	}

	worker = stagedWorkerJob(job, "run", &stagedRun{volume: model.StagingVolumeEmptyDir, size: resource.MustParse("20Gi")}, "", settings)
	emptyDir := worker.Volumes[0].EmptyDir
	if emptyDir == nil || emptyDir.SizeLimit.String() != "20Gi" || worker.Volumes[0].PersistentVolumeClaim != nil {
		t.Fatalf("emptyDir staging volume %+v", worker.Volumes[0])
	}
	request := worker.Resources.Requests[corev1.ResourceEphemeralStorage]
	if request.String() != "20Gi" || len(worker.Resources.Limits) != 0 {
		t.Errorf("emptyDir resources %+v, want an ephemeral-storage request of 20Gi and no limit", worker.Resources)
	}
	if worker.SizeLimitedVolume != "staging" {
		t.Errorf("SizeLimitedVolume = %q, want the staging volume watched for its sizeLimit", worker.SizeLimitedVolume)
	}
	if worker.VolumeMounts[0].MountPath != "/staging" {
		t.Errorf("mount %+v", worker.VolumeMounts[0])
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

func TestWorkerDeadlineSeconds(t *testing.T) {
	own, zero := int64(172800), int64(0)
	tests := []struct {
		name     string
		job      *int64
		settings int64
		want     int64
	}{
		{"the job's own deadline wins", &own, 3600, 172800},
		{"the settings apply without one", nil, 3600, 3600},
		{"the default applies without either", nil, 0, model.DefaultJobDeadlineSeconds},
		{"a zero job deadline counts as none", &zero, 3600, 3600},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			job := &model.BackupJob{DeadlineSeconds: test.job}
			if got := workerDeadlineSeconds(job, &model.Settings{JobDeadlineSeconds: test.settings}); got != test.want {
				t.Errorf("workerDeadlineSeconds = %d, want %d", got, test.want)
			}
		})
	}
}

func TestWorkerJobsCarryTheDeadline(t *testing.T) {
	own := int64(172800)
	job := &model.BackupJob{Name: "data", Namespace: "ops", DeadlineSeconds: &own, PVC: &model.PVCConfig{ClaimName: "data"}}
	settings := &model.Settings{JobDeadlineSeconds: 3600}
	staged := stagedWorkerJob(job, "run", &stagedRun{volume: model.StagingVolumePVC, size: resource.MustParse("1Gi")}, "run-staging", settings)
	pvc := (&BackupRunService{}).pvcWorkerJob(job, "run", testResticRepository, "run-tmp", settings)
	if staged.DeadlineSeconds != 172800 || pvc.DeadlineSeconds != 172800 {
		t.Errorf("deadlines %d and %d, want the job's 172800", staged.DeadlineSeconds, pvc.DeadlineSeconds)
	}
}

func TestOnlyThePVCWorkerReadsFilesOfAnyOwner(t *testing.T) {
	job := &model.BackupJob{Name: "data", Namespace: "ops", PVC: &model.PVCConfig{ClaimName: "data"}}
	settings := &model.Settings{}
	staged := stagedWorkerJob(job, "run", &stagedRun{volume: model.StagingVolumeEmptyDir, size: resource.MustParse("1Gi")}, "", settings)
	pvc := (&BackupRunService{}).pvcWorkerJob(job, "run", testResticRepository, "run-tmp", settings)
	if staged.ReadsAnyOwner || !pvc.ReadsAnyOwner {
		t.Errorf("ReadsAnyOwner staged %v, pvc %v, want only the pvc worker", staged.ReadsAnyOwner, pvc.ReadsAnyOwner)
	}
}

func TestRunName(t *testing.T) {
	job := &model.BackupJob{Name: "db", Type: model.BackupJobTypePostgres}
	if got := RunName(job, time.Date(2026, 11, 24, 3, 40, 5, 0, time.UTC)); got != "cryo-psql-db-20261124-034005" {
		t.Errorf("RunName = %q", got)
	}
}

// runFixture is a BackupRunService on fake clients whose worker Jobs finish with finalCondition as soon
// as they are created; without one they keep running.
type runFixture struct {
	service      *BackupRunService
	clientSet    *fake.Clientset
	backupJobs   *repository.BackupJobRepository
	runs         *repository.BackupRunRepository
	events       *eventRecorder
	registry     *prometheus.Registry
	failedRuns   []*model.BackupRun
	activeDuring *model.BackupRun // the active run seen when the worker Job was created
	jobMessage   string           // the final condition's message; empty is BackoffLimitExceeded
	snapshots    *dynamicfake.FakeDynamicClient
	mutex        sync.Mutex // guards failedRuns, which adopted runs append to from their goroutines
}

// failed returns the runs OnRunFailed got.
func (f *runFixture) failed() []*model.BackupRun {
	f.mutex.Lock()
	defer f.mutex.Unlock()
	return slices.Clone(f.failedRuns)
}

func newRunFixture(t *testing.T, finalCondition batchv1.JobConditionType) *runFixture {
	t.Helper()
	repositories := newTestRepositories(t)
	repositories.createHostAndRepository(t)
	runs := repositories.backupRuns
	fixture := &runFixture{clientSet: repositories.clientSet, backupJobs: repositories.backupJobs, runs: runs, events: &eventRecorder{}, registry: prometheus.NewRegistry()}
	repositories.clientSet.PrependReactor("create", "jobs", func(action k8stesting.Action) (bool, runtime.Object, error) {
		job := action.(k8stesting.CreateAction).GetObject().(*batchv1.Job)
		fixture.activeDuring = runs.GetActive("ops", job.Labels["go-cryo.github.com/backup-job"])
		if finalCondition != "" {
			job.Status.Conditions = []batchv1.JobCondition{{Type: finalCondition, Status: corev1.ConditionTrue, Message: cmp.Or(fixture.jobMessage, "BackoffLimitExceeded")}}
		}
		return false, nil, nil
	})
	// The fake's tracker has no delete-collection; the run deletes its pods with one.
	repositories.clientSet.PrependReactor("delete-collection", "pods", func(action k8stesting.Action) (bool, runtime.Object, error) {
		selector := action.(k8stesting.DeleteCollectionAction).GetListRestrictions().Labels
		pods, err := repositories.clientSet.Tracker().List(corev1.SchemeGroupVersion.WithResource("pods"), corev1.SchemeGroupVersion.WithKind("Pod"), action.GetNamespace())
		if err != nil {
			return true, nil, err
		}
		for _, pod := range pods.(*corev1.PodList).Items {
			if selector.Matches(labels.Set(pod.Labels)) {
				if err := repositories.clientSet.Tracker().Delete(corev1.SchemeGroupVersion.WithResource("pods"), pod.Namespace, pod.Name); err != nil {
					return true, nil, err
				}
			}
		}
		return true, nil, nil
	})
	fixture.snapshots = dynamicfake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(),
		map[schema.GroupVersionResource]string{{Group: "snapshot.storage.k8s.io", Version: "v1", Resource: "volumesnapshots"}: "VolumeSnapshotList"})
	serveSnapshotAPI(repositories.clientSet, true)
	workloads, err := workload.New(&workload.Options{
		ClientSet:       repositories.clientSet,
		DynamicClient:   fixture.snapshots,
		JobPollInterval: time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	fixture.service, err = NewBackupRunService(&BackupRunServiceOptions{
		BackupJobs:        repositories.backupJobs,
		Repositories:      repositories.resticRepositories,
		Runs:              runs,
		Workloads:         workloads,
		Emitter:           fixture.events,
		MetricsRegisterer: fixture.registry,
		S3BackupImage:     "s3:test",
		OnRunFailed: func(_ context.Context, _ *model.BackupJob, run *model.BackupRun) {
			fixture.mutex.Lock()
			defer fixture.mutex.Unlock()
			fixture.failedRuns = append(fixture.failedRuns, run)
		},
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
	claims, err := fixture.clientSet.CoreV1().PersistentVolumeClaims("ops").List(ctx, metav1.ListOptions{})
	if err != nil {
		t.Fatal(err)
	}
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

func TestBackupRunServiceExecuteWithEmptyDirCreatesNoClaim(t *testing.T) {
	fixture := newRunFixture(t, batchv1.JobComplete)
	job := *testS3Job
	job.S3 = &model.S3Config{Endpoint: "http://s3:9000", Bucket: "data", StagingVolume: model.StagingVolumeEmptyDir, StagingSize: "20Gi"}
	ctx := context.Background()

	if _, err := fixture.service.Execute(ctx, &job, "cryo-s3-bucket-1"); err != nil {
		t.Fatalf("Execute: %v", err)
	}
	for _, action := range fixture.clientSet.Actions() {
		if action.GetResource().Resource == "persistentvolumeclaims" {
			t.Errorf("emptyDir staging touched a PVC: %s", action.GetVerb())
		}
	}
	worker, err := fixture.clientSet.BatchV1().Jobs("ops").Get(ctx, "cryo-s3-bucket-1", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if volume := worker.Spec.Template.Spec.Volumes[0]; volume.EmptyDir == nil || volume.EmptyDir.SizeLimit.String() != "20Gi" {
		t.Errorf("worker staging volume %+v, want an emptyDir with sizeLimit 20Gi", volume)
	}
	if request := worker.Spec.Template.Spec.Containers[0].Resources.Requests[corev1.ResourceEphemeralStorage]; request.String() != "20Gi" {
		t.Errorf("worker container requests %s ephemeral storage, want 20Gi", request.String())
	}
	if fields := fixture.events.only(t); fields["backup"].(map[string]any)["staging_volume"] != "emptyDir" {
		t.Errorf("event %v, want backup.staging_volume emptyDir", fields)
	}
}

func TestBackupRunServiceExecuteNamesTheStagingLimit(t *testing.T) {
	fixture := newRunFixture(t, "") // the worker Job runs until the kubelet evicts its pod
	evicted := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "cryo-s3-bucket-1-x", Namespace: "ops", Labels: map[string]string{"job-name": "cryo-s3-bucket-1"}},
		Status:     corev1.PodStatus{Phase: corev1.PodFailed, Reason: "Evicted", Message: `Usage of EmptyDir volume "staging" exceeds the limit "20Gi". `},
	}
	if err := fixture.clientSet.Tracker().Add(evicted); err != nil {
		t.Fatal(err)
	}
	job := *testS3Job
	job.S3 = &model.S3Config{Endpoint: "http://s3:9000", Bucket: "data", StagingVolume: model.StagingVolumeEmptyDir, StagingSize: "20Gi"}

	run, err := fixture.service.Execute(context.Background(), &job, "cryo-s3-bucket-1")

	if !errors.Is(err, workload.ErrStagingLimitExceeded) || !strings.HasPrefix(run.Message, "staging volume exceeded sizeLimit 20Gi: ") {
		t.Fatalf("Execute = %q, %v; want the staging limit named with its size", run.Message, err)
	}
	if len(fixture.failedRuns) != 1 || !strings.Contains(fixture.failedRuns[0].Message, `EmptyDir volume "staging"`) {
		t.Errorf("the failure mail hook got %v, want the kubelet's message", fixture.failedRuns)
	}
	worker, err := fixture.clientSet.BatchV1().Jobs("ops").Get(context.Background(), "cryo-s3-bucket-1", metav1.GetOptions{})
	if err != nil {
		t.Fatalf("the worker Job is gone: %v", err)
	}
	if got := worker.Annotations["go-cryo.github.com/run-error"]; !strings.HasPrefix(got, "staging volume exceeded sizeLimit 20Gi: ") {
		t.Errorf("run error on the kept Job = %q", got)
	}
	if fields := fixture.events.only(t); fields["backup"].(map[string]any)["failure"] != "staging_limit_exceeded" {
		t.Errorf("event %v, want backup.failure staging_limit_exceeded", fields)
	}
}

func TestBackupRunServiceExecuteWithPVCStagingCreatesAndDeletesTheClaim(t *testing.T) {
	fixture := newRunFixture(t, batchv1.JobComplete)

	if _, err := fixture.service.Execute(context.Background(), testS3Job, "cryo-s3-bucket-1"); err != nil {
		t.Fatalf("Execute: %v", err)
	}
	var verbs []string
	for _, action := range fixture.clientSet.Actions() {
		if action.GetResource().Resource == "persistentvolumeclaims" {
			verbs = append(verbs, action.GetVerb())
		}
	}
	if strings.Join(verbs, ",") != "create,delete" {
		t.Errorf("PVC actions %v, want create then delete", verbs)
	}
}

func TestBackupRunServiceExecuteDeletesTheStagingClaimWhenTheWorkerFails(t *testing.T) {
	fixture := newRunFixture(t, batchv1.JobFailed)

	if _, err := fixture.service.Execute(context.Background(), testS3Job, "cryo-s3-bucket-1"); err == nil {
		t.Fatal("Execute = nil, want the worker's failure")
	}
	var verbs []string
	for _, action := range fixture.clientSet.Actions() {
		if action.GetResource().Resource == "persistentvolumeclaims" {
			verbs = append(verbs, action.GetVerb())
		}
	}
	if strings.Join(verbs, ",") != "create,delete" {
		t.Errorf("PVC actions %v, want create then delete", verbs)
	}
	claims, err := fixture.clientSet.CoreV1().PersistentVolumeClaims("ops").List(context.Background(), metav1.ListOptions{})
	if err != nil || len(claims.Items) != 0 {
		t.Errorf("staging PVCs after a failed run: %v, %v; want none", claims, err)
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
	runs, err := fixture.runs.List(context.Background(), "ops", "bucket")
	if err != nil || len(runs) != 1 || runs[0].Status != model.BackupRunStatusFailed || runs[0].Message != run.Message {
		t.Errorf("runs list %+v, %v; want the failed run with the controller's error", runs, err)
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
	if jobs, err := fixture.clientSet.BatchV1().Jobs("ops").List(context.Background(), metav1.ListOptions{}); err != nil || len(jobs.Items) != 0 {
		t.Errorf("a worker Job was created without a repository, or the list failed: %v", err)
	}
	// No Job carries the run, so the run history keeps it from memory and the failure mail goes out.
	runs, err := fixture.runs.List(context.Background(), "ops", "bucket")
	if err != nil || len(runs) != 1 || runs[0].Name != "run" || runs[0].Status != model.BackupRunStatusFailed || !strings.Contains(runs[0].Message, "ops/gone") {
		t.Errorf("runs list %+v, %v; want the failed run without a Job", runs, err)
	}
	if len(fixture.failedRuns) != 1 {
		t.Errorf("OnRunFailed got %v, want the run", fixture.failedRuns)
	}
}

func TestBackupRunServiceExecuteFailsVisiblyWhenTheJobPatchIsForbidden(t *testing.T) {
	fixture := newRunFixture(t, batchv1.JobFailed)
	fixture.clientSet.PrependReactor("patch", "jobs", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, apierrors.NewForbidden(schema.GroupResource{Group: "batch", Resource: "jobs"}, "cryo-s3-bucket-1", errors.New("RBAC"))
	})

	run, err := fixture.service.Execute(context.Background(), testS3Job, "cryo-s3-bucket-1")
	if err == nil || run.Status != model.BackupRunStatusFailed {
		t.Fatalf("Execute = %+v, %v; want a failed run", run, err)
	}
	runs, err := fixture.runs.List(context.Background(), "ops", "bucket")
	if err != nil || len(runs) != 1 || runs[0].Status != model.BackupRunStatusFailed || runs[0].Message != run.Message {
		t.Errorf("runs list %+v, %v; want the failed run with the controller's error, not the Job's reason", runs, err)
	}
	if len(fixture.failedRuns) != 1 {
		t.Errorf("OnRunFailed got %v, want the run", fixture.failedRuns)
	}
	workloadFields, _ := fixture.events.only(t)["workload"].(map[string]any)
	if hint, _ := workloadFields["hint"].(string); !strings.Contains(hint, "patch on batch/jobs") {
		t.Errorf("event workload fields %v, want a hint naming the missing permission", workloadFields)
	}
}

func TestBackupRunServiceExecuteSkipsWhileAnotherRunIsActive(t *testing.T) {
	fixture := newRunFixture(t, batchv1.JobComplete)
	fixture.runs.SetActive(&model.BackupRun{JobName: "bucket", Namespace: "ops", Name: "cryo-s3-bucket-0", Status: model.BackupRunStatusRunning})

	if _, err := fixture.service.Execute(context.Background(), testS3Job, "cryo-s3-bucket-1"); !errors.Is(err, model.ErrInProgress) {
		t.Fatalf("Execute = %v, want ErrInProgress", err)
	}
	if jobs, err := fixture.clientSet.BatchV1().Jobs("ops").List(context.Background(), metav1.ListOptions{}); err != nil || len(jobs.Items) != 0 {
		t.Errorf("a worker Job was created beside the active run, or the list failed: %v", err)
	}
	if active := fixture.runs.GetActive("ops", "bucket"); active == nil || active.Name != "cryo-s3-bucket-0" {
		t.Errorf("active run = %+v, want the first run untouched", active)
	}
	if len(fixture.failedRuns) != 0 {
		t.Errorf("OnRunFailed got %v for a skipped run", fixture.failedRuns)
	}
	fields := fixture.events.only(t)
	if fields["backup"].(map[string]any)["skipped"] != "run_in_progress" {
		t.Errorf("event %v, want backup.skipped run_in_progress", fields)
	}
	if fields["outcome"] != "success" || fields["error"] != nil {
		t.Errorf("event outcome %v, error %v; a skip is no failure", fields["outcome"], fields["error"])
	}
}

func TestBackupRunServiceExecuteRecoversAPanicInTheFailureHook(t *testing.T) {
	fixture := newRunFixture(t, batchv1.JobFailed)
	fixture.service.onRunFailed = func(context.Context, *model.BackupJob, *model.BackupRun) { panic("nil mailer") }

	_, err := fixture.service.Execute(context.Background(), testS3Job, "cryo-s3-bucket-1")

	if !errors.Is(err, errPanicked) || !strings.Contains(err.Error(), "nil mailer") {
		t.Fatalf("Execute = %v, want the panic as the run's error", err)
	}
	if active := fixture.runs.GetActive("ops", "bucket"); active != nil {
		t.Errorf("active run after the panic: %+v, want none so the next run starts", active)
	}
	if fields := fixture.events.only(t); fields[wideevent.KeyOutcome] != wideevent.OutcomeFailure {
		t.Errorf("event %v, want a failure", fields)
	}
}

func TestBackupRunServiceExecuteClearsTheActiveRunOnAPanicBeforeItsEnd(t *testing.T) {
	fixture := newRunFixture(t, batchv1.JobFailed)
	fixture.clientSet.PrependReactor("patch", "jobs", func(k8stesting.Action) (bool, runtime.Object, error) {
		panic("patch reactor")
	})

	if _, err := fixture.service.Execute(context.Background(), testS3Job, "cryo-s3-bucket-1"); err == nil {
		t.Fatal("Execute = nil, want the panic as the run's error")
	}
	if active := fixture.runs.GetActive("ops", "bucket"); active != nil {
		t.Errorf("active run after the panic: %+v, want none", active)
	}
}

func TestBackupRunServiceExecuteRedactsTheRunError(t *testing.T) {
	fixture := newRunFixture(t, batchv1.JobFailed)
	fixture.jobMessage = "Fatal: unable to open repository at rest:https://backup:hunter22@rest.example:8000/nightly, password secret"

	run, err := fixture.service.Execute(context.Background(), testS3Job, "cryo-s3-bucket-1")
	if err == nil {
		t.Fatal("Execute = nil, want the worker's failure")
	}
	for name, message := range map[string]string{"run": run.Message, "mail": fixture.failedRuns[0].Message} {
		if strings.Contains(message, "hunter22") || strings.Contains(message, "password secret") || !strings.Contains(message, "https://[redacted]@rest.example") {
			t.Errorf("%s message %q, want the URL userinfo and the repository password redacted", name, message)
		}
	}
	worker, err := fixture.clientSet.BatchV1().Jobs("ops").Get(context.Background(), "cryo-s3-bucket-1", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if annotation := worker.Annotations["go-cryo.github.com/run-error"]; annotation != run.Message {
		t.Errorf("run error on the Job %q, want the redacted message", annotation)
	}
	if logged, _ := fixture.events.only(t)[wideevent.KeyError].(string); strings.Contains(logged, "hunter22") {
		t.Errorf("event error %q carries the password", logged)
	}
}
