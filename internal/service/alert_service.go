package service

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/go-cryo/cryo/internal/model"
	"github.com/govengers/mail"
	wideevent "github.com/govengers/wide-event-logger"
	"github.com/robfig/cron/v3"
)

// overdueCheckInterval is how often the overdue check runs.
const overdueCheckInterval = 15 * time.Minute

// AlertServiceOptions configures an AlertService.
type AlertServiceOptions struct {
	Mailer        mailSender        // required
	To            []string          // required, the recipients of every alert
	SubjectPrefix string            // prefixes every subject, such as "[cryo]"
	BackupJobs    backupJobLister   // required
	Runs          overdueRuns       // required
	Settings      settingsReader    // optional, for the worker deadline; without it the default applies
	OverdueAfter  time.Duration     // required, the grace period after a due time
	Emitter       wideevent.Emitter // required, receives the alert.run_failed and alert.overdue_check events
}

// AlertService mails on failed backup runs and on scheduled jobs whose last successful run is older
// than their latest due time plus a grace period. The overdue check catches what failure alerts
// cannot: runs that never started at all.
type AlertService struct {
	mailer       mailSender
	to           []string
	prefix       string
	backupJobs   backupJobLister
	runs         overdueRuns
	settings     settingsReader
	overdueAfter time.Duration
	emitter      wideevent.Emitter
	notified     map[string]time.Time // job key -> due time already alerted; checkOverdue only
	invalid      map[string]string    // job key -> invalid config already alerted, by version and reason; checkOverdue only
}

// NewAlertService builds the service from options.
func NewAlertService(options *AlertServiceOptions) (*AlertService, error) {
	if options == nil || options.Mailer == nil || len(options.To) == 0 || options.BackupJobs == nil || options.Runs == nil ||
		options.OverdueAfter <= 0 || options.Emitter == nil {
		return nil, errors.New("alert service: Mailer, To, BackupJobs, Runs, OverdueAfter and Emitter are required")
	}
	return &AlertService{
		mailer:       options.Mailer,
		to:           slices.Clone(options.To),
		prefix:       options.SubjectPrefix,
		backupJobs:   options.BackupJobs,
		runs:         options.Runs,
		settings:     options.Settings,
		overdueAfter: options.OverdueAfter,
		emitter:      options.Emitter,
		notified:     make(map[string]time.Time),
		invalid:      make(map[string]string),
	}, nil
}

// RunFailed is the run service's failure hook, for scheduled and triggered runs alike, with the run's
// context. It is the unit of work alert.run_failed; the SMTP transport bounds the send (30 s by default).
func (s *AlertService) RunFailed(ctx context.Context, job *model.BackupJob, run *model.BackupRun) {
	key := job.Namespace + "/" + job.Name
	event := wideevent.Begin(s.emitter, "alert.run_failed").String("alert.job", key).String("alert.run", run.Name)
	defer event.Emit()

	var body strings.Builder
	fmt.Fprintf(&body, "Backup job %s failed.\n\n", key)
	fmt.Fprintf(&body, "Type:     %s\n", job.Type)
	fmt.Fprintf(&body, "Schedule: %s\n", job.Schedule)
	if run.Name != "" {
		fmt.Fprintf(&body, "Run:      %s\n", run.Name)
	}
	if run.StartTime != nil {
		fmt.Fprintf(&body, "Started:  %s\n", formatTime(*run.StartTime))
	}
	if run.EndTime != nil {
		fmt.Fprintf(&body, "Ended:    %s\n", formatTime(*run.EndTime))
	}
	fmt.Fprintf(&body, "\nError:\n%s\n", run.Message)

	if err := s.send(wideevent.NewContext(ctx, event), fmt.Sprintf("%s backup failed: %s", s.prefix, key), body.String()); err != nil {
		event.Failure(err)
		return
	}
	event.Success()
}

