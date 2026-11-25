package service

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-cryo/cryo/internal/model"
	"github.com/govengers/mail"
	"github.com/govengers/mail/mailtest"
	"github.com/govengers/mail/smtp"
	wideevent "github.com/govengers/wide-event-logger"
	"github.com/robfig/cron/v3"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func at(moment string) time.Time {
	parsed, err := time.Parse("2006-01-02 15:04", moment)
	if err != nil {
		panic(err)
	}
	return parsed
}

func TestOverdueSince(t *testing.T) {
	daily, err := cron.ParseStandard("40 3 * * *")
	if err != nil {
		t.Fatal(err)
	}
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
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			due, overdue := overdueSince(daily, test.created, test.lastSuccess, test.now, grace)
			if overdue != test.wantOverdue || !due.Equal(test.wantDue) {
				t.Errorf("got (%s, %v), want (%s, %v)", due, overdue, test.wantDue, test.wantOverdue)
			}
		})
	}
}

// smtpServer is a fake SMTP server that answers MAIL with 451 while reject is set.
func TestJudgeOverdue(t *testing.T) {
	daily, err := cron.ParseStandard("40 3 * * *")
	if err != nil {
		t.Fatal(err)
	}
	now := at("2026-09-23 12:00")
	due := at("2026-09-23 03:40") // the latest due time at least 6 h ago
	tests := []struct {
		name        string
		lastSuccess time.Time
		live        bool
		alerted     time.Time
		want        overdueVerdict
	}{
		{"succeeded after the due time", at("2026-09-23 03:47"), false, time.Time{}, overdueNot},
		{"missed the due time", at("2026-09-22 03:47"), false, time.Time{}, overdueAlert},
		{"missed it and was alerted for it", at("2026-09-22 03:47"), false, due, overdueAlerted},
		{"missed it and was alerted for the day before", at("2026-09-21 03:47"), false, at("2026-09-22 03:40"), overdueAlert},
		{"late with a live run", at("2026-09-22 03:47"), true, time.Time{}, overdueRunning},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			gotDue, verdict := judgeOverdue(&overdueFacts{
				schedule: daily, created: at("2026-09-01 00:00"), lastSuccess: test.lastSuccess, live: test.live,
				alerted: test.alerted, now: now, after: 6 * time.Hour,
			})
			if verdict != test.want {
				t.Errorf("verdict %d, want %d", verdict, test.want)
			}
			if verdict != overdueRunning && !gotDue.Equal(due) {
				t.Errorf("due %s, want %s", gotDue, due)
			}
		})
	}
}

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

// mailer sends through the fake server like production does: the smtp transport behind a mail.Mailer.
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

func newTestAlertService(t *testing.T, repositories *testRepositories, mailer mailSender, events *eventRecorder) *AlertService {
	t.Helper()
	alerts, err := NewAlertService(&AlertServiceOptions{
		Mailer:        mailer,
		To:            []string{"a@example.org", "b@example.org"},
		SubjectPrefix: "[cryo]",
		BackupJobs:    repositories.backupJobs,
		Runs:          repositories.backupRuns,
		OverdueAfter:  6 * time.Hour,
		Emitter:       events,
	})
	if err != nil {
		t.Fatal(err)
	}
	return alerts
}

func TestAlertServiceRunFailedMailCarriesTheLogTail(t *testing.T) {
	server := newSMTPServer(t)
	events := &eventRecorder{}
	alerts := newTestAlertService(t, newTestRepositories(t), server.mailer(t), events)
	job := &model.BackupJob{Name: "db", Namespace: "ops", Type: model.BackupJobTypePostgres, Schedule: "40 3 * * *"}
	run := &model.BackupRun{
		Name:    "cryo-psql-db-1",
		Message: "job ops/cryo-psql-db-1 failed: BackoffLimitExceeded\n\nlast log lines of pod cryo-psql-db-1-x:\npg_dump: error: relation dropped",
	}

	alerts.RunFailed(context.Background(), job, run)

	messages := server.Messages()
	if len(messages) != 1 {
		t.Fatalf("got %d messages, want 1", len(messages))
	}
	if messages[0].Message.Subject != "[cryo] backup failed: ops/db" || len(messages[0].To) != 2 {
		t.Errorf("subject %q to %v", messages[0].Message.Subject, messages[0].To)
	}
	for _, want := range []string{"cryo-psql-db-1", "pg_dump: error: relation dropped"} {
		if !strings.Contains(messages[0].Message.Text, want) {
			t.Errorf("mail text missing %q:\n%s", want, messages[0].Message.Text)
		}
	}
	fields := events.only(t)
	if fields[wideevent.KeyName] != "alert.run_failed" || fields[wideevent.KeyOutcome] != wideevent.OutcomeSuccess {
		t.Errorf("event %v", fields)
	}
	email, _ := fields["email"].(map[string]any)
	if email["subject"] != "[cryo] backup failed: ops/db" || email["recipients"] != 2 || email["result"] != "sent" {
		t.Errorf("email fields %v, want the subject, two recipients and sent", email)
	}
	if _, timed := email["duration"].(time.Duration); !timed {
		t.Errorf("email.duration = %v, want a duration", email["duration"])
	}
}

