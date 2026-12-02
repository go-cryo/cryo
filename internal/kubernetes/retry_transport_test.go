package kubernetes

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httptrace"
	"testing"
)

// failure is one failed attempt: err, after the transport got a connection or before.
type failure struct {
	err          error
	afterConnect bool
}

type flakyTransport struct {
	failures []failure
	calls    int
	bodies   []string
}

func (f *flakyTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	f.calls++
	if request.Body != nil {
		body, err := io.ReadAll(request.Body)
		if err != nil {
			return nil, err
		}
		f.bodies = append(f.bodies, string(body))
	}
	if f.calls > len(f.failures) {
		return &http.Response{StatusCode: http.StatusOK, Body: http.NoBody}, nil
	}
	failed := f.failures[f.calls-1]
	if failed.afterConnect {
		if trace := httptrace.ContextClientTrace(request.Context()); trace != nil && trace.GotConn != nil {
			trace.GotConn(httptrace.GotConnInfo{})
		}
	}
	return nil, failed.err
}

var (
	handshakeTimeout = failure{err: errors.New("net/http: TLS handshake timeout")}
	dialRefused      = failure{err: &net.OpError{Op: "dial", Err: errors.New("connection refused")}}
	connectionLost   = failure{err: errors.New("http2: client connection lost"), afterConnect: true}
)

func roundTrip(t *testing.T, flaky *flakyTransport, method string) error {
	t.Helper()
	transport := &retryTransport{next: flaky, attempts: 3}
	request, err := http.NewRequestWithContext(context.Background(), method, "https://apiserver/api/v1/namespaces/ops/configmaps", bytes.NewReader([]byte(`{"x":1}`)))
	if err != nil {
		t.Fatal(err)
	}
	response, err := transport.RoundTrip(request)
	if response != nil {
		_ = response.Body.Close() // the test asserts the attempts, not the body
	}
	return err
}

func TestRetryTransport(t *testing.T) {
	tests := []struct {
		name      string
		method    string
		failures  []failure
		wantCalls int
		wantError bool
	}{
		{"get retries any transport error", http.MethodGet, []failure{connectionLost, connectionLost}, 3, false},
		{"post retries tls handshake timeout", http.MethodPost, []failure{handshakeTimeout}, 2, false},
		{"post retries dial error", http.MethodPost, []failure{dialRefused}, 2, false},
		{"post does not retry once the request may have been sent", http.MethodPost, []failure{connectionLost}, 1, true},
		{"gives up after max attempts", http.MethodGet, []failure{connectionLost, connectionLost, connectionLost, connectionLost}, 3, true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			flaky := &flakyTransport{failures: test.failures}
			err := roundTrip(t, flaky, test.method)
			if flaky.calls != test.wantCalls {
				t.Errorf("calls = %d, want %d", flaky.calls, test.wantCalls)
			}
			if (err != nil) != test.wantError {
				t.Errorf("err = %v, wantError %v", err, test.wantError)
			}
			for index, body := range flaky.bodies {
				if body != `{"x":1}` {
					t.Errorf("attempt %d sent body %q, want the full body on every retry", index+1, body)
				}
			}
		})
	}
}

// countingTransport counts the attempts that reach next.
type countingTransport struct {
	next  http.RoundTripper
	calls int
}

func (c *countingTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	c.calls++
	return c.next.RoundTrip(request)
}

// TestRetryTransportTellsSentFromUnsentWithNetHTTP proves the connection trace with net/http's own
// transport: a refused dial is retried for a write, a connection the server drops after the request is not.
func TestRetryTransportTellsSentFromUnsentWithNetHTTP(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		if connection, _, err := writer.(http.Hijacker).Hijack(); err == nil {
			_ = connection.Close() // the request arrived, the answer never does
		}
	}))
	defer server.Close()
	refused := httptest.NewServer(http.NotFoundHandler())
	refusedURL := refused.URL
	refused.Close()

	tests := []struct {
		name      string
		url       string
		wantCalls int
	}{
		{"a dropped connection after the request is not retried", server.URL, 1},
		{"a refused dial is retried", refusedURL, 3},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			counting := &countingTransport{next: http.DefaultTransport.(*http.Transport).Clone()}
			transport := &retryTransport{next: counting, attempts: 3}
			request, err := http.NewRequestWithContext(context.Background(), http.MethodPost, test.url, http.NoBody)
			if err != nil {
				t.Fatal(err)
			}
			response, err := transport.RoundTrip(request)
			if err == nil {
				_ = response.Body.Close() // the test fails here anyway
				t.Fatal("POST succeeded, want a transport error")
			}
			if counting.calls != test.wantCalls {
				t.Errorf("attempts = %d, want %d", counting.calls, test.wantCalls)
			}
		})
	}
}
