package kubernetes

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"testing"
)

type flakyTransport struct {
	errs   []error
	calls  int
	bodies []string
}

func (f *flakyTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	f.calls++
	if req.Body != nil {
		b, _ := io.ReadAll(req.Body)
		f.bodies = append(f.bodies, string(b))
	}
	if f.calls <= len(f.errs) {
		return nil, f.errs[f.calls-1]
	}
	return &http.Response{StatusCode: http.StatusOK, Body: http.NoBody}, nil
}

var (
	errHandshake = errors.New("net/http: TLS handshake timeout")
	errDial      = &net.OpError{Op: "dial", Err: errors.New("connection refused")}
	errLost      = errors.New("http2: client connection lost")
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
		_ = response.Body.Close()
	}
	return err
}

func TestRetryTransport(t *testing.T) {
	tests := []struct {
		name      string
		method    string
		errs      []error
		wantCalls int
		wantErr   bool
	}{
		{"get retries any transport error", http.MethodGet, []error{errLost, errLost}, 3, false},
		{"post retries tls handshake timeout", http.MethodPost, []error{errHandshake}, 2, false},
		{"post retries dial error", http.MethodPost, []error{errDial}, 2, false},
		{"post does not retry once the request may have been sent", http.MethodPost, []error{errLost}, 1, true},
		{"gives up after max attempts", http.MethodGet, []error{errLost, errLost, errLost, errLost}, 3, true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			flaky := &flakyTransport{errs: test.errs}
			err := roundTrip(t, flaky, test.method)
			if flaky.calls != test.wantCalls {
				t.Errorf("calls = %d, want %d", flaky.calls, test.wantCalls)
			}
			if (err != nil) != test.wantErr {
				t.Errorf("err = %v, wantErr %v", err, test.wantErr)
			}
			for index, body := range flaky.bodies {
				if body != `{"x":1}` {
					t.Errorf("attempt %d sent body %q, want the full body on every retry", index+1, body)
				}
			}
		})
	}
}
