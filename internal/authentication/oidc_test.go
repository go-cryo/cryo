package authentication

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/govengers/auth"
	wideevent "github.com/govengers/wide-event-logger"
	"k8s.io/client-go/kubernetes/fake"
)

const (
	testClientID     = "cryo"
	testClientSecret = "client-secret"
	testSubject      = "operator-subject"
)

// fakeIssuer is a minimal OIDC identity provider after the pattern of govengers/auth's internal fake (which
// other modules cannot import): discovery, JWKS, an authorize endpoint that approves at once and a token
// endpoint that answers an RS256 ID token carrying realmRoles. It checks nothing the tests do not need.
type fakeIssuer struct {
	*httptest.Server
	key        *rsa.PrivateKey
	realmRoles []string
	status     atomic.Int64 // discovery answers this status instead of the document while not 0
	issuer     atomic.Value // the issuer the document names, when set: a mismatch
	mutex      sync.Mutex
	nonces     map[string]string // authorization code -> nonce
}

func startIssuer(t *testing.T, realmRoles ...string) *fakeIssuer {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("signing key: %v", err)
	}
	issuer := &fakeIssuer{key: key, realmRoles: realmRoles, nonces: map[string]string{}}
	serveMux := http.NewServeMux()
	serveMux.HandleFunc("GET /.well-known/openid-configuration", issuer.discovery)
	serveMux.HandleFunc("GET /jwks", issuer.jwks)
	serveMux.HandleFunc("GET /authorize", issuer.authorize)
	serveMux.HandleFunc("POST /token", issuer.token)
	issuer.Server = httptest.NewServer(serveMux)
	t.Cleanup(issuer.Close)
	return issuer
}

func (f *fakeIssuer) discovery(writer http.ResponseWriter, _ *http.Request) {
	if status := f.status.Load(); status != 0 {
		http.Error(writer, "no document", int(status))
		return
	}
	named, _ := f.issuer.Load().(string)
	if named == "" {
		named = f.URL
	}
	writeTestJSON(writer, map[string]any{
		"issuer":                                named,
		"authorization_endpoint":                f.URL + "/authorize",
		"token_endpoint":                        f.URL + "/token",
		"jwks_uri":                              f.URL + "/jwks",
		"response_types_supported":              []string{"code"},
		"subject_types_supported":               []string{"public"},
		"id_token_signing_alg_values_supported": []string{"RS256"},
		"token_endpoint_auth_methods_supported": []string{"client_secret_basic"},
	})
}

func (f *fakeIssuer) jwks(writer http.ResponseWriter, _ *http.Request) {
	writeTestJSON(writer, map[string]any{"keys": []map[string]string{{
		"kty": "RSA", "use": "sig", "alg": "RS256", "kid": "test",
		"n": base64.RawURLEncoding.EncodeToString(f.key.N.Bytes()),
		"e": base64.RawURLEncoding.EncodeToString(big.NewInt(int64(f.key.E)).Bytes()),
	}}})
}

func (f *fakeIssuer) authorize(writer http.ResponseWriter, request *http.Request) {
	query := request.URL.Query()
	code := rand.Text()
	f.mutex.Lock()
	f.nonces[code] = query.Get("nonce")
	f.mutex.Unlock()
	target, err := url.Parse(query.Get("redirect_uri"))
	if err != nil {
		http.Error(writer, "bad redirect_uri", http.StatusBadRequest)
		return
	}
	target.RawQuery = url.Values{"code": {code}, "state": {query.Get("state")}}.Encode()
	http.Redirect(writer, request, target.String(), http.StatusFound) //nolint:gosec // G710: a test issuer redirecting to the client it serves
}

