package alert

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-cryo/cryo/internal/model"
	"github.com/go-cryo/cryo/internal/repository"
	"github.com/govengers/mail"
	"github.com/govengers/mail/mailtest"
	"github.com/govengers/mail/smtp"
	"github.com/robfig/cron/v3"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
)

func at(s string) time.Time {
	t, err := time.Parse("2006-01-02 15:04", s)
	if err != nil {
		panic(err)
	}
	return t
}

func TestOverdueSince(t *testing.T) {
	daily, _ := cron.ParseStandard("40 3 * * *")
	created := at("2026-09-01 00:00")
	grace := 6 * time.Hour

	tests := []struct {
		name        string
		created     time.Time
		lastSuccess time.Time
		now         time.Time
		wantOverdue bool
		wantDue     time.Time
	}{
		{"succeeded today", created, at("2026-09-23 03:47"), at("2026-09-23 12:00"), false, at("2026-09-23 03:40")},
		{"today's run missing, still in grace", created, at("2026-09-22 03:47"), at("2026-09-23 09:00"), false, at("2026-09-22 03:40")},
		{"today's run missing, grace passed", created, at("2026-09-22 03:47"), at("2026-09-23 09:41"), true, at("2026-09-23 03:40")},
		{"never succeeded", created, time.Time{}, at("2026-09-23 12:00"), true, at("2026-09-23 03:40")},
		{"job created after last due time", at("2026-09-23 08:00"), time.Time{}, at("2026-09-23 20:00"), false, time.Time{}},
		{"manual run after due time counts", created, at("2026-09-23 16:29"), at("2026-09-23 20:00"), false, at("2026-09-23 03:40")},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			due, overdue := overdueSince(daily, tt.created, tt.lastSuccess, tt.now, grace)
			if overdue != tt.wantOverdue || !due.Equal(tt.wantDue) {
				t.Errorf("got (%s, %v), want (%s, %v)", due, overdue, tt.wantDue, tt.wantOverdue)
			}
		})
	}
}

// smtpServer is a fake SMTP server that answers MAIL with 451 while reject is set.
type smtpServer struct {
	*mailtest.SMTPServer
	reject atomic.Bool
}

func newSMTPServer(t *testing.T) *smtpServer {
	t.Helper()
	server := &smtpServer{}
	server.SMTPServer = mailtest.NewSMTPServer(t, &mailtest.SMTPServerOptions{Reply: func(command string) string {
		if server.reject.Load() && strings.HasPrefix(command, "MAIL") {
			return "451 try later"
		}
		return ""
	}})
	return server
}

// mailer sends through the fake server like production does: smtp transport behind a mail.Mailer.
func (s *smtpServer) mailer(t *testing.T) *mail.Mailer {
	t.Helper()
	transport, err := smtp.New(&smtp.Options{Host: s.Host(), Port: s.Port(), Security: smtp.SecurityNone})
	if err != nil {
		t.Fatal(err)
	}
	mailer, err := mail.New(&mail.Options{Transport: transport, From: "cryo@example.org"})
	if err != nil {
		t.Fatal(err)
	}
	return mailer
}

func (s *smtpServer) sent() []*mailtest.SMTPMessage {
	return s.Messages()
}

func TestRunFailedMailCarriesTheLogTail(t *testing.T) {
	server := newSMTPServer(t)
	alerter := NewAlerter(server.mailer(t), []string{"a@example.org", "b@example.org"}, "[cryo]", nil, nil, 6*time.Hour)
	job := &model.BackupJob{Name: "db", Namespace: "ops", Type: model.BackupJobTypePostgres, Schedule: "40 3 * * *"}
	run := &model.BackupRun{Name: "cryo-psql-db-1", Message: "job ops/cryo-psql-db-1 failed: BackoffLimitExceeded\n\nlast log lines of pod cryo-psql-db-1-x:\npg_dump: error: relation dropped"}

	alerter.RunFailed(job, run)

	messages := server.sent()
	if len(messages) != 1 {
		t.Fatalf("got %d messages, want 1", len(messages))
	}
	message := messages[0].Message
	if message.Subject != "[cryo] backup failed: ops/db" || len(messages[0].To) != 2 {
		t.Errorf("subject %q to %v", message.Subject, messages[0].To)
	}
	for _, want := range []string{"cryo-psql-db-1", "pg_dump: error: relation dropped"} {
		if !strings.Contains(message.Text, want) {
			t.Errorf("mail text missing %q:\n%s", want, message.Text)
		}
	}
}

