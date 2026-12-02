package repository

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/go-cryo/cryo/internal/model"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"
)

func TestBackupJobRepositoryCreatePSQL(t *testing.T) {
	clientset := fake.NewClientset()
	backupJobs := newTestBackupJobs(t, clientset)
	ctx := context.Background()

	job, err := backupJobs.Create(ctx, &model.CreateBackupJobInput{
		Name:          "psql-backup",
		Namespace:     "test-ns",
		Type:          model.BackupJobTypePostgres,
		Schedule:      "0 2 * * *",
		RepositoryRef: "test-ns/my-repo",
		Postgres: &model.PostgresConfig{
			Hostname: "postgres.svc",
			Port:     5432,
			Username: "admin",
			Database: "mydb",
			Password: "secret123",
		},
	})
	if err != nil {
		t.Fatalf("Create error: %v", err)
	}

	if job.Name != "psql-backup" {
		t.Errorf("expected name psql-backup, got %s", job.Name)
	}
	if job.Type != model.BackupJobTypePostgres {
		t.Errorf("expected type psql, got %s", job.Type)
	}
	if job.Schedule != "0 2 * * *" {
		t.Errorf("expected schedule 0 2 * * *, got %s", job.Schedule)
	}
	if job.Postgres == nil {
		t.Fatal("expected PSQL config to be set")
	}
	if job.Postgres.Hostname != "postgres.svc" {
		t.Errorf("expected hostname postgres.svc, got %s", job.Postgres.Hostname)
	}
	if job.Postgres.Password != "" {
		t.Errorf("expected password to be cleared from config, got %s", job.Postgres.Password)
	}
	expectedSecretRef := "psql-backup-psql-credentials"
	if job.Postgres.CredentialSecretRef != expectedSecretRef {
		t.Errorf("expected credentialSecretRef %s, got %s", expectedSecretRef, job.Postgres.CredentialSecretRef)
	}

	secret, err := clientset.CoreV1().Secrets("test-ns").Get(ctx, expectedSecretRef, metav1.GetOptions{})
	if err != nil {
		t.Fatalf("credential secret not found: %v", err)
	}
	if string(secret.Data["password"]) != "secret123" {
		t.Errorf("expected password secret123, got %s", string(secret.Data["password"]))
	}
	if string(secret.Data["hostname"]) != "postgres.svc" {
		t.Errorf("expected hostname postgres.svc, got %s", string(secret.Data["hostname"]))
	}
	if string(secret.Data["username"]) != "admin" {
		t.Errorf("expected username admin, got %s", string(secret.Data["username"]))
	}

	configMap, err := clientset.CoreV1().ConfigMaps("test-ns").Get(ctx, "psql-backup", metav1.GetOptions{})
	if err != nil {
		t.Fatalf("ConfigMap not found: %v", err)
	}
	if _, ok := configMap.Data["config"]; !ok {
		t.Error("expected 'config' key in ConfigMap data")
	}
}

func TestBackupJobRepositoryCreateS3(t *testing.T) {
	clientset := fake.NewClientset()
	backupJobs := newTestBackupJobs(t, clientset)
	ctx := context.Background()

	job, err := backupJobs.Create(ctx, &model.CreateBackupJobInput{
		Name:          "s3-backup",
		Namespace:     "test-ns",
		Type:          model.BackupJobTypeS3,
		Schedule:      "0 3 * * *",
		RepositoryRef: "test-ns/my-repo",
		S3: &model.S3Config{
			Endpoint:  "s3.amazonaws.com",
			Bucket:    "my-bucket",
			AccessKey: "AKID",
			SecretKey: "SECRET",
		},
	})
	if err != nil {
		t.Fatalf("Create error: %v", err)
	}

	if job.Type != model.BackupJobTypeS3 {
		t.Errorf("expected type s3, got %s", job.Type)
	}
	if job.S3 == nil {
		t.Fatal("expected S3 config to be set")
	}
	if job.S3.AccessKey != "" {
		t.Errorf("expected AccessKey to be cleared, got %s", job.S3.AccessKey)
	}
	if job.S3.SecretKey != "" {
		t.Errorf("expected SecretKey to be cleared, got %s", job.S3.SecretKey)
	}
	if job.S3.CredentialsSecretRef == nil {
		t.Fatal("expected CredentialsSecretRef to be set")
	}

	secretName := "s3-backup-s3-credentials"
	secret, err := clientset.CoreV1().Secrets("test-ns").Get(ctx, secretName, metav1.GetOptions{})
	if err != nil {
		t.Fatalf("credential secret not found: %v", err)
	}
	if string(secret.Data["accessKey"]) != "AKID" {
		t.Errorf("expected accessKey AKID, got %s", string(secret.Data["accessKey"]))
	}
	if string(secret.Data["secretKey"]) != "SECRET" {
		t.Errorf("expected secretKey SECRET, got %s", string(secret.Data["secretKey"]))
	}
}

