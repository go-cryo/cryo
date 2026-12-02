package server

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
	"github.com/govengers/auth/authorization"
	"github.com/govengers/livewire"
	"github.com/govengers/telemetry/health"
	wideevent "github.com/govengers/wide-event-logger"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/require"
	"k8s.io/client-go/kubernetes/fake"

	"github.com/go-cryo/cryo/internal/authentication"
	"github.com/go-cryo/cryo/internal/livewireadapter"
	"github.com/go-cryo/cryo/internal/repository"
)

func TestMain(m *testing.M) {
	gin.SetMode(gin.TestMode)
	os.Exit(m.Run())
}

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

type item struct {
	ID string `json:"id"`
}

// testServer is the production router through New on a one-list API, behind the password login
// without any user: every guarded request is refused.
type testServer struct {
	*Server
	events   *eventRecorder
	registry *prometheus.Registry
}

func newTestServer(t *testing.T, logUIRequests bool) *testServer {
	t.Helper()
	declarations, err := livewire.NewRegistry(&livewire.RegistryOptions{BasePath: "/api/v1"})
	require.NoError(t, err)
	require.NoError(t, declarations.Add(livewire.NewList("items", "/items", &livewire.ListOptions[item, livewire.NoParameters]{
		Read: authorization.IsUser(),
		Load: func(context.Context, *livewire.NoParameters) ([]item, error) { return []item{{ID: "one"}}, nil },
	})))
	users, err := repository.NewUserRepository(&repository.UserRepositoryOptions{ClientSet: fake.NewClientset(), Namespace: "cryo"})
	require.NoError(t, err)
	authenticator, err := authentication.New(&authentication.Options{
		PasswordEnabled: true,
		Users:           users,
		EncryptionKey:   []byte("0123456789abcdef0123456789abcdef"),
		InsecureCookie:  true,
	})
	require.NoError(t, err)
	engine, err := livewire.NewEngine(&livewire.EngineOptions{
		Registry: declarations, IdentitySource: authenticator, Transactor: livewireadapter.NewTransactor(), SameHostOnly: true,
	})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, engine.Close(context.Background())) })
	probes, err := health.New(nil)
	require.NoError(t, err)
	recorder := &eventRecorder{}
	registry := prometheus.NewRegistry()
	built, err := New(&Options{
		ServiceVersion:    "test",
		HealthEndpoint:    "/health",
		Emitter:           recorder,
		LogUIRequests:     logUIRequests,
		Health:            probes,
		MetricsRegisterer: registry,
		Engine:            engine,
		Authentication:    authenticator,
	})
	require.NoError(t, err)
	return &testServer{Server: built, events: recorder, registry: registry}
}

func (s *testServer) serve(target string) *httptest.ResponseRecorder {
	response := httptest.NewRecorder()
	s.Engine.ServeHTTP(response, httptest.NewRequestWithContext(context.Background(), http.MethodGet, target, nil))
	return response
}

func requestField(we *wideevent.Event, key string) any {
	request, _ := we.FieldsMap()["request"].(map[string]any)
	return request[key]
}

func TestGuardedAPIAnswers401AndProbesAnswerWithoutSession(t *testing.T) {
	t.Parallel()
	fixture := newTestServer(t, false)

	response := fixture.serve("/api/v1/items")
	require.Equal(t, http.StatusUnauthorized, response.Code)
	var body livewire.ErrorBody
	require.NoError(t, json.Unmarshal(response.Body.Bytes(), &body))
	require.Equal(t, livewire.CodeUnauthenticated, body.Code)

	for _, route := range []string{"/api/health", "/api/ready", "/api/v1/health"} {
		require.Equal(t, http.StatusOK, fixture.serve(route).Code, route)
	}
	require.Contains(t, fixture.serve("/api/v1/health").Body.String(), `"status":"ok"`)
	require.Len(t, fixture.events.recorded(), 1, "only the refused request is an event, the probes are none")
	require.Equal(t, 1, testutil.CollectAndCount(fixture.registry, "cryo_http_requests_total"), "the probes are not measured")

	require.Equal(t, http.StatusOK, fixture.serve("/auth/info").Code)
	version := fixture.serve("/api/v1/version")
	require.Equal(t, http.StatusOK, version.Code)
	require.JSONEq(t, `{"version":"test"}`, version.Body.String())
}

func TestEveryAnswerCarriesTheSecurityHeaders(t *testing.T) {
	t.Parallel()
	fixture := newTestServer(t, false)

	for _, route := range []string{"/", "/backupjobs", "/api/v1/items", "/auth/info", "/api/health", "/missing.js"} {
		header := fixture.serve(route).Header()
		require.Equal(t, contentSecurityPolicy, header.Get("Content-Security-Policy"), route)
		require.Equal(t, "DENY", header.Get("X-Frame-Options"), route)
		require.Equal(t, "nosniff", header.Get("X-Content-Type-Options"), route)
		require.Equal(t, "same-origin", header.Get("Referrer-Policy"), route)
	}
}

// A request a browser marks cross-site is refused before the authentication sees it; same-origin,
// same-site and non-browser requests reach it (401 here: the test server has no user).
func TestAPIRefusesCrossSiteRequests(t *testing.T) {
	t.Parallel()
	fixture := newTestServer(t, false)
	for site, want := range map[string]int{"cross-site": http.StatusForbidden, "same-origin": http.StatusUnauthorized, "same-site": http.StatusUnauthorized, "none": http.StatusUnauthorized} {
		require.Equal(t, want, fixture.serveWith("/api/v1/items", site).Code, site)
	}
	require.Equal(t, http.StatusUnauthorized, fixture.serve("/api/v1/items").Code, "a client that is no browser")
	require.Equal(t, http.StatusOK, fixture.serveWith("/api/health", "cross-site").Code, "the probes are no API request")
}

