// Package controller is cryo's transport layer (ARC-001): the livewire registry, whose declarations
// serve the API as REST routes, on the socket and as the generated clients, and translate every call
// into a service call. The payload types here are the wire format (API-004); the services never see
// them.
package controller

import (
	"errors"

	"github.com/govengers/livewire"

	"github.com/go-cryo/cryo/internal/kubernetes"
)

// BasePath is the prefix of every route of the API.
const BasePath = "/api/v1"

// The tables of the live reads: the change feed reports a change of the Kubernetes objects of each
// under the informer resource of the same name.
var (
	tableHosts        = string(kubernetes.ResourceHosts)
	tableRepositories = string(kubernetes.ResourceRepositories)
	tableBackupJobs   = string(kubernetes.ResourceBackupJobs)
	tableBackupRuns   = string(kubernetes.ResourceBackupRuns)
	tableSettings     = string(kubernetes.ResourceSettings)
)

// Options configures the registry. Every service is required; Observer receives every outcome of the
// engine and the REST adapter, StartUnit begins the units of work the engine runs on its own (socket
// frames, re-runs).
type Options struct {
	Hosts        HostService
	Repositories ResticRepositoryService
	BackupJobs   BackupJobService
	Settings     SettingsService
	Observer     livewire.Observer
	StartUnit    livewire.UnitStarter
}

// Declare builds the API's registry on the services.
func Declare(options *Options) (*livewire.Registry, error) {
	if options == nil || options.Hosts == nil || options.Repositories == nil || options.BackupJobs == nil || options.Settings == nil {
		return nil, errors.New("controller: Options.Hosts, Repositories, BackupJobs and Settings are required")
	}
	return declare(options)
}

// Contract is the API's registry without services, for the generator (cmd/generate): it describes
// every declaration, and none of its loaders or handlers may run.
func Contract() (*livewire.Registry, error) {
	return declare(&Options{})
}

func declare(options *Options) (*livewire.Registry, error) {
	registry, err := livewire.NewRegistry(&livewire.RegistryOptions{BasePath: BasePath, Observer: options.Observer, StartUnit: options.StartUnit})
	if err != nil {
		return nil, err
	}
	hosts := &hostController{hosts: options.Hosts}
	repositories := &resticRepositoryController{repositories: options.Repositories}
	backupJobs := &backupJobController{backupJobs: options.BackupJobs}
	settings := &settingsController{settings: options.Settings}
	var declarations []livewire.Declaration
	declarations = append(declarations, hosts.declarations()...)
	declarations = append(declarations, repositories.declarations()...)
	declarations = append(declarations, backupJobs.declarations()...)
	declarations = append(declarations, settings.declarations()...)
	return registry, registry.Add(declarations...)
}

// ObjectParameters name one namespaced Kubernetes-backed object: a host, a repository or a backup job.
type ObjectParameters struct {
	Namespace string `path:"namespace"`
	Name      string `path:"name"`
}

// ObjectRef is the object's namespace/name, as the unit events of the socket record it (LOG-003).
func (p *ObjectParameters) ObjectRef() string {
	return objectID(p.Namespace, p.Name)
}

// objectID is the id of a namespaced object in live lists and change feed reports.
func objectID(namespace, name string) string {
	return namespace + "/" + name
}

// mapItems converts every element of items with convert.
func mapItems[From, To any](items []*From, convert func(*From) To) []To {
	converted := make([]To, 0, len(items))
	for _, item := range items {
		converted = append(converted, convert(item))
	}
	return converted
}
