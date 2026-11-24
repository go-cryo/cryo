//go:build e2e

package e2e

import (
	"context"
	"fmt"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/go-cryo/cryo/internal/authentication"
	"github.com/go-cryo/cryo/internal/client/restic"
	"github.com/go-cryo/cryo/internal/client/workload"
	"github.com/go-cryo/cryo/internal/controller"
	"github.com/go-cryo/cryo/internal/livewireadapter"
	"github.com/go-cryo/cryo/internal/repository"
	"github.com/go-cryo/cryo/internal/server"
	"github.com/go-cryo/cryo/internal/service"
	"github.com/govengers/livewire"
	"github.com/govengers/telemetry/health"
	wideevent "github.com/govengers/wide-event-logger"
	"github.com/prometheus/client_golang/prometheus"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/tools/clientcmd"
)

const (
	adminSecretName   = "cryo-admin-credentials"
	sessionSecretName = "cryo-session-keys"
	adminUsername     = "admin"
)

var (
	testNamespace      string
	clientSet          kubernetes.Interface
	dynamicClient      dynamic.Interface
	hosts              *repository.HostRepository
	resticRepositories *repository.ResticRepositoryRepository
	backupJobs         *repository.BackupJobRepository
	settingsRepository *repository.SettingsRepository
	backupRuns         *repository.BackupRunRepository
	sched              *service.ScheduleService
	serverURL          string
	testHTTPServer     *httptest.Server
	// authClient carries the admin session cookie. The e2e suite runs with
	// BasicAuth enabled, so every protected API call goes through it.
	authClient *http.Client
)

