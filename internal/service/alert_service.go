package service

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/go-cryo/cryo/internal/model"
	"github.com/govengers/mail"
	wideevent "github.com/govengers/wide-event-logger"
	"github.com/robfig/cron/v3"
)

const (
	// defaultCheckInterval is how often the overdue check runs without AlertServiceOptions.CheckInterval.
	defaultCheckInterval = 15 * time.Minute
	// overdueLookBack bounds how far before the grace cutoff the check looks for a due time.
	overdueLookBack = 40 * 24 * time.Hour
)

// AlertServiceOptions configures an AlertService.
type AlertServiceOptions struct {
	Mailer        mailSender        // required
	To            []string          // required, the recipients of every alert
	SubjectPrefix string            // prefixes every subject, such as "[cryo]"
	BackupJobs    backupJobLister   // required
	Runs          overdueRuns       // required
	Settings      settingsReader    // optional, for the worker deadline; without it the default applies
	OverdueAfter  time.Duration     // required, the grace period after a due time
	CheckInterval time.Duration     // between overdue checks; default 15 min
	Emitter       wideevent.Emitter // required, receives the alert.run_failed and alert.overdue_check events
}

// AlertService mails on failed backup runs and on scheduled jobs whose last successful run is older
// than their latest due time plus a grace period. The overdue check catches what failure alerts
// cannot: runs that never started at all.
type AlertService struct {
	mailer        mailSender
	to            []string
	prefix        string
	backupJobs    backupJobLister
	runs          overdueRuns
	settings      settingsReader
	overdueAfter  time.Duration
	checkInterval time.Duration
	emitter       wideevent.Emitter
	notified      map[string]time.Time // job key -> due time already alerted; sendOverdueDigest only
	invalid       map[string]string    // job key -> invalid config already alerted, by version and reason; sendOverdueDigest only
	shared        map[string]bool      // shared snapshot group key -> alerted; sendOverdueDigest only
}

// NewAlertService builds the service from options.
func NewAlertService(options *AlertServiceOptions) (*AlertService, error) {
	if options == nil || options.Mailer == nil || len(options.To) == 0 || options.BackupJobs == nil || options.Runs == nil ||
		options.OverdueAfter <= 0 || options.CheckInterval < 0 || options.Emitter == nil {
		return nil, errors.New("alert service: Mailer, To, BackupJobs, Runs, OverdueAfter and Emitter are required, CheckInterval must not be negative")
	}
	return &AlertService{
		mailer:        options.Mailer,
		to:            slices.Clone(options.To),
		prefix:        options.SubjectPrefix,
		backupJobs:    options.BackupJobs,
		runs:          options.Runs,
		settings:      options.Settings,
		overdueAfter:  options.OverdueAfter,
		checkInterval: cmp.Or(options.CheckInterval, defaultCheckInterval),
		emitter:       options.Emitter,
		notified:      make(map[string]time.Time),
		invalid:       make(map[string]string),
		shared:        make(map[string]bool),
	}, nil
}

// RunFailed is the run service's failure hook, for scheduled and triggered runs alike, with the run's
// context. It is the unit of work alert.run_failed; the SMTP transport bounds the send (30 s by default).
func (s *AlertService) RunFailed(ctx context.Context, job *model.BackupJob, run *model.BackupRun) {
	key := job.Namespace + "/" + job.Name
	we := wideevent.Begin(s.emitter, "alert.run_failed").String("alert.job", key).String("alert.run", run.Name)
	defer we.Emit()

	subject := fmt.Sprintf("%s backup failed: %s", s.prefix, key)
	if err := s.send(wideevent.NewContext(ctx, we), subject, failureMailBody(job, run)); err != nil {
		we.Failure(err)
		return
	}
	we.Success()
}

// failureMailBody is the text of the mail on a failed run: the job, the run and its error.
func failureMailBody(job *model.BackupJob, run *model.BackupRun) string {
	var body strings.Builder
	fmt.Fprintf(&body, "Backup job %s/%s failed.\n\n", job.Namespace, job.Name)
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
	return body.String()
}

