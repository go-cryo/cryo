package restic

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/go-cryo/cryo/internal/model"
)

// useFakeRestic puts testdata/restic first on PATH.
func useFakeRestic(t *testing.T) {
	t.Helper()
	directory, err := filepath.Abs("testdata")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", directory+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func TestProbe(t *testing.T) {
	useFakeRestic(t)
	tests := []struct {
		repositoryURL string
		want          ProbeResult
		wantError     bool
	}{
		{"s3:https://bucket.example.com/data", ProbeReady, false},
		{"missing", ProbeMissing, false},
		{"wrong-password", ProbeWrongPassword, false},
		{"unreachable", "", true},
	}
	for _, test := range tests {
		t.Run(test.repositoryURL, func(t *testing.T) {
			repository := &model.ResticRepository{Credentials: map[string]string{"RESTIC_REPOSITORY": test.repositoryURL}}
			got, err := New().Probe(context.Background(), repository)
			if got != test.want || (err != nil) != test.wantError {
				t.Fatalf("Probe = %q, %v; want %q, error %v", got, err, test.want, test.wantError)
			}
			if test.wantError && !strings.Contains(err.Error(), "connection refused") {
				t.Errorf("error %q lacks restic's stderr", err)
			}
		})
	}
}

func TestProbeReadsTheConfigInsteadOfCheckingTheRepository(t *testing.T) {
	useFakeRestic(t)
	argumentsFile := filepath.Join(t.TempDir(), "arguments")
	repository := &model.ResticRepository{Credentials: map[string]string{"FAKE_RESTIC_ARGUMENTS": argumentsFile}}

	if _, err := New().Probe(context.Background(), repository); err != nil {
		t.Fatalf("Probe: %v", err)
	}
	arguments, err := os.ReadFile(argumentsFile) //nolint:gosec // G304: the test's own temp file
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Fields(string(arguments)); strings.Join(got, " ") != "cat config --no-lock" {
		t.Errorf("restic ran with %v, want cat config --no-lock", got)
	}
}

func TestBrowsePassesTheSnapshotIDAfterTheEndOfFlags(t *testing.T) {
	useFakeRestic(t)
	argumentsFile := filepath.Join(t.TempDir(), "arguments")
	repository := &model.ResticRepository{Credentials: map[string]string{"FAKE_RESTIC_ARGUMENTS": argumentsFile}}

	if _, err := New().Browse(context.Background(), repository, "--password-command=touch /tmp/pwned", "data/../logs"); err != nil {
		t.Fatalf("Browse: %v", err)
	}
	arguments, err := os.ReadFile(argumentsFile) //nolint:gosec // G304: the test's own temp file
	if err != nil {
		t.Fatal(err)
	}
	// the cleaned directory after the ID, so restic lists that folder only, not the whole snapshot
	if got := strings.Split(strings.TrimSpace(string(arguments)), "\n"); strings.Join(got, "|") != "ls|--json|--no-lock|--|--password-command=touch /tmp/pwned|/logs" {
		t.Errorf("restic ran with %q, want the snapshot ID and the directory after --", got)
	}
}
