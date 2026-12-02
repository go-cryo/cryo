//go:build e2e

package e2e

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"syscall"
	"time"
)

const (
	// controllerBinaryVariable names the controller binary under test; `just e2e-build` writes the default.
	controllerBinaryVariable = "CRYO_E2E_CONTROLLER"
	defaultControllerBinary  = "../../sandbox/e2e-build/controller"
	readyTimeout             = 90 * time.Second
	// stopTimeout covers the controller's drain (5 s) and the socket close before it is killed.
	stopTimeout = 30 * time.Second
)

// controllerProcess is the built controller binary running against the KIND cluster.
type controllerProcess struct {
	command *exec.Cmd
	exited  chan error
	url     string
	logPath string
}

// startController starts the controller binary for namespace with the auth variables in authEnvironment
// and waits until /api/ready answers 200. Its output goes to a log file next to the binary.
func startController(ctx context.Context, name, namespace string, authEnvironment ...string) (*controllerProcess, error) {
	binary, err := filepath.Abs(environmentOrDefault(controllerBinaryVariable, defaultControllerBinary))
	if err != nil {
		return nil, err
	}
	if _, err := os.Stat(binary); err != nil {
		return nil, fmt.Errorf("controller binary %s: %w (run `just e2e-build`)", binary, err)
	}
	port, err := freePort(ctx)
	if err != nil {
		return nil, err
	}
	metricsPort, err := freePort(ctx)
	if err != nil {
		return nil, err
	}
	logPath := filepath.Join(filepath.Dir(binary), "controller-"+name+".log")
	logFile, err := os.Create(logPath) //nolint:gosec // G304: the suite's own log file next to the binary
	if err != nil {
		return nil, err
	}
	defer logFile.Close() // the child holds its own descriptor

	command := exec.CommandContext(ctx, binary)
	command.Cancel = func() error { return command.Process.Signal(syscall.SIGTERM) } // drain, not kill
	command.Dir = filepath.Dir(binary)                                               // not the repository root, so no developer .env reaches the controller
	command.Stdout = logFile
	command.Stderr = logFile
	command.Env = append([]string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + os.Getenv("HOME"),
		"TMPDIR=" + os.TempDir(),
		"KUBECONFIG_PATH=" + kubeconfigPath(),
		"TARGET_NAMESPACE=" + namespace,
		"PORT=" + strconv.Itoa(port),
		"METRICS_PORT=" + strconv.Itoa(metricsPort),
		// DEV drops the Secure flag of the session cookie: the cookie jar sends no Secure cookie over http.
		"DEV=true",
		"PSQL_BACKUP_IMAGE=" + psqlImage(),
		"S3_BACKUP_IMAGE=" + s3Image(),
		"PVC_BACKUP_IMAGE=" + pvcImage(),
	}, authEnvironment...)
	if coverageDirectory := os.Getenv("GOCOVERDIR"); coverageDirectory != "" {
		command.Env = append(command.Env, "GOCOVERDIR="+coverageDirectory)
	}
	if err := command.Start(); err != nil {
		return nil, fmt.Errorf("start %s: %w", binary, err)
	}
	process := &controllerProcess{
		command: command,
		exited:  make(chan error, 1),
		url:     "http://127.0.0.1:" + strconv.Itoa(port),
		logPath: logPath,
	}
	go func() { process.exited <- command.Wait() }()
	if err := process.waitReady(ctx); err != nil {
		_ = process.stop() // the readiness error is the one to report; stop's names the same log
		return nil, err
	}
	return process, nil
}

// waitReady polls /api/ready until it answers 200, the process exits or readyTimeout passes.
func (p *controllerProcess) waitReady(ctx context.Context) error {
	deadline := time.Now().Add(readyTimeout)
	for time.Now().Before(deadline) {
		select {
		case err := <-p.exited:
			p.exited <- err
			return fmt.Errorf("controller exited before it was ready: %w (log: %s)", err, p.logPath)
		case <-time.After(500 * time.Millisecond):
		}
		request, err := http.NewRequestWithContext(ctx, http.MethodGet, p.url+"/api/ready", nil)
		if err != nil {
			return err
		}
		response, err := newClient(nil).Do(request)
		if err != nil {
			continue
		}
		_ = response.Body.Close() // nothing is read from the probe's body
		if response.StatusCode == http.StatusOK {
			return nil
		}
	}
	return fmt.Errorf("controller not ready after %s (log: %s)", readyTimeout, p.logPath)
}

// stop sends SIGTERM and waits for the drain; the coverage data is written on a clean exit only.
func (p *controllerProcess) stop() error {
	if err := p.command.Process.Signal(syscall.SIGTERM); err != nil && !errors.Is(err, os.ErrProcessDone) {
		return err
	}
	select {
	case err := <-p.exited:
		p.exited <- err
		if err != nil {
			return fmt.Errorf("controller exit: %w (log: %s)", err, p.logPath)
		}
		return nil
	case <-time.After(stopTimeout):
		_ = p.command.Process.Kill() // the error below reports the stop; a failed kill leaves nothing to do
		return fmt.Errorf("controller did not stop within %s (log: %s)", stopTimeout, p.logPath)
	}
}

// freePort asks the kernel for a free TCP port on the loopback interface.
func freePort(ctx context.Context) (int, error) {
	listener, err := (&net.ListenConfig{}).Listen(ctx, "tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer listener.Close()
	return listener.Addr().(*net.TCPAddr).Port, nil
}

func psqlImage() string {
	return environmentOrDefault("CRYO_PSQL_IMAGE", "localhost:5001/cryo-psql:test")
}

func s3Image() string { return environmentOrDefault("CRYO_S3_IMAGE", "localhost:5001/cryo-s3:test") }

func pvcImage() string { return environmentOrDefault("CRYO_PVC_IMAGE", "localhost:5001/cryo-pvc:test") }

// kubeconfigPath is the first file of KUBECONFIG, else ~/.kube/config.
func kubeconfigPath() string {
	if paths := filepath.SplitList(os.Getenv("KUBECONFIG")); len(paths) > 0 && paths[0] != "" {
		return paths[0]
	}
	home, _ := os.UserHomeDir() // without a home the path is relative, and the controller names the missing file
	return filepath.Join(home, ".kube", "config")
}
