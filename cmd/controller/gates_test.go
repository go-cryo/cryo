package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
	"github.com/govengers/livewire"
	"github.com/govengers/livewire/livewiretest"
	wideevent "github.com/govengers/wide-event-logger"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/require"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	"k8s.io/client-go/kubernetes/fake"
	clienttesting "k8s.io/client-go/testing"

	"github.com/go-cryo/cryo/internal/client/restic"
	"github.com/go-cryo/cryo/internal/controller"
	cryokubernetes "github.com/go-cryo/cryo/internal/kubernetes"
	"github.com/go-cryo/cryo/internal/model"
)

// The contract gates and the authentication of the API on the application as main wires it, on a fake
// Kubernetes API and a fake restic.

const (
	testNamespace  = "cryo"
	socketPath     = controller.BasePath + "/socket"
	seededJobName  = "nightly"
	seededHostName = "backups"
)

// fixedNow is the gate application's clock: nextRun depends on it.
var fixedNow = time.Date(2026, 11, 25, 0, 30, 0, 0, time.Local)

func TestMain(m *testing.M) {
	gin.SetMode(gin.TestMode)
	os.Exit(m.Run())
}

// fakeRestic answers every restic command at once: an existing repository with one snapshot.
type fakeRestic struct{}

func (fakeRestic) Probe(context.Context, *model.ResticRepository) (restic.ProbeResult, error) {
	return restic.ProbeReady, nil
}

func (fakeRestic) Init(context.Context, *model.ResticRepository) error { return nil }

func (fakeRestic) Check(context.Context, *model.ResticRepository) (*model.RepositoryStatus, error) {
	return &model.RepositoryStatus{OK: true}, nil
}

func (fakeRestic) Snapshots(context.Context, *model.ResticRepository) ([]*model.Snapshot, error) {
	return []*model.Snapshot{{ID: "abc", Time: time.Date(2026, 11, 24, 1, 0, 0, 0, time.UTC), Hostname: "cryo", Tags: []string{}, Paths: []string{"/data"}}}, nil
}

func (fakeRestic) Browse(_ context.Context, _ *model.ResticRepository, snapshotID, directory string) (*model.SnapshotDirectory, error) {
	return &model.SnapshotDirectory{SnapshotID: snapshotID, Path: directory, Entries: []*model.SnapshotEntry{{Name: "data", Type: "dir", Path: "/data"}}}, nil
}

// fakeAPIServer is the fake clientset with one apiserver behaviour more: every write gets a new
// resourceVersion, without which the informers take every update for a re-list and drop it.
func fakeAPIServer() *fake.Clientset {
	clientSet := fake.NewClientset()
	var resourceVersion atomic.Int64
	bump := func(action clienttesting.Action) (bool, runtime.Object, error) {
		if object, ok := action.(interface{ GetObject() runtime.Object }); ok {
			if accessor, err := meta.Accessor(object.GetObject()); err == nil {
				accessor.SetResourceVersion(strconv.FormatInt(resourceVersion.Add(1), 10))
			}
		}
		return false, nil, nil // the tracker stores the object as usual
	}
	clientSet.PrependReactor("create", "*", bump)
	clientSet.PrependReactor("update", "*", bump)
	return clientSet
}

// testApplication is the application served on a local test server.
type testApplication struct {
	*application
	clientSet *fake.Clientset
	http      *httptest.Server
	session   *http.Cookie // the admin's after login; nil before and with authentication off
}

func newTestApplication(t *testing.T, passwordLogin bool) *testApplication {
	t.Helper()
	return newTestApplicationWith(t, passwordLogin, &testSetup{})
}

// testSetup changes what a test application starts with.
type testSetup struct {
	apiServer func(clientSet *fake.Clientset) // optional: objects and reactors before the start
	emitter   wideevent.Emitter               // optional: receives the wide events; default discards them
}