func TestBackupJobRepositoryCreatePVC(t *testing.T) {
	clientset := fake.NewClientset()
	backupJobs := newTestBackupJobs(t, clientset)
	ctx := context.Background()

	job, err := backupJobs.Create(ctx, &model.CreateBackupJobInput{
		Name:          "pvc-backup",
		Namespace:     "test-ns",
		Type:          model.BackupJobTypePVC,
		Schedule:      "0 4 * * *",
		RepositoryRef: "test-ns/my-repo",
		PVC: &model.PVCConfig{
			ClaimName:               "my-pvc",
			VolumeSnapshotClassName: "csi-snapclass",
			SnapshotRetention:       3,
		},
	})
	if err != nil {
		t.Fatalf("Create error: %v", err)
	}

	if job.Type != model.BackupJobTypePVC {
		t.Errorf("expected type pvc, got %s", job.Type)
	}
	if job.PVC == nil {
		t.Fatal("expected PVC config to be set")
	}
	if job.PVC.ClaimName != "my-pvc" {
		t.Errorf("expected claimName my-pvc, got %s", job.PVC.ClaimName)
	}
	if job.PVC.VolumeSnapshotClassName != "csi-snapclass" {
		t.Errorf("expected volumeSnapshotClassName csi-snapclass, got %s", job.PVC.VolumeSnapshotClassName)
	}
	if job.PVC.SnapshotRetention != 3 {
		t.Errorf("expected snapshotRetention 3, got %d", job.PVC.SnapshotRetention)
	}
}

func TestBackupJobRepositoryUpdate_PreservesPassword(t *testing.T) {
	clientset := fake.NewClientset()
	backupJobs := newTestBackupJobs(t, clientset)
	ctx := context.Background()

	_, err := backupJobs.Create(ctx, &model.CreateBackupJobInput{
		Name:          "preserve-pw",
		Namespace:     "test-ns",
		Type:          model.BackupJobTypePostgres,
		Schedule:      "0 2 * * *",
		RepositoryRef: "test-ns/my-repo",
		Postgres: &model.PostgresConfig{
			Hostname: "postgres.svc",
			Port:     5432,
			Username: "admin",
			Database: "mydb",
			Password: "original-pass",
		},
	})
	if err != nil {
		t.Fatalf("Create error: %v", err)
	}

	secretName := "preserve-pw-psql-credentials"
	secret, err := clientset.CoreV1().Secrets("test-ns").Get(ctx, secretName, metav1.GetOptions{})
	if err != nil {
		t.Fatalf("get secret: %v", err)
	}
	if string(secret.Data["password"]) != "original-pass" {
		t.Fatalf("expected original-pass, got %s", string(secret.Data["password"]))
	}

	// an update without a password keeps the stored one
	_, err = backupJobs.Update(ctx, "test-ns", "preserve-pw", &model.UpdateBackupJobInput{
		Postgres: &model.PostgresConfig{
			Hostname: "new-postgres.svc",
			Username: "admin",
			Database: "mydb",
		},
	})
	if err != nil {
		t.Fatalf("Update error: %v", err)
	}

	secret, err = clientset.CoreV1().Secrets("test-ns").Get(ctx, secretName, metav1.GetOptions{})
	if err != nil {
		t.Fatalf("get secret after update: %v", err)
	}
	if string(secret.Data["password"]) != "original-pass" {
		t.Errorf("expected password to be preserved as original-pass, got %s", string(secret.Data["password"]))
	}
	if string(secret.Data["hostname"]) != "new-postgres.svc" {
		t.Errorf("expected hostname to be updated to new-postgres.svc, got %s", string(secret.Data["hostname"]))
	}
}

