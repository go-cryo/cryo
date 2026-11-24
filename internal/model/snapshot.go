package model

import "time"

// Snapshot is one restic snapshot as restic reports it.
type Snapshot struct {
	ID       string           `json:"id"`
	Time     time.Time        `json:"time"`
	Hostname string           `json:"hostname"`
	Tags     []string         `json:"tags"`
	Paths    []string         `json:"paths"`
	Summary  *SnapshotSummary `json:"summary,omitempty"`
}

// SnapshotSummary holds the totals restic records with a snapshot.
type SnapshotSummary struct {
	TotalBytesProcessed uint64 `json:"total_bytes_processed"`
}

// RepositoryStatus is the result of a restic check.
type RepositoryStatus struct {
	OK      bool   `json:"ok"`
	Message string `json:"message,omitempty"`
}

// SnapshotEntry is a file or directory in a snapshot.
type SnapshotEntry struct {
	Name  string `json:"name"`
	Type  string `json:"type"`
	Path  string `json:"path"`
	Size  uint64 `json:"size"`
	Mtime string `json:"mtime"`
}

// SnapshotDirectory lists the direct children of one directory of a snapshot.
type SnapshotDirectory struct {
	SnapshotID string           `json:"snapshotId"`
	Path       string           `json:"path"`
	Entries    []*SnapshotEntry `json:"entries"`
}
