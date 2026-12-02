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
	Issuer       string   // required
	ClientID     string   // required
	ClientSecret string   // required
	RedirectURI  string   // required: ends with /auth/oidc/callback, the external URL is what precedes it
	Scopes       []string // default openid, profile, email
	Role         string   // optional: the role every user needs
	RolePath     string   // where Role is looked up: realm_access.roles, resource_access.<client>.roles or a claims path
	// AllowedEmailDomains optionally admits only verified emails of these domains; the Google issuer needs it
	// or Role, since it admits every Google account otherwise.
	AllowedEmailDomains []string
	HTTPClient          *http.Client // optional: discovery, token exchange and JWKS; default 10 s timeout
}

// lazyOIDC is the OIDC provider, built in the background: discovery needs the identity provider, and
// backups must never depend on it (RES-007). Invalid options disable the OIDC login for the process's
// lifetime; every discovery failure is retried. Until one attempt succeeded, the OIDC routes answer 503
// while the password login and the backups keep working.
type lazyOIDC struct {
	options           oidc.Options
	disabled          error // the invalid configuration that turned the OIDC login off, nil when valid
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

// classificationDisabled is the classification of invalid options on their one oidc.discovery event: no
// discovery is attempted.
const classificationDisabled = "disabled"

// lazyOIDCOptions configures a lazyOIDC.
type lazyOIDCOptions struct {
	OIDC     *OIDCOptions      // required
	Sessions *session.Store    // required, holds the OIDC sessions
	Emitter  wideevent.Emitter // required, receives the oidc.discovery events
	Observer auth.Observer     // optional, sees every login
}

// newLazyOIDC builds the provider's options and validates them; invalid ones disable the OIDC login
// instead of failing, so a configuration error never stops the backups.
func newLazyOIDC(lazyOptions *lazyOIDCOptions) *lazyOIDC {
	options := lazyOptions.OIDC
	externalURL, found := strings.CutSuffix(options.RedirectURI, oidcCallbackPath)
	if !found {
		externalURL = ""
	}
	client, transport := discoveryClient(options.HTTPClient)
	lazy := &lazyOIDC{
		options: oidc.Options{
			Name:                oidcName,
			Issuer:              options.Issuer,
			ClientID:            options.ClientID,
			ClientSecret:        options.ClientSecret,
			Scopes:              slices.Clone(options.Scopes),
			ExternalURL:         externalURL,
			PathPrefix:          oidcPathPrefix,
			Sessions:            lazyOptions.Sessions,
			HTTPClient:          client,
			AllowedEmailDomains: slices.Clone(options.AllowedEmailDomains),
			OnLogin:             requireRole(options.Role, options.RolePath, options.ClientID),
			Observer:            lazyOptions.Observer,
		},
		emitter:           lazyOptions.Emitter,
		transport:         transport,
		retryDelay:        discoveryRetryDelay,
		maximumRetryDelay: discoveryMaximumRetryDelay,
	}
	lazy.disabled = validateOIDCOptions(options, &lazy.options)
	return lazy
}

// discoveryClient copies configured (default: a 10 s timeout, the library's) and routes it through an
// outageTransport, which tells an identity provider outage from a configuration error.
func discoveryClient(configured *http.Client) (*http.Client, *outageTransport) {
	client := &http.Client{Timeout: 10 * time.Second}
	if configured != nil {
		copied := *configured
		client = &copied
	}
	transport := &outageTransport{next: client.Transport}
	if transport.next == nil {
		transport.next = http.DefaultTransport
	}
	client.Transport = transport
	return client, transport
}

// validateOIDCOptions names the first invalid option. Last it runs oidc.New's validation alone: it checks
// every option before its first network call, which a cancelled context fails at once, so an error that
// is not the cancellation is an invalid option.
func validateOIDCOptions(options *OIDCOptions, resolved *oidc.Options) error {
	if err := requireOIDCOptions(options); err != nil {
		return err
	}
	if resolved.ExternalURL == "" {
		return errors.New("OIDC_REDIRECT_URI must be an absolute URL ending with " + oidcCallbackPath)
	}
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := oidc.New(cancelled, resolved)
	switch {
	case errors.Is(err, context.Canceled):
		return nil
	case resolved.Issuer == oidc.GoogleIssuer && resolved.OnLogin == nil && len(resolved.AllowedEmailDomains) == 0:
		// The library's text names its Go options (AllowedEmailDomains, OnLogin, AllowAnyAccount), which
		// an operator cannot set: the reason says it in cryo's variable, the event keeps the library's.
		return &configurationError{reason: "the Google issuer admits every Google account: set OIDC_ALLOWED_EMAIL_DOMAINS", err: err}
	default:
		return fmt.Errorf("invalid OIDC configuration (OIDC_ISSUER, OIDC_SCOPES, OIDC_REDIRECT_URI, OIDC_ALLOWED_EMAIL_DOMAINS): %w", err)
	}
}

// configurationError is an invalid OIDC configuration whose reason, in cryo's environment variables, is
// what an operator reads (/auth/info); Error adds the library's error for the wide event.
type configurationError struct {
	reason string
	err    error
}

func (e *configurationError) Error() string { return e.reason + ": " + e.err.Error() }
func (e *configurationError) Unwrap() error { return e.err }

// disabledReason is what /auth/info says about the configuration error that turned the OIDC login off.
func disabledReason(disabled error) string {
	if configuration, ok := errors.AsType[*configurationError](disabled); ok {
		return configuration.reason
	}
	return disabled.Error()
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
		return fmt.Errorf("the OIDC login needs %s", strings.Join(missing, ", "))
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
		answer := auth.ErrorResponse{Code: "oidc_unavailable", Message: "The identity provider cannot be reached yet. Try again later."}
		if l.disabled != nil {
			answer = auth.ErrorResponse{Code: "oidc_disabled", Message: "The OIDC login is off: its configuration is invalid."}
		}
		writer.Header().Set("Content-Type", "application/json")
		writer.Header().Set("Cache-Control", "no-store")
		writer.WriteHeader(http.StatusServiceUnavailable)
		if err := json.NewEncoder(writer).Encode(answer); err != nil { // the client hung up: nothing left to answer
			wideevent.FromContext(request.Context()).Err("response.write_error", err)
		}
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
// mismatch, insecure endpoints) at the maximum, since only a fix at the identity provider helps. Invalid
// options are reported once: only a restart with fixed ones helps.
func (l *lazyOIDC) run(ctx context.Context) {
	if l.disabled != nil {
		wideevent.Begin(l.emitter, "oidc.discovery").
			String("oidc.issuer", l.options.Issuer).
			String("oidc.classification", classificationDisabled).
			Failure(l.disabled).
			Emit()
		return
	}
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
	we := wideevent.Begin(l.emitter, "oidc.discovery").
		String("oidc.issuer", l.options.Issuer).
		Int("oidc.attempt", attempt)
	defer we.Emit()
	l.transport.outage.Store(false)
	// ctx lives as long as the controller: the provider may keep it for later key set fetches.
	provider, err := oidc.New(ctx, &l.options)
	if err != nil {
		outcome := discoveryConfiguration
		if l.transport.outage.Load() {
			outcome = discoveryOutage
		}
		we.String("oidc.classification", string(outcome)).Failure(err)
		return outcome
	}
	handlers := make(map[string]http.Handler, len(oidcRouteSuffixes))
	for _, route := range provider.Routes() {
		handlers[route.Path] = route.Handler
	}
	l.handlers.Store(&handlers)
	we.Success()
	return discoveryBuilt
}