func TestBackupJobRepositoryDelete(t *testing.T) {
	clientset := fake.NewClientset()
	backupJobs := newTestBackupJobs(t, clientset)
	ctx := context.Background()

	_, err := backupJobs.Create(ctx, &model.CreateBackupJobInput{
		Name:          "delete-me",
		Namespace:     "test-ns",
		Type:          model.BackupJobTypePVC,
		Schedule:      "0 4 * * *",
		RepositoryRef: "test-ns/my-repo",
		PVC: &model.PVCConfig{
			ClaimName: "pvc1",
		},
	})
	if err != nil {
		t.Fatalf("Create error: %v", err)
	}

	_, err = clientset.CoreV1().ConfigMaps("test-ns").Get(ctx, "delete-me", metav1.GetOptions{})
	if err != nil {
		t.Fatalf("expected ConfigMap to exist: %v", err)
	}

	err = backupJobs.Delete(ctx, "test-ns", "delete-me")
	if err != nil {
		t.Fatalf("Delete error: %v", err)
	}

	_, err = clientset.CoreV1().ConfigMaps("test-ns").Get(ctx, "delete-me", metav1.GetOptions{})
	if err == nil {
		t.Error("expected ConfigMap to be deleted")
	}
}

func TestBackupJobRepositoryLabels(t *testing.T) {
	clientset := fake.NewClientset()
	backupJobs := newTestBackupJobs(t, clientset)
	ctx := context.Background()

	_, err := backupJobs.Create(ctx, &model.CreateBackupJobInput{
		Name:          "label-check",
		Namespace:     "test-ns",
		Type:          model.BackupJobTypePVC,
		Schedule:      "0 4 * * *",
		RepositoryRef: "test-ns/my-repo",
		PVC: &model.PVCConfig{
			ClaimName: "pvc1",
		},
	})
	if err != nil {
		t.Fatalf("Create error: %v", err)
	}

	configMap, err := clientset.CoreV1().ConfigMaps("test-ns").Get(ctx, "label-check", metav1.GetOptions{})
	if err != nil {
		t.Fatalf("Get ConfigMap error: %v", err)
	}

	labelVal, ok := configMap.Labels["go-cryo.github.com/config"]
	if !ok {
		t.Error("expected label go-cryo.github.com/config to be present")
	}
	if labelVal != "true" {
		t.Errorf("expected label value true, got %s", labelVal)
	}
}

func newTestBackupJobs(t *testing.T, clientset *fake.Clientset) *BackupJobRepository {
	t.Helper()
	backupJobs, err := NewBackupJobRepository(&BackupJobRepositoryOptions{ClientSet: clientset, Namespace: "test-ns"})
	if err != nil {
		t.Fatalf("NewBackupJobRepository: %v", err)
	}
	return backupJobs
}