func newTestApplicationWith(t *testing.T, passwordLogin bool, setup *testSetup) *testApplication {
	t.Helper()
	configuration := &Configuration{
		HealthEndpoint:      "/health",
		DevMode:             true, // the session cookie without Secure: the test server is plain http
		TargetNamespace:     testNamespace,
		PostgresBackupImage: "cryo-psql:test",
		S3BackupImage:       "cryo-s3:test",
		PVCBackupImage:      "cryo-pvc:test",
		BasicAuthEnabled:    passwordLogin,
		AdminUsername:       "admin",
		AdminSecretName:     "cryo-admin-credentials",
		SessionSecretName:   "cryo-session-keys",
	}
	clientSet := fakeAPIServer()
	if setup.apiServer != nil {
		setup.apiServer(clientSet)
	}
	emitter := setup.emitter
	if emitter == nil {
		emitter = wideevent.EmitterFunc(func(*wideevent.Event) {})
	}
	app, err := newApplication(t.Context(), &applicationOptions{
		configuration: configuration,
		emitter:       emitter,
		registry:      prometheus.NewRegistry(),
		clientSet:     clientSet,
		dynamicClient: dynamicfake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(), map[schema.GroupVersionResource]string{
			{Group: "snapshot.storage.k8s.io", Version: "v1", Resource: "volumesnapshots"}: "VolumeSnapshotList",
		}),
		restic: fakeRestic{},
		ping:   func(context.Context) error { return nil },
		now:    func() time.Time { return fixedNow }, // REST and the pushes compute nextRun at one instant
	})
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(context.Background())
	group, _ := app.start(ctx)
	t.Cleanup(func() {
		closing, stop := context.WithTimeout(context.Background(), 5*time.Second)
		defer stop()
		require.NoError(t, app.engine.Close(closing))
		app.scheduler.Stop()
		cancel()
		require.NoError(t, group.Wait())
	})
	require.Eventually(t, app.watches.Synced, 5*time.Second, 10*time.Millisecond)
	httpServer := httptest.NewServer(app.server.Engine)
	t.Cleanup(httpServer.Close)
	return &testApplication{application: app, clientSet: clientSet, http: httpServer}
}

// login signs the admin in with the password the controller wrote into its Secret, keeps the session
// cookie for api and answers it.
func (a *testApplication) login(t *testing.T) *http.Cookie {
	t.Helper()
	secret, err := a.clientSet.CoreV1().Secrets(testNamespace).Get(t.Context(), "cryo-admin-credentials", metav1.GetOptions{})
	require.NoError(t, err)
	body, err := json.Marshal(map[string]string{"identifier": "admin", "password": string(secret.Data["PASSWORD"])})
	require.NoError(t, err)
	response := a.request(t, http.MethodPost, "/auth/password/login", body, nil)
	require.Equal(t, http.StatusOK, response.status, response.body)
	for _, cookie := range response.cookies {
		if strings.HasSuffix(cookie.Name, "cryo_session") {
			a.session = cookie
			return cookie
		}
	}
	t.Fatalf("the login set no session cookie: %v", response.cookies)
	return nil
}

type answer struct {
	status  int
	body    string
	cookies []*http.Cookie
}

// request sends one request, with the session cookie when it is given.
func (a *testApplication) request(t *testing.T, method, path string, body []byte, session *http.Cookie) answer {
	t.Helper()
	request, err := http.NewRequestWithContext(t.Context(), method, a.http.URL+path, bytes.NewReader(body))
	require.NoError(t, err)
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	if session != nil {
		request.AddCookie(session)
	}
	response, err := a.http.Client().Do(request)
	require.NoError(t, err)
	defer response.Body.Close()
	read, err := io.ReadAll(response.Body)
	require.NoError(t, err)
	return answer{status: response.StatusCode, body: string(read), cookies: response.Cookies()}
}

// api sends a request below the API's base path, with the session when there is one, and requires the
// status.
func (a *testApplication) api(ctx context.Context, method, path, body string, status int) error {
	request, err := http.NewRequestWithContext(ctx, method, a.http.URL+controller.BasePath+path, strings.NewReader(body))
	if err != nil {
		return err
	}
	request.Header.Set("Content-Type", "application/json")
	if a.session != nil {
		request.AddCookie(a.session)
	}
	response, err := a.http.Client().Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	read, err := io.ReadAll(response.Body)
	if err != nil {
		return err
	}
	if response.StatusCode != status {
		return errors.New(method + " " + path + ": " + response.Status + " " + string(read))
	}
	return nil
}

