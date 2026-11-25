package controller

import (
	"cmp"
	"context"
	"net/http"
	"time"

	"github.com/govengers/auth/authorization"
	"github.com/govengers/livewire"

	"github.com/go-cryo/cryo/internal/model"
)

// ResticRepositoryService is what the repository declarations call.
type ResticRepositoryService interface {
	List(ctx context.Context) ([]*model.ResticRepository, error)
	Get(ctx context.Context, namespace, name string) (*model.ResticRepository, error)
	Create(ctx context.Context, input *model.CreateResticRepositoryInput) (*model.ResticRepository, error)
	Update(ctx context.Context, namespace, name string, input *model.UpdateResticRepositoryInput) (*model.ResticRepository, error)
	Delete(ctx context.Context, namespace, name string) error
	Check(ctx context.Context, namespace, name string) (*model.RepositoryStatus, error)
	Snapshots(ctx context.Context, namespace, name string) ([]*model.Snapshot, error)
	Browse(ctx context.Context, namespace, name, snapshotID, directory string) (*model.SnapshotDirectory, error)
}

// ResticRepositoryItem is a restic repository as the API answers it; the password and credentials
// never leave the server. HostRef and Path are empty for a repository in the legacy format (a full URL
// with its own credentials).
type ResticRepositoryItem struct {
	ID        string            `json:"id"` // namespace/name
	Name      string            `json:"name"`
	Namespace string            `json:"namespace"`
	Type      model.BackendType `json:"type"`
	URL       string            `json:"url"`
	HostRef   string            `json:"hostRef,omitempty"`
	Path      string            `json:"path,omitempty"`
	// Initialization is how far the controller got opening or creating the repository at its URL.
	Initialization InitializationItem `json:"initialization"`
}

// InitializationItem is a repository's initialization at its current URL: pending until the first
// attempt ends, ready once restic opened or created it, failed with the last error (credentials and URL
// userinfo redacted) and the time of the next attempt while it keeps failing.
type InitializationItem struct {
	State       model.InitializationState `json:"state"`
	LastError   string                    `json:"lastError,omitempty"`
	LastAttempt *time.Time                `json:"lastAttempt,omitempty"`
	NextAttempt *time.Time                `json:"nextAttempt,omitempty"`
}

// CreateResticRepositoryPayload creates a repository at path on the host hostRef (namespace/name);
// without a namespace it goes into the controller's namespace.
type CreateResticRepositoryPayload struct {
	Name           string `json:"name" check:"required"`
	Namespace      string `json:"namespace,omitempty"`
	HostRef        string `json:"hostRef" check:"required"`
	Path           string `json:"path" check:"required"`
	ResticPassword string `json:"resticPassword" check:"required"`
}

// UpdateResticRepositoryPayload changes a repository; an absent or empty value keeps the current one.
type UpdateResticRepositoryPayload struct {
	HostRef        string `json:"hostRef,omitempty"`
	Path           string `json:"path,omitempty"`
	ResticPassword string `json:"resticPassword,omitempty"`
}

// RepositoryCheckItem is the outcome of restic check: OK, or the reason it failed.
type RepositoryCheckItem struct {
	OK      bool   `json:"ok"`
	Message string `json:"message,omitempty"`
}

// SnapshotItem is one restic snapshot.
type SnapshotItem struct {
	ID       string               `json:"id"`
	Time     time.Time            `json:"time"`
	Hostname string               `json:"hostname"`
	Tags     []string             `json:"tags"`
	Paths    []string             `json:"paths"`
	Summary  *SnapshotSummaryItem `json:"summary,omitempty"`
}

// SnapshotSummaryItem holds the totals restic recorded with a snapshot, in restic's names.
type SnapshotSummaryItem struct {
	TotalBytesProcessed uint64 `json:"total_bytes_processed"` // restic's name
}

// SnapshotEntriesParameters name one directory of a snapshot; path defaults to the root "/".
type SnapshotEntriesParameters struct {
	ObjectParameters
	SnapshotID string  `path:"snapshotId"`
	Path       *string `query:"path"`
}

