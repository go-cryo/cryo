package authentication

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/govengers/auth"
	"github.com/govengers/auth/oidc"
	"github.com/govengers/auth/session"
	wideevent "github.com/govengers/wide-event-logger"
)

const (
	oidcName         = "oidc"       // Identity.Provider of OIDC users
	oidcPathPrefix   = "/auth/oidc" // keeps the callback URL registered at the identity provider
	oidcCallbackPath = oidcPathPrefix + "/callback"
	oidcLoginPath    = oidcPathPrefix + "/login"
	// Discovery retries start at the first delay and double up to the maximum.
	discoveryRetryDelay        = 5 * time.Second
	discoveryMaximumRetryDelay = 5 * time.Minute
)

// oidcRouteSuffixes are the routes oidc.Provider serves below its PathPrefix. They are registered at start,
// before the provider exists.
var oidcRouteSuffixes = []string{"/login", "/callback", "/logout", "/frontchannel-logout"}

// OIDCOptions configures the OIDC login.
type OIDCOptions struct {
	Issuer       string       // required
	ClientID     string       // required
	ClientSecret string       // required
	RedirectURI  string       // required: ends with /auth/oidc/callback, the external URL is what precedes it
	Scopes       []string     // default openid, profile, email
	Role         string       // optional: the role every user needs
	RolePath     string       // where Role is looked up: realm_access.roles, resource_access.<client>.roles or a claims path
	HTTPClient   *http.Client // optional: discovery, token exchange and JWKS; default 10 s timeout
}

// lazyOIDC is the OIDC provider, built in the background: discovery needs the identity provider, and
// backups must never depend on it (RES-007). New refuses invalid options; every discovery failure after
// that is retried, and until one attempt succeeded the OIDC routes answer 503 while the password login and
// the backups keep working.
type lazyOIDC struct {
	options           oidc.Options
	emitter           wideevent.Emitter
	transport         *outageTransport
	handlers          atomic.Pointer[map[string]http.Handler] // the provider's routes by path, nil before discovery
	retryDelay        time.Duration
	maximumRetryDelay time.Duration
}

// discoveryOutcome is how a discovery attempt ended; the failures are its classification on the event.
type discoveryOutcome string

const (
	discoveryBuilt         discoveryOutcome = "built"
	discoveryOutage        discoveryOutcome = "outage"        // no answer, a 5xx or 429: retried soon
	discoveryConfiguration discoveryOutcome = "configuration" // answered, but unusable: retried at the maximum delay
)

func newLazyOIDC(options *OIDCOptions, store *session.Store, emitter wideevent.Emitter, observer auth.Observer) (*lazyOIDC, error) {
	if err := requireOIDCOptions(options); err != nil {
		return nil, err
	}
	externalURL, found := strings.CutSuffix(options.RedirectURI, oidcCallbackPath)
	if !found || externalURL == "" {
		return nil, errors.New("authentication: OIDC_REDIRECT_URI must be an absolute URL ending with " + oidcCallbackPath)
	}
	client := &http.Client{Timeout: 10 * time.Second} // the library's default
	if options.HTTPClient != nil {
		copied := *options.HTTPClient
		client = &copied
	}
	transport := &outageTransport{next: client.Transport}
	if transport.next == nil {
		transport.next = http.DefaultTransport
	}
	client.Transport = transport
	lazy := &lazyOIDC{
		options: oidc.Options{
			Name:         oidcName,
			Issuer:       options.Issuer,
			ClientID:     options.ClientID,
			ClientSecret: options.ClientSecret,
			Scopes:       options.Scopes,
			ExternalURL:  externalURL,
			PathPrefix:   oidcPathPrefix,
			Sessions:     store,
			HTTPClient:   client,
			OnLogin:      requireRole(options.Role, options.RolePath, options.ClientID),
			Observer:     observer,
		},
		emitter:           emitter,
		transport:         transport,
		retryDelay:        discoveryRetryDelay,
		maximumRetryDelay: discoveryMaximumRetryDelay,
	}
	// oidc.New validates every option before its first network call, which a cancelled context fails at
	// once: an error that is not the cancellation is an invalid option.
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := oidc.New(cancelled, &lazy.options); !errors.Is(err, context.Canceled) {
		return nil, fmt.Errorf("authentication: invalid OIDC configuration (OIDC_ISSUER, OIDC_SCOPES, OIDC_REDIRECT_URI): %w", err)
	}
	return lazy, nil
}

