package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"

	"github.com/gin-gonic/gin"
	"github.com/govengers/livewire"
	"github.com/govengers/livewire/prometheusadapter"
	telemetrygin "github.com/govengers/telemetry/ginadapter"
	"github.com/govengers/telemetry/health"
	wideevent "github.com/govengers/wide-event-logger"
	wideeventgin "github.com/govengers/wide-event-logger/ginadapter"
)

// apiPathPrefixes mark the requests that are always a wide event: the API, the socket and the login
// routes. Everything else is the UI's static assets and SPA routes.
var apiPathPrefixes = []string{"/api/", "/auth/"}

// probeRoutes are the health routes: they make no wide event and no request metrics (LAY-004).
func probeRoutes(options *Options) []string {
	return []string{health.LivenessRoute, health.ReadinessRoute, legacyHealthRoute(options)}
}

// metricsOptions records rate, errors and duration of every request but the probes and the socket,
// whose request lives as long as the socket (the livewire metrics measure it), by route template as
// cryo_http_* (MET-003).
func metricsOptions(options *Options) *telemetrygin.MetricsOptions {
	return &telemetrygin.MetricsOptions{
		Registerer: options.MetricsRegisterer,
		Namespace:  "cryo",
		SkipRoutes: append(probeRoutes(options), options.Engine.Registry().BasePath()+socketRoute),
	}
}

// wideEventOptions configures the request event middleware: the probes make no event, every
// query value but path (the snapshot browser's directory) is redacted, and UI requests are kept only
// when LogUIRequests is set or they failed.
func wideEventOptions(options *Options) *wideeventgin.Options {
	emitter := options.Emitter
	if !options.LogUIRequests {
		emitter = wideevent.SampledEmitter(emitter, wideevent.CompositeSampler(
			wideevent.AlwaysOnError(),
			wideevent.SamplerFunc(isAPIRequestEvent),
		))
	}
	return &wideeventgin.Options{
		Emitter:        emitter,
		SkipPaths:      probeRoutes(options),
		QueryAllowlist: []string{"path"},
	}
}

func isAPIRequestEvent(we *wideevent.Event) bool {
	for _, field := range we.Fields() {
		if field.Key != wideevent.KeyRequestPath {
			continue
		}
		path, _ := field.Value.(string)
		for _, prefix := range apiPathPrefixes {
			if strings.HasPrefix(path, prefix) {
				return true
			}
		}
		return false
	}
	return false
}

// recovery answers a panic with the 500 error body and prints nothing, so no header or cookie reaches
// a log (LOG-009); the wide-event middleware inside it recorded the panic. A handler that aborts with
// http.ErrAbortHandler panics on, so net/http drops the connection as the handler meant.
func recovery() gin.HandlerFunc {
	return func(ginContext *gin.Context) {
		defer func() {
			recovered := recover()
			if recovered == nil {
				return
			}
			if err, isError := recovered.(error); isError && errors.Is(err, http.ErrAbortHandler) {
				panic(recovered)
			}
			if !ginContext.Writer.Written() {
				status, body := livewire.ResponseFor(fmt.Errorf("panic: %v", recovered))
				ginContext.JSON(status, body)
			}
			ginContext.Abort()
		}()
		ginContext.Next()
	}
}

// objectParameters are the parameters of an operation on one object (controller.ObjectParameters).
type objectParameters interface{ ObjectRef() string }

// unitEventKey carries the unitEvent NewUnitStarter began for a unit of work.
type unitEventKey struct{}

// unitEvent is the wide event of a unit of work and whether an outcome was recorded on it.
type unitEvent struct {
	we       *wideevent.Event
	observed atomic.Bool
}

// NewUnitStarter is the registry's StartUnit: a unit of work the engine runs on its own (a socket
// frame, a re-run, a re-validation) gets a wide event of its own before its work runs, emitted when the
// unit finishes; one that ended without an outcome (a re-run whose socket ended) states success with
// livewire.unanswered (LOG-011). A unit inside a request keeps the request's event.
func NewUnitStarter(emitter wideevent.Emitter) livewire.UnitStarter {
	return func(ctx context.Context, unit livewire.Unit) (context.Context, func()) {
		if wideevent.FromContext(ctx) != nil {
			return ctx, nil
		}
		event := &unitEvent{we: wideevent.Begin(emitter, "livewire."+string(unit.Kind))}
		event.we.String("livewire.kind", string(unit.Kind)).
			String("livewire.operation", string(unit.Operation)).
			String("livewire.target", unit.Target).
			String("livewire.subscription", unit.Subscription)
		ctx = context.WithValue(wideevent.NewContext(ctx, event.we), unitEventKey{}, event)
		return ctx, func() {
			if !event.observed.Load() {
				event.we.Bool("livewire.unanswered", true).Success()
			}
			event.we.Emit()
		}
	}
}

// NewObserver is the registry's Observer: every outcome feeds the livewire metrics, and an outcome of a
// unit NewUnitStarter began is recorded on the unit's event (an after-commit report aside, whose call's
// outcome said everything). A REST outcome is on the request's event already.
func NewObserver(metrics *prometheusadapter.Metrics) livewire.Observer {
	return func(ctx context.Context, outcome livewire.Outcome) {
		metrics.Observe(ctx, outcome)
		event, ok := ctx.Value(unitEventKey{}).(*unitEvent)
		if !ok || outcome.Kind == livewire.OutcomeAfterCommit {
			return
		}
		event.observed.Store(true)
		we := event.we
		we.String("livewire.kind", string(outcome.Kind)).
			String("livewire.operation", string(outcome.Operation)).
			String("livewire.target", outcome.Target).
			String("livewire.subscription", outcome.Subscription).
			Int("livewire.status", outcome.Status).
			Duration("livewire.duration", outcome.Duration).
			Duration("livewire.query_wait", outcome.QueryWait)
		if outcome.Identity != nil {
			we.String("user.subject", outcome.Identity.Provider+":"+outcome.Identity.Subject)
		}
		// A REST request names the object in its path; a socket frame only in its parameters
		if object, ok := outcome.Parameters.(objectParameters); ok {
			we.String("livewire.object", object.ObjectRef())
		}
		if outcome.Err != nil {
			we.Failure(outcome.Err)
		} else if !we.HasError() {
			we.Success()
		}
	}
}