// seed creates a host, a repository on it and a backup job into it through the API, so every read has
// something to answer.
func (a *testApplication) seed(t *testing.T) {
	t.Helper()
	ctx := t.Context()
	require.NoError(t, a.api(ctx, http.MethodPost, "/hosts", `{"name":"`+seededHostName+`","baseUrl":"s3:http://storage:9000/backups"}`, http.StatusCreated))
	require.NoError(t, a.api(ctx, http.MethodPost, "/repositories", `{"name":"pvc","hostRef":"cryo/`+seededHostName+`","path":"/pvc","resticPassword":"secret"}`, http.StatusCreated))
	require.NoError(t, a.api(ctx, http.MethodPost, "/backupjobs", `{"name":"`+seededJobName+`","type":"pvc","schedule":"0 1 * * *","repositoryRef":"cryo/pvc","pvc":{"claimName":"data"}}`, http.StatusCreated))
}

// reads are the parameters of the reads that need some, for the seeded objects.
func reads() []livewiretest.Read {
	host := map[string]string{"namespace": testNamespace, "name": seededHostName}
	repository := map[string]string{"namespace": testNamespace, "name": "pvc"}
	job := map[string]string{"namespace": testNamespace, "name": seededJobName}
	return []livewiretest.Read{
		{Target: "host", Parameters: host},
		{Target: "repository", Parameters: repository},
		{Target: "repositoryCheck", Parameters: repository},
		{Target: "snapshots", Parameters: repository},
		{Target: "snapshotEntries", Parameters: map[string]string{"namespace": testNamespace, "name": "pvc", "snapshotId": "abc"}},
		{Target: "backupJob", Parameters: job},
		{Target: "backupRuns", Parameters: job},
	}
}

func (a *testApplication) gateApplication() livewiretest.Application {
	return livewiretest.Application{Engine: a.engine, Handler: a.server.Engine, SocketPath: socketPath}
}

func withSession(session *http.Cookie) func(*http.Request) {
	return func(request *http.Request) { request.AddCookie(session) }
}

func TestRESTAndSocketAnswerTheSameBytes(t *testing.T) {
	t.Parallel()
	app := newTestApplication(t, true)
	session := app.login(t)
	app.seed(t)
	livewiretest.Parity(t, &livewiretest.ParityOptions{
		Application:  app.gateApplication(),
		Authenticate: withSession(session),
		Reads:        reads(),
	})
}

func TestEveryWriteReachesTheSubscriptionsOfItsTables(t *testing.T) {
	t.Parallel()
	app := newTestApplication(t, true)
	session := app.login(t)
	app.seed(t)
	live := []livewiretest.Read{}
	for _, read := range reads() {
		if read.Target != "repositoryCheck" && read.Target != "snapshots" && read.Target != "snapshotEntries" {
			live = append(live, read)
		}
	}
	livewiretest.Stale(t, &livewiretest.StaleOptions{
		Application:  app.gateApplication(),
		Authenticate: withSession(session),
		Reads:        live,
		Writes: []livewiretest.Write{
			{Table: "hosts", Commit: func(ctx context.Context) error {
				return app.api(ctx, http.MethodPut, "/hosts/cryo/"+seededHostName, `{"baseUrl":"s3:http://storage:9000/moved"}`, http.StatusOK)
			}},
			{Table: "repositories", Commit: func(ctx context.Context) error {
				return app.api(ctx, http.MethodPut, "/repositories/cryo/pvc", `{"path":"/moved"}`, http.StatusOK)
			}},
			{Table: "backupjobs", Commit: func(ctx context.Context) error {
				return app.api(ctx, http.MethodPut, "/backupjobs/cryo/"+seededJobName, `{"schedule":"0 2 * * *"}`, http.StatusOK)
			}},
			{Table: "backupruns", Commit: func(ctx context.Context) error {
				// a worker Job as the backup run service starts it, written past the API like any other writer
				_, err := app.clientSet.BatchV1().Jobs(testNamespace).Create(ctx, &batchv1.Job{ObjectMeta: metav1.ObjectMeta{
					Name: "cryo-pvc-nightly-20261124-010000", Namespace: testNamespace,
					Labels: map[string]string{cryokubernetes.LabelBackupJob: seededJobName, cryokubernetes.LabelBackupJobNamespace: testNamespace},
				}}, metav1.CreateOptions{})
				return err
			}},
			{Table: "settings", Commit: func(ctx context.Context) error {
				return app.api(ctx, http.MethodPut, "/settings", `{"jobTTLSeconds":3600}`, http.StatusOK)
			}},
		},
	})
}