func TestCheckOverdue_AlertsOnceAndRetriesFailedSends(t *testing.T) {
	cm := &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{
			Name: "cnpg-intranet", Namespace: "ops",
			Labels:            map[string]string{"go-cryo.github.com/config": "true"},
			CreationTimestamp: metav1.NewTime(at("2026-09-01 00:00")),
		},
		Data: map[string]string{"config": "type: psql\nschedule: \"40 3 * * *\"\nrepositoryRef: ops/cnpg-intranet\npsql:\n  hostname: db\n  username: u\n  database: d\n  credentialSecretRef: s\n"},
	}
	// Last success two days ago: today's and yesterday's runs never happened.
	succeeded := &batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: "run-1", Namespace: "ops", Labels: map[string]string{
			"go-cryo.github.com/backup-job": "cnpg-intranet", "go-cryo.github.com/backup-job-namespace": "ops",
		}},
		Status: batchv1.JobStatus{Conditions: []batchv1.JobCondition{{
			Type: batchv1.JobComplete, Status: corev1.ConditionTrue, LastTransitionTime: metav1.NewTime(at("2026-09-21 03:47")),
		}}},
	}
	cs := fake.NewSimpleClientset(cm, succeeded)

	srv := newSMTPServer(t)
	alerter := NewAlerter(srv.mailer(t), []string{"a@example.org"}, "[cryo]", newBackupJobs(t, cs), newBackupRuns(t, cs), 6*time.Hour)
	now := at("2026-09-23 12:00")

	srv.reject.Store(true)
	alerter.checkOverdue(context.Background(), now)
	if len(srv.sent()) != 0 {
		t.Fatal("rejected mail should not count as sent")
	}

	srv.reject.Store(false)
	alerter.checkOverdue(context.Background(), now)
	alerter.checkOverdue(context.Background(), now.Add(15*time.Minute))
	msgs := srv.sent()
	if len(msgs) != 1 {
		t.Fatalf("got %d mails, want exactly 1 (retry after rejection, then no repeat)", len(msgs))
	}
	if text := msgs[0].Message.Text; !strings.Contains(text, "ops/cnpg-intranet") || !strings.Contains(text, "2026-09-21 03:47") {
		t.Errorf("digest missing job or last success:\n%s", text)
	}

	// The next day's due time is a new incident and alerts again.
	alerter.checkOverdue(context.Background(), now.Add(24*time.Hour))
	if len(srv.sent()) != 2 {
		t.Errorf("got %d mails, want a second alert for the next missed run", len(srv.sent()))
	}
}

func newBackupJobs(t *testing.T, clientSet *fake.Clientset) *repository.BackupJobRepository {
	t.Helper()
	backupJobs, err := repository.NewBackupJobRepository(&repository.BackupJobRepositoryOptions{ClientSet: clientSet})
	if err != nil {
		t.Fatalf("NewBackupJobRepository: %v", err)
	}
	return backupJobs
}

func newBackupRuns(t *testing.T, clientSet *fake.Clientset) *repository.BackupRunRepository {
	t.Helper()
	backupRuns, err := repository.NewBackupRunRepository(&repository.BackupRunRepositoryOptions{ClientSet: clientSet})
	if err != nil {
		t.Fatalf("NewBackupRunRepository: %v", err)
	}
	return backupRuns
}
