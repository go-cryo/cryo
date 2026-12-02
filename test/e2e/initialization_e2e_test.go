//go:build e2e

package e2e

import (
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/go-cryo/cryo/internal/controller"
	"github.com/go-cryo/cryo/internal/model"
	"github.com/govengers/livewire"
)

// A repository restic cannot create (a local path the controller may not write) reads as failed with
// restic's error and its next attempt, and its snapshot read answers conflict, not in_progress.
func TestE2E_RepositoryWhoseInitializationFailsSaysSo(t *testing.T) {
	call(t, http.MethodPost, serverURL+"/api/v1/hosts", controller.CreateHostPayload{
		Name: "e2e-nonwritable", Namespace: testNamespace, BaseURL: "/nonwritable",
	}, http.StatusCreated)
	defer deleteResource(t, "hosts", testNamespace, "e2e-nonwritable")
	// Hosts and repositories are Secrets of one namespace: the repository needs a name of its own
	createRepository(t, "e2e-nonwritable-repo", "e2e-nonwritable", "repository")
	defer deleteResource(t, "repositories", testNamespace, "e2e-nonwritable-repo")
	repositoryURL := fmt.Sprintf("%s/api/v1/repositories/%s/e2e-nonwritable-repo", serverURL, testNamespace)

	var repository controller.ResticRepositoryItem
	deadline := time.Now().Add(90 * time.Second)
	for {
		decodeJSON(t, call(t, http.MethodGet, repositoryURL, nil, http.StatusOK), &repository)
		if repository.Initialization.State == model.InitializationFailed {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("initialization %+v, want failed", repository.Initialization)
		}
		time.Sleep(time.Second)
	}
	if state := repository.Initialization; state.LastError == "" || state.LastAttempt == nil || state.NextAttempt == nil {
		t.Errorf("failed initialization %+v, want its error, last and next attempt", state)
	}

	t.Logf("lastError: %s", repository.Initialization.LastError)

	var refusal livewire.ErrorBody
	decodeJSON(t, call(t, http.MethodGet, repositoryURL+"/snapshots", nil, http.StatusConflict), &refusal)
	if refusal.Code != livewire.CodeConflict {
		t.Errorf("snapshots of the failed repository answered %q, want conflict", refusal.Code)
	}
}