func TestAuthenticationGuardsTheAPI(t *testing.T) {
	t.Parallel()
	app := newTestApplication(t, true)

	refused := app.request(t, http.MethodGet, controller.BasePath+"/hosts", nil, nil)
	require.Equal(t, http.StatusUnauthorized, refused.status)
	require.Contains(t, refused.body, `"code":"unauthenticated"`)
	for _, path := range []string{"/api/health", "/api/ready", "/auth/info", controller.BasePath + "/version"} {
		require.Equal(t, http.StatusOK, app.request(t, http.MethodGet, path, nil, nil).status, path)
	}
	require.JSONEq(t, `{"passwordEnabled":true,"oidcEnabled":false,"oidcAvailable":false}`, app.request(t, http.MethodGet, "/auth/info", nil, nil).body)

	session := app.login(t)
	require.Equal(t, http.StatusOK, app.request(t, http.MethodGet, controller.BasePath+"/hosts", nil, session).status)
	identity := app.request(t, http.MethodGet, "/auth/me", nil, session)
	require.Equal(t, http.StatusOK, identity.status)
	require.Contains(t, identity.body, `"provider":"password"`)
}

func TestLogoutClosesTheSocket4401(t *testing.T) {
	t.Parallel()
	app := newTestApplication(t, true)
	session := app.login(t)

	url := "ws" + strings.TrimPrefix(app.http.URL, "http") + socketPath
	header := http.Header{"Origin": {app.http.URL}, "Cookie": {session.String()}}
	connection, response, err := websocket.DefaultDialer.DialContext(t.Context(), url, header)
	require.NoError(t, err)
	defer response.Body.Close()
	defer connection.Close()
	query := func(id string) error {
		if err := connection.WriteJSON(livewire.RequestFrame{ID: id, Operation: livewire.OperationQuery, Target: "hosts"}); err != nil {
			return err
		}
		require.NoError(t, connection.SetReadDeadline(time.Now().Add(5*time.Second)))
		var answered livewire.ResponseFrame
		return connection.ReadJSON(&answered)
	}
	require.NoError(t, query("1"), "the session's socket answers")

	require.Equal(t, http.StatusNoContent, app.request(t, http.MethodPost, "/auth/password/logout", nil, session).status)
	err = query("2")
	var closed *websocket.CloseError
	require.True(t, errors.As(err, &closed), "%v", err)
	require.Equal(t, 4401, closed.Code)
}

func TestAnonymousOperatorServesTheAPIWhenAuthenticationIsOff(t *testing.T) {
	t.Parallel()
	app := newTestApplication(t, false)
	app.seed(t)

	require.JSONEq(t, `{"passwordEnabled":false,"oidcEnabled":false,"oidcAvailable":false}`, app.request(t, http.MethodGet, "/auth/info", nil, nil).body)
	identity := app.request(t, http.MethodGet, "/auth/me", nil, nil)
	require.Equal(t, http.StatusOK, identity.status)
	require.Contains(t, identity.body, `"provider":"anonymous"`)
	livewiretest.Parity(t, &livewiretest.ParityOptions{
		Application:  app.gateApplication(),
		Authenticate: func(*http.Request) {},
		Reads:        reads(),
	})
	require.NoError(t, app.api(t.Context(), http.MethodPost, "/backupjobs/cryo/"+seededJobName+"/trigger", "", http.StatusAccepted))
}

