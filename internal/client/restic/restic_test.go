package restic

import (
	"slices"
	"strings"
	"testing"

	"github.com/go-cryo/cryo/internal/model"
)

func TestCleanDirectory(t *testing.T) {
	for input, want := range map[string]string{"": "/", "/": "/", "data": "/data", "/data/../etc/": "/etc"} {
		if got := cleanDirectory(input); got != want {
			t.Errorf("cleanDirectory(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestDirectChildrenKeepsOnlyTheDirectChildrenOnce(t *testing.T) {
	output := strings.Join([]string{
		`{"time":"2026-11-24T10:00:00Z","tree":"abc","paths":["/data"]}`,
		`{"name":"data","type":"dir","path":"/data"}`,
		`{"name":"a.txt","type":"file","path":"/data/a.txt","size":3}`,
		`{"name":"sub","type":"dir","path":"/data/sub"}`,
		`{"name":"deep.txt","type":"file","path":"/data/sub/deep.txt"}`,
		`not json`,
		`{"name":"a.txt","type":"file","path":"/data/a.txt","size":3}`,
	}, "\n")

	entries, err := directChildren(strings.NewReader(output), "/data")
	if err != nil {
		t.Fatalf("directChildren: %v", err)
	}
	paths := make([]string, 0, len(entries))
	for _, entry := range entries {
		paths = append(paths, entry.Path)
	}
	if !slices.Equal(paths, []string{"/data/a.txt", "/data/sub"}) {
		t.Errorf("paths = %v, want [/data/a.txt /data/sub]", paths)
	}
	if entries[0].Size != 3 || entries[0].Type != "file" {
		t.Errorf("first entry = %+v, want a 3 byte file", entries[0])
	}
}

func TestEnvironmentCarriesTheRepositoryButNotTheControllerCredentials(t *testing.T) {
	t.Setenv("AWS_ACCESS_KEY_ID", "controller-key")
	t.Setenv("SMTP_PASSWORD", "controller-secret")
	t.Setenv("HOME", "/home/cryo")

	variables := environment(&model.ResticRepository{Credentials: map[string]string{
		"RESTIC_REPOSITORY": "s3:https://bucket.example.com/data",
		"AWS_ACCESS_KEY_ID": "repository-key",
	}})

	for _, want := range []string{"HOME=/home/cryo", "RESTIC_REPOSITORY=s3:https://bucket.example.com/data", "AWS_ACCESS_KEY_ID=repository-key"} {
		if !slices.Contains(variables, want) {
			t.Errorf("environment lacks %s: %v", want, variables)
		}
	}
	for _, leaked := range []string{"AWS_ACCESS_KEY_ID=controller-key", "SMTP_PASSWORD=controller-secret"} {
		if slices.Contains(variables, leaked) {
			t.Errorf("environment leaks %s", leaked)
		}
	}
}
