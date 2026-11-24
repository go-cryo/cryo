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

// lazyOIDC is the OIDC provider, built in the background: discovery needs the identity provider, and an
// unreachable one must not stop the controller and its backups (RES-007). Until discovery succeeded, its
// routes answer 503. A configuration error is no outage: New refuses invalid options, and run ends with an
// error when the identity provider answered, but not with a usable discovery document.
type lazyOIDC struct {
	options           oidc.Options
	emitter           wideevent.Emitter
	transport         *outageTransport
	handlers          atomic.Pointer[map[string]http.Handler] // the provider's routes by path, nil before discovery
	retryDelay        time.Duration
	maximumRetryDelay time.Duration
}

// errDiscoveryOutage marks a discovery attempt that failed because the identity provider could not be
// reached or answered with a server error: worth a retry.
var errDiscoveryOutage = errors.New("identity provider unavailable")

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

// run builds the provider, retrying discovery with a growing delay while the identity provider is
// unavailable. It returns nil once the provider exists or ctx ended, and the error of an attempt that the
// identity provider answered, but that still failed: a configuration error, which a retry does not fix.
func (l *lazyOIDC) run(ctx context.Context) error {
	delay := l.retryDelay
	for attempt := 1; ; attempt++ {
		err := l.discover(ctx, attempt)
		if err == nil {
			return nil
		}
		if ctx.Err() == nil && !errors.Is(err, errDiscoveryOutage) {
			return fmt.Errorf("authentication: OIDC discovery at OIDC_ISSUER %s: %w", l.options.Issuer, err)
		}
		select { // an outage, or ctx ended during the attempt
		case <-ctx.Done():
			return nil
		case <-time.After(delay):
		}
		delay = min(delay*2, l.maximumRetryDelay)
	}
}

// discover is one discovery attempt, a unit of work of its own (LOG-001). Its error wraps
// errDiscoveryOutage when the identity provider was unavailable.
func (l *lazyOIDC) discover(ctx context.Context, attempt int) error {
	event := wideevent.Begin(l.emitter, "oidc.discovery").
		String("oidc.issuer", l.options.Issuer).
		Int("oidc.attempt", attempt)
	defer event.Emit()
	l.transport.outage.Store(false)
	// ctx lives as long as the controller: the provider may keep it for later key set fetches.
	provider, err := oidc.New(ctx, &l.options)
	if err != nil {
		outage := l.transport.outage.Load()
		event.Bool("oidc.outage", outage).Failure(err)
		if outage {
			return fmt.Errorf("%w: %w", errDiscoveryOutage, err)
		}
		return err
	}
	handlers := make(map[string]http.Handler, len(oidcRouteSuffixes))
	for _, route := range provider.Routes() {
		handlers[route.Path] = route.Handler
	}
	l.handlers.Store(&handlers)
	event.Success()
	return nil
}
