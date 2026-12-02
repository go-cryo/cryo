// Package restic runs the restic CLI against a repository: init, check, snapshot listing and browsing.
package restic

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/go-cryo/cryo/internal/model"
	wideevent "github.com/govengers/wide-event-logger"
)

// InheritedVariables are the variables of the controller's own environment restic still sees: where to
// find binaries and the cache, temporary files, CA certificates and proxies. Everything else, AWS_* above
// all, comes from the repository only.
func InheritedVariables() []string {
	return []string{
		"PATH", "HOME", "TMPDIR", "XDG_CACHE_HOME", "RESTIC_CACHE_DIR",
		"SSL_CERT_FILE", "SSL_CERT_DIR",
		"HTTP_PROXY", "HTTPS_PROXY", "NO_PROXY", "http_proxy", "https_proxy", "no_proxy",
	}
}

// Options configures a Client.
type Options struct {
	// Environment is the NAME=value pairs of the InheritedVariables the controller has set. The restic
	// binary itself is looked up on the controller's PATH.
	Environment []string
}

// Client runs restic commands.
type Client struct {
	environment []string
}

// New builds a client from options; nil options run restic with the repository's variables only.
func New(options *Options) *Client {
	if options == nil {
		return &Client{}
	}
	return &Client{environment: slices.Clone(options.Environment)}
}

// ProbeResult is what restic found when it opened a repository.
type ProbeResult string

const (
	ProbeReady         ProbeResult = "ready"          // the repository exists and the password opens it
	ProbeMissing       ProbeResult = "missing"        // nothing at the URL: restic init creates it
	ProbeWrongPassword ProbeResult = "wrong_password" // a repository exists, but not for this password
)

// restic's exit codes for a repository it cannot open.
const (
	exitCodeRepositoryMissing = 10
	exitCodeWrongPassword     = 12
)

// The failures of a restic command that callers branch on; the error wraps the command's own error with
// restic's stderr too.
var (
	ErrRepositoryMissing = errors.New("no restic repository at the URL")
	ErrWrongPassword     = errors.New("the password does not open the restic repository")
	ErrSnapshotNotFound  = errors.New("no snapshot with that ID")
)

// failure wraps a failed command's error with the condition restic reported: exit code 10 or 12, or an
// unknown snapshot ID, which restic answers with exit code 1 and "no matching ID found" for a prefix, or
// "failed to load snapshot" with the backend's not-found error for a full ID.
func failure(err error, stderr string) error {
	var exitError *exec.ExitError
	var condition error
	switch {
	case !errors.As(err, &exitError):
	case exitError.ExitCode() == exitCodeRepositoryMissing:
		condition = ErrRepositoryMissing
	case exitError.ExitCode() == exitCodeWrongPassword:
		condition = ErrWrongPassword
	case strings.Contains(stderr, "no matching ID found"), unknownFullSnapshotID(stderr):
		condition = ErrSnapshotNotFound
	}
	stderr = strings.TrimSpace(stderr)
	if condition == nil {
		return fmt.Errorf("%w; stderr: %s", err, stderr)
	}
	return fmt.Errorf("%w: %w; stderr: %s", condition, err, stderr)
}

// unknownFullSnapshotID tells a full snapshot ID whose file the backend does not have from a snapshot
// restic could not load for another reason, such as an unreachable backend.
func unknownFullSnapshotID(stderr string) bool {
	if !strings.Contains(stderr, "failed to load snapshot") {
		return false
	}
	// The not-found wording of the local and SFTP backends, S3, and the REST server's status
	for _, notFound := range []string{"no such file or directory", "does not exist", "404"} {
		if strings.Contains(stderr, notFound) {
			return true
		}
	}
	return false
}

// Probe opens the repository with restic cat config: it reads one small file, so time and memory stay
// constant whatever the repository's size, unlike restic check. An error means restic could not tell,
// such as an unreachable backend.
func (c *Client) Probe(ctx context.Context, repository *model.ResticRepository) (ProbeResult, error) {
	_, err := c.run(ctx, repository, "cat", "config", "--no-lock")
	var exitError *exec.ExitError
	switch {
	case err == nil:
		return ProbeReady, nil
	case errors.As(err, &exitError) && exitError.ExitCode() == exitCodeRepositoryMissing:
		return ProbeMissing, nil
	case errors.As(err, &exitError) && exitError.ExitCode() == exitCodeWrongPassword:
		return ProbeWrongPassword, nil
	default:
		return "", fmt.Errorf("restic cat config: %w", err)
	}
}

func (c *Client) Init(ctx context.Context, repository *model.ResticRepository) error {
	if _, err := c.run(ctx, repository, "init"); err != nil {
		return fmt.Errorf("restic init: %w", err)
	}
	return nil
}

// Check runs restic check. A failed check is a status, not an error. It reads the whole index, so its
// memory grows with the repository: run it on request only, never for every repository.
func (c *Client) Check(ctx context.Context, repository *model.ResticRepository) (*model.RepositoryStatus, error) {
	if _, err := c.run(ctx, repository, "check", "--no-lock"); err != nil {
		return &model.RepositoryStatus{OK: false, Message: err.Error()}, nil //nolint:nilerr // a failed check is the answer, not an error
	}
	return &model.RepositoryStatus{OK: true}, nil
}

