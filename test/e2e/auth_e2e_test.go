//go:build e2e

package e2e

import (
	"encoding/json"
	"net/http"
	"net/http/cookiejar"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// TestE2E_Auth_Info verifies the public auth-info endpoint reports BasicAuth on.
func TestE2E_Auth_Info(t *testing.T) {
	var info struct {
		PasswordEnabled bool `json:"passwordEnabled"`
		OIDCEnabled     bool `json:"oidcEnabled"`
	}
	status, answer := get(t, http.DefaultClient, serverURL+"/auth/info")
	if status != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", status, answer)
	}
	decodeJSON(t, answer, &info)
	if !info.PasswordEnabled {
		t.Fatal("expected passwordEnabled=true")
	}
}

// TestE2E_Auth_ProtectedRequiresSession verifies a protected API route rejects
// unauthenticated requests and accepts them once a session is established.
func TestE2E_Auth_ProtectedRequiresSession(t *testing.T) {
	// Unauthenticated client (no cookie jar) must be rejected.
	if status, _ := get(t, &http.Client{}, serverURL+"/api/v1/hosts"); status != http.StatusUnauthorized {
		t.Fatalf("expected 401 without session, got %d", status)
	}

	// Fresh authenticated client (kept separate from the shared authClient so
	// the logout below doesn't disturb other tests).
	secret, err := clientSet.CoreV1().Secrets(testNamespace).Get(t.Context(), adminSecretName, metav1.GetOptions{})
	if err != nil {
		t.Fatalf("getting admin secret: %v", err)
	}
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatalf("creating cookie jar: %v", err)
	}
	client := &http.Client{Jar: jar}
	status, answer := post(t, client, serverURL+"/auth/password/login", map[string]string{
		"identifier": string(secret.Data["USERNAME"]),
		"password":   string(secret.Data["PASSWORD"]),
	})
	if status != http.StatusOK {
		t.Fatalf("expected 200 on login, got %d: %s", status, answer)
	}

	// Authenticated request succeeds.
	if status, _ := get(t, client, serverURL+"/api/v1/hosts"); status != http.StatusOK {
		t.Fatalf("expected 200 with session, got %d", status)
	}
	if provider := identityProvider(t, client, serverURL); provider != "password" {
		t.Fatalf("expected /auth/me to answer the password identity, got provider %q", provider)
	}

	// After logout the same client is rejected again.
	logout, err := http.NewRequestWithContext(t.Context(), http.MethodPost, serverURL+"/auth/password/logout", nil)
	if err != nil {
		t.Fatalf("logout: %v", err)
	}
	if status, answer := send(t, client, logout); status != http.StatusNoContent {
		t.Fatalf("expected 204 on logout, got %d: %s", status, answer)
	}
	if status, _ := get(t, client, serverURL+"/api/v1/hosts"); status != http.StatusUnauthorized {
		t.Fatalf("expected 401 after logout, got %d", status)
	}
	if status, _ := get(t, client, serverURL+"/auth/me"); status != http.StatusUnauthorized {
		t.Fatalf("expected /auth/me 401 after logout, got %d", status)
	}
}

// identityProvider is the provider of the identity the controller at baseURL answers on /auth/me.
func identityProvider(t *testing.T, client *http.Client, baseURL string) string {
	t.Helper()
	status, answer := get(t, client, baseURL+"/auth/me")
	if status != http.StatusOK {
		t.Fatalf("expected /auth/me 200, got %d: %s", status, answer)
	}
	var identity struct {
		Provider string `json:"provider"`
	}
	if err := json.Unmarshal(answer, &identity); err != nil {
		t.Fatalf("decoding /auth/me %s: %v", answer, err)
	}
	return identity.Provider
}
