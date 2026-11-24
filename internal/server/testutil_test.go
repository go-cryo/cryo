package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/go-cryo/cryo/internal/model"
	"github.com/govengers/telemetry/health"
	wideevent "github.com/govengers/wide-event-logger"
	"github.com/prometheus/client_golang/prometheus"
)

func init() {
	gin.SetMode(gin.TestMode)
}

// --- Mock Host Provider ---

// mockHostProvider refuses to delete a host a repository of repos references, as the host service does.
type mockHostProvider struct {
	hosts map[string]*model.Host
	repos *mockRepoProvider
}

func newMockHostProvider(repos *mockRepoProvider) *mockHostProvider {
	return &mockHostProvider{hosts: make(map[string]*model.Host), repos: repos}
}

func (m *mockHostProvider) List(_ context.Context) ([]*model.Host, error) {
	result := make([]*model.Host, 0, len(m.hosts))
	for _, h := range m.hosts {
		result = append(result, h)
	}
	return result, nil
}

func (m *mockHostProvider) Get(_ context.Context, namespace, name string) (*model.Host, error) {
	key := namespace + "/" + name
	h, ok := m.hosts[key]
	if !ok {
		return nil, fmt.Errorf("not found: %s", key)
	}
	return h, nil
}

func (m *mockHostProvider) Create(_ context.Context, req *model.CreateHostInput) (*model.Host, error) {
	ns := req.Namespace
	if ns == "" {
		ns = "default"
	}
	host := &model.Host{
		Name:      req.Name,
		Namespace: ns,
		BaseURL:   req.BaseURL,
		Type:      model.InferBackendType(req.BaseURL),
	}
	m.hosts[ns+"/"+req.Name] = host
	return host, nil
}

func (m *mockHostProvider) Update(_ context.Context, namespace, name string, req *model.UpdateHostInput) (*model.Host, error) {
	key := namespace + "/" + name
	h, ok := m.hosts[key]
	if !ok {
		return nil, fmt.Errorf("not found: %s", key)
	}
	if req.BaseURL != "" {
		h.BaseURL = req.BaseURL
		h.Type = model.InferBackendType(req.BaseURL)
	}
	return h, nil
}

func (m *mockHostProvider) Delete(_ context.Context, namespace, name string) error {
	key := namespace + "/" + name
	if _, ok := m.hosts[key]; !ok {
		return fmt.Errorf("not found: %s", key)
	}
	var references []string
	for _, resticRepository := range m.repos.repos {
		if resticRepository.HostRef == key {
			references = append(references, resticRepository.Namespace+"/"+resticRepository.Name)
		}
	}
	if len(references) > 0 {
		return &model.ReferencedError{References: references}
	}
	delete(m.hosts, key)
	return nil
}

// --- Mock Repository Provider ---

type mockRepoProvider struct {
	repos map[string]*model.ResticRepository
}

func newMockRepoProvider() *mockRepoProvider {
	return &mockRepoProvider{repos: make(map[string]*model.ResticRepository)}
}

func (m *mockRepoProvider) List(_ context.Context) ([]*model.ResticRepository, error) {
	result := make([]*model.ResticRepository, 0, len(m.repos))
	for _, r := range m.repos {
		result = append(result, r)
	}
	return result, nil
}

func (m *mockRepoProvider) Get(_ context.Context, namespace, name string) (*model.ResticRepository, error) {
	key := namespace + "/" + name
	r, ok := m.repos[key]
	if !ok {
		return nil, fmt.Errorf("not found: %s", key)
	}
	return r, nil
}

func (m *mockRepoProvider) Create(_ context.Context, req *model.CreateResticRepositoryInput) (*model.ResticRepository, error) {
	ns := req.Namespace
	if ns == "" {
		ns = "default"
	}
	resticRepository := &model.ResticRepository{
		Name:      req.Name,
		Namespace: ns,
		HostRef:   req.HostRef,
		Path:      req.Path,
	}
	m.repos[ns+"/"+req.Name] = resticRepository
	return resticRepository, nil
}

func (m *mockRepoProvider) Update(_ context.Context, namespace, name string, req *model.UpdateResticRepositoryInput) (*model.ResticRepository, error) {
	key := namespace + "/" + name
	r, ok := m.repos[key]
	if !ok {
		return nil, fmt.Errorf("not found: %s", key)
	}
	if req.HostRef != "" {
		r.HostRef = req.HostRef
	}
	if req.Path != "" {
		r.Path = req.Path
	}
	return r, nil
}

func (m *mockRepoProvider) Delete(_ context.Context, namespace, name string) error {
	key := namespace + "/" + name
	if _, ok := m.repos[key]; !ok {
		return fmt.Errorf("not found: %s", key)
	}
	delete(m.repos, key)
	return nil
}