func TestBackupJobRepositoryStagingVolumeRoundTrip(t *testing.T) {
	clientset := fake.NewClientset()
	backupJobs := newTestBackupJobs(t, clientset)
	ctx := context.Background()
	deadline := int64(172800)
	input := &model.CreateBackupJobInput{
		Name: "bucket", Namespace: "test-ns", Type: model.BackupJobTypeS3, Schedule: "0 3 * * *", RepositoryRef: "test-ns/my-repo",
		DeadlineSeconds: &deadline,
		S3:              &model.S3Config{Endpoint: "s3", Bucket: "data", StagingVolume: model.StagingVolumeEmptyDir, StagingSize: "20Gi"},
	}
	if _, err := backupJobs.Create(ctx, input); err != nil {
		t.Fatal(err)
	}
	job, err := backupJobs.Get(ctx, "test-ns", "bucket")
	if err != nil || job.S3.StagingVolume != model.StagingVolumeEmptyDir || job.S3.StagingSize != "20Gi" {
		t.Fatalf("Get = %+v, %v; want emptyDir with 20Gi", job, err)
	}
	if job.DeadlineSeconds == nil || *job.DeadlineSeconds != deadline {
		t.Errorf("DeadlineSeconds = %v, want 172800", job.DeadlineSeconds)
	}
	shorter := int64(3600)
	if updated, err := backupJobs.Update(ctx, "test-ns", "bucket", &model.UpdateBackupJobInput{DeadlineSeconds: &shorter}); err != nil || *updated.DeadlineSeconds != shorter {
		t.Errorf("Update deadline = %+v, %v", updated, err)
	}

	input.Name = "default-staging"
	input.DeadlineSeconds = nil
	input.S3 = &model.S3Config{Endpoint: "s3", Bucket: "data"}
	if _, err := backupJobs.Create(ctx, input); err != nil {
		t.Fatal(err)
	}
	configMap, err := clientset.CoreV1().ConfigMaps("test-ns").Get(ctx, "default-staging", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(configMap.Data["config"], "stagingVolume") || strings.Contains(configMap.Data["config"], "deadlineSeconds") {
		t.Errorf("an absent stagingVolume or deadlineSeconds was written:\n%s", configMap.Data["config"])
	}
}

func TestBackupJobRepositoryKeepsAnInvalidJobVisible(t *testing.T) {
	configMap := &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Name: "bucket", Namespace: "test-ns", ResourceVersion: "7", Labels: map[string]string{"go-cryo.github.com/config": "true"}},
		Data: map[string]string{"config": "type: s3\nschedule: \"0 3 * * *\"\nrepositoryRef: test-ns/my-repo\n" +
			"s3:\n  endpoint: s3\n  bucket: data\n  stagingVolume: emptyDir\n  stagingStorageClassName: fast\n"},
	}
	broken := &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Name: "broken", Namespace: "test-ns", Labels: map[string]string{"go-cryo.github.com/config": "true"}},
		Data:       map[string]string{"config": "type: [s3"},
	}
	empty := &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Name: "empty", Namespace: "test-ns", Labels: map[string]string{"go-cryo.github.com/config": "true"}},
	}
	backupJobs := newTestBackupJobs(t, fake.NewClientset(configMap, broken, empty))

	job, err := backupJobs.Get(context.Background(), "test-ns", "bucket")
	if err != nil || !strings.Contains(job.ConfigError, "s3.stagingStorageClassName") || job.Schedule != "0 3 * * *" || job.ConfigVersion != "7" {
		t.Fatalf("Get = %+v, %v; want the job as it parsed with the field's error and its version", job, err)
	}
	jobs, err := backupJobs.List(context.Background())
	if err != nil || len(jobs) != 3 {
		t.Fatalf("List = %v, %v; want all three invalid jobs listed", jobs, err)
	}
	// Only YAML that does not parse is unparsable: a missing data key or a broken rule an update can fix.
	wantCodes := map[string]model.ConfigErrorCode{"bucket": model.ConfigErrorInvalid, "broken": model.ConfigErrorUnparsable, "empty": model.ConfigErrorInvalid}
	for _, job := range jobs {
		if job.ConfigError == "" || job.ConfigErrorCode != wantCodes[job.Name] {
			t.Errorf("job %s listed with ConfigError %q, code %q; want an error with code %q", job.Name, job.ConfigError, job.ConfigErrorCode, wantCodes[job.Name])
		}
	}
}

