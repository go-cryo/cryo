package server

import (
	"context"
	"testing"

	"github.com/govengers/livewire"
	"github.com/govengers/livewire/prometheusadapter"
	"github.com/prometheus/client_golang/prometheus"

	"github.com/go-cryo/cryo/internal/controller"
)

func TestSocketUnitEventNamesTheObjectOfItsParameters(t *testing.T) {
	metrics, err := prometheusadapter.New(&prometheusadapter.Options{Registerer: prometheus.NewRegistry(), Namespace: "cryo"})
	if err != nil {
		t.Fatal(err)
	}
	recorder := &eventRecorder{}
	observe := NewObserver(metrics)
	start := NewUnitStarter(recorder)

	for _, parameters := range []any{&controller.ObjectParameters{Namespace: "ops", Name: "nightly"}, &livewire.NoParameters{}} {
		ctx, finish := start(context.Background(), livewire.Unit{Kind: livewire.OutcomeSubscribe, Operation: "subscribe", Target: "backupJob"})
		observe(ctx, livewire.Outcome{Kind: livewire.OutcomeSubscribe, Operation: "subscribe", Target: "backupJob", Parameters: parameters, Status: 200})
		finish()
	}

	events := recorder.recorded()
	if len(events) != 2 {
		t.Fatalf("got %d events, want 2", len(events))
	}
	if got := events[0].FieldsMap()["livewire"].(map[string]any)["object"]; got != "ops/nightly" {
		t.Errorf("livewire.object = %v, want ops/nightly", got)
	}
	if got, found := events[1].FieldsMap()["livewire"].(map[string]any)["object"]; found {
		t.Errorf("livewire.object = %v without object parameters, want none", got)
	}
}
