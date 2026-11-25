package kubernetes

import (
	"context"
	"errors"
	"fmt"
	"runtime/debug"
	"sync"

	wideevent "github.com/govengers/wide-event-logger"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/informers"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/tools/cache"
)

// Resource is a kind of object cryo watches.
type Resource string

const (
	ResourceHosts        Resource = "hosts"        // host Secrets
	ResourceRepositories Resource = "repositories" // repository Secrets
	ResourceBackupJobs   Resource = "backupjobs"   // backup job ConfigMaps
	ResourceSettings     Resource = "settings"     // the settings ConfigMap
	ResourceBackupRuns   Resource = "backupruns"   // worker Jobs
)

// labelSelectors select each resource's objects, so an informer caches only cryo's.
var labelSelectors = map[Resource]string{
	ResourceHosts:        LabelRepositoryHost + "=true",
	ResourceRepositories: LabelRepository + "=true",
	ResourceBackupJobs:   LabelBackupJobConfig + "=true",
	ResourceSettings:     LabelSettings + "=true",
	ResourceBackupRuns:   LabelBackupJob,
}

// Handlers receive the changes of one resource by namespace and name, with the context Start runs the
// informers under. A nil handler ignores its operation.
type Handlers struct {
	OnAdd    Handler
	OnUpdate Handler
	OnDelete Handler
}

// Handler receives one change; ctx ends when the informers stop.
type Handler func(ctx context.Context, namespace, name string)

// InformersOptions configures Informers.
type InformersOptions struct {
	ClientSet kubernetes.Interface // required
	Namespace string               // the watched namespace; empty watches every namespace
	Emitter   wideevent.Emitter    // required, records a handler that panicked
}

// Informers watch cryo's objects through label-selected shared informers. Unlike a raw watch, an
// informer resumes from its last resourceVersion after the apiserver closes the watch, and the
// re-list it falls back to reports objects that did not change as updates with an unchanged
// resourceVersion, which Informers drop: a reconnect no longer replays every object as new.
// Only resources with handlers get an informer.
type Informers struct {
	clientSet kubernetes.Interface
	namespace string
	emitter   wideevent.Emitter
	mutex     sync.Mutex
	factories map[Resource]informers.SharedInformerFactory
	informers []cache.SharedIndexInformer
	watches   []watch // registered by Watch, handed to their informers by Start
}

// watch is the handlers of one resource and the informer that reports its changes.
type watch struct {
	resource Resource
	informer cache.SharedIndexInformer
	handlers Handlers
}

// NewInformers builds the informers from options.
func NewInformers(options *InformersOptions) (*Informers, error) {
	if options == nil || options.ClientSet == nil || options.Emitter == nil {
		return nil, errors.New("informers: ClientSet and Emitter are required")
	}
	return &Informers{
		clientSet: options.ClientSet,
		namespace: options.Namespace,
		emitter:   options.Emitter,
		factories: make(map[Resource]informers.SharedInformerFactory),
	}, nil
}

// Watch registers handlers for resource. Call it before Start.
func (i *Informers) Watch(resource Resource, handlers Handlers) error {
	informer, err := i.informer(resource)
	if err != nil {
		return err
	}
	i.mutex.Lock()
	defer i.mutex.Unlock()
	i.watches = append(i.watches, watch{resource: resource, informer: informer, handlers: handlers})
	return nil
}

// Start runs the informers until ctx ends; each first lists its objects, which reach OnAdd. The handlers
// receive ctx with every change.
func (i *Informers) Start(ctx context.Context) error {
	i.mutex.Lock()
	defer i.mutex.Unlock()
	for _, registered := range i.watches {
		if _, err := registered.informer.AddEventHandler(i.eventHandler(ctx, registered)); err != nil {
			return fmt.Errorf("watch %s: %w", registered.resource, err)
		}
	}
	for _, factory := range i.factories {
		factory.Start(ctx.Done())
	}
	return nil
}