func requireOIDCOptions(options *OIDCOptions) error {
	var missing []string
	for variable, value := range map[string]string{
		"OIDC_ISSUER": options.Issuer, "OIDC_CLIENT_ID": options.ClientID, "OIDC_CLIENT_SECRET": options.ClientSecret,
	} {
		if value == "" {
			missing = append(missing, variable)
		}
	}
	if len(missing) > 0 {
		slices.Sort(missing)
		return fmt.Errorf("authentication: the OIDC login needs %s", strings.Join(missing, ", "))
	}
	return nil
}

// outageTransport notes whether a request found the identity provider unavailable: no answer, a server
// error or 429. The library hides the cause of a failed discovery, so this is how run tells an outage from
// a configuration error. Only run's attempts read and reset it, one at a time.
type outageTransport struct {
	next   http.RoundTripper
	outage atomic.Bool
}

func (t *outageTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	response, err := t.next.RoundTrip(request)
	if err != nil || response.StatusCode >= http.StatusInternalServerError || response.StatusCode == http.StatusTooManyRequests {
		t.outage.Store(true)
	}
	return response, err
}

func (l *lazyOIDC) routes() []auth.Route {
	routes := make([]auth.Route, 0, len(oidcRouteSuffixes))
	for _, suffix := range oidcRouteSuffixes {
		path := oidcPathPrefix + suffix
		routes = append(routes, auth.Route{Method: http.MethodGet, Path: path, Handler: http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
			l.serve(path, writer, request)
		})})
	}
	return routes
}

func (l *lazyOIDC) serve(path string, writer http.ResponseWriter, request *http.Request) {
	handlers := l.handlers.Load()
	if handlers == nil {
		writer.Header().Set("Content-Type", "application/json")
		writer.Header().Set("Cache-Control", "no-store")
		writer.WriteHeader(http.StatusServiceUnavailable)
		_ = json.NewEncoder(writer).Encode(auth.ErrorResponse{ // the client hung up: nothing left to do
			Code:    "oidc_unavailable",
			Message: "The identity provider cannot be reached yet. Try again later.",
		})
		return
	}
	handler, found := (*handlers)[path]
	if !found {
		http.NotFound(writer, request)
		return
	}
	handler.ServeHTTP(writer, request)
}

// run builds the provider, retrying every failed discovery until one succeeds or ctx ends: an outage with
// a delay that doubles up to the maximum, a configuration error (no discovery document, an issuer
// mismatch, insecure endpoints) at the maximum, since only a fix at the identity provider helps.
func (l *lazyOIDC) run(ctx context.Context) {
	delay := l.retryDelay
	for attempt := 1; ; attempt++ {
		wait := delay
		switch l.discover(ctx, attempt) {
		case discoveryBuilt:
			return
		case discoveryConfiguration:
			wait = l.maximumRetryDelay
		case discoveryOutage:
			delay = min(delay*2, l.maximumRetryDelay)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
	}
}

// ready reports whether discovery succeeded and the OIDC routes serve the provider.
func (l *lazyOIDC) ready() bool {
	return l.handlers.Load() != nil
}

// discover is one discovery attempt, a unit of work of its own (LOG-001): a failure is recorded with its
// classification.
func (l *lazyOIDC) discover(ctx context.Context, attempt int) discoveryOutcome {
	event := wideevent.Begin(l.emitter, "oidc.discovery").
		String("oidc.issuer", l.options.Issuer).
		Int("oidc.attempt", attempt)
	defer event.Emit()
	l.transport.outage.Store(false)
	// ctx lives as long as the controller: the provider may keep it for later key set fetches.
	provider, err := oidc.New(ctx, &l.options)
	if err != nil {
		outcome := discoveryConfiguration
		if l.transport.outage.Load() {
			outcome = discoveryOutage
		}
		event.String("oidc.classification", string(outcome)).Failure(err)
		return outcome
	}
	handlers := make(map[string]http.Handler, len(oidcRouteSuffixes))
	for _, route := range provider.Routes() {
		handlers[route.Path] = route.Handler
	}
	l.handlers.Store(&handlers)
	event.Success()
	return discoveryBuilt
}
