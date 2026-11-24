package authentication

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/govengers/auth"
	"github.com/govengers/auth/authorization"
)

func TestAnonymousOperatorWhenAuthenticationIsOff(t *testing.T) {
	authentication, err := New(&Options{})
	if err != nil {
		t.Fatalf("New with both logins off: %v", err)
	}
	server := startServer(t, func(string) *Authentication { return authentication })

	if status, body := server.do(t, http.MethodGet, protectedPath, ""); status != http.StatusOK || body != "operator" {
		t.Fatalf("protected route = %d %q, want the anonymous operator", status, body)
	}
	status, body := server.do(t, http.MethodGet, "/auth/me", "")
	var identity auth.IdentityResponse
	if err := json.Unmarshal([]byte(body), &identity); status != http.StatusOK || err != nil || identity.Provider != "anonymous" || !identity.Active {
		t.Fatalf("/auth/me = %d %s", status, body)
	}
	if status, body := server.do(t, http.MethodGet, "/auth/info", ""); status != http.StatusOK || body != `{"passwordEnabled":false,"oidcEnabled":false,"oidcAvailable":false}`+"\n" {
		t.Fatalf("/auth/info = %d %s", status, body)
	}
	if status, _ := server.do(t, http.MethodPost, "/auth/password/login", `{"identifier":"admin","password":"x"}`); status != http.StatusNotFound {
		t.Fatalf("password login while authentication is off: %d, want 404", status)
	}
}

func TestAnonymousOperatorIdentifiesSocketsAndPassesIsUser(t *testing.T) {
	authentication, err := New(&Options{})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	request, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "/api/v1/socket", nil)
	if err != nil {
		t.Fatalf("request: %v", err)
	}

	identity, err := authentication.Identify(t.Context(), request)
	if err != nil || identity.Provider != "anonymous" || identity.Subject != "operator" {
		t.Fatalf("Identify = %+v, %v", identity, err)
	}
	if err := authorization.IsUser()(auth.WithIdentity(t.Context(), identity)); err != nil {
		t.Fatalf("IsUser refused the anonymous operator: %v", err)
	}
	if err := authentication.Run(t.Context()); err != nil {
		t.Fatalf("Run without OIDC: %v", err)
	}
}