func TestARefusedDeleteAnswersConflictAndAFieldErrorNamesTheField(t *testing.T) {
	t.Parallel()
	app := newTestApplication(t, false)
	app.seed(t)
	ctx := t.Context()

	require.NoError(t, app.api(ctx, http.MethodDelete, "/hosts/cryo/"+seededHostName, "", http.StatusConflict), "the repository still references the host")
	zeroDeadline := app.request(t, http.MethodPut, controller.BasePath+"/settings", []byte(`{"jobDeadlineSeconds":0}`), nil)
	require.Equal(t, http.StatusBadRequest, zeroDeadline.status)
	require.Contains(t, zeroDeadline.body, `"jobDeadlineSeconds"`)
	missing := app.request(t, http.MethodPost, controller.BasePath+"/hosts", []byte(`{"baseUrl":"/x"}`), nil)
	require.Equal(t, http.StatusBadRequest, missing.status)
	require.Contains(t, missing.body, `"fields":{"name":"is required"}`, "a readable message, not the bare rule")
	require.NoError(t, app.api(ctx, http.MethodPut, "/backupjobs/cryo/"+seededJobName, `{"image":"cryo-pvc:custom","deadlineSeconds":600}`, http.StatusOK))
	cleared := app.request(t, http.MethodPut, controller.BasePath+"/backupjobs/cryo/"+seededJobName, []byte(`{"clearImage":true,"clearDeadlineSeconds":true}`), nil)
	require.Equal(t, http.StatusOK, cleared.status, cleared.body)
	require.NotContains(t, cleared.body, `"image"`)
	require.NotContains(t, cleared.body, `"deadlineSeconds"`)
	both := app.request(t, http.MethodPut, controller.BasePath+"/backupjobs/cryo/"+seededJobName, []byte(`{"image":"x","clearImage":true}`), nil)
	require.Equal(t, http.StatusBadRequest, both.status)
	require.Contains(t, both.body, `"clearImage"`)
	badSchedule := app.request(t, http.MethodPut, controller.BasePath+"/backupjobs/cryo/"+seededJobName, []byte(`{"schedule":"every night"}`), nil)
	require.Equal(t, http.StatusBadRequest, badSchedule.status)
	require.Contains(t, badSchedule.body, `"schedule":"must be a valid cron expression`)
	unknown := app.request(t, http.MethodPost, controller.BasePath+"/hosts", []byte(`{"name":"x","baseUrl":"/x","basicAuth":true}`), nil)
	require.Equal(t, http.StatusBadRequest, unknown.status, "strict decoding refuses an unknown member")
}

// A run that ends changes no Kubernetes object any more (its Job completed before the run stopped being
// active), yet the open job list must show its final state: the end of the active run is a change of its
// own.
func TestTheEndOfARunReachesTheLiveJobListWithoutAnInformerEvent(t *testing.T) {
	t.Parallel()
	app := newTestApplication(t, false)
	app.seed(t)
	ctx := t.Context()
	runName := "cryo-pvc-nightly-20261125-003000"
	started := fixedNow
	app.runs.SetActive(&model.BackupRun{JobName: seededJobName, Namespace: testNamespace, Name: runName, Status: model.BackupRunStatusRunning, StartTime: &started})

	url := "ws" + strings.TrimPrefix(app.http.URL, "http") + socketPath
	connection, response, err := websocket.DefaultDialer.DialContext(ctx, url, http.Header{"Origin": {app.http.URL}})
	require.NoError(t, err)
	defer response.Body.Close()
	defer connection.Close()
	require.NoError(t, connection.WriteJSON(livewire.RequestFrame{ID: "1", Operation: livewire.OperationSubscribe, Target: "backupJobs"}))
	// waitFor reads frames until one carries text, failing after five seconds.
	waitFor := func(text string) {
		t.Helper()
		require.NoError(t, connection.SetReadDeadline(time.Now().Add(5*time.Second)))
		for {
			_, frame, err := connection.ReadMessage()
			require.NoError(t, err, "no frame with %s", text)
			if strings.Contains(string(frame), text) {
				return
			}
		}
	}
	waitFor(`"status":"Running"`)

	// the worker Job completes while the run is still active: its informer event re-runs a read that
	// still answers the active run
	_, err = app.clientSet.BatchV1().Jobs(testNamespace).Create(ctx, &batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: runName, Namespace: testNamespace, Labels: map[string]string{
			cryokubernetes.LabelBackupJob: seededJobName, cryokubernetes.LabelBackupJobNamespace: testNamespace,
		}},
		Status: batchv1.JobStatus{
			StartTime:  &metav1.Time{Time: started},
			Conditions: []batchv1.JobCondition{{Type: batchv1.JobComplete, Status: corev1.ConditionTrue, LastTransitionTime: metav1.Time{Time: started.Add(time.Minute)}}},
		},
	}, metav1.CreateOptions{})
	require.NoError(t, err)
	time.Sleep(300 * time.Millisecond) // the Job's event and its re-run are over

	app.runs.ClearActive(testNamespace, seededJobName, runName)
	waitFor(`"status":"Succeeded"`)
}