func (f *fakeIssuer) token(writer http.ResponseWriter, request *http.Request) {
	if err := request.ParseForm(); err != nil {
		http.Error(writer, "bad form", http.StatusBadRequest)
		return
	}
	f.mutex.Lock()
	nonce, found := f.nonces[request.PostForm.Get("code")]
	delete(f.nonces, request.PostForm.Get("code"))
	f.mutex.Unlock()
	if !found {
		writer.WriteHeader(http.StatusBadRequest)
		writeTestJSON(writer, map[string]string{"error": "invalid_grant"})
		return
	}
	now := time.Now()
	identityToken, err := f.sign(map[string]any{
		"iss": f.URL, "sub": testSubject, "aud": testClientID, "iat": now.Unix(), "exp": now.Add(time.Minute).Unix(),
		"nonce": nonce, "preferred_username": "operator",
		"realm_access": map[string]any{"roles": f.realmRoles},
	})
	if err != nil {
		http.Error(writer, err.Error(), http.StatusInternalServerError)
		return
	}
	writeTestJSON(writer, map[string]any{"token_type": "Bearer", "expires_in": 60, "access_token": rand.Text(), "id_token": identityToken})
}

func (f *fakeIssuer) sign(claims map[string]any) (string, error) {
	header, err := json.Marshal(map[string]string{"alg": "RS256", "typ": "JWT", "kid": "test"})
	if err != nil {
		return "", err
	}
	payload, err := json.Marshal(claims)
	if err != nil {
		return "", err
	}
	signingInput := base64.RawURLEncoding.EncodeToString(header) + "." + base64.RawURLEncoding.EncodeToString(payload)
	digest := sha256.Sum256([]byte(signingInput))
	signature, err := rsa.SignPKCS1v15(rand.Reader, f.key, crypto.SHA256, digest[:])
	if err != nil {
		return "", err
	}
	return signingInput + "." + base64.RawURLEncoding.EncodeToString(signature), nil
}

func writeTestJSON(writer http.ResponseWriter, body any) {
	writer.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(writer).Encode(body) // a failed write fails the discovery the test asserts on
}

// recordedEvents collects the emitted wide events.
type recordedEvents struct {
	mutex  sync.Mutex
	events []map[string]any
}

func (r *recordedEvents) emitter() wideevent.Emitter {
	return wideevent.EmitterFunc(func(event *wideevent.Event) {
		r.mutex.Lock()
		defer r.mutex.Unlock()
		r.events = append(r.events, event.FieldsMap())
	})
}

// classifications are the oidc.classification fields of the oidc.discovery events, in order.
func (r *recordedEvents) classifications() []any {
	r.mutex.Lock()
	defer r.mutex.Unlock()
	var classifications []any
	for _, event := range r.events {
		if fields, ok := event["oidc"].(map[string]any); ok && event[wideevent.KeyName] == "oidc.discovery" {
			classifications = append(classifications, fields["classification"])
		}
	}
	return classifications
}

func (r *recordedEvents) outcomes(name string) []any {
	r.mutex.Lock()
	defer r.mutex.Unlock()
	var outcomes []any
	for _, event := range r.events {
		if event[wideevent.KeyName] == name {
			outcomes = append(outcomes, event[wideevent.KeyOutcome])
		}
	}
	return outcomes
}

// startOIDCServer serves an OIDC-only authentication against issuer, with discovery retried every
// millisecond; it does not run discovery yet.
func startOIDCServer(t *testing.T, issuer *fakeIssuer, role string, events *recordedEvents) (*testServer, *Service) {
	t.Helper()
	var authentication *Service
	server := startServer(t, func(baseURL string) *Service {
		var err error
		authentication, err = New(&Options{
			OIDC: &OIDCOptions{
				Issuer: issuer.URL, ClientID: testClientID, ClientSecret: testClientSecret,
				RedirectURI: baseURL + oidcCallbackPath, Role: role, RolePath: realmRolesPath,
			},
			EncryptionKey:  testEncryptionKey(),
			InsecureCookie: true,
			Emitter:        events.emitter(),
		})
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		authentication.oidc.retryDelay = time.Millisecond
		authentication.oidc.maximumRetryDelay = time.Millisecond
		return authentication
	})
	return server, authentication
}

