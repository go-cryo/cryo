package authentication

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"strings"
	"testing"

	cryokubernetes "github.com/go-cryo/cryo/internal/kubernetes"
	"github.com/go-cryo/cryo/internal/repository"
	"github.com/govengers/auth"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
)

// Hashes go-basicauth v1.2.1 wrote for legacyPassword: with its default parameters (the ones cryo used,
// equal to govengers/auth's defaults) and with cheaper ones a login must rehash.
const (
	legacyPassword      = "correct horse battery"
	legacyDefaultHash   = "$argon2id$v=19$m=65536,t=3,p=2$hJ7S3VfPsthNLDvQ9gZ0HQ$Ujvai8GBDz0zAa2w3nnCt3sCTnc/xK528oXEvFuysWY"
	legacyCheapHash     = "$argon2id$v=19$m=32768,t=1,p=1$ZvAmwbj9qXf+20GtSx2doQ$Is5r2+etdoG2efBBtMH8/MdOkG7snsHWhhhnTbyfOnY"
	defaultHashPrefix   = "$argon2id$v=19$m=65536,t=3,p=2$"
	adminSecretName     = "cryo-admin-credentials"
	testNamespace       = "cryo"
	protectedPath       = "/api/v1/protected"
	encryptionKeyLength = 32
)

func testEncryptionKey() []byte {
	key := make([]byte, encryptionKeyLength)
	for index := range key {
		key[index] = byte(index)
	}
	return key
}

// adminSecret is the admin Secret the go-basicauth based controller wrote, with hash as its password hash.
func adminSecret(hash string) *corev1.Secret {
	return &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:      adminSecretName,
			Namespace: testNamespace,
			Labels:    map[string]string{cryokubernetes.LabelAuthUser: "true"},
		},
		Data: map[string][]byte{
			"USER_ID":       []byte("7d1f6c2e-3b4a-4c5d-8e9f-0a1b2c3d4e5f"),
			"USERNAME":      []byte("admin"),
			"EMAIL":         []byte(""),
			"PASSWORD_HASH": []byte(hash),
			"PASSWORD":      []byte(legacyPassword),
		},
	}
}

func newTestUsers(t *testing.T, clientset *fake.Clientset) *repository.UserRepository {
	t.Helper()
	users, err := repository.NewUserRepository(&repository.UserRepositoryOptions{ClientSet: clientset, Namespace: testNamespace})
	if err != nil {
		t.Fatalf("NewUserRepository: %v", err)
	}
	return users
}

// testServer serves the authentication's routes and protectedPath behind its Middleware; the client keeps
// cookies.
type testServer struct {
	*httptest.Server
	client *http.Client
}

// startServer builds the authentication for the server's base URL and serves it.
func startServer(t *testing.T, build func(baseURL string) *Service) *testServer {
	t.Helper()
	server := httptest.NewUnstartedServer(nil)
	authentication := build("http://" + server.Listener.Addr().String())
	serveMux := http.NewServeMux()
	auth.RegisterRoutes(serveMux, authentication.Routes())
	serveMux.Handle("GET "+protectedPath, authentication.Middleware(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		_, _ = writer.Write([]byte(auth.IdentityFrom(request.Context()).Subject)) // the test reads the answer and fails on a short one
	})))
	server.Config.Handler = serveMux
	server.Start()
	t.Cleanup(server.Close)
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatalf("cookie jar: %v", err)
	}
	return &testServer{Server: server, client: &http.Client{Jar: jar}}
}

