// Package harness is the shared envtest harness for root-module integration
// tests. A package calls Start from TestMain; the harness starts one envtest
// control plane and one manager running the production MCPServer reconciler
// (and its field indexes) and then runs the package's tests.
//
// When envtest binaries are unavailable the tests are skipped (not failed),
// unless MCP_REQUIRE_ENVTEST=1, which turns a missing control plane into a
// failure so CI cannot skip silently.
//
// Run envtest packages with `go test -p 1` so only one API server runs at a time.
package harness

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	mcpv1alpha1 "mcp-runtime/api/v1alpha1"
	"mcp-runtime/internal/operator"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	apiruntime "k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/rest"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	controllerconfig "sigs.k8s.io/controller-runtime/pkg/config"
	"sigs.k8s.io/controller-runtime/pkg/envtest"
	"sigs.k8s.io/controller-runtime/pkg/log/zap"
	"sigs.k8s.io/controller-runtime/pkg/manager"
	"sigs.k8s.io/controller-runtime/pkg/metrics/server"
)

// GatewayProxyImage is the gateway image the harness reconciler is configured with.
const GatewayProxyImage = "example.com/mcp-gateway:test"

// PollInterval is the Eventually polling interval.
const PollInterval = 25 * time.Millisecond

var (
	env         *envtest.Environment
	cfg         *rest.Config
	mgr         manager.Manager
	scheme      *apiruntime.Scheme
	skipReason  string
	nameCounter atomic.Uint64
)

// Scheme returns the scheme used by the harness manager and clients.
func Scheme() *apiruntime.Scheme { return scheme }

// NewScheme builds a fresh scheme with the types the operator uses.
func NewScheme() *apiruntime.Scheme {
	s := apiruntime.NewScheme()
	_ = clientgoscheme.AddToScheme(s)
	_ = mcpv1alpha1.AddToScheme(s)
	_ = appsv1.AddToScheme(s)
	_ = corev1.AddToScheme(s)
	_ = networkingv1.AddToScheme(s)
	return s
}

// SkipNameValidation returns controller options that allow several controllers
// with the same name in one process (used by tests that build extra managers).
func SkipNameValidation() controllerconfig.Controller {
	skip := true
	return controllerconfig.Controller{SkipNameValidation: &skip}
}

// Start boots the control plane and manager, runs the package's tests and
// tears everything down. Use it as: os.Exit(harness.Start(m)).
func Start(m *testing.M) int {
	ctrl.SetLogger(zap.New(zap.UseDevMode(true)))
	scheme = NewScheme()

	if reason := assetsProblem(); reason != "" {
		if os.Getenv("MCP_REQUIRE_ENVTEST") == "1" {
			fmt.Fprintln(os.Stderr, "envtest required but unavailable:", reason)
			return 1
		}
		skipReason = reason
		return m.Run()
	}

	env = &envtest.Environment{
		CRDDirectoryPaths:     []string{crdDir()},
		ErrorIfCRDPathMissing: true,
		BinaryAssetsDirectory: os.Getenv("KUBEBUILDER_ASSETS"),
	}
	var err error
	cfg, err = env.Start()
	if err != nil {
		fmt.Fprintln(os.Stderr, "failed to start envtest:", err)
		return 1
	}

	ctx, cancel := context.WithCancel(context.Background())
	code := 1
	func() {
		defer func() {
			cancel()
			if err := env.Stop(); err != nil {
				fmt.Fprintln(os.Stderr, "failed to stop envtest:", err)
			}
		}()
		mgr, err = NewManager(cfg)
		if err != nil {
			fmt.Fprintln(os.Stderr, "failed to build manager:", err)
			return
		}
		go func() {
			if err := mgr.Start(ctx); err != nil {
				fmt.Fprintln(os.Stderr, "manager stopped:", err)
			}
		}()
		syncCtx, syncCancel := context.WithTimeout(ctx, 60*time.Second)
		defer syncCancel()
		if !mgr.GetCache().WaitForCacheSync(syncCtx) {
			fmt.Fprintln(os.Stderr, "manager cache did not sync")
			return
		}
		code = m.Run()
	}()
	return code
}

