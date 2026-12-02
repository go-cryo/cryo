//go:build e2e

package e2e

import (
	"strings"
	"testing"
	"time"

	"github.com/go-cryo/cryo/internal/model"
)

func TestE2E_BackupRunPastItsDeadlineFails(t *testing.T) {
	hostName := "e2e-deadline-host"
	repositoryName := "e2e-deadline-repo"
	jobName := "e2e-deadline-job"

	createHost(t, hostName)
	defer deleteResource(t, "hosts", testNamespace, hostName)
	createRepository(t, repositoryName, hostName, "s3-deadline-e2e")
	defer deleteResource(t, "repositories", testNamespace, repositoryName)

	job := s3Job(jobName, repositoryName)
	deadlineSeconds := int64(1) // the worker image alone takes longer to start
	job.DeadlineSeconds = &deadlineSeconds
	createBackupJob(t, job)
	defer deleteResource(t, "backupjobs", testNamespace, jobName)

	run := triggerBackup(t, jobName)
	finished := waitForBackupRunFinished(t, jobName, run.Name, 3*time.Minute)
	if finished.Status != model.BackupRunStatusFailed {
		t.Fatalf("run ended %s, want Failed", finished.Status)
	}
	// Until the controller's next poll of the worker Job writes the run error, the run shows the Job
	// condition's text.
	const deadlineError = "ran longer than its deadline of 1s"
	for deadline := time.Now().Add(time.Minute); !strings.Contains(finished.Message, deadlineError); time.Sleep(2 * time.Second) {
		if time.Now().After(deadline) {
			t.Fatalf("failed run says %q, want the deadline error %q", finished.Message, deadlineError)
		}
		finished = waitForBackupRunFinished(t, jobName, run.Name, time.Minute)
	}
}