func TestAlertServiceRunFailedSendsUnderTheRunsContext(t *testing.T) {
	server := newSMTPServer(t)
	events := &eventRecorder{}
	alerts := newTestAlertService(t, newTestRepositories(t), server.mailer(t), events)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	alerts.RunFailed(ctx, &model.BackupJob{Name: "db", Namespace: "ops"}, &model.BackupRun{Name: "run", Message: "failed"})

	if len(server.Messages()) != 0 || events.only(t)[wideevent.KeyOutcome] != wideevent.OutcomeFailure {
		t.Errorf("a mail went out under an ended context, or its failure was not recorded")
	}
}

// overdueFixture stores the psql job ops/cnpg-intranet, created 01.09., due daily at 03:40, whose last
// success was 21.09. 03:47.
func overdueFixture(t *testing.T) *testRepositories {
	t.Helper()
	repositories := newTestRepositories(t)
	configMap := &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{
			Name: "cnpg-intranet", Namespace: "ops",
			Labels:            map[string]string{"go-cryo.github.com/config": "true"},
			CreationTimestamp: metav1.NewTime(at("2026-09-01 00:00")),
		},
		Data: map[string]string{"config": "type: psql\nschedule: \"40 3 * * *\"\nrepositoryRef: ops/cnpg-intranet\npsql:\n  hostname: db\n  username: u\n  database: d\n  credentialSecretRef: s\n"},
	}
	if err := repositories.clientSet.Tracker().Add(configMap); err != nil {
		t.Fatal(err)
	}
	addWorkerJob(t, repositories, "run-1", &batchv1.JobCondition{
		Type: batchv1.JobComplete, Status: corev1.ConditionTrue, LastTransitionTime: metav1.NewTime(at("2026-09-21 03:47")),
	})
	return repositories
}

// addWorkerJob stores a worker Job of ops/cnpg-intranet; without a final condition it is still running.
func addWorkerJob(t *testing.T, repositories *testRepositories, name string, condition *batchv1.JobCondition) {
	t.Helper()
	job := &batchv1.Job{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "ops", Labels: map[string]string{
		"go-cryo.github.com/backup-job": "cnpg-intranet", "go-cryo.github.com/backup-job-namespace": "ops",
	}}}
	if condition != nil {
		job.Status.Conditions = []batchv1.JobCondition{*condition}
	}
	if err := repositories.clientSet.Tracker().Add(job); err != nil {
		t.Fatal(err)
	}
}

func TestAlertServiceCheckOverdueAlertsOnceAndRetriesFailedSends(t *testing.T) {
	repositories := overdueFixture(t)
	server := newSMTPServer(t)
	events := &eventRecorder{}
	alerts := newTestAlertService(t, repositories, server.mailer(t), events)
	now := at("2026-09-23 12:00")

	server.reject.Store(true)
	alerts.sendOverdueDigest(context.Background(), now)
	if len(server.Messages()) != 0 {
		t.Fatal("a rejected mail counted as sent")
	}
	if fields := events.last(t); fields[wideevent.KeyOutcome] != wideevent.OutcomeFailure || fields["email"].(map[string]any)["result"] != "failed" {
		t.Errorf("event %v, want the failed send recorded", fields)
	}

	server.reject.Store(false)
	alerts.sendOverdueDigest(context.Background(), now)
	alerts.sendOverdueDigest(context.Background(), now.Add(15*time.Minute))
	messages := server.Messages()
	if len(messages) != 1 {
		t.Fatalf("got %d mails, want exactly 1 (retry after rejection, then no repeat)", len(messages))
	}
	if text := messages[0].Message.Text; !strings.Contains(text, "ops/cnpg-intranet") || !strings.Contains(text, "2026-09-21 03:47") {
		t.Errorf("digest missing job or last success:\n%s", text)
	}

	// The next day's due time is a new incident and alerts again.
	alerts.sendOverdueDigest(context.Background(), now.Add(24*time.Hour))
	if len(server.Messages()) != 2 {
		t.Errorf("got %d mails, want a second alert for the next missed run", len(server.Messages()))
	}
}

