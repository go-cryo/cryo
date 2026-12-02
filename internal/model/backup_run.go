package model

import "time"

// BackupRunStatus is the state of one execution of a backup job.
type BackupRunStatus string

const (
	BackupRunStatusRunning   BackupRunStatus = "Running"
	BackupRunStatusSucceeded BackupRunStatus = "Succeeded"
	BackupRunStatusFailed    BackupRunStatus = "Failed"
)

// BackupRun is one execution of a backup job, backed by its Kubernetes Job.
type BackupRun struct {
	JobName   string          `json:"jobName"`
	Namespace string          `json:"namespace"`
	Name      string          `json:"name"`
	Status    BackupRunStatus `json:"status"`
	StartTime *time.Time      `json:"startTime,omitempty"`
	EndTime   *time.Time      `json:"endTime,omitempty"`
	Message   string          `json:"message,omitempty"`
}
