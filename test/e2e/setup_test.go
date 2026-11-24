//go:build e2e

package e2e

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/uuid"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/tools/clientcmd"
)

const adminSecretName = "cryo-admin-credentials"

var (
	testNamespace string
	clientSet     kubernetes.Interface
	// controllerUnderTest is the built controller binary with the password login, on testNamespace.
	controllerUnderTest *controllerProcess
	serverURL           string
	// authClient carries the admin session cookie. The e2e suite runs with BasicAuth enabled, so every
	// protected API call goes through it.
	authClient *http.Client
)

func TestMain(m *testing.M) {
	config, err := clientcmd.BuildConfigFromFlags("", kubeconfigPath())
	if err != nil {
		fmt.Fprintf(os.Stderr, "Failed to build kubeconfig: %v\n", err)
		os.Exit(1)
	}
	clientSet, err = kubernetes.NewForConfig(config)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Failed to create clientset: %v\n", err)
		os.Exit(1)
	}

	testNamespace = "cryo-e2e-" + uuid.NewString()[:8]
	ctx := context.Background()
	if err := createNamespace(ctx, testNamespace); err != nil {
		fmt.Fprintf(os.Stderr, "Failed to create namespace %s: %v\n", testNamespace, err)
		os.Exit(1)
	}

	// Deploy test infrastructure (RustFS, PostgreSQL, test PVC)
	if err := deployTestInfrastructure(ctx); err != nil {
		fatal(ctx, "Failed to deploy test infrastructure: %v\n", err)
	}

	controllerUnderTest, err = startController(ctx, "password", testNamespace, "AUTH_BASIC_ENABLED=true")
	if err != nil {
		fatal(ctx, "Failed to start the controller: %v\n", err)
	}
	serverURL = controllerUnderTest.url

	// Log in as the admin the controller bootstrapped and reuse the session for all tests.
	authClient, err = loginAdmin(ctx)
	if err != nil {
		fatal(ctx, "Failed to log in admin: %v\n", err)
	}

	code := m.Run()

	if err := controllerUnderTest.stop(); err != nil {
		fmt.Fprintf(os.Stderr, "Stopping the controller: %v\n", err)
		code = 1
	}
	deleteNamespace(ctx, testNamespace)
	os.Exit(code)
}

// fatal stops the controller, tears down the test namespace and exits non-zero.
func fatal(ctx context.Context, format string, args ...any) {
	fmt.Fprintf(os.Stderr, format, args...)
	if controllerUnderTest != nil {
		_ = controllerUnderTest.stop()
	}
	deleteNamespace(ctx, testNamespace)
	os.Exit(1)
}

func createNamespace(ctx context.Context, name string) error {
	namespace := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: name}}
	_, err := clientSet.CoreV1().Namespaces().Create(ctx, namespace, metav1.CreateOptions{})
	return err
}

func deleteNamespace(ctx context.Context, name string) {
	if err := clientSet.CoreV1().Namespaces().Delete(ctx, name, metav1.DeleteOptions{}); err != nil {
		fmt.Fprintf(os.Stderr, "Deleting namespace %s: %v\n", name, err)
	}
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
