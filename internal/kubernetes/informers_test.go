package kubernetes

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	wideevent "github.com/govengers/wide-event-logger"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
)

// changes records what the handlers received.
type changes struct {
	mutex    sync.Mutex
	received []string
}

func (c *changes) handler(operation string) Handler {
	return func(_ context.Context, namespace, name string) {
		c.mutex.Lock()
		defer c.mutex.Unlock()
		c.received = append(c.received, operation+" "+namespace+"/"+name)
	}
}

func (c *changes) snapshot() []string {
	c.mutex.Lock()
	defer c.mutex.Unlock()
	return append([]string(nil), c.received...)
}

func repositorySecret(resourceVersion string) *corev1.Secret {
	return &corev1.Secret{ObjectMeta: metav1.ObjectMeta{
		Name:            "nightly",
		Namespace:       "ops",
		ResourceVersion: resourceVersion,
		Labels:          map[string]string{LabelRepository: "true"},
	}}
}

// startInformers watches repositories with handlers that record into the returned changes.
func startInformers(t *testing.T, clientSet *fake.Clientset, emitter wideevent.Emitter, onAdd Handler) (*Informers, *changes) {
	t.Helper()
	informers, err := NewInformers(&InformersOptions{ClientSet: clientSet, Namespace: "ops", Emitter: emitter})
	if err != nil {
		t.Fatalf("NewInformers: %v", err)
	}
	recorded := &changes{}
	if onAdd == nil {
		onAdd = recorded.handler("add")
	}
	handlers := Handlers{OnAdd: onAdd, OnUpdate: recorded.handler("update"), OnDelete: recorded.handler("delete")}
	if err := informers.Watch(ResourceRepositories, handlers); err != nil {
		t.Fatalf("Watch: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	if err := informers.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	waitFor(t, "sync", informers.Synced)
	return informers, recorded
}

func waitFor(t *testing.T, what string, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !condition() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestInformersDropUpdatesWithAnUnchangedResourceVersion(t *testing.T) {
	clientSet := fake.NewClientset(repositorySecret("1"))
	_, recorded := startInformers(t, clientSet, wideevent.EmitterFunc(func(*wideevent.Event) {}), nil)
	waitFor(t, "the initial add", func() bool { return len(recorded.snapshot()) == 1 })
	secrets := clientSet.CoreV1().Secrets("ops")
	ctx := context.Background()

	// A re-list or resync delivers the object again with the same resourceVersion.
	if _, err := secrets.Update(ctx, repositorySecret("1"), metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, err := secrets.Update(ctx, repositorySecret("2"), metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	if err := secrets.Delete(ctx, "nightly", metav1.DeleteOptions{}); err != nil {
		t.Fatal(err)
	}

	want := []string{"add ops/nightly", "update ops/nightly", "delete ops/nightly"}
	waitFor(t, "the delete", func() bool { return len(recorded.snapshot()) >= len(want) })
	if got := recorded.snapshot(); strings.Join(got, ", ") != strings.Join(want, ", ") {
		t.Errorf("handlers received %v, want %v", got, want)
	}
}

func TestInformersRecoverAPanickingHandler(t *testing.T) {
	var mutex sync.Mutex
	var failures []string
	emitter := wideevent.EmitterFunc(func(event *wideevent.Event) {
		mutex.Lock()
		defer mutex.Unlock()
		if event.HasError() {
			failures = append(failures, event.FieldsMap()["kubernetes"].(map[string]any)["name"].(string))
		}
	})
	clientSet := fake.NewClientset(repositorySecret("1"))
	_, recorded := startInformers(t, clientSet, emitter, func(context.Context, string, string) { panic("boom") })

	waitFor(t, "the panic event", func() bool {
		mutex.Lock()
		defer mutex.Unlock()
		return len(failures) == 1
	})
	// The informer goroutine survived: later changes still arrive.
	if _, err := clientSet.CoreV1().Secrets("ops").Update(context.Background(), repositorySecret("2"), metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the update after the panic", func() bool { return len(recorded.snapshot()) == 1 })
	if failures[0] != "nightly" {
		t.Errorf("panic event names %q, want nightly", failures[0])
	}
}

func TestInformersWatchRejectsAnUnknownResource(t *testing.T) {
	informers, err := NewInformers(&InformersOptions{ClientSet: fake.NewClientset(), Emitter: wideevent.EmitterFunc(func(*wideevent.Event) {})})
	if err != nil {
		t.Fatal(err)
	}
	if err := informers.Watch("pods", Handlers{}); err == nil {
		t.Error("Watch(pods) succeeded, want an error")
	}
	if !informers.Synced() {
		t.Error("Synced() without informers = false, want true")
	}
}

func TestInformersWaitForSync(t *testing.T) {
	informers, _ := startInformers(t, fake.NewClientset(repositorySecret("1")), wideevent.EmitterFunc(func(*wideevent.Event) {}), nil)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if !informers.WaitForSync(ctx) {
		t.Error("WaitForSync of started informers = false, want true")
	}

	unstarted, err := NewInformers(&InformersOptions{ClientSet: fake.NewClientset(), Emitter: wideevent.EmitterFunc(func(*wideevent.Event) {})})
	if err != nil {
		t.Fatal(err)
	}
	if err := unstarted.Watch(ResourceHosts, Handlers{}); err != nil {
		t.Fatal(err)
	}
	ended, end := context.WithCancel(context.Background())
	end()
	if unstarted.WaitForSync(ended) {
		t.Error("WaitForSync of informers that never started = true after ctx ended, want false")
	}
}

func TestInformersHandTheContextOfStartToTheHandlers(t *testing.T) {
	informers, err := NewInformers(&InformersOptions{ClientSet: fake.NewClientset(repositorySecret("1")), Namespace: "ops", Emitter: wideevent.EmitterFunc(func(*wideevent.Event) {})})
	if err != nil {
		t.Fatal(err)
	}
	received := make(chan context.Context, 1)
	if err := informers.Watch(ResourceRepositories, Handlers{OnAdd: func(ctx context.Context, _, _ string) { received <- ctx }}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := informers.Start(ctx); err != nil {
		t.Fatal(err)
	}

	handlerContext := <-received
	if handlerContext.Err() != nil {
		t.Fatalf("the handler's context ended while the informers run: %v", handlerContext.Err())
	}
	cancel()
	select {
	case <-handlerContext.Done():
	case <-time.After(5 * time.Second):
		t.Error("the handler's context did not end when the informers stopped")
	}
}