func TestAlertServiceCheckOverdueSkipsARunningJob(t *testing.T) {
	repositories := overdueFixture(t)
	addWorkerJob(t, repositories, "run-2", nil) // started after the last due time, still uploading
	server := newSMTPServer(t)
	events := &eventRecorder{}
	alerts := newTestAlertService(t, repositories, server.mailer(t), events)

	alerts.sendOverdueDigest(context.Background(), at("2026-09-23 12:00"))

	if messages := server.Messages(); len(messages) != 0 {
		t.Fatalf("a job with a run in progress was mailed as overdue:\n%s", messages[0].Message.Text)
	}
	fields := events.only(t)
	if alert := fields["alert"].(map[string]any); alert["running"] != 1 || alert["overdue"] != 0 {
		t.Errorf("event %v, want one running and no overdue job", fields)
	}
}

func TestAlertServiceCheckOverdueMailsAnInvalidConfigOncePerVersion(t *testing.T) {
	repositories := overdueFixture(t)
	configMaps := repositories.clientSet.CoreV1().ConfigMaps("ops")
	configMap, err := configMaps.Get(context.Background(), "cnpg-intranet", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	configMap.ResourceVersion = "2"
	configMap.Data["config"] += "  stagingVolume: tmpfs\n"
	if _, err := configMaps.Update(context.Background(), configMap, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	server := newSMTPServer(t)
	alerts := newTestAlertService(t, repositories, server.mailer(t), &eventRecorder{})
	now := at("2026-09-21 12:00") // the last success was this night, so the job is not overdue

	alerts.sendOverdueDigest(context.Background(), now)
	alerts.sendOverdueDigest(context.Background(), now.Add(15*time.Minute))
	messages := server.Messages()
	if len(messages) != 1 {
		t.Fatalf("got %d mails, want one for the invalid config", len(messages))
	}
	if subject, text := messages[0].Message.Subject, messages[0].Message.Text; subject != "[cryo] 1 backup config(s) invalid" ||
		!strings.Contains(text, "ops/cnpg-intranet") || !strings.Contains(text, "psql.stagingVolume") {
		t.Errorf("mail %q:\n%s\nwant the job and the invalid field", subject, text)
	}

	configMap.ResourceVersion = "3"
	configMap.Data["config"] += "  stagingSize: 2Gi\n"
	if _, err := configMaps.Update(context.Background(), configMap, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	alerts.sendOverdueDigest(context.Background(), now.Add(30*time.Minute))
	if len(server.Messages()) != 2 {
		t.Errorf("got %d mails, want a second one for the new, still invalid config version", len(server.Messages()))
	}

	// Never scheduled, the job also turns overdue: the digest names it.
	alerts.sendOverdueDigest(context.Background(), at("2026-09-22 12:00"))
	if messages := server.Messages(); len(messages) != 3 || !strings.Contains(messages[2].Message.Subject, "1 backup(s) overdue") {
		t.Errorf("got %d mails, want the invalid job's overdue digest", len(messages))
	}
}

func TestAlertServiceCheckOverdueMailsAnUnparsableSchedule(t *testing.T) {
	repositories := overdueFixture(t)
	configMaps := repositories.clientSet.CoreV1().ConfigMaps("ops")
	configMap, err := configMaps.Get(context.Background(), "cnpg-intranet", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	configMap.Data["config"] = strings.Replace(configMap.Data["config"], `schedule: "40 3 * * *"`, "schedule: nightly", 1)
	if _, err := configMaps.Update(context.Background(), configMap, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	server := newSMTPServer(t)
	alerts := newTestAlertService(t, repositories, server.mailer(t), &eventRecorder{})

	alerts.sendOverdueDigest(context.Background(), at("2026-09-21 12:00"))
	if messages := server.Messages(); len(messages) != 1 || !strings.Contains(messages[0].Message.Text, "ops/cnpg-intranet") ||
		!strings.Contains(messages[0].Message.Text, "schedule") {
		t.Fatalf("got %d mails, want one naming the job and its schedule", len(messages))
	}
}

func TestAlertServiceCheckOverdueSkipsAnActiveRunWithoutWorkerJob(t *testing.T) {
	repositories := overdueFixture(t)
	started := at("2026-09-23 11:55")
	repositories.backupRuns.SetActive(&model.BackupRun{JobName: "cnpg-intranet", Namespace: "ops", Name: "run-2", Status: model.BackupRunStatusRunning, StartTime: &started})
	server := newSMTPServer(t)
	alerts := newTestAlertService(t, repositories, server.mailer(t), &eventRecorder{})

	alerts.sendOverdueDigest(context.Background(), at("2026-09-23 12:00"))

	if messages := server.Messages(); len(messages) != 0 {
		t.Fatalf("a job whose run snapshots its PVC was mailed as overdue:\n%s", messages[0].Message.Text)
	}
}

func TestAlertServiceCheckOverdueCountsARunPastItsDeadlineAsDead(t *testing.T) {
	repositories := overdueFixture(t)
	stuck := &batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: "run-v0", Namespace: "ops", Labels: map[string]string{
			"go-cryo.github.com/backup-job": "cnpg-intranet", "go-cryo.github.com/backup-job-namespace": "ops",
		}},
		Status: batchv1.JobStatus{StartTime: new(metav1.NewTime(at("2026-09-20 03:40")))}, // no deadline, Pending since
	}
	if err := repositories.clientSet.Tracker().Add(stuck); err != nil {
		t.Fatal(err)
	}
	server := newSMTPServer(t)
	alerts := newTestAlertService(t, repositories, server.mailer(t), &eventRecorder{})

	alerts.sendOverdueDigest(context.Background(), at("2026-09-23 12:00"))

	if messages := server.Messages(); len(messages) != 1 || !strings.Contains(messages[0].Message.Text, "ops/cnpg-intranet") {
		t.Fatalf("got %d mails, want the overdue digest despite the Job stuck for three days", len(messages))
	}
}

func TestAlertServiceKeepsItsOwnRecipients(t *testing.T) {
	options := &AlertServiceOptions{
		Mailer: newSMTPServer(t).mailer(t), To: []string{"ops@example.org"}, BackupJobs: newTestRepositories(t).backupJobs,
		Runs: newTestRepositories(t).backupRuns, OverdueAfter: time.Hour, Emitter: &eventRecorder{},
	}
	alerts, err := NewAlertService(options)
	if err != nil {
		t.Fatal(err)
	}
	options.To[0] = "someone@else.example"
	if alerts.to[0] != "ops@example.org" {
		t.Errorf("recipients %v, want the caller's change kept out", alerts.to)
	}
}

// The overdue check lists the worker Jobs once per namespace, not once per backup job (DAT-013).
func TestAlertServiceCheckOverdueListsTheRunsOncePerNamespace(t *testing.T) {
	repositories := overdueFixture(t)
	addPSQLConfig(t, repositories, "second", "e")
	alerts := newTestAlertService(t, repositories, newSMTPServer(t).mailer(t), &eventRecorder{})
	repositories.clientSet.ClearActions()

	alerts.sendOverdueDigest(context.Background(), at("2026-09-21 12:00"))

	lists := 0
	for _, action := range repositories.clientSet.Actions() {
		if action.GetVerb() == "list" && action.GetResource().Resource == "jobs" {
			lists++
		}
	}
	if lists != 1 {
		t.Errorf("%d worker Job lists for two jobs of one namespace, want 1", lists)
	}
}

// The digest names its lines sorted and leaves the collected ones as they were (FUN-002).
func TestDigestMailSortsWithoutChangingTheDigest(t *testing.T) {
	digest := &overdueDigest{overdueLines: []string{"- b", "- a"}, invalidLines: []string{"- d", "- c"}}
	_, body := (&AlertService{prefix: "[cryo]"}).digestMail(digest)
	if !strings.Contains(body, "- a\n\n- b") || !strings.Contains(body, "- c\n\n- d") {
		t.Errorf("digest body %q, want the lines sorted", body)
	}
	if digest.overdueLines[0] != "- b" || digest.invalidLines[0] != "- d" {
		t.Errorf("digestMail sorted the digest's own lines: %v, %v", digest.overdueLines, digest.invalidLines)
	}
}