func TestMain(m *testing.M) {
	kubeconfig := os.Getenv("KUBECONFIG")
	if kubeconfig == "" {
		home, _ := os.UserHomeDir()
		kubeconfig = home + "/.kube/config"
	}

	config, err := clientcmd.BuildConfigFromFlags("", kubeconfig)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Failed to build kubeconfig: %v\n", err)
		os.Exit(1)
	}

	cs, err := kubernetes.NewForConfig(config)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Failed to create clientset: %v\n", err)
		os.Exit(1)
	}
	clientSet = cs

	dynClient, err := dynamic.NewForConfig(config)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Failed to create dynamic client: %v\n", err)
		os.Exit(1)
	}
	dynamicClient = dynClient

	testNamespace = fmt.Sprintf("cryo-e2e-%d", rand.Intn(10000))
	ctx := context.Background()

	ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: testNamespace}}
	_, err = clientSet.CoreV1().Namespaces().Create(ctx, ns, metav1.CreateOptions{})
	if err != nil {
		fmt.Fprintf(os.Stderr, "Failed to create namespace %s: %v\n", testNamespace, err)
		os.Exit(1)
	}

	// Deploy test infrastructure (RustFS, PostgreSQL, test PVC)
	if err := deployTestInfrastructure(ctx); err != nil {
		fmt.Fprintf(os.Stderr, "Failed to deploy test infrastructure: %v\n", err)
		clientSet.CoreV1().Namespaces().Delete(ctx, testNamespace, metav1.DeleteOptions{})
		os.Exit(1)
	}

	// Create providers
	hosts, err = repository.NewHostRepository(&repository.HostRepositoryOptions{ClientSet: cs, Namespace: testNamespace})
	if err != nil {
		fatal(ctx, "Failed to create host repository: %v\n", err)
	}
	resticRepositories, err = repository.NewResticRepositoryRepository(&repository.ResticRepositoryRepositoryOptions{
		ClientSet: cs,
		Namespace: testNamespace,
		Hosts:     hosts,
	})
	if err != nil {
		fatal(ctx, "Failed to create restic repository repository: %v\n", err)
	}
	backupJobs, err = repository.NewBackupJobRepository(&repository.BackupJobRepositoryOptions{ClientSet: cs, Namespace: testNamespace})
	if err != nil {
		fatal(ctx, "Failed to create backup job repository: %v\n", err)
	}
	settingsRepository, err = repository.NewSettingsRepository(&repository.SettingsRepositoryOptions{ClientSet: cs, Namespace: testNamespace})
	if err != nil {
		fatal(ctx, "Failed to create settings repository: %v\n", err)
	}

	// Get backup images from env (set by CI or developer)
	psqlImage := envOrDefault("CRYO_PSQL_IMAGE", "localhost:5001/cryo-psql:test")
	s3Image := envOrDefault("CRYO_S3_IMAGE", "localhost:5001/cryo-s3:test")
	pvcImage := envOrDefault("CRYO_PVC_IMAGE", "localhost:5001/cryo-pvc:test")

	// Create executor components
	backupRuns, err = repository.NewBackupRunRepository(&repository.BackupRunRepositoryOptions{ClientSet: cs})
	if err != nil {
		fatal(ctx, "Failed to create backup run repository: %v\n", err)
	}
	workloads, err := workload.New(&workload.Options{ClientSet: cs, DynamicClient: dynClient})
	if err != nil {
		fatal(ctx, "Failed to create workload client: %v\n", err)
	}
	backupRunService, err := service.NewBackupRunService(&service.BackupRunServiceOptions{
		Repositories:        resticRepositories,
		Runs:                backupRuns,
		Workloads:           workloads,
		Settings:            settingsRepository,
		Emitter:             wideevent.EmitterFunc(func(*wideevent.Event) {}),
		MetricsRegisterer:   prometheus.NewRegistry(),
		PostgresBackupImage: psqlImage,
		S3BackupImage:       s3Image,
		PVCBackupImage:      pvcImage,
	})
	if err != nil {
		fatal(ctx, "Failed to create backup run service: %v\n", err)
	}

	// Create scheduler
	sched, err = service.NewScheduleService(&service.ScheduleServiceOptions{
		BackupJobs: backupJobs,
		Runner:     backupRunService,
		Emitter:    wideevent.EmitterFunc(func(*wideevent.Event) {}),
	})
	if err != nil {
		fatal(ctx, "Failed to create schedule service: %v\n", err)
	}
	sched.Start()

	hostService, err := service.NewHostService(&service.HostServiceOptions{Hosts: hosts, Repositories: resticRepositories})
	if err != nil {
		fatal(ctx, "Failed to create host service: %v\n", err)
	}

	resticRepositoryService, err := service.NewResticRepositoryService(&service.ResticRepositoryServiceOptions{
		Repositories: resticRepositories,
		Restic:       restic.New(),
		Emitter:      wideevent.EmitterFunc(func(*wideevent.Event) {}),
	})
	if err != nil {
		fatal(ctx, "Failed to create restic repository service: %v\n", err)
	}

	settingsService, err := service.NewSettingsService(&service.SettingsServiceOptions{Settings: settingsRepository})
	if err != nil {
		fatal(ctx, "Failed to create settings service: %v\n", err)
	}

	backupJobService, err := service.NewBackupJobService(&service.BackupJobServiceOptions{
		BackupJobs: backupJobs, Runs: backupRuns, Schedule: sched, Runner: backupRunService,
	})
	if err != nil {
		fatal(ctx, "Failed to create backup job service: %v\n", err)
	}

	// The API as the controller serves it, behind the password login. InsecureCookie keeps the session
	// cookie without Secure: the cookie jar sends no Secure cookie to the plain-http test server.
	users, err := repository.NewUserRepository(&repository.UserRepositoryOptions{ClientSet: cs, Namespace: testNamespace})
	if err != nil {
		fatal(ctx, "Failed to create user repository: %v\n", err)
	}
	if _, err := authentication.EnsureAdmin(ctx, users, adminUsername, adminSecretName); err != nil {
		fatal(ctx, "Failed to create the admin: %v\n", err)
	}
	sessionKeys, err := repository.NewSessionKeyRepository(&repository.SessionKeyRepositoryOptions{ClientSet: cs, Namespace: testNamespace, SecretName: sessionSecretName})
	if err != nil {
		fatal(ctx, "Failed to create session key repository: %v\n", err)
	}
	encryptionKey, err := sessionKeys.EncryptionKey(ctx)
	if err != nil {
		fatal(ctx, "Failed to read the session key: %v\n", err)
	}
	authenticator, err := authentication.New(&authentication.Options{
		PasswordEnabled: true,
		Users:           users,
		EncryptionKey:   encryptionKey,
		InsecureCookie:  true,
	})
	if err != nil {
		fatal(ctx, "Failed to create authentication: %v\n", err)
	}
	registry, err := controller.Declare(&controller.Options{
		Hosts: hostService, Repositories: resticRepositoryService, BackupJobs: backupJobService, Settings: settingsService,
	})
	if err != nil {
		fatal(ctx, "Failed to declare the API: %v\n", err)
	}
	engine, err := livewire.NewEngine(&livewire.EngineOptions{
		Registry:         registry,
		IdentitySource:   authenticator,
		Transactor:       livewireadapter.NewTransactor(),
		IdempotencyStore: livewireadapter.NewIdempotencyStore(),
		SameHostOnly:     true,
	})
	if err != nil {
		fatal(ctx, "Failed to create the livewire engine: %v\n", err)
	}
	probes, err := health.New(nil)
	if err != nil {
		fatal(ctx, "Failed to create health probes: %v\n", err)
	}
	srv, err := server.NewServer(&server.Options{
		ServiceVersion:    "test",
		HealthEndpoint:    "/health",
		Emitter:           wideevent.EmitterFunc(func(*wideevent.Event) {}),
		Health:            probes,
		MetricsRegisterer: prometheus.NewRegistry(),
		Engine:            engine,
		Authentication:    authenticator,
	})
	if err != nil {
		fatal(ctx, "Failed to create server: %v\n", err)
	}

	testHTTPServer = httptest.NewServer(srv.Engine)
	serverURL = testHTTPServer.URL

	// Log in as the bootstrapped admin and reuse the session for all tests.
	authClient, err = loginAdmin(ctx)
	if err != nil {
		fatal(ctx, "Failed to log in admin: %v\n", err)
	}

	code := m.Run()

	testHTTPServer.Close()
	sched.Stop()
	clientSet.CoreV1().Namespaces().Delete(ctx, testNamespace, metav1.DeleteOptions{})

	os.Exit(code)
}

