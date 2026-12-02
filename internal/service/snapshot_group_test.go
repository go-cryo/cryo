package service

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/go-cryo/cryo/internal/model"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func psqlJob(namespace, name, repository, database string) *model.BackupJob {
	return &model.BackupJob{Namespace: namespace, Name: name, RepositoryRef: repository, Type: model.BackupJobTypePostgres, Postgres: &model.PostgresConfig{Database: database}}
}

func TestSharedSnapshotGroupsFindsAndWarnsTheJobsThatShareAGroup(t *testing.T) {
	first := psqlJob("ops", "app-eu", "ops/backups", "app")
	second := psqlJob("ops", "app-us", "ops/backups", "app")
	volume := &model.BackupJob{Namespace: "web", Name: "app-files", RepositoryRef: "ops/backups", Type: model.BackupJobTypePVC, PVC: &model.PVCConfig{ClaimName: "app"}}
	otherRepository := psqlJob("ops", "app-dev", "ops/dev", "app")
	otherDatabase := psqlJob("ops", "billing", "ops/backups", "billing")
	invalid := psqlJob("ops", "broken", "ops/backups", "app")
	invalid.ConfigError = "schedule: is required"

	jobs := []*model.BackupJob{first, second, volume, otherRepository, otherDatabase, invalid}

	groups := sharedSnapshotGroups(jobs)
	if len(groups) != 1 || groups[0].group != "app-backup" || groups[0].repository != "ops/backups" ||
		strings.Join(groups[0].jobs, " ") != "ops/app-eu ops/app-us web/app-files" {
		t.Fatalf("groups %+v, want app-backup of ops/backups shared by the two psql jobs and the pvc job", groups)
	}
	if len(first.Warnings) != 0 {
		t.Fatalf("finding the groups warned ops/app-eu %+v, want the jobs untouched", first.Warnings)
	}
	attachSharedGroupWarnings(groups, jobs)
	if len(first.Warnings) != 1 || first.Warnings[0].Code != model.BackupJobWarningSharedSnapshotGroup ||
		strings.Join(first.Warnings[0].Jobs, " ") != "ops/app-us web/app-files" || !strings.Contains(first.Warnings[0].Message, "app-backup") {
		t.Errorf("warnings of ops/app-eu %+v, want the shared group naming the two other jobs", first.Warnings)
	}
	for _, job := range []*model.BackupJob{otherRepository, otherDatabase, invalid} {
		if len(job.Warnings) != 0 {
			t.Errorf("job %s warned %+v, want none", job.Name, job.Warnings)
		}
	}
}

// addPSQLConfig stores the psql backup job namespace ops, name, of database into the repository ops/nightly.
func addPSQLConfig(t *testing.T, repositories *testRepositories, name, database string) {
	t.Helper()
	addPSQLConfigInto(t, repositories, name, database, "ops/nightly")
}

// addPSQLConfigInto stores the psql backup job namespace ops, name, of database into repositoryRef.
func addPSQLConfigInto(t *testing.T, repositories *testRepositories, name, database, repositoryRef string) {
	t.Helper()
	if err := repositories.clientSet.Tracker().Add(&corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "ops", Labels: map[string]string{"go-cryo.github.com/config": "true"}},
		Data: map[string]string{"config": "type: psql\nschedule: \"40 3 * * *\"\nrepositoryRef: " + repositoryRef + "\npsql:\n  hostname: db\n  username: u\n" +
			"  database: " + database + "\n  credentialSecretRef: s\n"},
	}); err != nil {
		t.Fatal(err)
	}
}

func TestBackupJobServiceReadsCarryTheSharedGroupWarning(t *testing.T) {
	repositories := newTestRepositories(t)
	addPSQLConfig(t, repositories, "app-eu", "app")
	addPSQLConfig(t, repositories, "app-us", "app")
	backupJobs := newTestBackupJobService(t, repositories, &fakeSchedule{}, &fakeRunner{names: make(chan string, 1)})

	jobs, err := backupJobs.List(context.Background())
	if err != nil || len(jobs) != 2 || len(jobs[0].Warnings) != 1 || len(jobs[1].Warnings) != 1 {
		t.Fatalf("List = %+v, %v; want both jobs warned", jobs, err)
	}
	job, err := backupJobs.Get(context.Background(), "ops", "app-us")
	if err != nil || len(job.Warnings) != 1 || strings.Join(job.Warnings[0].Jobs, " ") != "ops/app-eu" {
		t.Errorf("Get = %+v, %v; want the warning naming ops/app-eu", job, err)
	}
}

// A repositoryRef without a namespace names the repository of the watched namespace: the job shares the
// group of the job that names that repository in full.
func TestBackupJobServiceWarnsAJobWhoseRefOmitsTheNamespace(t *testing.T) {
	repositories := newTestRepositories(t) // watches ops
	addPSQLConfig(t, repositories, "app-eu", "app")
	addPSQLConfigInto(t, repositories, "app-us", "app", "/nightly")
	backupJobs := newTestBackupJobService(t, repositories, &fakeSchedule{}, &fakeRunner{names: make(chan string, 1)})

	jobs, err := backupJobs.List(context.Background())
	if err != nil || len(jobs) != 2 {
		t.Fatalf("List = %+v, %v; want two jobs", jobs, err)
	}
	for _, job := range jobs {
		if job.RepositoryRef != "ops/nightly" || len(job.Warnings) != 1 {
			t.Errorf("job %s: repositoryRef %q, warnings %+v; want ops/nightly and the shared group", job.Name, job.RepositoryRef, job.Warnings)
		}
	}
}

func TestAlertServiceMailsASharedSnapshotGroupOnce(t *testing.T) {
	repositories := overdueFixture(t) // ops/cnpg-intranet backs up database d into ops/cnpg-intranet
	if err := repositories.clientSet.Tracker().Add(&corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Name: "cnpg-copy", Namespace: "ops", Labels: map[string]string{"go-cryo.github.com/config": "true"}, CreationTimestamp: metav1.NewTime(at("2026-09-01 00:00"))},
		Data:       map[string]string{"config": "type: psql\nschedule: \"40 3 * * *\"\nrepositoryRef: ops/cnpg-intranet\nsuspend: true\npsql:\n  hostname: other\n  username: u\n  database: d\n  credentialSecretRef: s\n"},
	}); err != nil {
		t.Fatal(err)
	}
	server := newSMTPServer(t)
	events := &eventRecorder{}
	alerts := newTestAlertService(t, repositories, server.mailer(t), events)
	now := at("2026-09-21 12:00") // the last success was this night, so nothing is overdue

	alerts.sendOverdueDigest(context.Background(), now)
	alerts.sendOverdueDigest(context.Background(), now.Add(15*time.Minute))
	messages := server.Messages()
	if len(messages) != 1 {
		t.Fatalf("got %d mails, want one for the shared group", len(messages))
	}
	if subject, text := messages[0].Message.Subject, messages[0].Message.Text; subject != "[cryo] 1 snapshot group(s) shared" ||
		!strings.Contains(text, "d-backup") || !strings.Contains(text, "ops/cnpg-copy, ops/cnpg-intranet") {
		t.Errorf("mail %q:\n%s\nwant the group and both jobs", subject, text)
	}
	if alert := events.last(t)["alert"].(map[string]any); alert["shared_groups"] != 1 {
		t.Errorf("event alert fields %v, want shared_groups 1", alert)
	}
}
