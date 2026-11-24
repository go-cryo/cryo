package kubernetes

import (
	"errors"
	"net"
	"net/http"
	"strings"
	"time"

	wideevent "github.com/govengers/wide-event-logger"
)

// retryTransport retries apiserver requests that failed at the transport level.
// Without it a single TLS handshake timeout failed a whole backup run or
// dropped a job's schedule. Reads are retried on any transport error; writes
// only when the request provably never left the client (dial or TLS handshake
// failure), so a Create is never sent twice.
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
		response, err := t.next.RoundTrip(request)
		if err == nil || attempt >= t.attempts || !retryable(request, err) {
			return response, err
		}

		// The failed attempt consumed the body; a retry needs a fresh one.
		if request.Body != nil && request.Body != http.NoBody {
			if request.GetBody == nil {
				return response, err
			}
			body, bodyError := request.GetBody()
			if bodyError != nil {
				return response, err
			}
			request = request.Clone(request.Context())
			request.Body = body
		}

		recordRetry(request, attempt, err)
		select {
		case <-request.Context().Done():
			return nil, request.Context().Err()
		case <-time.After(delay):
		}
		delay *= 2
	}
}

func retryable(request *http.Request, err error) bool {
	if request.Context().Err() != nil {
		return false
	}
	if request.Method == http.MethodGet || request.Method == http.MethodHead {
		return true
	}
	return notSent(err)
}

// notSent reports errors raised before any request bytes reached the server.
func notSent(err error) bool {
	var operationError *net.OpError
	if errors.As(err, &operationError) && operationError.Op == "dial" {
		return true
	}
	// net/http's tlsHandshakeTimeoutError is unexported; match its message.
	return strings.Contains(err.Error(), "TLS handshake timeout")
}

// recordRetry notes the latest retried apiserver request on the wide event of the unit of work.
func recordRetry(request *http.Request, attempt int, err error) {
	wideevent.FromContext(request.Context()).
		String("kubernetes.retry.method", request.Method).
		String("kubernetes.retry.path", request.URL.Path).
		Int("kubernetes.retry.attempts", attempt).
		Err("kubernetes.retry.error", err)
}