func (c *Client) Snapshots(ctx context.Context, repository *model.ResticRepository) ([]*model.Snapshot, error) {
	output, err := c.run(ctx, repository, "snapshots", "--json", "--no-lock")
	if err != nil {
		return nil, fmt.Errorf("restic snapshots: %w", err)
	}
	var snapshots []*model.Snapshot
	if err := json.Unmarshal(output, &snapshots); err != nil {
		return nil, fmt.Errorf("parsing restic snapshots output: %w", err)
	}
	return snapshots, nil
}

// Browse lists the direct children of directory in a snapshot. restic ls with a directory and without
// --recursive descends only along that path and lists the directory and its direct children, so a
// folder costs its own path, not the whole snapshot; the directory itself is dropped here.
func (c *Client) Browse(ctx context.Context, repository *model.ResticRepository, snapshotID, directory string) (*model.SnapshotDirectory, error) {
	directory = cleanDirectory(directory)
	// "--": an ID like --password-command=... must not become a flag; the directory is absolute after it
	command := c.command(ctx, repository, "ls", "--json", "--no-lock", "--", snapshotID, directory)
	var stderr bytes.Buffer
	command.Stderr = &stderr
	stdout, err := command.StdoutPipe()
	if err != nil {
		return nil, fmt.Errorf("creating stdout pipe: %w", err)
	}
	if err := command.Start(); err != nil {
		return nil, fmt.Errorf("starting restic ls: %w", err)
	}
	started := time.Now()
	listing, scanError := directChildren(stdout, directory)
	_, _ = io.Copy(io.Discard, stdout) // a reader that stopped early must not leave restic blocked on a full pipe
	err = command.Wait()
	record(ctx, repository, "ls", started, err)
	if listing.skipped > 0 { // a restic whose ls output changed shows a partial folder, and this says why
		wideevent.FromContext(ctx).Int("restic.ls.skipped_lines", listing.skipped).Err("restic.ls.parse_error", listing.parseError)
	}
	if err != nil {
		return nil, fmt.Errorf("restic ls: %w", failure(err, stderr.String()))
	}
	if scanError != nil {
		return nil, fmt.Errorf("reading restic ls output: %w", scanError)
	}
	return &model.SnapshotDirectory{SnapshotID: snapshotID, Path: directory, Entries: listing.entries}, nil
}

// cleanDirectory makes directory an absolute, clean path; empty means the root.
func cleanDirectory(directory string) string {
	if directory == "" {
		return "/"
	}
	directory = path.Clean(directory)
	if !strings.HasPrefix(directory, "/") {
		directory = "/" + directory
	}
	return directory
}

// lsListing is what directChildren read: the entries, and how many lines it skipped for not parsing,
// with the first such error.
type lsListing struct {
	entries    []*model.SnapshotEntry
	skipped    int
	parseError error
}

// directChildren reads restic ls JSON lines and keeps the nodes directly below directory, once each.
// The first line describes the snapshot and lines that do not parse are skipped, counted in the listing.
func directChildren(output io.Reader, directory string) (*lsListing, error) {
	seen := make(map[string]bool)
	listing := &lsListing{}
	scanner := bufio.NewScanner(output)
	firstLine := true
	for scanner.Scan() {
		if firstLine {
			firstLine = false
			continue
		}
		var entry model.SnapshotEntry
		if err := json.Unmarshal(scanner.Bytes(), &entry); err != nil {
			listing.skipped++
			listing.parseError = cmp.Or(listing.parseError, err)
			continue
		}
		if path.Dir(entry.Path) != directory || seen[entry.Path] {
			continue
		}
		seen[entry.Path] = true
		listing.entries = append(listing.entries, &entry)
	}
	return listing, scanner.Err()
}

// run executes restic and returns its stdout; a failure carries restic's stderr.
func (c *Client) run(ctx context.Context, repository *model.ResticRepository, arguments ...string) ([]byte, error) {
	command := c.command(ctx, repository, arguments...)
	var stdout, stderr bytes.Buffer
	command.Stdout = &stdout
	command.Stderr = &stderr
	started := time.Now()
	err := command.Run()
	record(ctx, repository, arguments[0], started, err)
	if err != nil {
		return nil, failure(err, stderr.String())
	}
	return stdout.Bytes(), nil
}

func (c *Client) command(ctx context.Context, repository *model.ResticRepository, arguments ...string) *exec.Cmd {
	command := exec.CommandContext(ctx, "restic", arguments...) //nolint:gosec // G204: no shell; fixed subcommands and flags, a snapshot ID only after "--"
	command.Env = c.environmentOf(repository)
	return command
}

// environmentOf is the inherited variables plus the repository's credentials.
func (c *Client) environmentOf(repository *model.ResticRepository) []string {
	variables := slices.Grow(slices.Clone(c.environment), len(repository.Credentials))
	for name, value := range repository.Credentials {
		variables = append(variables, name+"="+value)
	}
	return variables
}

// record notes one restic command on the wide event of the unit of work (LOG-004): the repository, and
// per command (init, cat, check, snapshots, ls) how long it ran and its exit code, 0 on success and -1
// for a restic that did not start or was killed. The caller records the error itself.
func record(ctx context.Context, repository *model.ResticRepository, command string, started time.Time, err error) {
	exitCode := 0
	var exitError *exec.ExitError
	switch {
	case errors.As(err, &exitError):
		exitCode = exitError.ExitCode()
	case err != nil:
		exitCode = -1
	}
	wideevent.FromContext(ctx).
		String("restic.repository", repository.Namespace+"/"+repository.Name).
		Duration("restic."+command+".duration", time.Since(started)).
		Int("restic."+command+".exit_code", exitCode)
}
