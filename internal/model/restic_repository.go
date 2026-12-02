package model

import "time"

// ResticRepository is a restic repository: a path on a host (HostRef) or, in the legacy format, a full
// RESTIC_REPOSITORY URL with its own credentials.
type ResticRepository struct {
	Name      string      `json:"name"`
	Namespace string      `json:"namespace"`
	Type      BackendType `json:"type"`
	URL       string      `json:"url"`
	HostRef   string      `json:"hostRef,omitempty"`
	Path      string      `json:"path,omitempty"`
	// Credentials is the environment restic runs with: the host credentials plus RESTIC_REPOSITORY and
	// RESTIC_PASSWORD.
	Credentials map[string]string `json:"-"`
	// HostSecretName is the Secret that holds the host credentials; empty in the legacy format.
	HostSecretName string `json:"-"`
	// Initialization is how far the controller got opening or creating the repository at its URL; the
	// service fills it on reads.
	Initialization Initialization `json:"initialization"`
}

// InitializationState is how far the controller got opening or creating a repository at its URL.
type InitializationState string

const (
	// InitializationPending is a repository not tried at its current URL yet, or whose first attempt runs.
	InitializationPending InitializationState = "pending"
	// InitializationReady is a repository restic opened or created at its URL.
	InitializationReady InitializationState = "ready"
	// InitializationFailed is a repository whose last attempt failed; the next one is scheduled.
	InitializationFailed InitializationState = "failed"
)

// Initialization is the state of a repository's initialization at its current URL. LastError is the
// last failed attempt's error with credentials and URL userinfo redacted.
type Initialization struct {
	State       InitializationState `json:"state"`
	LastError   string              `json:"lastError,omitempty"`
	LastAttempt *time.Time          `json:"lastAttempt,omitempty"`
	NextAttempt *time.Time          `json:"nextAttempt,omitempty"`
}

// CreateResticRepositoryInput describes a new repository on a host.
type CreateResticRepositoryInput struct {
	Name           string `json:"name"`
	Namespace      string `json:"namespace"`
	HostRef        string `json:"hostRef"`
	Path           string `json:"path"`
	ResticPassword string `json:"resticPassword"`
}

// UpdateResticRepositoryInput changes a repository; empty values keep the current ones.
type UpdateResticRepositoryInput struct {
	HostRef        string `json:"hostRef"`
	Path           string `json:"path"`
	ResticPassword string `json:"resticPassword"`
}