func startPasswordServer(t *testing.T, clientset *fake.Clientset) *testServer {
	t.Helper()
	authentication, err := New(&Options{
		PasswordEnabled: true,
		Users:           newTestUsers(t, clientset),
		EncryptionKey:   testEncryptionKey(),
		InsecureCookie:  true, // httptest serves plain http
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return startServer(t, func(string) *Service { return authentication })
}

func (s *testServer) do(t *testing.T, method, path, body string) (int, string) {
	t.Helper()
	request, err := http.NewRequestWithContext(t.Context(), method, s.URL+path, strings.NewReader(body))
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	if body != "" {
		request.Header.Set("Content-Type", "application/json")
	}
	response, err := s.client.Do(request)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer func() { _ = response.Body.Close() }() // read to the end below; closing it cannot fail the request
	var answer bytes.Buffer
	if _, err := answer.ReadFrom(response.Body); err != nil {
		t.Fatalf("%s %s: reading the answer: %v", method, path, err)
	}
	return response.StatusCode, answer.String()
}

func (s *testServer) login(t *testing.T, identifier, plainPassword string) int {
	t.Helper()
	body, err := json.Marshal(map[string]string{"identifier": identifier, "password": plainPassword})
	if err != nil {
		t.Fatalf("login body: %v", err)
	}
	status, _ := s.do(t, http.MethodPost, "/auth/password/login", string(body))
	return status
}

func storedHash(t *testing.T, clientset *fake.Clientset) string {
	t.Helper()
	secret, err := clientset.CoreV1().Secrets(testNamespace).Get(t.Context(), adminSecretName, metav1.GetOptions{})
	if err != nil {
		t.Fatalf("admin Secret: %v", err)
	}
	return string(secret.Data["PASSWORD_HASH"])
}

func TestPasswordLoginWithTheLegacyAdminSecret(t *testing.T) {
	clientset := fake.NewClientset(adminSecret(legacyDefaultHash))
	server := startPasswordServer(t, clientset)

	if status, _ := server.do(t, http.MethodGet, protectedPath, ""); status != http.StatusUnauthorized {
		t.Fatalf("protected route without a session: %d, want 401", status)
	}
	if status := server.login(t, "admin", "wrong password"); status != http.StatusUnauthorized {
		t.Fatalf("wrong password: %d, want 401", status)
	}
	if status := server.login(t, "ADMIN", legacyPassword); status != http.StatusOK {
		t.Fatalf("login with the username in another case: %d, want 200", status)
	}
	if status, body := server.do(t, http.MethodGet, protectedPath, ""); status != http.StatusOK || body != "7d1f6c2e-3b4a-4c5d-8e9f-0a1b2c3d4e5f" {
		t.Fatalf("protected route with a session: %d %q", status, body)
	}
	status, body := server.do(t, http.MethodGet, "/auth/me", "")
	var identity auth.IdentityResponse
	if err := json.Unmarshal([]byte(body), &identity); status != http.StatusOK || err != nil || identity.Provider != "password" || identity.Username != "admin" {
		t.Fatalf("/auth/me = %d %s", status, body)
	}
	if hash := storedHash(t, clientset); hash != legacyDefaultHash {
		t.Fatalf("a hash on the default parameters was rewritten: %s", hash)
	}

	if status, _ := server.do(t, http.MethodPost, "/auth/password/logout", ""); status != http.StatusNoContent {
		t.Fatalf("logout: %d, want 204", status)
	}
	if status, _ := server.do(t, http.MethodGet, "/auth/me", ""); status != http.StatusUnauthorized {
		t.Fatalf("/auth/me after logout: %d, want 401", status)
	}
}

func TestPasswordLoginRehashesAHashOnOtherParameters(t *testing.T) {
	clientset := fake.NewClientset(adminSecret(legacyCheapHash))
	server := startPasswordServer(t, clientset)

	if status := server.login(t, "admin", legacyPassword); status != http.StatusOK {
		t.Fatalf("login with the cheap legacy hash: %d, want 200", status)
	}
	if hash := storedHash(t, clientset); !strings.HasPrefix(hash, defaultHashPrefix) {
		t.Fatalf("hash after login = %s, want the default parameters", hash)
	}
	if status := server.login(t, "admin", legacyPassword); status != http.StatusOK {
		t.Fatalf("login with the rehashed password: %d, want 200", status)
	}
}

func TestInfoNamesThePasswordLogin(t *testing.T) {
	server := startPasswordServer(t, fake.NewClientset())

	status, body := server.do(t, http.MethodGet, "/auth/info", "")
	if status != http.StatusOK || strings.TrimSpace(body) != `{"passwordEnabled":true,"oidcEnabled":false,"oidcAvailable":false}` {
		t.Fatalf("/auth/info = %d %s", status, body)
	}
}

func TestEnsureAdminCreatesTheAdminOnce(t *testing.T) {
	clientset := fake.NewClientset()
	users := newTestUsers(t, clientset)

	created, err := EnsureAdmin(t.Context(), users, "admin", adminSecretName)
	if err != nil || !created {
		t.Fatalf("EnsureAdmin on an empty namespace = %v, %v", created, err)
	}
	secret, err := clientset.CoreV1().Secrets(testNamespace).Get(t.Context(), adminSecretName, metav1.GetOptions{})
	if err != nil {
		t.Fatalf("admin Secret: %v", err)
	}
	server := startPasswordServer(t, clientset)
	if status := server.login(t, "admin", string(secret.Data["PASSWORD"])); status != http.StatusOK {
		t.Fatalf("login with the generated password: %d, want 200", status)
	}

	if created, err := EnsureAdmin(t.Context(), users, "other", "other-secret"); err != nil || created {
		t.Fatalf("EnsureAdmin with a user present = %v, %v, want no new admin", created, err)
	}
}

func TestNewRefusesMissingOptions(t *testing.T) {
	testCases := map[string]*Options{
		"no options":          nil,
		"password, no users":  {PasswordEnabled: true, EncryptionKey: testEncryptionKey()},
		"password, short key": {PasswordEnabled: true, Users: newTestUsers(t, fake.NewClientset()), EncryptionKey: []byte("short")},
	}
	for name, options := range testCases {
		t.Run(name, func(t *testing.T) {
			if _, err := New(options); err == nil {
				t.Fatal("New succeeded")
			}
		})
	}
}