// v0.5.3 stored and listed a GitOps schedule the scheduler cannot parse; now such a job is invalid, so it
// is alerted and shown instead of silently never running.
func TestBackupJobRepositoryMarksAnUnparsableScheduleInvalid(t *testing.T) {
	configMap := &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Name: "badcron", Namespace: "test-ns", Labels: map[string]string{"go-cryo.github.com/config": "true"}},
		Data:       map[string]string{"config": "type: s3\nschedule: nightly\nrepositoryRef: test-ns/my-repo\ns3:\n  endpoint: s3\n  bucket: data\n"},
	}
	job, err := newTestBackupJobs(t, fake.NewClientset(configMap)).Get(context.Background(), "test-ns", "badcron")
	if err != nil || !strings.HasPrefix(job.ConfigError, "backup job config invalid: schedule:") || job.Schedule != "nightly" {
		t.Fatalf("Get = %+v, %v; want the schedule's error and the schedule as stored", job, err)
	}
}

// psqlJobInput is a psql job input of the database at hostname with password.
func psqlJobInput(hostname, password string) *model.CreateBackupJobInput {
	return &model.CreateBackupJobInput{
		Name: "db", Namespace: "test-ns", Type: model.BackupJobTypePostgres, Schedule: "0 2 * * *", RepositoryRef: "test-ns/my-repo",
		Postgres: &model.PostgresConfig{Hostname: hostname, Username: "admin", Database: "app", Password: password},
	}
}

// credentials reads the data of the job db's psql credential Secret.
func credentials(t *testing.T, clientset *fake.Clientset) map[string][]byte {
	t.Helper()
	secret, err := clientset.CoreV1().Secrets("test-ns").Get(context.Background(), "db-psql-credentials", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	return secret.Data
}

// A create under a name that is taken answers its conflict and leaves the existing job's credentials alone.
func TestBackupJobRepositoryRefusedCreateKeepsTheCredentials(t *testing.T) {
	clientset := fake.NewClientset()
	backupJobs := newTestBackupJobs(t, clientset)
	if _, err := backupJobs.Create(context.Background(), psqlJobInput("live.db", "live-password")); err != nil {
		t.Fatal(err)
	}

	_, err := backupJobs.Create(context.Background(), psqlJobInput("other.db", "other-password"))
	if !errors.Is(err, model.ErrConflict) {
		t.Fatalf("Create of a taken name = %v, want ErrConflict", err)
	}
	if data := credentials(t, clientset); string(data["hostname"]) != "live.db" || string(data["password"]) != "live-password" {
		t.Errorf("credentials %s/%s after the refused create, want the live job's", data["hostname"], data["password"])
	}
}

// An update refused for a concurrent change leaves the credentials as they were.
func TestBackupJobRepositoryRefusedUpdateKeepsTheCredentials(t *testing.T) {
	clientset := fake.NewClientset()
	backupJobs := newTestBackupJobs(t, clientset)
	if _, err := backupJobs.Create(context.Background(), psqlJobInput("live.db", "live-password")); err != nil {
		t.Fatal(err)
	}
	clientset.PrependReactor("update", "configmaps", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, apierrors.NewConflict(schema.GroupResource{Resource: "configmaps"}, "db", errors.New("the object has been modified"))
	})

	_, err := backupJobs.Update(context.Background(), "test-ns", "db", &model.UpdateBackupJobInput{
		Postgres: &model.PostgresConfig{Hostname: "other.db", Username: "admin", Database: "app", Password: "other-password"},
	})
	if !errors.Is(err, model.ErrConflict) {
		t.Fatalf("Update = %v, want ErrConflict", err)
	}
	if data := credentials(t, clientset); string(data["hostname"]) != "live.db" || string(data["password"]) != "live-password" {
		t.Errorf("credentials %s/%s after the refused update, want the stored ones", data["hostname"], data["password"])
	}
}