// Run checks for overdue jobs until ctx ends. Alert state is in memory, so a controller restart re-sends
// one digest for jobs that are still overdue.
func (s *AlertService) Run(ctx context.Context) {
	ticker := time.NewTicker(overdueCheckInterval)
	defer ticker.Stop()
	for {
		s.checkOverdue(ctx, time.Now())
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// checkOverdue is the unit of work alert.overdue_check: one digest mail for the jobs that became
// overdue since the last mail and the jobs whose config became invalid.
func (s *AlertService) checkOverdue(ctx context.Context, now time.Time) {
	event := wideevent.Begin(s.emitter, "alert.overdue_check")
	defer event.Emit()
	ctx = wideevent.NewContext(ctx, event)

	jobs, err := s.backupJobs.List(ctx)
	if err != nil {
		event.Failure(fmt.Errorf("listing backup jobs: %w", err))
		return
	}
	lines, pending := s.overdueLines(ctx, jobs, now)
	invalidLines, pendingInvalid := s.invalidLines(jobs)
	event.Int("alert.jobs", len(jobs)).Int("alert.overdue", len(lines)).Int("alert.invalid", len(invalidLines))
	if len(lines) == 0 && len(invalidLines) == 0 {
		event.Success()
		return
	}

	var sections, subjects []string
	if len(lines) > 0 {
		sort.Strings(lines)
		sections = append(sections, fmt.Sprintf("%d backup job(s) have not completed a successful run for more than %s after their scheduled time:\n\n%s",
			len(lines), s.overdueAfter, strings.Join(lines, "\n\n")))
		subjects = append(subjects, fmt.Sprintf("%d backup(s) overdue", len(lines)))
	}
	if len(invalidLines) > 0 {
		sort.Strings(invalidLines)
		sections = append(sections, fmt.Sprintf("%d backup job(s) have an invalid config and do not run until it is fixed:\n\n%s",
			len(invalidLines), strings.Join(invalidLines, "\n\n")))
		subjects = append(subjects, fmt.Sprintf("%d backup config(s) invalid", len(invalidLines)))
	}
	// Only mark as alerted once the mail went out, so a failed send retries.
	if err := s.send(ctx, s.prefix+" "+strings.Join(subjects, ", "), strings.Join(sections, "\n\n")+"\n"); err != nil {
		event.Failure(err)
		return
	}
	for key, due := range pending {
		s.notified[key] = due
	}
	for key, version := range pendingInvalid {
		s.invalid[key] = version
	}
	event.Success()
}

// invalidLines returns a digest line per job whose config is invalid and not alerted in this version
// yet, and those jobs' versions. A job that is valid again is forgotten, so breaking it again alerts.
func (s *AlertService) invalidLines(jobs []*model.BackupJob) ([]string, map[string]string) {
	var lines []string
	pending := make(map[string]string)
	for _, job := range jobs {
		key := job.Namespace + "/" + job.Name
		if job.ConfigError == "" {
			delete(s.invalid, key)
			continue
		}
		version := job.ConfigVersion + "\x00" + job.ConfigError
		if s.invalid[key] == version {
			continue
		}
		pending[key] = version
		lines = append(lines, fmt.Sprintf("- %s\n  error: %s", key, job.ConfigError))
	}
	return lines, pending
}

// overdueLines returns a digest line per job that is overdue and not alerted for this due time yet,
// and those jobs' due times. A job with a live run in progress is not overdue. Run lists that fail are
// counted on the wide event; their jobs are skipped.
func (s *AlertService) overdueLines(ctx context.Context, jobs []*model.BackupJob, now time.Time) ([]string, map[string]time.Time) {
	var lines []string
	pending := make(map[string]time.Time)
	settings := s.currentSettings(ctx)
	running, listFailures, firstListError := 0, 0, error(nil)
	for _, job := range jobs {
		key := job.Namespace + "/" + job.Name
		if job.Suspend {
			delete(s.notified, key)
			continue
		}
		schedule, err := cron.ParseStandard(job.Schedule)
		if err != nil {
			continue
		}
		runs, err := s.runs.List(ctx, job.Namespace, job.Name)
		if err != nil {
			listFailures++
			if firstListError == nil {
				firstListError = err
			}
			continue
		}
		// A long run, such as the first one of a large volume, is late but not dead: no alert while it runs.
		if s.hasLiveRun(job, runs, settings, now) {
			running++
			continue
		}
		lastSuccess := lastSuccessfulRun(runs)
		due, overdue := overdueSince(schedule, job.CreatedAt, lastSuccess, now, s.overdueAfter)
		if !overdue {
			delete(s.notified, key)
			continue
		}
		if s.notified[key].Equal(due) {
			continue
		}
		pending[key] = due

		last := "none in the retained run history"
		if !lastSuccess.IsZero() {
			last = formatTime(lastSuccess)
		}
		lines = append(lines, fmt.Sprintf("- %s (%s, schedule %q)\n  due:          %s\n  last success: %s", key, job.Type, job.Schedule, formatTime(due), last))
	}
	wideevent.FromContext(ctx).Int("alert.running", running)
	if listFailures > 0 {
		wideevent.FromContext(ctx).Int("alert.run_list_failures", listFailures).Err("alert.run_list_error", firstListError)
	}
	return lines, pending
}

// hasLiveRun reports whether the job has a run in progress within its worker deadline. The active run
// counts before it has a worker Job (a pvc run during its snapshot); a run past its deadline is dead,
// such as a stuck Job of a version that set no deadline.
func (s *AlertService) hasLiveRun(job *model.BackupJob, runs []*model.BackupRun, settings *model.Settings, now time.Time) bool {
	live := func(run *model.BackupRun) bool { return liveRun(run, job, settings, now) }
	active := s.runs.GetActive(job.Namespace, job.Name)
	return (active != nil && live(active)) || slices.ContainsFunc(runs, live)
}

// overdueSince reports whether the latest run due at least `after` ago has no
// successful run completed since, and returns that due time. Runs due before
// the job existed do not count.
//
// shortcut: success history comes from Kubernetes Jobs, which expire after the
// job TTL (default 7d); schedules longer than the TTL read as overdue. Read the
// latest restic snapshot instead if such schedules appear.
func overdueSince(schedule cron.Schedule, created, lastSuccess, now time.Time, after time.Duration) (time.Time, bool) {
	cutoff := now.Add(-after)
	start := cutoff.Add(-40 * 24 * time.Hour)
	if created.After(start) {
		start = created
	}

	var due time.Time
	for next := schedule.Next(start); !next.After(cutoff); next = schedule.Next(next) {
		due = next
	}
	if due.IsZero() {
		return due, false
	}
	return due, lastSuccess.Before(due)
}

func lastSuccessfulRun(runs []*model.BackupRun) time.Time {
	var last time.Time
	for _, run := range runs {
		if run.Status == model.BackupRunStatusSucceeded && run.EndTime != nil && run.EndTime.After(last) {
			last = *run.EndTime
		}
	}
	return last
}

// currentSettings reads the settings for one check; without them, or when the read fails, the defaults
// apply and the failure is recorded on the wide event.
func (s *AlertService) currentSettings(ctx context.Context) *model.Settings {
	if s.settings == nil {
		return model.DefaultSettings()
	}
	settings, err := s.settings.Get(ctx)
	if err != nil {
		wideevent.FromContext(ctx).Err("alert.settings_error", err)
		return model.DefaultSettings()
	}
	return settings
}

// send mails subject and body to every recipient. The send's subject, recipient count, duration and
// result go on the wide event (LOG-004); the caller records the error.
func (s *AlertService) send(ctx context.Context, subject, body string) error {
	started := time.Now()
	err := s.mailer.Send(ctx, &mail.Message{To: s.to, Subject: subject, Text: body})
	result := "sent"
	if err != nil {
		result = "failed"
	}
	wideevent.FromContext(ctx).
		String("email.subject", subject).
		Int("email.recipients", len(s.to)).
		Duration("email.duration", time.Since(started)).
		String("email.result", result)
	if err != nil {
		return fmt.Errorf("sending alert mail %q: %w", subject, err)
	}
	return nil
}

func formatTime(moment time.Time) string {
	return moment.UTC().Format("2006-01-02 15:04 MST")
}

// mailSender sends mail, a govengers/mail Mailer.
type mailSender interface {
	Send(ctx context.Context, message *mail.Message) error
}

// overdueRuns reads the runs of a backup job: its worker Jobs and the run this controller executes.
type overdueRuns interface {
	backupRunLister
	GetActive(namespace, jobName string) *model.BackupRun
}

// backupJobLister lists the backup jobs.
type backupJobLister interface {
	List(ctx context.Context) ([]*model.BackupJob, error)
}
