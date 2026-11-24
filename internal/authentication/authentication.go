// Package authentication wires govengers/auth for cryo: the password login on the users in Kubernetes
// Secrets, server-side sessions in memory (cryo runs as one replica), the Guard in front of the API and the
// public /auth/info the login page reads. Every route it serves is plain HTTP, never livewire.
package authentication

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/govengers/auth"
	"github.com/govengers/auth/password"
	"github.com/govengers/auth/session"
)

// cookieName is the session cookie; browsers see __Host-cryo_session while it is Secure.
const cookieName = "cryo_session"

// Options configures New.
type Options struct {
	PasswordEnabled bool             // AUTH_BASIC_ENABLED: username and password login
	Users           password.Storage // required with PasswordEnabled
	EncryptionKey   []byte           // required: the 32 byte session encryption key
	InsecureCookie  bool             // drops Secure from the cookie, for plain-http development only
	Observer        auth.Observer    // optional: every authentication outcome, e.g. ginadapter.Observe
}

// Authentication serves the login routes and authenticates the API's requests and sockets.
type Authentication struct {
	password *password.Provider
	guard    *session.Guard
}

// New builds the session store, the enabled providers and the Guard.
func New(options *Options) (*Authentication, error) {
	if options == nil {
		return nil, errors.New("authentication: options are required")
	}
	if !options.PasswordEnabled {
		return nil, errors.New("authentication: no login provider is enabled")
	}
	if options.Users == nil {
		return nil, errors.New("authentication: Users is required with the password login")
	}
	backend, err := session.NewMemoryBackend(nil)
	if err != nil {
		return nil, err
	}
	store, err := session.NewStore(&session.StoreOptions{
		Backend:        backend,
		EncryptionKey:  options.EncryptionKey,
		CookieName:     cookieName,
		InsecureCookie: options.InsecureCookie,
	})
	if err != nil {
		return nil, err
	}
	authentication := &Authentication{}
	authentication.password, err = password.New(&password.Options{
		Sessions:          store,
		Storage:           options.Users,
		DisableEmailLogin: true,                              // the admin has no email; the login was username only before
		Policy:            password.Policy{MinimumLength: 8}, // the old minimum; registration is off, so no route checks it yet
		Observer:          options.Observer,
	})
	if err != nil {
		return nil, err
	}
	authentication.guard, err = session.NewGuard(&session.GuardOptions{
		Store:      store,
		Refreshers: []session.Refresher{authentication.password}, // a deleted user or changed password ends the session
		Observer:   options.Observer,
	})
	if err != nil {
		return nil, err
	}
	return authentication, nil
}

// Routes are GET /auth/info (public), GET /auth/me (behind the Guard) and the providers' login and logout
// routes. Register them on the router root.
func (a *Authentication) Routes() []auth.Route {
	routes := []auth.Route{
		{Method: http.MethodGet, Path: "/auth/info", Handler: http.HandlerFunc(a.info)},
		{Method: http.MethodGet, Path: "/auth/me", Handler: a.Middleware(auth.IdentityHandler())},
	}
	return append(routes, a.password.Routes()...)
}

// Middleware lets a request with a valid session through with its identity in the context and answers
// every other one 401 JSON.
func (a *Authentication) Middleware(next http.Handler) http.Handler {
	return a.guard.RequireAPI()(next)
}

// Identify re-validates a socket by the cookies of its upgrade request (livewire.IdentitySource).
func (a *Authentication) Identify(ctx context.Context, request *http.Request) (*auth.Identity, error) {
	return a.guard.Identify(ctx, request)
}

// Info is the answer of GET /auth/info: which logins the login page offers.
type Info struct {
	PasswordEnabled bool   `json:"passwordEnabled"`
	OIDCEnabled     bool   `json:"oidcEnabled"`
	OIDCLoginURL    string `json:"oidcLoginUrl,omitempty"`
}

func (a *Authentication) info(writer http.ResponseWriter, _ *http.Request) {
	writer.Header().Set("Content-Type", "application/json")
	writer.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(writer).Encode(Info{PasswordEnabled: a.password != nil}) // the client hung up: nothing left to do
}