// runDiscovery runs Run until the test ends and waits for the provider.
func runDiscovery(t *testing.T, authentication *Service) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = authentication.Run(ctx) // ends with ctx; the test asserts the discovery events Run emitted
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})
	waitFor(t, func() bool { return authentication.oidc.handlers.Load() != nil })
}

func waitFor(t *testing.T, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !condition() {
		if time.Now().After(deadline) {
			t.Fatal("condition not met within 10 s")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestOIDCLoginWithTheRequiredRole(t *testing.T) {
	events := &recordedEvents{}
	server, authentication := startOIDCServer(t, startIssuer(t, "cryo-admin"), "cryo-admin", events)
	runDiscovery(t, authentication)

	// The client follows the redirects: cryo login, the issuer's authorize, cryo's callback, the return path.
	if status, _ := server.do(t, http.MethodGet, oidcLoginPath, ""); status != http.StatusNotFound {
		t.Fatalf("login flow ended with %d, want 404 of the return path the test serves nothing at", status)
	}
	status, body := server.do(t, http.MethodGet, "/auth/me", "")
	var identity auth.IdentityResponse
	if err := json.Unmarshal([]byte(body), &identity); status != http.StatusOK || err != nil || identity.Provider != oidcName || identity.Subject != testSubject {
		t.Fatalf("/auth/me after the OIDC login = %d %s", status, body)
	}
	if status, _ := server.do(t, http.MethodGet, protectedPath, ""); status != http.StatusOK {
		t.Fatalf("protected route after the OIDC login: %d", status)
	}
	if outcomes := events.outcomes("oidc.discovery"); !slices.Equal(outcomes, []any{wideevent.OutcomeSuccess}) {
		t.Fatalf("oidc.discovery outcomes = %v", outcomes)
	}
	status, body = server.do(t, http.MethodGet, "/auth/info", "")
	if status != http.StatusOK || body != `{"passwordEnabled":false,"oidcEnabled":true,"oidcAvailable":true,"oidcLoginUrl":"/auth/oidc/login"}`+"\n" {
		t.Fatalf("/auth/info = %d %s", status, body)
	}
}

func TestOIDCLoginRefusesAUserWithoutTheRole(t *testing.T) {
	server, authentication := startOIDCServer(t, startIssuer(t, "offline_access"), "cryo-admin", &recordedEvents{})
	runDiscovery(t, authentication)

	if status, _ := server.do(t, http.MethodGet, oidcLoginPath, ""); status != http.StatusForbidden {
		t.Fatalf("callback without the role: %d, want 403", status)
	}
	if status, _ := server.do(t, http.MethodGet, "/auth/me", ""); status != http.StatusUnauthorized {
		t.Fatalf("/auth/me after a refused login: %d, want 401", status)
	}
}

func TestOIDCRoutesAnswer503UntilDiscoverySucceeds(t *testing.T) {
	issuer := startIssuer(t, "cryo-admin")
	issuer.status.Store(http.StatusServiceUnavailable)
	events := &recordedEvents{}
	server, authentication := startOIDCServer(t, issuer, "", events)
	server.client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

	if status, _ := server.do(t, http.MethodGet, oidcLoginPath, ""); status != http.StatusServiceUnavailable {
		t.Fatalf("login before discovery: %d, want 503", status)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = authentication.Run(ctx) // ends with ctx; the test asserts the discovery events Run emitted
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})
	waitFor(t, func() bool { return len(events.outcomes("oidc.discovery")) >= 2 })
	if status, _ := server.do(t, http.MethodGet, oidcLoginPath, ""); status != http.StatusServiceUnavailable {
		t.Fatalf("login while the issuer is down: %d, want 503", status)
	}
	if authentication.OIDCReady() {
		t.Fatal("OIDCReady while the issuer is down")
	}

	issuer.status.Store(0)
	waitFor(t, authentication.OIDCReady)
	if status, _ := server.do(t, http.MethodGet, oidcLoginPath, ""); status != http.StatusFound {
		t.Fatalf("login after the issuer recovered: %d, want 302 to the issuer", status)
	}
	if classification := events.classifications()[0]; classification != string(discoveryOutage) {
		t.Fatalf("classification of a 503 = %v, want outage", classification)
	}
	outcomes := events.outcomes("oidc.discovery")
	if outcomes[0] != wideevent.OutcomeFailure || outcomes[len(outcomes)-1] != wideevent.OutcomeSuccess {
		t.Fatalf("oidc.discovery outcomes = %v, want failures then one success", outcomes)
	}
}

func TestOIDCRouteSuffixesMatchTheProvider(t *testing.T) {
	_, authentication := startOIDCServer(t, startIssuer(t), "", &recordedEvents{})
	runDiscovery(t, authentication)

	handlers := *authentication.oidc.handlers.Load()
	for _, route := range authentication.oidc.routes() {
		if _, found := handlers[route.Path]; !found {
			t.Errorf("registered route %s is not one of the provider's", route.Path)
		}
	}
	if len(handlers) != len(oidcRouteSuffixes) {
		t.Errorf("the provider serves %d routes, cryo registers %d", len(handlers), len(oidcRouteSuffixes))
	}
}

func TestAnInvalidOIDCConfigurationTurnsOnlyTheOIDCLoginOff(t *testing.T) {
	valid := OIDCOptions{
		Issuer: "https://issuer.example.com", ClientID: "cryo", ClientSecret: "secret",
		RedirectURI: "https://cryo.example.com" + oidcCallbackPath,
	}
	testCases := []struct {
		name       string
		change     func(options *OIDCOptions)
		wantReason string // a part of the reason: the variable to fix
	}{
		{name: "redirect URI with another callback", change: func(options *OIDCOptions) { options.RedirectURI = "https://cryo.example.com/oidc/callback" }, wantReason: "OIDC_REDIRECT_URI"},
		{name: "relative redirect URI", change: func(options *OIDCOptions) { options.RedirectURI = oidcCallbackPath }, wantReason: "OIDC_REDIRECT_URI"},
		{name: "plain http issuer off loopback", change: func(options *OIDCOptions) { options.Issuer = "http://issuer.example.com" }, wantReason: "OIDC_ISSUER"},
		{name: "issuer is no URL", change: func(options *OIDCOptions) { options.Issuer = "issuer.example.com" }, wantReason: "OIDC_ISSUER"},
		{name: "missing client ID and secret", change: func(options *OIDCOptions) { options.ClientID, options.ClientSecret = "", "" }, wantReason: "OIDC_CLIENT_ID, OIDC_CLIENT_SECRET"},
		{name: "missing issuer", change: func(options *OIDCOptions) { options.Issuer = "" }, wantReason: "OIDC_ISSUER"},
		{name: "scope with a space", change: func(options *OIDCOptions) { options.Scopes = []string{"openid email"} }, wantReason: "OIDC_SCOPES"},
		{name: "Google without a role or domains", change: func(options *OIDCOptions) { options.Issuer = "https://accounts.google.com" }, wantReason: "set OIDC_ALLOWED_EMAIL_DOMAINS"},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			options := valid
			testCase.change(&options)
			events := &recordedEvents{}
			clientset := fake.NewClientset(adminSecret(legacyDefaultHash))
			var authentication *Service
			server := startServer(t, func(string) *Service {
				var err error
				authentication, err = New(&Options{
					PasswordEnabled: true,
					Users:           newTestUsers(t, clientset),
					OIDC:            &options,
					EncryptionKey:   testEncryptionKey(),
					InsecureCookie:  true,
					Emitter:         events.emitter(),
				})
				if err != nil {
					t.Fatalf("New: %v, want the OIDC login turned off instead", err)
				}
				return authentication
			})

			assertOIDCLoginOff(t, server, authentication, events, testCase.wantReason)
		})
	}
}

