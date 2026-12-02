// Package authentication wires govengers/auth for cryo: the password login on the users in Kubernetes
// Secrets, the OIDC login, server-side sessions in memory (cryo runs as one replica), the Guard in front of
// the API and the public /auth/info the login page reads; with both logins off, an anonymous operator.
// Every route it serves is plain HTTP, never livewire.
package authentication

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"

	"github.com/govengers/auth"
	"github.com/govengers/auth/password"
	"github.com/govengers/auth/session"
	wideevent "github.com/govengers/wide-event-logger"
)

// cookieName is the session cookie; browsers see __Host-cryo_session while it is Secure.
const cookieName = "cryo_session"

// anonymousIdentity is who every request acts as while both logins are off: the operator who reaches the
// controller through a port-forward or an authenticating proxy. Checks such as authorization.IsUser pass.
func anonymousIdentity() *auth.Identity {
	return &auth.Identity{Provider: "anonymous", Subject: "operator", Active: true}
}

// Options configures New.
type Options struct {
	PasswordEnabled bool              // AUTH_BASIC_ENABLED: username and password login
	Users           password.Storage  // required with PasswordEnabled
	OIDC            *OIDCOptions      // AUTH_OIDC_ENABLED: the OIDC login; nil is off
	EncryptionKey   []byte            // required: the 32 byte session encryption key
	InsecureCookie  bool              // drops Secure from the cookie, for plain-http development only
	Emitter         wideevent.Emitter // receives the oidc.discovery events
	Observer        auth.Observer     // optional: every authentication outcome, e.g. ginadapter.Observe
}

// Service serves the login routes and authenticates the API's requests and sockets.
type Service struct {
	password *password.Provider // nil without the password login
	oidc     *lazyOIDC          // nil without the OIDC login
	guard    *session.Guard     // nil while authentication is off
}

// New builds the session store, the enabled providers and the Guard. The OIDC provider is built by Run;
// invalid OIDC options do not fail New but turn the OIDC login off (/auth/info and the oidc.discovery event name why), so they never
// stop the backups. With both logins off, authentication is off: every request acts as the anonymous
// operator.
func New(options *Options) (*Service, error) {
	if options == nil {
		return nil, errors.New("authentication: options are required")
	}
	if !options.PasswordEnabled && options.OIDC == nil {
		return &Service{}, nil
	}
	backend, err := session.NewMemoryBackend(nil)
	if err != nil {
		return nil, fmt.Errorf("session backend: %w", err)
	}
	store, err := session.NewStore(&session.StoreOptions{
		Backend:        backend,
		EncryptionKey:  options.EncryptionKey,
		CookieName:     cookieName,
		InsecureCookie: options.InsecureCookie,
	})
	if err != nil {
		return nil, fmt.Errorf("session store: %w", err)
	}
	authentication := &Service{}
	var refreshers []session.Refresher
	if options.PasswordEnabled {
		if authentication.password, err = newPassword(options, store); err != nil {
			return nil, fmt.Errorf("password login: %w", err)
		}
		refreshers = append(refreshers, authentication.password) // a deleted user or changed password ends the session
	}
	if options.OIDC != nil {
		authentication.oidc = newLazyOIDC(&lazyOIDCOptions{OIDC: options.OIDC, Sessions: store, Emitter: options.Emitter, Observer: options.Observer})
	}
	authentication.guard, err = session.NewGuard(&session.GuardOptions{Store: store, Refreshers: refreshers, Observer: options.Observer})
	if err != nil {
		return nil, fmt.Errorf("session guard: %w", err)
	}
	return authentication, nil
}

func newPassword(options *Options, store *session.Store) (*password.Provider, error) {
	if options.Users == nil {
		return nil, errors.New("authentication: Users is required with the password login")
	}
	return password.New(&password.Options{
		Sessions:          store,
		Storage:           options.Users,
		DisableEmailLogin: true,                              // the admin has no email; the login was username only before
		Policy:            password.Policy{MinimumLength: 8}, // the old minimum; registration is off, so no route checks it yet
		Observer:          options.Observer,
	})
}

// Run builds the OIDC provider, retrying every failed discovery until one succeeds; without OIDC it returns
// at once. It returns nil once the provider exists or ctx ended, never an error: backups must not depend on
// the identity provider. Run it next to the server: until it succeeded, the OIDC routes answer 503 and
// /auth/info reports OIDC as unavailable.
func (a *Service) Run(ctx context.Context) error {
	if a.oidc != nil {
		a.oidc.run(ctx)
	}
	return nil
}

// OIDCReady reports whether the OIDC login serves: discovery succeeded. It is false without OIDC.
func (a *Service) OIDCReady() bool {
	return a.oidc != nil && a.oidc.ready()
}

// Routes are GET /auth/info (public), GET /auth/me (behind the Guard) and the providers' login and logout
// routes. Register them on the router root.
func (a *Service) Routes() []auth.Route {
	routes := []auth.Route{
		{Method: http.MethodGet, Path: "/auth/info", Handler: http.HandlerFunc(a.info)},
		{Method: http.MethodGet, Path: "/auth/me", Handler: a.Middleware(auth.IdentityHandler())},
	}
	if a.password != nil {
		routes = append(routes, a.password.Routes()...)
	}
	if a.oidc != nil {
		routes = append(routes, a.oidc.routes()...)
	}
	return routes
}

// Middleware lets a request with a valid session through with its identity in the context and answers
// every other one 401 JSON; while authentication is off, every request goes through as the anonymous
// operator.
func (a *Service) Middleware(next http.Handler) http.Handler {
	if a.guard == nil {
		return http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
			next.ServeHTTP(writer, request.WithContext(auth.WithIdentity(request.Context(), anonymousIdentity())))
		})
	}
	return a.guard.RequireAPI()(next)
}

// Identify re-validates a socket by the cookies of its upgrade request (livewire.IdentitySource); while
// authentication is off, it answers the anonymous operator.
func (a *Service) Identify(ctx context.Context, request *http.Request) (*auth.Identity, error) {
	if a.guard == nil {
		return anonymousIdentity(), nil
	}
	return a.guard.Identify(ctx, request)
}

// Info is the answer of GET /auth/info: which logins the login page offers.
type Info struct {
	PasswordEnabled bool   `json:"passwordEnabled"`
	OIDCEnabled     bool   `json:"oidcEnabled"`
	OIDCAvailable   bool   `json:"oidcAvailable"` // false while discovery has not succeeded: the OIDC login answers 503
	OIDCLoginURL    string `json:"oidcLoginUrl,omitempty"`
	// OIDCDisabledReason names the invalid configuration that turned the enabled OIDC login off until a
	// restart with a fixed one.
	OIDCDisabledReason string `json:"oidcDisabledReason,omitempty"`
}

func (a *Service) info(writer http.ResponseWriter, request *http.Request) {
	info := Info{PasswordEnabled: a.password != nil, OIDCEnabled: a.oidc != nil}
	if info.OIDCEnabled {
		info.OIDCAvailable = a.oidc.ready()
		info.OIDCLoginURL = oidcLoginPath
		if a.oidc.disabled != nil {
			info.OIDCDisabledReason = disabledReason(a.oidc.disabled)
		}
	}
	writer.Header().Set("Content-Type", "application/json")
	writer.Header().Set("Cache-Control", "no-store")
	if err := json.NewEncoder(writer).Encode(info); err != nil { // the client hung up: nothing left to answer
		wideevent.FromContext(request.Context()).Err("response.write_error", err)
	}
}