// serveWith serves a GET of target that a browser marked with Sec-Fetch-Site site.
func (s *testServer) serveWith(target, site string) *httptest.ResponseRecorder {
	request := httptest.NewRequestWithContext(context.Background(), http.MethodGet, target, nil)
	request.Header.Set("Sec-Fetch-Site", site)
	response := httptest.NewRecorder()
	s.Engine.ServeHTTP(response, request)
	return response
}

// The socket refuses a foreign Origin, so a cross-site page cannot open it either.
func TestSocketRefusesAForeignOrigin(t *testing.T) {
	t.Parallel()
	fixture := newTestServer(t, false)
	httpServer := httptest.NewServer(fixture.Engine)
	t.Cleanup(httpServer.Close)

	url := "ws" + strings.TrimPrefix(httpServer.URL, "http") + "/api/v1/socket"
	connection, response, err := websocket.DefaultDialer.DialContext(t.Context(), url, http.Header{"Origin": {"https://attacker.example"}})
	if connection != nil {
		_ = connection.Close() // the dial must fail; close what a wrong answer opened
	}
	require.Error(t, err)
	require.NotNil(t, response)
	defer response.Body.Close()
	require.Equal(t, http.StatusForbidden, response.StatusCode)
}

func TestSocketWithoutSessionCloses4401(t *testing.T) {
	t.Parallel()
	fixture := newTestServer(t, false)
	httpServer := httptest.NewServer(fixture.Engine)
	t.Cleanup(httpServer.Close)

	url := "ws" + strings.TrimPrefix(httpServer.URL, "http") + "/api/v1/socket"
	connection, response, err := websocket.DefaultDialer.DialContext(t.Context(), url, http.Header{"Origin": {httpServer.URL}})
	require.NoError(t, err, "the upgrade is outside the guard")
	defer response.Body.Close()
	defer connection.Close()
	require.NoError(t, connection.SetReadDeadline(time.Now().Add(5*time.Second)))
	_, _, err = connection.ReadMessage()
	var closed *websocket.CloseError
	require.True(t, errors.As(err, &closed), "%v", err)
	require.Equal(t, 4401, closed.Code)
}

func TestRequestEventRedactsQueryValuesButPath(t *testing.T) {
	t.Parallel()
	fixture := newTestServer(t, false)

	fixture.serve("/api/v1/items?path=/data&code=oauth-code")

	events := fixture.events.recorded()
	require.Len(t, events, 1)
	require.Equal(t, "code=redacted&path=%2Fdata", requestField(events[0], "query"))
}

func TestUIRequestEventsNeedLogUIRequests(t *testing.T) {
	t.Parallel()
	for _, logUIRequests := range []bool{false, true} {
		fixture := newTestServer(t, logUIRequests)

		fixture.serve("/assets/app.js")
		fixture.serve("/api/v1/items")

		want := 1
		if logUIRequests {
			want = 2
		}
		require.Len(t, fixture.events.recorded(), want, "LogUIRequests=%v", logUIRequests)
	}
}

func TestPanicAnswers500WithTheErrorBodyAndIsRecorded(t *testing.T) {
	t.Parallel()
	fixture := newTestServer(t, false)
	fixture.Engine.GET("/api/v1/panic", func(*gin.Context) { panic("boom") })

	response := fixture.serve("/api/v1/panic")
	require.Equal(t, http.StatusInternalServerError, response.Code)
	require.NotContains(t, response.Body.String(), "boom")
	require.Contains(t, response.Body.String(), `"code":"internal"`)
	events := fixture.events.recorded()
	require.Len(t, events, 1)
	require.True(t, events[0].HasError())
}

func TestRunFailsReadinessWhileDraining(t *testing.T) {
	t.Parallel()
	fixture := newTestServer(t, false)
	fixture.httpServer.Addr = "127.0.0.1:0"
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	require.NoError(t, fixture.Run(ctx))
	require.Equal(t, http.StatusServiceUnavailable, fixture.serve("/api/ready").Code)
}

func TestLongReadsOutliveTheWriteTimeout(t *testing.T) {
	t.Parallel()
	slow := func(ginContext *gin.Context) {
		time.Sleep(200 * time.Millisecond)
		ginContext.String(http.StatusOK, "done")
	}
	engine := gin.New()
	engine.Use(liftWriteDeadline("/api/v1"))
	engine.GET("/api/v1"+longReads[0], slow)
	engine.GET("/api/v1/repositories/:namespace/:name", slow)
	fixture := httptest.NewUnstartedServer(engine)
	fixture.Config.WriteTimeout = 50 * time.Millisecond
	fixture.Start()
	defer fixture.Close()

	get := func(path string) (string, error) {
		request, err := http.NewRequestWithContext(t.Context(), http.MethodGet, fixture.URL+path, nil)
		require.NoError(t, err)
		response, err := fixture.Client().Do(request)
		if err != nil {
			return "", err
		}
		defer response.Body.Close()
		body, err := io.ReadAll(response.Body)
		return string(body), err
	}
	body, err := get("/api/v1/repositories/cryo/backups/check")
	require.NoError(t, err)
	require.Equal(t, "done", body)
	_, err = get("/api/v1/repositories/cryo/backups")
	require.Error(t, err, "every other route keeps the write timeout")
}