// assertOIDCLoginOff runs Run and checks that only the OIDC login is off: one disabled oidc.discovery
// event, /auth/info naming wantReason, the OIDC routes 503 oidc_disabled, the password login working.
func assertOIDCLoginOff(t *testing.T, server *testServer, authentication *Service, events *recordedEvents, wantReason string) {
	t.Helper()
	if err := authentication.Run(t.Context()); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if classifications := events.classifications(); !slices.Equal(classifications, []any{classificationDisabled}) {
		t.Fatalf("oidc.discovery classifications = %v, want one disabled", classifications)
	}
	if outcomes := events.outcomes("oidc.discovery"); !slices.Equal(outcomes, []any{wideevent.OutcomeFailure}) {
		t.Fatalf("oidc.discovery outcomes = %v", outcomes)
	}
	var info Info
	status, body := server.do(t, http.MethodGet, "/auth/info", "")
	if err := json.Unmarshal([]byte(body), &info); err != nil || status != http.StatusOK || !info.OIDCEnabled || info.OIDCAvailable || !strings.Contains(info.OIDCDisabledReason, wantReason) {
		t.Fatalf("/auth/info = %d %s, want OIDC unavailable with a reason naming %s", status, body, wantReason)
	}
	for _, option := range []string{"AllowedEmailDomains", "OnLogin", "AllowAnyAccount"} {
		if strings.Contains(info.OIDCDisabledReason, option) {
			t.Errorf("oidcDisabledReason %q names the library option %s, which no environment variable sets", info.OIDCDisabledReason, option)
		}
	}
	if status, body := server.do(t, http.MethodGet, oidcLoginPath, ""); status != http.StatusServiceUnavailable || !strings.Contains(body, `"oidc_disabled"`) {
		t.Fatalf("OIDC login = %d %s, want 503 oidc_disabled", status, body)
	}
	if authentication.OIDCReady() {
		t.Fatal("OIDCReady with an invalid configuration")
	}
	if status := server.login(t, "admin", legacyPassword); status != http.StatusOK {
		t.Fatalf("password login beside the disabled OIDC login: %d, want 200", status)
	}
}