// SnapshotEntryItem is a file or directory in a snapshot.
type SnapshotEntryItem struct {
	Name  string `json:"name"`
	Type  string `json:"type"` // restic's node type: dir, file, symlink, ...
	Path  string `json:"path"`
	Size  uint64 `json:"size"`
	Mtime string `json:"mtime"`
}

// resticRepositoryController translates the repository declarations into ResticRepositoryService calls.
type resticRepositoryController struct {
	repositories ResticRepositoryService
}

func (c *resticRepositoryController) declarations() []livewire.Declaration {
	// The type and URL of a repository come from its host, so a host write re-runs the repository reads.
	tables := []string{tableRepositories, tableHosts}
	return []livewire.Declaration{
		livewire.NewList("repositories", "/repositories", &livewire.ListOptions[ResticRepositoryItem, livewire.NoParameters]{
			Description: "The restic repositories.",
			Tables:      tables, Read: authorization.IsUser(), Load: c.list,
		}),
		livewire.NewObject("repository", "/repositories/{namespace}/{name}", &livewire.ObjectOptions[ResticRepositoryItem, ObjectParameters]{
			Description: "One restic repository.",
			Tables:      tables, Read: authorization.IsUser(), Load: c.get,
		}),
		// The restic reads are not live: they run restic, whose memory grows with the repository.
		livewire.NewObject("repositoryCheck", "/repositories/{namespace}/{name}/check", &livewire.ObjectOptions[RepositoryCheckItem, ObjectParameters]{
			Description: "Runs restic check on a repository; takes minutes on a large one.",
			Read:        authorization.IsUser(), Load: c.check,
		}),
		livewire.NewList("snapshots", "/repositories/{namespace}/{name}/snapshots", &livewire.ListOptions[SnapshotItem, ObjectParameters]{
			Description: "The snapshots of a repository, as restic lists them.",
			Read:        authorization.IsUser(), Load: c.snapshots,
		}),
		livewire.NewList("snapshotEntries", "/repositories/{namespace}/{name}/snapshots/{snapshotId}/browse", &livewire.ListOptions[SnapshotEntryItem, SnapshotEntriesParameters]{
			Description: "The direct children of one directory (path, default /) of a snapshot.",
			Read:        authorization.IsUser(), Load: c.snapshotEntries,
		}),
		livewire.NewMutation("createRepository", http.MethodPost, "/repositories", &livewire.MutationOptions[livewire.NoParameters, CreateResticRepositoryPayload, ResticRepositoryItem]{
			Description: "Creates a restic repository on a host; the controller initializes it.",
			Check:       authorization.IsUser(), Status: http.StatusCreated, Effect: livewire.Upserts("repositories"),
			Handle: validated(c.create),
		}),
		livewire.NewMutation("updateRepository", http.MethodPut, "/repositories/{namespace}/{name}", &livewire.MutationOptions[ObjectParameters, UpdateResticRepositoryPayload, ResticRepositoryItem]{
			Description: "Changes the values of a restic repository that the body carries.",
			Check:       authorization.IsUser(), Effect: livewire.Upserts("repositories"),
			Handle: validated(c.update),
		}),
		livewire.NewMutation("deleteRepository", http.MethodDelete, "/repositories/{namespace}/{name}", &livewire.MutationOptions[ObjectParameters, livewire.NoBody, livewire.NoContent]{
			Description: "Deletes a restic repository's configuration; the data stays on the host.",
			Check:       authorization.IsUser(),
			Handle:      c.delete,
		}),
	}
}

func (c *resticRepositoryController) list(ctx context.Context, _ *livewire.NoParameters) ([]ResticRepositoryItem, error) {
	repositories, err := c.repositories.List(ctx)
	if err != nil {
		return nil, responseError(err)
	}
	return mapItems(repositories, toResticRepositoryItem), nil
}

func (c *resticRepositoryController) get(ctx context.Context, parameters *ObjectParameters) (*ResticRepositoryItem, error) {
	resticRepository, err := c.repositories.Get(ctx, parameters.Namespace, parameters.Name)
	if err != nil {
		return nil, responseError(err)
	}
	return new(toResticRepositoryItem(resticRepository)), nil
}