// eventLog keeps the fields of every emitted wide event.
type eventLog struct {
	mutex  sync.Mutex
	events []map[string]any
}

func (l *eventLog) Emit(we *wideevent.Event) {
	l.mutex.Lock()
	defer l.mutex.Unlock()
	l.events = append(l.events, we.FieldsMap())
}

// emitted reports whether an event's fields match.
func (l *eventLog) emitted(match func(fields map[string]any) bool) bool {
	l.mutex.Lock()
	defer l.mutex.Unlock()
	return slices.ContainsFunc(l.events, match)
}

// The periodic reconcile is wired: a job whose every read fails, so no informer event schedules it, is
// scheduled by the reconcile after the start.
func TestTheReconcileSchedulesAJobItsInformerEventMissed(t *testing.T) {
	t.Parallel()
	events := &eventLog{}
	newTestApplicationWith(t, false, &testSetup{emitter: events, apiServer: func(clientSet *fake.Clientset) {
		require.NoError(t, clientSet.Tracker().Add(&corev1.ConfigMap{
			ObjectMeta: metav1.ObjectMeta{Name: "missed", Namespace: testNamespace, Labels: map[string]string{"go-cryo.github.com/config": "true"}},
			Data:       map[string]string{"config": "type: pvc\nschedule: \"0 1 * * *\"\nrepositoryRef: cryo/pvc\npvc:\n  claimName: data\n"},
		}))
		clientSet.PrependReactor("get", "configmaps", func(action clienttesting.Action) (bool, runtime.Object, error) {
			if action.(clienttesting.GetAction).GetName() == "missed" {
				return true, nil, apierrors.NewServiceUnavailable("etcd leader changed")
			}
			return false, nil, nil
		})
	}})

	require.Eventually(t, func() bool {
		return events.emitted(func(fields map[string]any) bool {
			schedule, _ := fields["schedule"].(map[string]any)
			return schedule["scope"] == "all" && schedule["scheduled"] == 1
		})
	}, 5*time.Second, 10*time.Millisecond, "no reconcile scheduled the job")
}

// The host informer is wired: a repository applied before its host initializes once the host appears,
// long before its own retry (a minute).
func TestARepositoryInitializesWhenItsHostAppears(t *testing.T) {
	t.Parallel()
	events := &eventLog{}
	app := newTestApplicationWith(t, false, &testSetup{emitter: events})
	ctx := t.Context()
	_, err := app.clientSet.CoreV1().Secrets(testNamespace).Create(ctx, &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "early", Namespace: testNamespace, Labels: map[string]string{"go-cryo.github.com/repository": "true"}},
		Data:       map[string][]byte{"HOST_REF": []byte("cryo/late"), "PATH": []byte("/early"), "RESTIC_PASSWORD": []byte("secret")},
	}, metav1.CreateOptions{})
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		return events.emitted(func(fields map[string]any) bool {
			repository, _ := fields["repository"].(map[string]any)
			return repository["name"] == "early" && fields[wideevent.KeyOutcome] == wideevent.OutcomeFailure
		})
	}, 5*time.Second, 10*time.Millisecond, "the initialization without the host")

	_, err = app.clientSet.CoreV1().Secrets(testNamespace).Create(ctx, &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "late", Namespace: testNamespace, Labels: map[string]string{"go-cryo.github.com/repository-host": "true"}},
		Data:       map[string][]byte{"BASE_URL": []byte("s3:http://storage:9000/backups")},
	}, metav1.CreateOptions{})
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		response := app.request(t, http.MethodGet, controller.BasePath+"/repositories/cryo/early", nil, nil)
		return response.status == http.StatusOK && strings.Contains(response.body, `"state":"ready"`)
	}, 5*time.Second, 10*time.Millisecond, "the repository ready once its host exists")
}
