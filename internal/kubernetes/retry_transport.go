package kubernetes

import (
	"net/http"
	"net/http/httptrace"
	"sync/atomic"
	"time"

	wideevent "github.com/govengers/wide-event-logger"
)

// retryTransport retries apiserver requests that failed at the transport level.
// Without it a single TLS handshake timeout failed a whole backup run or
// dropped a job's schedule. Reads are retried on any transport error; writes
// only when the request provably never left the client: it failed before the
// transport got a connection (dial or TLS handshake failure), so a Create is
// never sent twice.
type retryTransport struct {
	next     http.RoundTripper
	attempts int
	backoff  time.Duration
}

func newRetryTransport(next http.RoundTripper) http.RoundTripper {
	return &retryTransport{next: next, attempts: 5, backoff: time.Second}
}

func (t *retryTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	delay := t.backoff
	for attempt := 1; ; attempt++ {
		response, connected, err := t.attempt(request)
		if err == nil || attempt >= t.attempts || !retryable(request, connected) {
			return response, err
		}
		retry, rewound := rewindBody(request)
		if !rewound {
			return response, err
		}
		request = retry

		recordRetry(request, attempt, err)
		select {
		case <-request.Context().Done():
			return nil, request.Context().Err()
		case <-time.After(delay):
		}
		delay *= 2
	}
}

// attempt sends the request once and reports whether the transport got a connection for it: before
// that, no byte of the request reached the server.
func (t *retryTransport) attempt(request *http.Request) (*http.Response, bool, error) {
	var connected atomic.Bool
	trace := &httptrace.ClientTrace{GotConn: func(httptrace.GotConnInfo) { connected.Store(true) }}
	response, err := t.next.RoundTrip(request.WithContext(httptrace.WithClientTrace(request.Context(), trace)))
	return response, connected.Load(), err
}

// rewindBody returns the request to send again with a fresh body: the failed attempt consumed it. A body
// that cannot be read again reports false.
func rewindBody(request *http.Request) (*http.Request, bool) {
	if request.Body == nil || request.Body == http.NoBody {
		return request, true
	}
	if request.GetBody == nil {
		return nil, false
	}
	body, err := request.GetBody()
	if err != nil {
		return nil, false
	}
	retry := request.Clone(request.Context())
	retry.Body = body
	return retry, true
}

// retryable reports whether a request that failed at the transport level may be sent again: a read
// always, a write only when it never got a connection.
func retryable(request *http.Request, connected bool) bool {
	if request.Context().Err() != nil {
		return false
	}
	idempotent := request.Method == http.MethodGet || request.Method == http.MethodHead
	return idempotent || !connected
}

// recordRetry notes the latest retried apiserver request on the wide event of the unit of work.
func recordRetry(request *http.Request, attempt int, err error) {
	wideevent.FromContext(request.Context()).
		String("kubernetes.retry.method", request.Method).
		String("kubernetes.retry.path", request.URL.Path).
		Int("kubernetes.retry.attempts", attempt).
		Err("kubernetes.retry.error", err)
}