func (c *resticRepositoryController) check(ctx context.Context, parameters *ObjectParameters) (*RepositoryCheckItem, error) {
	status, err := c.repositories.Check(ctx, parameters.Namespace, parameters.Name)
	if err != nil {
		return nil, responseError(err)
	}
	return &RepositoryCheckItem{OK: status.OK, Message: status.Message}, nil
}

func (c *resticRepositoryController) snapshots(ctx context.Context, parameters *ObjectParameters) ([]SnapshotItem, error) {
	snapshots, err := c.repositories.Snapshots(ctx, parameters.Namespace, parameters.Name)
	if err != nil {
		return nil, responseError(err)
	}
	return mapItems(snapshots, toSnapshotItem), nil
}

func (c *resticRepositoryController) snapshotEntries(ctx context.Context, parameters *SnapshotEntriesParameters) ([]SnapshotEntryItem, error) {
	directory := "/"
	if parameters.Path != nil && *parameters.Path != "" {
		directory = *parameters.Path
	}
	listing, err := c.repositories.Browse(ctx, parameters.Namespace, parameters.Name, parameters.SnapshotID, directory)
	if err != nil {
		return nil, responseError(err)
	}
	return mapItems(listing.Entries, toSnapshotEntryItem), nil
}

func (c *resticRepositoryController) create(ctx context.Context, _ *livewire.NoParameters, body *CreateResticRepositoryPayload) (*ResticRepositoryItem, error) {
	resticRepository, err := c.repositories.Create(ctx, &model.CreateResticRepositoryInput{
		Name:           body.Name,
		Namespace:      body.Namespace,
		HostRef:        body.HostRef,
		Path:           body.Path,
		ResticPassword: body.ResticPassword,
	})
	if err != nil {
		return nil, responseError(err)
	}
	return new(toResticRepositoryItem(resticRepository)), nil
}

func (c *resticRepositoryController) update(ctx context.Context, parameters *ObjectParameters, body *UpdateResticRepositoryPayload) (*ResticRepositoryItem, error) {
	resticRepository, err := c.repositories.Update(ctx, parameters.Namespace, parameters.Name, &model.UpdateResticRepositoryInput{
		HostRef:        body.HostRef,
		Path:           body.Path,
		ResticPassword: body.ResticPassword,
	})
	if err != nil {
		return nil, responseError(err)
	}
	return new(toResticRepositoryItem(resticRepository)), nil
}

func (c *resticRepositoryController) delete(ctx context.Context, parameters *ObjectParameters, _ *livewire.NoBody) (*livewire.NoContent, error) {
	if err := c.repositories.Delete(ctx, parameters.Namespace, parameters.Name); err != nil {
		return nil, responseError(err)
	}
	return &livewire.NoContent{}, nil
}

func toResticRepositoryItem(resticRepository *model.ResticRepository) ResticRepositoryItem {
	return ResticRepositoryItem{
		ID:        objectID(resticRepository.Namespace, resticRepository.Name),
		Name:      resticRepository.Name,
		Namespace: resticRepository.Namespace,
		Type:      resticRepository.Type,
		URL:       resticRepository.URL,
		HostRef:   resticRepository.HostRef,
		Path:      resticRepository.Path,
		Initialization: InitializationItem{
			State:       cmp.Or(resticRepository.Initialization.State, model.InitializationPending),
			LastError:   resticRepository.Initialization.LastError,
			LastAttempt: resticRepository.Initialization.LastAttempt,
			NextAttempt: resticRepository.Initialization.NextAttempt,
		},
	}
}

func toSnapshotItem(snapshot *model.Snapshot) SnapshotItem {
	item := SnapshotItem{
		ID:       snapshot.ID,
		Time:     snapshot.Time,
		Hostname: snapshot.Hostname,
		Tags:     snapshot.Tags,
		Paths:    snapshot.Paths,
	}
	if snapshot.Summary != nil {
		item.Summary = &SnapshotSummaryItem{TotalBytesProcessed: snapshot.Summary.TotalBytesProcessed}
	}
	return item
}

func toSnapshotEntryItem(entry *model.SnapshotEntry) SnapshotEntryItem {
	return SnapshotEntryItem{Name: entry.Name, Type: entry.Type, Path: entry.Path, Size: entry.Size, Mtime: entry.Mtime}
}