// NewManager builds a manager wired like cmd/operator (production reconciler
// and field indexes). It does not start it.
func NewManager(c *rest.Config) (manager.Manager, error) {
	mg, err := ctrl.NewManager(c, ctrl.Options{
		Scheme:         scheme,
		LeaderElection: false,
		Metrics:        server.Options{BindAddress: "0"},
		Controller:     SkipNameValidation(),
	})
	if err != nil {
		return nil, err
	}
	r := &operator.MCPServerReconciler{
		Client:            mg.GetClient(),
		Scheme:            mg.GetScheme(),
		GatewayProxyImage: GatewayProxyImage,
	}
	if err := r.SetupWithManager(mg); err != nil {
		return nil, err
	}
	return mg, nil
}

func crdDir() string {
	_, file, _, _ := runtime.Caller(0)
	return filepath.Join(filepath.Dir(file), "..", "..", "..", "config", "crd", "bases")
}

func assetsProblem() string {
	dir := os.Getenv("KUBEBUILDER_ASSETS")
	if dir == "" {
		return "KUBEBUILDER_ASSETS is not set"
	}
	if _, err := os.Stat(filepath.Join(dir, "etcd")); err != nil { // #nosec G703 -- KUBEBUILDER_ASSETS is the test runner's own envtest binary directory; only stat'd.
		return fmt.Sprintf("envtest binaries not found in KUBEBUILDER_ASSETS: %v", err)
	}
	return ""
}

// require skips the test when the control plane is unavailable.
func require(t testing.TB) {
	t.Helper()
	if skipReason != "" {
		t.Skip(skipReason)
	}
}

// Skip skips t when envtest is unavailable. Tests that need no namespace may call it directly.
func Skip(t testing.TB) { t.Helper(); require(t) }

// RESTConfig returns the control-plane REST config (nil when skipped).
func RESTConfig() *rest.Config { return rest.CopyConfig(cfg) }

// Manager returns the running package manager.
func Manager() manager.Manager { return mgr }

// Client returns the manager's cache-backed client (production read path).
func Client() client.Client { return mgr.GetClient() }

// APIReader returns an uncached reader for read-your-writes assertions.
func APIReader() client.Reader { return mgr.GetAPIReader() }

var invalid = regexp.MustCompile(`[^a-z0-9-]+`)

// Name returns a unique DNS-1123 object name derived from prefix.
func Name(t testing.TB, prefix string) string {
	t.Helper()
	n := nameCounter.Add(1)
	s := fmt.Sprintf("%s-%d-%d", prefix, time.Now().UnixNano()%1_000_000, n)
	return strings.Trim(invalid.ReplaceAllString(strings.ToLower(s), "-"), "-")
}

// NewNamespace creates a unique namespace for the test and deletes it on cleanup.
// It skips the test when envtest is unavailable.
func NewNamespace(t testing.TB) string {
	t.Helper()
	require(t)
	base := invalid.ReplaceAllString(strings.ToLower(t.Name()), "-")
	if len(base) > 30 {
		base = base[:30]
	}
	name := Name(t, "t-"+strings.Trim(base, "-"))
	ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: name}}
	if err := Client().Create(context.Background(), ns); err != nil {
		t.Fatalf("create namespace %s: %v", name, err)
	}
	t.Cleanup(func() {
		_ = Client().Delete(context.Background(), ns)
	})
	return name
}

// Eventually polls fn every PollInterval until it returns true or timeout elapses.
// fn may return a description of what it is waiting for via the second result.
func Eventually(t testing.TB, timeout time.Duration, fn func() (bool, string)) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	last := ""
	for {
		ok, msg := fn()
		if ok {
			return
		}
		last = msg
		if time.Now().After(deadline) {
			t.Fatalf("condition not met within %s: %s", timeout, last)
		}
		time.Sleep(PollInterval)
	}
}

// WaitFor polls until obj exists (read through the cache-backed client).
func WaitFor(t testing.TB, timeout time.Duration, obj client.Object, key client.ObjectKey) {
	t.Helper()
	Eventually(t, timeout, func() (bool, string) {
		err := Client().Get(context.Background(), key, obj)
		return err == nil, fmt.Sprintf("get %T %s: %v", obj, key, err)
	})
}