// A create whose Secret write fails leaves no job behind, and removes only the ConfigMap it created.
func TestBackupJobRepositoryCreateRemovesTheConfigWhenItsSecretFails(t *testing.T) {
	clientset := fake.NewClientset()
	backupJobs := newTestBackupJobs(t, clientset)
	clientset.PrependReactor("create", "configmaps", func(action k8stesting.Action) (bool, runtime.Object, error) {
		action.(k8stesting.CreateAction).GetObject().(*corev1.ConfigMap).UID = "created-uid" // the fake assigns none
		return false, nil, nil
	})
	clientset.PrependReactor("create", "secrets", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, apierrors.NewForbidden(schema.GroupResource{Resource: "secrets"}, "db-psql-credentials", errors.New("RBAC"))
	})
	var precondition *metav1.Preconditions
	clientset.PrependReactor("delete", "configmaps", func(action k8stesting.Action) (bool, runtime.Object, error) {
		precondition = action.(k8stesting.DeleteAction).GetDeleteOptions().Preconditions
		return false, nil, nil
	})

	if _, err := backupJobs.Create(context.Background(), psqlJobInput("live.db", "live-password")); err == nil {
		t.Fatal("Create = nil, want the failed Secret write")
	}
	if _, err := backupJobs.Get(context.Background(), "test-ns", "db"); !errors.Is(err, model.ErrNotFound) {
		t.Errorf("Get after the failed create = %v, want ErrNotFound", err)
	}
	if precondition == nil || precondition.UID == nil || *precondition.UID != "created-uid" {
		t.Errorf("rollback precondition %+v, want the created ConfigMap's UID", precondition)
	}
}

// An update whose Secret write fails restores the previous config, so config and credentials never
// diverge, and guards the restore with the resourceVersion it wrote.
func TestBackupJobRepositoryUpdateRestoresTheConfigWhenItsSecretFails(t *testing.T) {
	clientset := fake.NewClientset()
	backupJobs := newTestBackupJobs(t, clientset)
	ctx := context.Background()
	if _, err := backupJobs.Create(ctx, psqlJobInput("live.db", "live-password")); err != nil {
		t.Fatal(err)
	}
	var written []string
	clientset.PrependReactor("update", "configmaps", func(action k8stesting.Action) (bool, runtime.Object, error) {
		configMap := action.(k8stesting.UpdateAction).GetObject().(*corev1.ConfigMap)
		written = append(written, configMap.ResourceVersion)
		configMap.ResourceVersion = "written" // the fake assigns none
		return false, nil, nil
	})
	clientset.PrependReactor("update", "secrets", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, apierrors.NewForbidden(schema.GroupResource{Resource: "secrets"}, "db-psql-credentials", errors.New("RBAC"))
	})

	_, err := backupJobs.Update(ctx, "test-ns", "db", &model.UpdateBackupJobInput{
		Postgres: &model.PostgresConfig{Hostname: "other.db", Username: "admin", Database: "app", Password: "other-password"},
	})
	if err == nil {
		t.Fatal("Update = nil, want the failed Secret write")
	}
	job, err := backupJobs.Get(ctx, "test-ns", "db")
	if err != nil || job.Postgres == nil || job.Postgres.Hostname != "live.db" {
		t.Errorf("Get after the failed update = %+v, %v; want the previous config", job, err)
	}
	if len(written) != 2 || written[1] != "written" {
		t.Errorf("ConfigMap updates with resourceVersions %q, want the restore guarded by the written one", written)
	}
}

// storedConfig is the backup job ConfigMap test-ns/name holding config as it is, valid or not.
func storedConfig(name, config string) *corev1.ConfigMap {
	return &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "test-ns", Labels: map[string]string{"go-cryo.github.com/config": "true"}},
		Data:       map[string]string{"config": config},
	}
}