func TestAValidOIDCConfigurationIsNotDisabled(t *testing.T) {
	valid := OIDCOptions{
		Issuer: "https://issuer.example.com", ClientID: "cryo", ClientSecret: "secret",
		RedirectURI: "https://cryo.example.com" + oidcCallbackPath,
	}
	google := valid
	google.Issuer = "https://accounts.google.com"
	googleWithDomains, googleWithRole := google, google
	googleWithDomains.AllowedEmailDomains = []string{"example.com"}
	googleWithRole.Role, googleWithRole.RolePath = "cryo-admin", "groups"
	for name, options := range map[string]OIDCOptions{"unreachable issuer": valid, "Google with email domains": googleWithDomains, "Google with a role": googleWithRole} {
		t.Run(name, func(t *testing.T) {
			authentication, err := New(&Options{OIDC: &options, EncryptionKey: testEncryptionKey()})
			if err != nil {
				t.Fatalf("New: %v", err)
			}
			if err := authentication.oidc.disabled; err != nil {
				t.Fatalf("OIDC login turned off: %v", err)
			}
		})
	}
}

func TestOIDCDiscoveryRetriesAnUnreachableIssuer(t *testing.T) {
	gone := httptest.NewServer(http.NotFoundHandler())
	gone.Close() // connections are refused from now on
	events := &recordedEvents{}
	authentication, err := New(&Options{
		OIDC: &OIDCOptions{
			Issuer: gone.URL, ClientID: testClientID, ClientSecret: testClientSecret,
			RedirectURI: "http://127.0.0.1:1" + oidcCallbackPath,
		},
		EncryptionKey: testEncryptionKey(),
		Emitter:       events.emitter(),
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	authentication.oidc.retryDelay = time.Millisecond
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- authentication.Run(ctx) }()

	waitFor(t, func() bool { return len(events.outcomes("oidc.discovery")) >= 3 })
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("Run after the context ended: %v, want nil", err)
	}
}

