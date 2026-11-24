package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/gin-gonic/gin"
	wideevent "github.com/govengers/wide-event-logger"
	"github.com/prometheus/client_golang/prometheus"
)

// eventRecorder collects the emitted wide events.
type eventRecorder struct {
	mutex  sync.Mutex
	events []*wideevent.Event
}

func (r *eventRecorder) Emit(we *wideevent.Event) {
	r.mutex.Lock()
	defer r.mutex.Unlock()
	r.events = append(r.events, we)
}

func (r *eventRecorder) recorded() []*wideevent.Event {
	r.mutex.Lock()
	defer r.mutex.Unlock()
	return append([]*wideevent.Event(nil), r.events...)
}

// newObservedServer builds the server through NewServer, so the tests cover the production middleware.
func newObservedServer(t *testing.T, logUIRequests bool) (*Server, *eventRecorder) {
	t.Helper()
	recorder := &eventRecorder{}
	srv, err := NewServer(&ServerOptions{
		ApiBaseUrl:        "/api/v1",
		HealthEndpoint:    "/health",
		Emitter:           recorder,
		LogUIRequests:     logUIRequests,
		Health:            newTestProbes(t),
		MetricsRegisterer: prometheus.NewRegistry(),
	})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	ok := func(ginContext *gin.Context) { ginContext.Status(http.StatusOK) }
	srv.Engine.GET("/api/v1/repositories/:namespace/:name/snapshots/:snapshotId/browse", ok)
	srv.Engine.GET("/assets/app.js", ok)
	srv.Engine.GET("/api/v1/panic", func(*gin.Context) { panic("boom") })
	return srv, recorder
}

func serve(srv *Server, target string) *httptest.ResponseRecorder {
	response := httptest.NewRecorder()
	srv.Engine.ServeHTTP(response, httptest.NewRequestWithContext(context.Background(), http.MethodGet, target, nil))
	return response
}

func requestField(t *testing.T, we *wideevent.Event, key string) any {
	t.Helper()
	request, _ := we.FieldsMap()["request"].(map[string]any)
	return request[key]
}

func TestRequestEventRedactsQueryValuesButPath(t *testing.T) {
	srv, recorder := newObservedServer(t, false)

	serve(srv, "/api/v1/repositories/cryo/repo/snapshots/abc/browse?path=/data&code=oauth-code")

	events := recorder.recorded()
	if len(events) != 1 {
		t.Fatalf("got %d events, want 1", len(events))
	}
	if query := requestField(t, events[0], "query"); query != "code=redacted&path=%2Fdata" {
		t.Fatalf("request.query = %v, want the code redacted and the path kept", query)
	}
}

func TestUIRequestEventsNeedLogUIRequests(t *testing.T) {
	for _, logUIRequests := range []bool{false, true} {
		srv, recorder := newObservedServer(t, logUIRequests)

		serve(srv, "/assets/app.js")
		serve(srv, "/api/v1/repositories/cryo/repo/snapshots/abc/browse")

		var paths []any
		for _, we := range recorder.recorded() {
			paths = append(paths, requestField(t, we, "path"))
		}
		want := 1
		if logUIRequests {
			want = 2
		}
		if len(paths) != want {
			t.Fatalf("LogUIRequests=%v: events for %v, want %d", logUIRequests, paths, want)
		}
	}
}

func TestPanicAnswers500AndIsRecorded(t *testing.T) {
	srv, recorder := newObservedServer(t, false)

	if response := serve(srv, "/api/v1/panic"); response.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", response.Code)
	}
	events := recorder.recorded()
	if len(events) != 1 || !events[0].HasError() {
		t.Fatalf("want one failure event, got %d", len(events))
	}
}
