package authentication

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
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
// routes answer 503.
type lazyOIDC struct {
	options           oidc.Options
	emitter           wideevent.Emitter
	handlers          atomic.Pointer[map[string]http.Handler] // the provider's routes by path, nil before discovery
	retryDelay        time.Duration
	maximumRetryDelay time.Duration
}

func newLazyOIDC(options *OIDCOptions, store *session.Store, emitter wideevent.Emitter, observer auth.Observer) (*lazyOIDC, error) {
	externalURL, found := strings.CutSuffix(options.RedirectURI, oidcCallbackPath)
	if !found || externalURL == "" {
		return nil, errors.New("authentication: OIDC_REDIRECT_URI must be an absolute URL ending with " + oidcCallbackPath)
	}
	return &lazyOIDC{
		options: oidc.Options{
			Name:         oidcName,
			Issuer:       options.Issuer,
			ClientID:     options.ClientID,
			ClientSecret: options.ClientSecret,
			Scopes:       options.Scopes,
			ExternalURL:  externalURL,
			PathPrefix:   oidcPathPrefix,
			Sessions:     store,
			HTTPClient:   options.HTTPClient,
			OnLogin:      requireRole(options.Role, options.RolePath, options.ClientID),
			Observer:     observer,
		},
		emitter:           emitter,
		retryDelay:        discoveryRetryDelay,
		maximumRetryDelay: discoveryMaximumRetryDelay,
	}, nil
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

// run builds the provider, retrying discovery with a growing delay until it succeeds or ctx ends.
func (l *lazyOIDC) run(ctx context.Context) {
	delay := l.retryDelay
	for attempt := 1; ; attempt++ {
		if l.discover(ctx, attempt) {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
		}
		delay = min(delay*2, l.maximumRetryDelay)
	}
}

// discover is one discovery attempt, a unit of work of its own (LOG-001).
func (l *lazyOIDC) discover(ctx context.Context, attempt int) bool {
	event := wideevent.Begin(l.emitter, "oidc.discovery").
		String("oidc.issuer", l.options.Issuer).
		Int("oidc.attempt", attempt)
	defer event.Emit()
	// ctx lives as long as the controller: the provider may keep it for later key set fetches.
	provider, err := oidc.New(ctx, &l.options)
	if err != nil {
		event.Failure(err)
		return false
	}
	handlers := make(map[string]http.Handler, len(oidcRouteSuffixes))
	for _, route := range provider.Routes() {
		handlers[route.Path] = route.Handler
	}
	l.handlers.Store(&handlers)
	event.Success()
	return true
}
