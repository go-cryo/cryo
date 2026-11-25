package restic

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/go-cryo/cryo/internal/model"
	wideevent "github.com/govengers/wide-event-logger"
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
			got, err := New(nil).Probe(context.Background(), repository)
			if got != test.want || (err != nil) != test.wantError {
				t.Fatalf("Probe = %q, %v; want %q, error %v", got, err, test.want, test.wantError)
			}
			// The text users read: restic's own stderr travels in the message, nothing to branch on.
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

	if _, err := New(nil).Probe(context.Background(), repository); err != nil {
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

	if _, err := New(nil).Browse(context.Background(), repository, "--password-command=touch /tmp/pwned", "data/../logs"); err != nil {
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

func TestFailuresCarryTheConditionResticReported(t *testing.T) {
	useFakeRestic(t)
	tests := []struct {
		repositoryURL string
		want          error
	}{
		{"missing", ErrRepositoryMissing},
		{"wrong-password", ErrWrongPassword},
		{"unknown-snapshot", ErrSnapshotNotFound},
		{"unknown-full-snapshot", ErrSnapshotNotFound},
		{"unloadable-snapshot", nil},
		{"unreachable", nil},
	}
	for _, test := range tests {
		t.Run(test.repositoryURL, func(t *testing.T) {
			repository := &model.ResticRepository{Credentials: map[string]string{"RESTIC_REPOSITORY": test.repositoryURL}}
			_, snapshotsError := New(nil).Snapshots(context.Background(), repository)
			_, browseError := New(nil).Browse(context.Background(), repository, "deadbeef", "/")
			for _, err := range []error{snapshotsError, browseError} {
				// The text users read: the message carries restic's stderr; the conditions are checked below.
				if err == nil || !strings.Contains(err.Error(), "stderr:") {
					t.Fatalf("error %v, want one with restic's stderr", err)
				}
				for _, condition := range []error{ErrRepositoryMissing, ErrWrongPassword, ErrSnapshotNotFound} {
					want := test.want != nil && errors.Is(condition, test.want)
					if errors.Is(err, condition) != want {
						t.Errorf("%v: errors.Is(%v) = %v, want %v", err, condition, !want, want)
					}
				}
			}
		})
	}
}

func TestCommandsAreRecordedOnTheWideEvent(t *testing.T) {
	useFakeRestic(t)
	event := wideevent.Begin(nil, "test")
	ctx := wideevent.NewContext(context.Background(), event)
	repository := &model.ResticRepository{Namespace: "ops", Name: "nightly", Credentials: map[string]string{"RESTIC_REPOSITORY": "missing"}}

	if _, err := New(nil).Probe(ctx, repository); err != nil {
		t.Fatalf("Probe: %v", err)
	}
	repository.Credentials["RESTIC_REPOSITORY"] = "s3:https://bucket.example.com/data"
	if err := New(nil).Init(ctx, repository); err != nil {
		t.Fatalf("Init: %v", err)
	}

	fields := event.FieldsMap()["restic"].(map[string]any)
	if fields["repository"] != "ops/nightly" {
		t.Errorf("restic.repository = %v, want ops/nightly", fields["repository"])
	}
	for command, exitCode := range map[string]int{"cat": 10, "init": 0} {
		recorded, _ := fields[command].(map[string]any)
		if recorded["exit_code"] != exitCode {
			t.Errorf("restic.%s.exit_code = %v, want %d", command, recorded["exit_code"], exitCode)
		}
		if _, timed := recorded["duration"].(time.Duration); !timed {
			t.Errorf("restic.%s.duration = %v, want a duration", command, recorded["duration"])
		}
	}
	if strings.Contains(fmt.Sprint(event.Fields()), "bucket.example.com") {
		t.Errorf("the wide event carries the repository URL: %v", event.Fields())
	}
}