// eventHandler hands the informer's changes of one watch to its handlers.
func (i *Informers) eventHandler(ctx context.Context, registered watch) cache.ResourceEventHandler {
	resource, handlers := registered.resource, registered.handlers
	return cache.ResourceEventHandlerFuncs{
		AddFunc: func(object any) { i.dispatch(ctx, resource, "add", handlers.OnAdd, object) },
		UpdateFunc: func(previous, current any) {
			if !resourceVersionChanged(previous, current) {
				return
			}
			i.dispatch(ctx, resource, "update", handlers.OnUpdate, current)
		},
		DeleteFunc: func(object any) { i.dispatch(ctx, resource, "delete", handlers.OnDelete, object) },
	}
}

// Synced reports whether every informer has delivered its first list, for the readiness probe.
func (i *Informers) Synced() bool {
	i.mutex.Lock()
	defer i.mutex.Unlock()
	for _, informer := range i.informers {
		if !informer.HasSynced() {
			return false
		}
	}
	return true
}

// WaitForSync blocks until every informer delivered its first list or ctx ends, and reports whether
// they did.
func (i *Informers) WaitForSync(ctx context.Context) bool {
	i.mutex.Lock()
	synced := make([]cache.InformerSynced, 0, len(i.informers))
	for _, informer := range i.informers {
		synced = append(synced, informer.HasSynced)
	}
	i.mutex.Unlock()
	return cache.WaitForCacheSync(ctx.Done(), synced...)
}

// informer returns the informer of resource, creating its factory on first use.
func (i *Informers) informer(resource Resource) (cache.SharedIndexInformer, error) {
	selector, known := labelSelectors[resource]
	if !known {
		return nil, fmt.Errorf("watch %s: unknown resource", resource)
	}
	i.mutex.Lock()
	defer i.mutex.Unlock()
	factory, exists := i.factories[resource]
	if !exists {
		factory = informers.NewSharedInformerFactoryWithOptions(i.clientSet, 0,
			informers.WithNamespace(i.namespace),
			informers.WithTweakListOptions(func(options *metav1.ListOptions) { options.LabelSelector = selector }),
		)
		i.factories[resource] = factory
	}
	var informer cache.SharedIndexInformer
	switch resource {
	case ResourceHosts, ResourceRepositories:
		informer = factory.Core().V1().Secrets().Informer()
	case ResourceBackupJobs, ResourceSettings:
		informer = factory.Core().V1().ConfigMaps().Informer()
	case ResourceBackupRuns:
		informer = factory.Batch().V1().Jobs().Informer()
	}
	if !exists {
		i.informers = append(i.informers, informer)
	}
	return informer, nil
}

// dispatch hands one change to its handler. A panicking handler is recovered and recorded on its own
// wide event (CON-001): the informer's goroutine would otherwise take the process down.
func (i *Informers) dispatch(ctx context.Context, resource Resource, operation string, handler Handler, object any) {
	if handler == nil {
		return
	}
	key, err := cache.DeletionHandlingMetaNamespaceKeyFunc(object)
	if err != nil {
		return // not an object with metadata; client-go hands only those to typed informers
	}
	namespace, name, err := cache.SplitMetaNamespaceKey(key)
	if err != nil {
		return
	}
	defer func() {
		if recovered := recover(); recovered != nil {
			wideevent.Begin(i.emitter, "kubernetes.change").
				String("kubernetes.resource", string(resource)).
				String("kubernetes.operation", operation).
				String("kubernetes.namespace", namespace).
				String("kubernetes.name", name).
				Failure(fmt.Errorf("handler panicked: %v\n%s", recovered, debug.Stack())).
				Emit()
		}
	}()
	handler(ctx, namespace, name)
}

// resourceVersionChanged tells a real update from a resync or re-list of an unchanged object.
func resourceVersionChanged(previous, current any) bool {
	previousObject, previousError := meta.Accessor(previous)
	currentObject, currentError := meta.Accessor(current)
	if previousError != nil || currentError != nil {
		return true
	}
	return previousObject.GetResourceVersion() != currentObject.GetResourceVersion()
}