// Run checks for overdue jobs until ctx ends. Alert state is in memory, so a controller restart re-sends
// one digest for jobs that are still overdue.
func (s *AlertService) Run(ctx context.Context) {
	ticker := time.NewTicker(s.checkInterval)
	defer ticker.Stop()
	for {
		s.sendOverdueDigest(ctx, time.Now())
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// overdueDigest is what one overdue check found: the lines of the digest mail and the alert state it
// changes.
type overdueDigest struct {
	overdueLines []string
	invalidLines []string
	sharedLines  []string
	due          map[string]time.Time // job key -> the due time this digest alerts
	versions     map[string]string    // job key -> the invalid config version this digest alerts
	shared       []string             // the shared snapshot groups this digest alerts
	onTime       []string             // jobs suspended or not overdue: their next due time alerts again
	valid        []string             // jobs with a valid config: breaking it again alerts again
}

func (d *overdueDigest) empty() bool {
	return len(d.overdueLines) == 0 && len(d.invalidLines) == 0 && len(d.sharedLines) == 0
}

// sendOverdueDigest is the unit of work alert.overdue_check: one digest mail for the jobs that became
// overdue since the last mail, the jobs whose config became invalid and the snapshot groups that several
// jobs came to share.
func (s *AlertService) sendOverdueDigest(ctx context.Context, now time.Time) {
	we := wideevent.Begin(s.emitter, "alert.overdue_check")
	defer we.Emit()
	ctx = wideevent.NewContext(ctx, we)

	jobs, err := s.backupJobs.List(ctx)
	if err != nil {
		we.Failure(fmt.Errorf("listing backup jobs: %w", err))
		return
	}
	digest := s.collectOverdue(ctx, jobs, now)
	groups := sharedSnapshotGroups(jobs)
	s.collectShared(digest, groups)
	we.Int("alert.jobs", len(jobs)).Int("alert.overdue", len(digest.overdueLines)).Int("alert.invalid", len(digest.invalidLines)).
		Int("alert.shared_groups", len(groups))
	for _, key := range digest.onTime {
		delete(s.notified, key)
	}
	for _, key := range digest.valid {
		delete(s.invalid, key)
	}
	if digest.empty() {
		we.Success()
		return
	}
	// Only mark as alerted once the mail went out, so a failed send retries.
	subject, body := s.digestMail(digest)
	if err := s.send(ctx, subject, body); err != nil {
		we.Failure(err)
		return
	}
	maps.Copy(s.notified, digest.due)
	maps.Copy(s.invalid, digest.versions)
	for _, key := range digest.shared {
		s.shared[key] = true
	}
	we.Success()
}

// digestMail is the subject and text of the digest.
func (s *AlertService) digestMail(digest *overdueDigest) (subject, body string) {
	var sections, subjects []string
	if lines := slices.Sorted(slices.Values(digest.overdueLines)); len(lines) > 0 {
		sections = append(sections, fmt.Sprintf("%d backup job(s) have not completed a successful run for more than %s after their scheduled time:\n\n%s",
			len(lines), s.overdueAfter, strings.Join(lines, "\n\n")))
		subjects = append(subjects, fmt.Sprintf("%d backup(s) overdue", len(lines)))
	}
	if lines := slices.Sorted(slices.Values(digest.invalidLines)); len(lines) > 0 {
		sections = append(sections, fmt.Sprintf("%d backup job(s) have an invalid config and do not run until it is fixed:\n\n%s",
			len(lines), strings.Join(lines, "\n\n")))
		subjects = append(subjects, fmt.Sprintf("%d backup config(s) invalid", len(lines)))
	}
	if lines := digest.sharedLines; len(lines) > 0 {
		sections = append(sections, fmt.Sprintf("%d restic snapshot group(s) are shared by several backup jobs of one repository. Each run "+
			"forgets the whole group with its own job's retention, so these jobs prune each other's snapshots. Use one repository per "+
			"backup job, or distinct database, bucket or claim names:\n\n%s", len(lines), strings.Join(lines, "\n\n")))
		subjects = append(subjects, fmt.Sprintf("%d snapshot group(s) shared", len(lines)))
	}
	return s.prefix + " " + strings.Join(subjects, ", "), strings.Join(sections, "\n\n") + "\n"
}

// collectOverdue decides the digest for jobs: the jobs whose config is invalid and not alerted in this
// version yet, and the jobs that are overdue and not alerted for this due time yet. The runs come from one
// list per namespace; a namespace whose list fails is recorded on the wide event, its jobs are not judged
// overdue.
func (s *AlertService) collectOverdue(ctx context.Context, jobs []*model.BackupJob, now time.Time) *overdueDigest {
	digest := &overdueDigest{due: make(map[string]time.Time), versions: make(map[string]string)}
	check := &overdueCheck{settings: s.currentSettings(ctx), now: now}
	check.runs, check.unlisted = runsByJob(ctx, s.runs, jobs)
	running := 0
	for _, job := range jobs {
		if s.judgeJob(digest, job, check) {
			running++
		}
	}
	we := wideevent.FromContext(ctx).Int("alert.running", running)
	if len(check.unlisted) > 0 {
		we.Int("alert.run_list_failures", len(check.unlisted)).Err("alert.run_list_error", firstListError(check.unlisted))
	}
	return digest
}

// overdueCheck is what one overdue check judges every job against: the settings, the time and the runs
// it listed, by namespace/job name, with the namespaces whose list failed.
type overdueCheck struct {
	settings *model.Settings
	now      time.Time
	runs     map[string][]*model.BackupRun
	unlisted map[string]error
}

// judgeJob puts one job into the digest where it belongs: its invalid config, its overdue state from its
// runs (unless they could not be listed). It reports whether the job has a live run in progress, which
// is never overdue.
func (s *AlertService) judgeJob(digest *overdueDigest, job *model.BackupJob, check *overdueCheck) bool {
	key := job.Namespace + "/" + job.Name
	runs := check.runs[key]
	_, unlisted := check.unlisted[job.Namespace]
	if job.ConfigError == "" {
		digest.valid = append(digest.valid, key)
	} else {
		s.collectInvalid(digest, job)
	}
	if job.Suspend {
		digest.onTime = append(digest.onTime, key)
		return false
	}
	schedule, err := cron.ParseStandard(job.Schedule)
	if err != nil || unlisted { // an unparsable schedule is an invalid config, collected above
		return false
	}
	live := s.hasLiveRun(job, runs, check.settings, check.now)
	lastSuccess := lastSuccessfulRun(runs)
	due, verdict := judgeOverdue(&overdueFacts{
		schedule: schedule, created: job.CreatedAt, lastSuccess: lastSuccess, live: live,
		alerted: s.notified[key], now: check.now, after: s.overdueAfter,
	})
	switch verdict {
	case overdueNot:
		digest.onTime = append(digest.onTime, key)
	case overdueAlert:
		digest.due[key] = due
		digest.overdueLines = append(digest.overdueLines, overdueLine(job, due, lastSuccess))
	case overdueRunning, overdueAlerted:
	}
	return live
}

// collectShared adds every shared snapshot group that was not alerted yet to the digest, and forgets the
// alerted groups that are no longer shared, so sharing one again alerts again.
func (s *AlertService) collectShared(digest *overdueDigest, groups []*sharedSnapshotGroup) {
	current := make(map[string]bool, len(groups))
	for _, group := range groups {
		key := group.key()
		current[key] = true
		if s.shared[key] {
			continue
		}
		digest.shared = append(digest.shared, key)
		digest.sharedLines = append(digest.sharedLines, fmt.Sprintf("- repository %s, snapshot group %s\n  jobs: %s", group.repository, group.group, strings.Join(group.jobs, ", ")))
	}
	maps.DeleteFunc(s.shared, func(key string, _ bool) bool { return !current[key] })
}

// collectInvalid adds the job with an invalid config to the digest unless it was alerted in this version.
func (s *AlertService) collectInvalid(digest *overdueDigest, job *model.BackupJob) {
	key := job.Namespace + "/" + job.Name
	version := job.ConfigVersion + "\x00" + job.ConfigError
	if s.invalid[key] == version {
		return
	}
	digest.versions[key] = version
	digest.invalidLines = append(digest.invalidLines, fmt.Sprintf("- %s\n  error: %s", key, job.ConfigError))
}

// overdueLine is the digest line of an overdue job.
func overdueLine(job *model.BackupJob, due, lastSuccess time.Time) string {
	last := "none in the retained run history"
	if !lastSuccess.IsZero() {
		last = formatTime(lastSuccess)
	}
	return fmt.Sprintf("- %s/%s (%s, schedule %q)\n  due:          %s\n  last success: %s", job.Namespace, job.Name, job.Type, job.Schedule, formatTime(due), last)
}

// overdueVerdict is what the overdue check decides for one job.
type overdueVerdict int

const (
	overdueNot     overdueVerdict = iota // no successful run is missing: an earlier alert is forgotten
	overdueRunning                       // late, but a run is in progress: no alert while it runs
	overdueAlerted                       // overdue and alerted for this due time already
	overdueAlert                         // overdue and not alerted yet: the digest names it
)

// overdueFacts is what the overdue decision of one job reads.
type overdueFacts struct {
	schedule    cron.Schedule
	created     time.Time // runs due before the job existed do not count
	lastSuccess time.Time
	live        bool      // a run is in progress within its deadline
	alerted     time.Time // the due time the job was alerted for, zero for none
	now         time.Time
	after       time.Duration // the grace period after a due time
}

// judgeOverdue decides whether the job is overdue and whether to alert it, and answers the due time.
func judgeOverdue(facts *overdueFacts) (time.Time, overdueVerdict) {
	if facts.live {
		// A long run, such as the first one of a large volume, is late but not dead.
		return time.Time{}, overdueRunning
	}
	due, overdue := overdueSince(facts.schedule, facts.created, facts.lastSuccess, facts.now, facts.after)
	switch {
	case !overdue:
		return due, overdueNot
	case facts.alerted.Equal(due):
		return due, overdueAlerted
	default:
		return due, overdueAlert
	}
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
	start := cutoff.Add(-overdueLookBack)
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

// overdueRuns reads the runs of the backup jobs: their worker Jobs and the run this controller executes.
type overdueRuns interface {
	namespaceRunLister
	GetActive(namespace, jobName string) *model.BackupRun
}

// backupJobLister lists the backup jobs.
type backupJobLister interface {
	List(ctx context.Context) ([]*model.BackupJob, error)
}
