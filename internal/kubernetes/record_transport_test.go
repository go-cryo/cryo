package kubernetes

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	wideevent "github.com/govengers/wide-event-logger"
)

// answeringTransport answers each request with the next status, or fails it when the status is 0.
type answeringTransport struct {
	statuses []int
	calls    int
}

func (a *answeringTransport) RoundTrip(*http.Request) (*http.Response, error) {
	status := a.statuses[a.calls]
	a.calls++
	if status == 0 {
		return nil, errors.New("connection refused")
	}
	return &http.Response{StatusCode: status, Body: http.NoBody}, nil
}

func sendThrough(ctx context.Context, t *testing.T, transport http.RoundTripper, method, path string) {
	t.Helper()
	request, err := http.NewRequestWithContext(ctx, method, "https://apiserver"+path, http.NoBody)
	if err != nil {
		t.Fatal(err)
	}
	response, err := transport.RoundTrip(request)
	if response != nil {
		_ = response.Body.Close() // the test asserts the recorded request, not the body
	}
	_ = err // the transport's answer is what the test feeds it; the event is under test
}

func TestRecordTransportSumsTheRequestsOfAUnitOfWork(t *testing.T) {
	transport := newRecordTransport(&answeringTransport{statuses: []int{http.StatusOK, http.StatusNotFound, http.StatusForbidden, 0}})
	event := wideevent.Begin(nil, "test")
	ctx := wideevent.NewContext(context.Background(), event)

	sendThrough(ctx, t, transport, http.MethodGet, "/api/v1/namespaces/ops/secrets/host")
	sendThrough(ctx, t, transport, http.MethodGet, "/api/v1/namespaces/ops/configmaps/gone")
	sendThrough(ctx, t, transport, http.MethodPatch, "/apis/batch/v1/namespaces/ops/jobs/run")
	sendThrough(ctx, t, transport, http.MethodPost, "/apis/batch/v1/namespaces/ops/jobs")

	fields := make(map[string]any)
	for _, field := range event.Fields() {
		fields[field.Key] = field.Value
	}
	want := map[string]any{
		"kubernetes.requests":        4,
		"kubernetes.failures":        2, // the 404 is an answer, the 403 and the transport error are not
		"kubernetes.failure.request": "PATCH /apis/batch/v1/namespaces/ops/jobs/run",
		"kubernetes.failure.status":  http.StatusForbidden,
	}
	for key, value := range want {
		if fields[key] != value {
			t.Errorf("%s = %v, want %v", key, fields[key], value)
		}
	}
	for _, key := range []string{"kubernetes.duration", "kubernetes.slowest.duration"} {
		if _, timed := fields[key].(time.Duration); !timed {
			t.Errorf("%s = %v, want a duration", key, fields[key])
		}
	}
	if fields["kubernetes.slowest.request"] == nil {
		t.Error("kubernetes.slowest.request is missing")
	}
}

func TestRecordTransportRecordsNothingOutsideAUnitOfWork(t *testing.T) {
	next := &answeringTransport{statuses: []int{http.StatusOK}}
	sendThrough(context.Background(), t, newRecordTransport(next), http.MethodGet, "/api/v1/secrets")
	if next.calls != 1 {
		t.Errorf("calls = %d, want the request passed through once", next.calls)
	}
}
