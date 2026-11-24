//go:build e2e

package e2e

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/govengers/livewire"

	"github.com/go-cryo/cryo/internal/controller"
)

// TestE2E_AnonymousModeBoot starts a second controller with both logins off, as deployments behind a
// port-forward or a proxy's own auth run it: every request acts as the anonymous operator.
func TestE2E_AnonymousModeBoot(t *testing.T) {
	namespace := "cryo-e2e-anon-" + uuid.NewString()[:8]
	if err := createNamespace(t.Context(), namespace); err != nil {
		t.Fatalf("creating namespace %s: %v", namespace, err)
	}
	t.Cleanup(func() { deleteNamespace(context.Background(), namespace) }) // t.Context() ends before the cleanups
	// Without cancel: t.Context() ends before the cleanup, whose stop drains the controller.
	anonymous, err := startController(context.WithoutCancel(t.Context()), "anonymous", namespace)
	if err != nil {
		t.Fatalf("starting the controller without logins: %v", err)
	}
	t.Cleanup(func() {
		if err := anonymous.stop(); err != nil {
			t.Errorf("stopping the anonymous controller: %v", err)
		}
	})
	client := &http.Client{Transport: idempotentWrites{next: http.DefaultTransport}} // no cookie jar: no session

	_, info := get(t, client, anonymous.url+"/auth/info")
	var logins struct {
		PasswordEnabled bool `json:"passwordEnabled"`
		OIDCEnabled     bool `json:"oidcEnabled"`
	}
	if err := json.Unmarshal(info, &logins); err != nil || logins.PasswordEnabled || logins.OIDCEnabled {
		t.Fatalf("expected both logins off, got %s (%v)", info, err)
	}
	if provider := identityProvider(t, client, anonymous.url); provider != "anonymous" {
		t.Fatalf("expected the anonymous identity, got provider %q", provider)
	}

	host := controller.CreateHostPayload{Name: "e2e-anonymous-host", Namespace: namespace, BaseURL: "s3:http://rustfs:9000/cryo-repo"}
	if status, answer := post(t, client, anonymous.url+"/api/v1/hosts", host); status != http.StatusCreated {
		t.Fatalf("expected the anonymous operator to create a host (201), got %d: %s", status, answer)
	}

	// The socket serves the anonymous operator too, without a cookie.
	socket := dialSocket(t, client, anonymous.url)
	if err := socket.WriteJSON(livewire.RequestFrame{ID: "hosts", Operation: livewire.OperationQuery, Target: "hosts"}); err != nil {
		t.Fatalf("querying hosts on the socket: %v", err)
	}
	answer := readFrame(t, socket, 10*time.Second)
	var hosts livewire.ListResponse[controller.HostItem]
	if err := json.Unmarshal(answer.Payload, &hosts); err != nil || !answer.OK {
		t.Fatalf("socket answered %d %+v (%v), want the hosts", answer.Status, answer.Error, err)
	}
	if len(hosts.Items) != 1 || hosts.Items[0].Name != host.Name {
		t.Fatalf("socket listed %+v, want only %s", hosts.Items, host.Name)
	}
}
