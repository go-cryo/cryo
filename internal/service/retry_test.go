package service

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/go-cryo/cryo/internal/client/restic"
	"github.com/go-cryo/cryo/internal/model"
	wideevent "github.com/govengers/wide-event-logger"
)

func TestBackoffDoublesUpToTheMaximum(t *testing.T) {
	for attempt, want := range map[int]time.Duration{1: 5 * time.Second, 2: 10 * time.Second, 4: 40 * time.Second, 7: time.Minute, 1000: time.Minute} {
		if got := backoff(5*time.Second, time.Minute, attempt); got != want {
			t.Errorf("backoff of attempt %d = %s, want %s", attempt, got, want)
		}
	}
}

// panickingProbe panics on every probe after the first.
type panickingProbe struct {
	fakeRestic
	probes int
}

func (p *panickingProbe) Probe(ctx context.Context, repository *model.ResticRepository) (restic.ProbeResult, error) {
	p.probes++
	if p.probes > 1 {
		panic("probe on a nil client")
	}
	return restic.ProbeMissing, context.DeadlineExceeded
}

// A panic in a retried initialization becomes a failed repository.initialize event instead of taking the
// controller down.
func TestAPanickingInitializeRetryIsRecorded(t *testing.T) {
	repositories := newTestRepositories(t)
	repositories.createHostAndRepository(t)
	events := &eventRecorder{}
	resticRepositories := newTestResticRepositoryService(t, repositories, &fakeRestic{}, events)
	resticRepositories.restic = &panickingProbe{}
	resticRepositories.retryDelay = time.Millisecond

	resticRepositories.Initialize(context.Background(), "ops", "nightly")

	eventually(t, "the panic recorded", func() bool {
		return events.emitted(func(fields map[string]any) bool {
			message, _ := fields[wideevent.KeyError].(string)
			return fields[wideevent.KeyOutcome] == wideevent.OutcomeFailure && strings.Contains(message, "probe on a nil client")
		})
	})
}
