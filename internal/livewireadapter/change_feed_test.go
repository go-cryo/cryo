package livewireadapter

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/govengers/livewire"
	wideevent "github.com/govengers/wide-event-logger"
	"github.com/stretchr/testify/require"
	batchv1 "k8s.io/api/batch/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"

	"github.com/go-cryo/cryo/internal/kubernetes"
)

// changes collects what the feed reports.
type changes struct {
	mutex    sync.Mutex
	reported []livewire.Change
	resyncs  int
}

func (c *changes) change(change livewire.Change) {
	c.mutex.Lock()
	defer c.mutex.Unlock()
	c.reported = append(c.reported, change)
}

func (c *changes) resync() {
	c.mutex.Lock()
	defer c.mutex.Unlock()
	c.resyncs++
}

func (c *changes) snapshot() ([]livewire.Change, int) {
	c.mutex.Lock()
	defer c.mutex.Unlock()
	return append([]livewire.Change(nil), c.reported...), c.resyncs
}

// workerJob is a backup run's worker Job: batch Jobs are the one kind only one resource watches, and the
// fake clientset ignores label selectors, so a Secret would reach the hosts and the repositories alike.
func workerJob(resourceVersion string) *batchv1.Job {
	return &batchv1.Job{ObjectMeta: metav1.ObjectMeta{
		Name: "cryo-s3-nightly-20261124-010000", Namespace: "cryo", ResourceVersion: resourceVersion,
		Labels: map[string]string{kubernetes.LabelBackupJob: "nightly"},
	}}
}

func TestChangeFeedReportsChangesByTableAndNamespacedName(t *testing.T) {
	t.Parallel()
	clientSet := fake.NewClientset()
	informers, err := kubernetes.NewInformers(&kubernetes.InformersOptions{ClientSet: clientSet, Namespace: "cryo", Emitter: wideevent.EmitterFunc(func(*wideevent.Event) {})})
	require.NoError(t, err)
	feed, err := NewChangeFeed(&ChangeFeedOptions{Informers: informers})
	require.NoError(t, err)

	ctx, cancel := context.WithCancel(t.Context())
	if err := informers.Start(ctx); err != nil {
		t.Fatal(err)
	}
	collected := &changes{}
	stopped := make(chan error, 1)
	go func() { stopped <- feed.Run(ctx, collected.change, collected.resync) }()
	require.Eventually(t, func() bool { _, resyncs := collected.snapshot(); return resyncs == 1 }, 5*time.Second, 10*time.Millisecond)

	jobs := clientSet.BatchV1().Jobs("cryo")
	_, err = jobs.Create(ctx, workerJob("1"), metav1.CreateOptions{})
	require.NoError(t, err)
	_, err = jobs.Update(ctx, workerJob("2"), metav1.UpdateOptions{})
	require.NoError(t, err)
	require.NoError(t, jobs.Delete(ctx, "cryo-s3-nightly-20261124-010000", metav1.DeleteOptions{}))

	id := "cryo/cryo-s3-nightly-20261124-010000"
	want := []livewire.Change{
		{Table: "backupruns", Operation: livewire.ChangeInsert, ID: id},
		{Table: "backupruns", Operation: livewire.ChangeUpdate, ID: id},
		{Table: "backupruns", Operation: livewire.ChangeDelete, ID: id},
	}
	require.Eventually(t, func() bool { reported, _ := collected.snapshot(); return len(reported) == len(want) }, 5*time.Second, 10*time.Millisecond)
	reported, _ := collected.snapshot()
	require.Equal(t, want, reported)

	cancel()
	require.ErrorIs(t, <-stopped, context.Canceled)
}

func TestChangeFeedNeedsInformers(t *testing.T) {
	t.Parallel()
	_, err := NewChangeFeed(&ChangeFeedOptions{})
	require.Error(t, err)
}

func TestChangeFeedReportsWhatTheInformersCannotSee(t *testing.T) {
	t.Parallel()
	informers, err := kubernetes.NewInformers(&kubernetes.InformersOptions{ClientSet: fake.NewClientset(), Namespace: "cryo", Emitter: wideevent.EmitterFunc(func(*wideevent.Event) {})})
	require.NoError(t, err)
	feed, err := NewChangeFeed(&ChangeFeedOptions{Informers: informers})
	require.NoError(t, err)
	feed.Report("backupruns", "cryo/before-run") // dropped: Run does not run yet

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	if err := informers.Start(ctx); err != nil {
		t.Fatal(err)
	}
	collected := &changes{}
	go func() { _ = feed.Run(ctx, collected.change, collected.resync) }() // ends with ctx; the test asserts the changes it delivered
	require.Eventually(t, func() bool { _, resyncs := collected.snapshot(); return resyncs == 1 }, 5*time.Second, 10*time.Millisecond)
	feed.Report("backupruns", "cryo/cryo-pvc-nightly-20261124-010000")
	reported, _ := collected.snapshot()
	require.Equal(t, []livewire.Change{{Table: "backupruns", Operation: livewire.ChangeUpdate, ID: "cryo/cryo-pvc-nightly-20261124-010000"}}, reported)
}