// fatal tears down the test namespace and exits non-zero.
func fatal(ctx context.Context, format string, args ...any) {
	fmt.Fprintf(os.Stderr, format, args...)
	if sched != nil {
		sched.Stop()
	}
	clientSet.CoreV1().Namespaces().Delete(ctx, testNamespace, metav1.DeleteOptions{})
	os.Exit(1)
}

// deployTestInfrastructure deploys RustFS, PostgreSQL, and a test PVC into the
// test namespace, waits for them to be ready, and seeds them with test data.
func deployTestInfrastructure(ctx context.Context) error {
	mDir := filepath.Join("manifests")

	// Apply manifests
	if err := applyManifest(ctx, filepath.Join(mDir, "rustfs.yaml")); err != nil {
		return fmt.Errorf("deploying rustfs: %w", err)
	}
	if err := applyManifest(ctx, filepath.Join(mDir, "postgres.yaml")); err != nil {
		return fmt.Errorf("deploying postgres: %w", err)
	}
	if err := applyManifest(ctx, filepath.Join(mDir, "test-pvc.yaml")); err != nil {
		return fmt.Errorf("deploying test pvc: %w", err)
	}

	// Wait for deployments to be ready
	fmt.Println("Waiting for RustFS deployment...")
	if err := waitForDeploymentReady(ctx, "rustfs", 3*time.Minute); err != nil {
		return fmt.Errorf("waiting for rustfs: %w", err)
	}
	fmt.Println("Waiting for PostgreSQL deployment...")
	if err := waitForDeploymentReady(ctx, "postgres", 3*time.Minute); err != nil {
		return fmt.Errorf("waiting for postgres: %w", err)
	}

	// Seed RustFS: create buckets and upload test data
	fmt.Println("Seeding RustFS buckets...")
	if err := seedRustFS(ctx); err != nil {
		return fmt.Errorf("seeding rustfs: %w", err)
	}

	// Seed PostgreSQL: create test table and data
	fmt.Println("Seeding PostgreSQL data...")
	if err := seedPostgres(ctx); err != nil {
		return fmt.Errorf("seeding postgres: %w", err)
	}

	// Seed test PVC with files
	fmt.Println("Seeding test PVC...")
	if err := seedTestPVC(ctx); err != nil {
		return fmt.Errorf("seeding test pvc: %w", err)
	}

	fmt.Println("Test infrastructure ready")
	return nil
}
