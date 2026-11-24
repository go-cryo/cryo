package server

import (
	"context"
	"crypto/rand"
	"net/http"
	"strings"
	"testing"

	"github.com/go-cryo/cryo/internal/auth"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"k8s.io/client-go/kubernetes/fake"
)

// newGuardedServer is the production route setup with BasicAuth on.
func newGuardedServer(t *testing.T) (*Server, *eventRecorder, *prometheus.Registry) {
	t.Helper()
	recorder := &eventRecorder{}
	registry := prometheus.NewRegistry()
	srv, err := NewServer(&ServerOptions{
		ApiBaseUrl:        "/api/v1",
		HealthEndpoint:    "/health",
		Emitter:           recorder,
		Health:            newTestProbes(t),
		MetricsRegisterer: registry,
		HostProvider:      newMockHostProvider(newMockRepoProvider()),
	})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	srv.BasicAuthHandler, err = auth.NewBasicAuthHandler(srv.Engine, fake.NewClientset(), "cryo", &auth.BasicAuthHandlerOptions{
		AdminUsername:   "admin",
		AdminSecretName: "cryo-admin-credentials",
		SessionKeys:     &auth.SessionKeys{SigningKey: randomBytes(t, 64), EncryptionKey: randomBytes(t, 32)},
		ApiBaseUrl:      "/api/v1",
	})
	if err != nil {
		t.Fatalf("NewBasicAuthHandler: %v", err)
	}
	if err := srv.RegisterRoutes(); err != nil {
		t.Fatalf("RegisterRoutes: %v", err)
	}
	return srv, recorder, registry
}

func randomBytes(t *testing.T, length int) []byte {
	t.Helper()
	data := make([]byte, length)
	if _, err := rand.Read(data); err != nil {
		t.Fatalf("rand: %v", err)
	}
	return data
}

func TestProbesAnswerWithoutAuthAndAreNotObserved(t *testing.T) {
	srv, recorder, registry := newGuardedServer(t)

	if response := serve(srv, "/api/v1/hosts"); response.Code != http.StatusUnauthorized {
		t.Fatalf("GET /api/v1/hosts = %d, want 401: auth is not on", response.Code)
	}
	for _, route := range []string{"/api/health", "/api/ready", "/api/v1/health"} {
		if response := serve(srv, route); response.Code != http.StatusOK {
			t.Fatalf("GET %s = %d, want 200", route, response.Code)
		}
	}
	if response := serve(srv, "/api/v1/health"); !strings.Contains(response.Body.String(), `"status":"ok"`) {
		t.Fatalf("legacy health body = %s", response.Body.String())
	}

	if events := recorder.recorded(); len(events) != 1 {
		t.Fatalf("got %d events, want only the one of the unauthorized request", len(events))
	}
	if count := testutil.CollectAndCount(registry, "cryo_http_requests_total"); count != 1 {
		t.Fatalf("cryo_http_requests_total has %d series, want only the unauthorized request's", count)
	}
}

func TestRunFailsReadinessWhileDraining(t *testing.T) {
	srv, _, _ := newGuardedServer(t)
	srv.HttpServer.Addr = "127.0.0.1:0"
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	if err := srv.Run(ctx); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if response := serve(srv, "/api/ready"); response.Code != http.StatusServiceUnavailable {
		t.Fatalf("GET /api/ready after the drain = %d, want 503", response.Code)
	}
}