func TestOIDCDiscoveryRetriesAConfigurationErrorAndRecovers(t *testing.T) {
	testCases := map[string]struct {
		breakIssuer func(issuer *fakeIssuer)
		fixIssuer   func(issuer *fakeIssuer)
	}{
		"no discovery document": {
			breakIssuer: func(issuer *fakeIssuer) { issuer.status.Store(http.StatusNotFound) },
			fixIssuer:   func(issuer *fakeIssuer) { issuer.status.Store(0) },
		},
		"issuer mismatch": {
			breakIssuer: func(issuer *fakeIssuer) { issuer.issuer.Store("http://127.0.0.1/another-issuer") },
			fixIssuer:   func(issuer *fakeIssuer) { issuer.issuer.Store(issuer.URL) },
		},
	}
	for name, testCase := range testCases {
		t.Run(name, func(t *testing.T) {
			issuer := startIssuer(t)
			testCase.breakIssuer(issuer)
			events := &recordedEvents{}
			server, authentication := startOIDCServer(t, issuer, "", events)
			server.client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
			ctx, cancel := context.WithCancel(t.Context())
			done := make(chan error, 1)
			go func() { done <- authentication.Run(ctx) }()
			t.Cleanup(func() {
				cancel()
				if err := <-done; err != nil {
					t.Errorf("Run: %v, want nil", err)
				}
			})

			waitFor(t, func() bool { return len(events.outcomes("oidc.discovery")) >= 2 })
			if status, _ := server.do(t, http.MethodGet, oidcLoginPath, ""); status != http.StatusServiceUnavailable {
				t.Fatalf("login while discovery fails: %d, want 503", status)
			}
			if _, body := server.do(t, http.MethodGet, "/auth/info", ""); !strings.Contains(body, `"oidcAvailable":false`) {
				t.Fatalf("/auth/info while discovery fails = %s", body)
			}
			if classification := events.classifications()[0]; classification != string(discoveryConfiguration) {
				t.Fatalf("classification = %v, want configuration", classification)
			}

			testCase.fixIssuer(issuer)
			waitFor(t, authentication.oidc.ready)
			if status, _ := server.do(t, http.MethodGet, oidcLoginPath, ""); status != http.StatusFound {
				t.Fatalf("login after the fix: %d, want 302 to the issuer", status)
			}
			if _, body := server.do(t, http.MethodGet, "/auth/info", ""); !strings.Contains(body, `"oidcAvailable":true`) {
				t.Fatalf("/auth/info after the fix = %s", body)
			}
		})
	}
}

func TestLazyOIDCKeepsItsOwnScopesAndDomains(t *testing.T) {
	options := &OIDCOptions{
		Issuer: "https://issuer.example.com", ClientID: testClientID, ClientSecret: testClientSecret,
		RedirectURI: "https://cryo.example.com/auth/oidc/callback",
		Scopes:      []string{"openid", "email"}, AllowedEmailDomains: []string{"example.com"},
	}
	lazy := newLazyOIDC(&lazyOIDCOptions{OIDC: options, Emitter: wideevent.EmitterFunc(func(*wideevent.Event) {})})

	options.Scopes[1], options.AllowedEmailDomains[0] = "groups", "other.example"

	if !slices.Equal(lazy.options.Scopes, []string{"openid", "email"}) || !slices.Equal(lazy.options.AllowedEmailDomains, []string{"example.com"}) {
		t.Errorf("the caller's change reached the provider: scopes %v, domains %v", lazy.options.Scopes, lazy.options.AllowedEmailDomains)
	}
}