// A GitOps config that misses a required field is repaired by an update that supplies it.
func TestBackupJobRepositoryUpdateRepairsAMissingField(t *testing.T) {
	backupJobs := newTestBackupJobs(t, fake.NewClientset(
		storedConfig("noschedule", "type: s3\nrepositoryRef: test-ns/my-repo\ns3:\n  endpoint: s3\n  bucket: data\n"),
		storedConfig("notype", "schedule: \"0 2 * * *\"\nrepositoryRef: test-ns/my-repo\ns3:\n  endpoint: s3\n  bucket: data\n"),
	))
	ctx := context.Background()

	job, err := backupJobs.Update(ctx, "test-ns", "noschedule", &model.UpdateBackupJobInput{Schedule: "0 2 * * *"})
	if err != nil || job.ConfigError != "" || job.Schedule != "0 2 * * *" {
		t.Errorf("Update of the missing schedule = %+v, %v; want a valid job", job, err)
	}
	job, err = backupJobs.Update(ctx, "test-ns", "notype", &model.UpdateBackupJobInput{Type: model.BackupJobTypeS3})
	if err != nil || job.ConfigError != "" || job.Type != model.BackupJobTypeS3 {
		t.Errorf("Update of the missing type = %+v, %v; want a valid s3 job", job, err)
	}
	var fieldError *model.FieldError
	if _, err := backupJobs.Update(ctx, "test-ns", "notype", &model.UpdateBackupJobInput{Type: model.BackupJobTypePVC}); !errors.As(err, &fieldError) || fieldError.Field != "type" {
		t.Errorf("Update changing a valid type = %v, want a type field error", err)
	}
}

// A stored config that misses its psql or s3 block is repaired by an update that supplies the block, also
// together with the missing type.
func TestBackupJobRepositoryUpdateRepairsAMissingBlock(t *testing.T) {
	backupJobs := newTestBackupJobs(t, fake.NewClientset(
		storedConfig("nopsql", "type: psql\nschedule: \"0 2 * * *\"\nrepositoryRef: test-ns/my-repo\n"),
		storedConfig("nos3", "type: s3\nschedule: \"0 2 * * *\"\nrepositoryRef: test-ns/my-repo\n"),
		storedConfig("nothing", "schedule: \"0 2 * * *\"\nrepositoryRef: test-ns/my-repo\n"),
	))
	ctx := context.Background()
	postgres := func() *model.PostgresConfig {
		return &model.PostgresConfig{Hostname: "db", Username: "admin", Database: "app", Password: "secret"}
	}

	for name, input := range map[string]*model.UpdateBackupJobInput{
		"nopsql":  {Postgres: postgres()},
		"nos3":    {S3: &model.S3Config{Endpoint: "s3", Bucket: "data", AccessKey: "AKID", SecretKey: "SECRET"}},
		"nothing": {Type: model.BackupJobTypePostgres, Postgres: postgres()},
	} {
		job, err := backupJobs.Update(ctx, "test-ns", name, input)
		if err != nil || job.ConfigError != "" || (job.Postgres == nil && job.S3 == nil) {
			t.Errorf("Update of %s supplying the block = %+v, %v; want a valid job", name, job, err)
		}
	}
}

// An update that leaves a required field missing is refused naming it; stored YAML that does not parse
// is a conflict only the ConfigMap fixes.
func TestBackupJobRepositoryUpdateRefusesWhatItCannotRepair(t *testing.T) {
	backupJobs := newTestBackupJobs(t, fake.NewClientset(
		storedConfig("noschedule", "type: s3\nrepositoryRef: test-ns/my-repo\ns3:\n  endpoint: s3\n  bucket: data\n"),
		storedConfig("broken", "type: [s3"),
	))
	ctx := context.Background()

	var fieldError *model.FieldError
	if _, err := backupJobs.Update(ctx, "test-ns", "noschedule", &model.UpdateBackupJobInput{Image: "worker:2"}); !errors.As(err, &fieldError) || fieldError.Field != "schedule" {
		t.Errorf("Update that leaves the schedule missing = %v, want a schedule field error", err)
	}
	if _, err := backupJobs.Update(ctx, "test-ns", "broken", &model.UpdateBackupJobInput{Schedule: "0 2 * * *"}); !errors.Is(err, model.ErrConflict) {
		t.Errorf("Update of unparsable YAML = %v, want ErrConflict", err)
	}
}
