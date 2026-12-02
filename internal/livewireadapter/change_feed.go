package livewireadapter

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/govengers/livewire"

	"github.com/go-cryo/cryo/internal/kubernetes"
)

// feedResources are the watched resources; each one's name is the table its live reads list.
var feedResources = []kubernetes.Resource{
	kubernetes.ResourceHosts,
	kubernetes.ResourceRepositories,
	kubernetes.ResourceBackupJobs,
	kubernetes.ResourceBackupRuns,
	kubernetes.ResourceSettings,
}

// syncPollInterval is how often Run looks whether the informers delivered their first list.
const syncPollInterval = 100 * time.Millisecond

// Informers are the watches the change feed listens on.
type Informers interface {
	Watch(resource kubernetes.Resource, handlers kubernetes.Handlers) error
	Synced() bool
}

// ChangeFeedOptions configures NewChangeFeed.
type ChangeFeedOptions struct {
	Informers Informers // required; NewChangeFeed registers its handlers, so build it before they start
}

// ChangeFeed reports every change of the watched Kubernetes objects to the engine, by the resource's
// table and the object's namespace/name. It sees writes of the API, of the backups and of kubectl or
// GitOps alike, which is what keeps the live reads current. The informers drop re-lists of unchanged
// objects, so a reconnect of a watch reports nothing.
type ChangeFeed struct {
	informers Informers
	mutex     sync.Mutex
	onChange  func(livewire.Change) // nil while Run does not run
}

// NewChangeFeed registers the feed's handlers on every resource of the informers.
func NewChangeFeed(options *ChangeFeedOptions) (*ChangeFeed, error) {
	if options == nil || options.Informers == nil {
		return nil, errors.New("livewireadapter: ChangeFeedOptions.Informers is required")
	}
	feed := &ChangeFeed{informers: options.Informers}
	for _, resource := range feedResources {
		table := string(resource)
		err := options.Informers.Watch(resource, kubernetes.Handlers{
			OnAdd:    feed.reporter(table, livewire.ChangeInsert),
			OnUpdate: feed.reporter(table, livewire.ChangeUpdate),
			OnDelete: feed.reporter(table, livewire.ChangeDelete),
		})
		if err != nil {
			return nil, err
		}
	}
	return feed, nil
}

// Run reports changes until ctx ends and returns ctx.Err() then. It calls onResync once the informers
// delivered their first list: the live reads re-run then, so nothing listed before is missed.
func (f *ChangeFeed) Run(ctx context.Context, onChange func(livewire.Change), onResync func()) error {
	f.setOnChange(onChange)
	defer f.setOnChange(nil)
	ticker := time.NewTicker(syncPollInterval)
	defer ticker.Stop()
	for !f.informers.Synced() {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
	onResync()
	<-ctx.Done()
	return ctx.Err()
}

// Report tells the engine of a change the informers cannot see, such as a backup run that is active in
// memory before its worker Job exists; id is the object's namespace/name.
func (f *ChangeFeed) Report(table, id string) {
	f.mutex.Lock()
	defer f.mutex.Unlock()
	if f.onChange != nil {
		f.onChange(livewire.Change{Table: table, Operation: livewire.ChangeUpdate, ID: id})
	}
}

func (f *ChangeFeed) setOnChange(onChange func(livewire.Change)) {
	f.mutex.Lock()
	defer f.mutex.Unlock()
	f.onChange = onChange
}

// reporter is the informer handler of one table and operation. The informers call it from one
// goroutine each; the mutex hands the engine one change at a time.
func (f *ChangeFeed) reporter(table string, operation livewire.ChangeOperation) kubernetes.Handler {
	return func(_ context.Context, namespace, name string) {
		f.mutex.Lock()
		defer f.mutex.Unlock()
		if f.onChange != nil {
			f.onChange(livewire.Change{Table: table, Operation: operation, ID: namespace + "/" + name})
		}
	}
}
