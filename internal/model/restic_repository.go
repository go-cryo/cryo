package model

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