func (m *mockRepoProvider) Check(_ context.Context, namespace, name string) (*model.RepositoryStatus, error) {
	if _, ok := m.repos[namespace+"/"+name]; !ok {
		return nil, model.ErrNotFound
	}
	return &model.RepositoryStatus{OK: true}, nil
}

func (m *mockRepoProvider) Snapshots(_ context.Context, namespace, name string) ([]*model.Snapshot, error) {
	if _, ok := m.repos[namespace+"/"+name]; !ok {
		return nil, model.ErrNotFound
	}
	return []*model.Snapshot{}, nil
}

func (m *mockRepoProvider) Browse(_ context.Context, namespace, name, snapshotID, directory string) (*model.SnapshotDirectory, error) {
	if _, ok := m.repos[namespace+"/"+name]; !ok {
		return nil, model.ErrNotFound
	}
	return &model.SnapshotDirectory{SnapshotID: snapshotID, Path: directory}, nil
}

// --- Mock BackupJob Provider ---

type mockBackupJobProvider struct {
	jobs map[string]*model.BackupJob
}

func newMockBackupJobProvider() *mockBackupJobProvider {
	return &mockBackupJobProvider{jobs: make(map[string]*model.BackupJob)}
}

func (m *mockBackupJobProvider) List(_ context.Context) ([]*model.BackupJob, error) {
	result := make([]*model.BackupJob, 0, len(m.jobs))
	for _, j := range m.jobs {
		result = append(result, j)
	}
	return result, nil
}

func (m *mockBackupJobProvider) Get(_ context.Context, namespace, name string) (*model.BackupJob, error) {
	key := namespace + "/" + name
	j, ok := m.jobs[key]
	if !ok {
		return nil, fmt.Errorf("not found: %s", key)
	}
	return j, nil
}

func (m *mockBackupJobProvider) Create(_ context.Context, req *model.CreateBackupJobInput) (*model.BackupJob, error) {
	ns := req.Namespace
	if ns == "" {
		ns = "default"
	}
	job := &model.BackupJob{
		Name:          req.Name,
		Namespace:     ns,
		Type:          req.Type,
		Schedule:      req.Schedule,
		Suspend:       req.Suspend,
		RepositoryRef: req.RepositoryRef,
		Image:         req.Image,
		Retention:     req.Retention,
		Postgres:      req.Postgres,
		S3:            req.S3,
		PVC:           req.PVC,
	}
	m.jobs[ns+"/"+req.Name] = job
	return job, nil
}

func (m *mockBackupJobProvider) Update(_ context.Context, namespace, name string, req *model.UpdateBackupJobInput) (*model.BackupJob, error) {
	key := namespace + "/" + name
	j, ok := m.jobs[key]
	if !ok {
		return nil, fmt.Errorf("not found: %s", key)
	}
	if req.Schedule != "" {
		j.Schedule = req.Schedule
	}
	if req.Suspend != nil {
		j.Suspend = *req.Suspend
	}
	if req.RepositoryRef != "" {
		j.RepositoryRef = req.RepositoryRef
	}
	return j, nil
}

func (m *mockBackupJobProvider) Delete(_ context.Context, namespace, name string) error {
	key := namespace + "/" + name
	if _, ok := m.jobs[key]; !ok {
		return fmt.Errorf("not found: %s", key)
	}
	delete(m.jobs, key)
	return nil
}

// --- Mock Settings Provider ---

type mockSettingsProvider struct {
	settings *model.Settings
}

func newMockSettingsProvider() *mockSettingsProvider {
	return &mockSettingsProvider{settings: model.DefaultSettings()}
}

func (m *mockSettingsProvider) Get(_ context.Context) (*model.Settings, error) {
	return m.settings, nil
}

func (m *mockSettingsProvider) Update(_ context.Context, req *model.UpdateSettingsInput) (*model.Settings, error) {
	if req.DefaultStorageClassName != nil {
		m.settings.DefaultStorageClassName = *req.DefaultStorageClassName
	}
	if req.DefaultRetention != nil {
		m.settings.DefaultRetention = req.DefaultRetention
	}
	if req.JobTTLSeconds != nil {
		m.settings.JobTTLSeconds = *req.JobTTLSeconds
	}
	return m.settings, nil
}

// --- Test Server Helper ---

var discardEvents = wideevent.EmitterFunc(func(*wideevent.Event) {})

func newTestProbes(t *testing.T) *health.Health {
	t.Helper()
	probes, err := health.New(nil)
	if err != nil {
		t.Fatalf("health.New: %v", err)
	}
	return probes
}

type testServer struct {
	router           *gin.Engine
	hostProvider     *mockHostProvider
	repoProvider     *mockRepoProvider
	backupProvider   *mockBackupJobProvider
	settingsProvider *mockSettingsProvider
}

