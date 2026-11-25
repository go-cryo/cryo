package kubernetes

import (
	"net/http"
	"sync"
	"time"

	wideevent "github.com/govengers/wide-event-logger"
)

// recordTransport records the apiserver requests of a unit of work on its wide event (LOG-004), for every
// store and client built on the clientset: how many requests it made and how long they took together, the
// slowest one and the first failed one with method, path and status. Requests outside a unit of work,
// such as the informers' watches, record nothing. Retries happen inside it, so a request's duration
// includes its retries.
type recordTransport struct {
	next http.RoundTripper
	// mutex makes the read-modify-write of the sums atomic between concurrent requests of one unit of work
	mutex sync.Mutex
}

func newRecordTransport(next http.RoundTripper) http.RoundTripper {
	return &recordTransport{next: next}
}

func (t *recordTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	we := wideevent.FromContext(request.Context())
	if we == nil {
		return t.next.RoundTrip(request)
	}
	started := time.Now()
	response, err := t.next.RoundTrip(request)
	status := 0
	if response != nil {
		status = response.StatusCode
	}
	t.record(we, request, status, time.Since(started), err)
	return response, err
}

// record adds one request to the sums on the event.
func (t *recordTransport) record(we *wideevent.Event, request *http.Request, status int, duration time.Duration, err error) {
	t.mutex.Lock()
	defer t.mutex.Unlock()
	recorded := make(map[string]any)
	for _, field := range we.Fields() {
		recorded[field.Key] = field.Value
	}
	requests, _ := recorded["kubernetes.requests"].(int)
	total, _ := recorded["kubernetes.duration"].(time.Duration)
	slowest, _ := recorded["kubernetes.slowest.duration"].(time.Duration)
	failures, _ := recorded["kubernetes.failures"].(int)

	target := request.Method + " " + request.URL.Path
	we.Int("kubernetes.requests", requests+1).Duration("kubernetes.duration", total+duration)
	if duration >= slowest {
		we.String("kubernetes.slowest.request", target).Int("kubernetes.slowest.status", status).Duration("kubernetes.slowest.duration", duration)
	}
	if !failed(status, err) {
		return
	}
	we.Int("kubernetes.failures", failures+1)
	if failures == 0 {
		we.String("kubernetes.failure.request", target).Int("kubernetes.failure.status", status).Err("kubernetes.failure.error", err)
	}
}

// failed reports a request that did not get its answer: a transport error or an error status other than
// 404 and 409, which are answers the stores branch on (a missing object, a conflicting write).
func failed(status int, err error) bool {
	expectedAnswer := status == http.StatusNotFound || status == http.StatusConflict
	return err != nil || (status >= http.StatusBadRequest && !expectedAnswer)
}