func setupTestServer(t *testing.T) *testServer {
	t.Helper()

	rp := newMockRepoProvider()
	hp := newMockHostProvider(rp)
	bp := newMockBackupJobProvider()
	sp := newMockSettingsProvider()

	srv, err := NewServer(&ServerOptions{
		ServiceVersion:     "test",
		DevMode:            false,
		Port:               0,
		ApiBaseUrl:         "/api/v1",
		Emitter:            discardEvents,
		Health:             newTestProbes(t),
		MetricsRegisterer:  prometheus.NewRegistry(),
		HealthEndpoint:     "/health",
		HostProvider:       hp,
		RepositoryProvider: rp,
		BackupJobProvider:  bp,
		SettingsProvider:   sp,
	})
	if err != nil {
		t.Fatalf("failed to create server: %v", err)
	}

	// Register only the API routes we need for testing, avoiding
	// event.RegisterWebsocketManager and web.RegisterUI which have
	// side effects (goroutines, embedded FS) unsuitable for unit tests.
	srv.registerHealthRoutes()
	srv.registerVersionRoute()
	apiGroup := srv.Engine.Group("/api/v1")
	srv.registerHostRoutes(apiGroup)
	srv.registerRepositoryRoutes(apiGroup)
	srv.registerBackupJobRoutes(apiGroup)
	srv.registerSettingsRoutes(apiGroup)

	return &testServer{
		router:           srv.Engine,
		hostProvider:     hp,
		repoProvider:     rp,
		backupProvider:   bp,
		settingsProvider: sp,
	}
}

func (ts *testServer) request(method, path string, body interface{}) *httptest.ResponseRecorder {
	var reqBody *bytes.Buffer
	if body != nil {
		b, _ := json.Marshal(body)
		reqBody = bytes.NewBuffer(b)
	} else {
		reqBody = &bytes.Buffer{}
	}
	req := httptest.NewRequest(method, path, reqBody)
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	ts.router.ServeHTTP(w, req)
	return w
}

func decodeJSON(t *testing.T, w *httptest.ResponseRecorder, v interface{}) {
	t.Helper()
	if err := json.NewDecoder(w.Body).Decode(v); err != nil {
		t.Fatalf("failed to decode response body: %v", err)
	}
}

func assertStatus(t *testing.T, w *httptest.ResponseRecorder, expected int) {
	t.Helper()
	if w.Code != expected {
		t.Fatalf("expected status %d, got %d; body: %s", expected, w.Code, w.Body.String())
	}
}

func seedHost(ts *testServer, namespace, name, baseURL string) {
	ts.hostProvider.hosts[namespace+"/"+name] = &model.Host{
		Name:      name,
		Namespace: namespace,
		BaseURL:   baseURL,
		Type:      model.InferBackendType(baseURL),
	}
}

func seedRepo(ts *testServer, namespace, name, hostRef, path string) {
	ts.repoProvider.repos[namespace+"/"+name] = &model.ResticRepository{
		Name:      name,
		Namespace: namespace,
		HostRef:   hostRef,
		Path:      path,
	}
}

func seedBackupJob(ts *testServer, job *model.BackupJob) {
	ts.backupProvider.jobs[job.Namespace+"/"+job.Name] = job
}

// setupTestServerNoScheduler creates a server with Scheduler and RunStore set to nil.
func setupTestServerNoScheduler(t *testing.T) *testServer {
	t.Helper()

	rp := newMockRepoProvider()
	hp := newMockHostProvider(rp)
	bp := newMockBackupJobProvider()
	sp := newMockSettingsProvider()

	srv, err := NewServer(&ServerOptions{
		ServiceVersion:     "test",
		DevMode:            false,
		Port:               0,
		ApiBaseUrl:         "/api/v1",
		Emitter:            discardEvents,
		Health:             newTestProbes(t),
		MetricsRegisterer:  prometheus.NewRegistry(),
		HealthEndpoint:     "/health",
		HostProvider:       hp,
		RepositoryProvider: rp,
		BackupJobProvider:  bp,
		SettingsProvider:   sp,
	})
	if err != nil {
		t.Fatalf("failed to create server: %v", err)
	}

	apiGroup2 := srv.Engine.Group("/api/v1")
	srv.registerBackupJobRoutes(apiGroup2)

	return &testServer{
		router:           srv.Engine,
		hostProvider:     hp,
		repoProvider:     rp,
		backupProvider:   bp,
		settingsProvider: sp,
	}
}

func (ts *testServer) do(method, path string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, nil)
	w := httptest.NewRecorder()
	ts.router.ServeHTTP(w, req)
	return w
}

func (ts *testServer) doJSON(method, path string, body interface{}) *httptest.ResponseRecorder {
	return ts.request(method, path, body)
}
