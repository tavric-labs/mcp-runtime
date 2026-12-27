package platform

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"testing"
	"time"

	"go.uber.org/zap"

	"mcp-runtime/internal/cli/cluster"
	"mcp-runtime/internal/cli/core"
	"mcp-runtime/internal/cli/registry"
	"mcp-runtime/internal/cli/registry/config"
	setupplan "mcp-runtime/internal/cli/setup/plan"
)

func TestBuildSetupStepsOrderWithTLS(t *testing.T) {
	ctx := &SetupContext{
		Plan: setupplan.Plan{
			TLSEnabled: true,
		},
	}
	steps := buildSetupSteps(ctx)

	got := make([]string, len(steps))
	for i, s := range steps {
		got[i] = s.Name()
	}
	want := []string{"preflight", "cluster", "catalog-namespace", "tls", "registry", "operator-image", "operator-deploy", "verify"}
	if len(got) != len(want) {
		t.Fatalf("steps = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("step %d: expected %q, got %q", i, want[i], got[i])
		}
	}
}

func TestBuildSetupStepsOrderWithoutTLS(t *testing.T) {
	ctx := &SetupContext{
		Plan: setupplan.Plan{
			TLSEnabled: false,
		},
	}
	steps := buildSetupSteps(ctx)

	got := make([]string, len(steps))
	for i, s := range steps {
		got[i] = s.Name()
	}
	want := []string{"preflight", "cluster", "catalog-namespace", "registry", "operator-image", "operator-deploy", "verify"}
	if len(got) != len(want) {
		t.Fatalf("steps = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("step %d: expected %q, got %q", i, want[i], got[i])
		}
	}
}

func TestBuildSetupStepsOrderWithWorkloadPKI(t *testing.T) {
	ctx := &SetupContext{
		Plan: setupplan.Plan{
			MTLSClusterIssuer: setupplan.DefaultTestMTLSClusterIssuer,
		},
	}
	steps := buildSetupSteps(ctx)

	got := make([]string, len(steps))
	for i, s := range steps {
		got[i] = s.Name()
	}
	want := []string{"preflight", "cluster", "catalog-namespace", "workload-pki", "registry", "operator-image", "operator-deploy", "verify"}
	if len(got) != len(want) {
		t.Fatalf("steps = %v, want %v", got, want)
	}
	if len(got) != len(want) {
		t.Fatalf("expected %d steps, got %d: %v", len(want), len(got), got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("step %d: expected %q, got %q", i, want[i], got[i])
		}
	}
}

func TestTestModeDefaultsWorkloadIssuer(t *testing.T) {
	got := setupplan.Build(setupplan.Input{TestMode: true})
	if got.MTLSClusterIssuer != setupplan.DefaultTestMTLSClusterIssuer {
		t.Fatalf("MTLSClusterIssuer = %q, want %q", got.MTLSClusterIssuer, setupplan.DefaultTestMTLSClusterIssuer)
	}

	explicit := setupplan.Build(setupplan.Input{TestMode: true, MTLSClusterIssuer: "company-ca"})
	if explicit.MTLSClusterIssuer != "company-ca" {
		t.Fatalf("explicit MTLSClusterIssuer = %q, want company-ca", explicit.MTLSClusterIssuer)
	}

	production := setupplan.Build(setupplan.Input{})
	if production.MTLSClusterIssuer != "" {
		t.Fatalf("production MTLSClusterIssuer = %q, want empty", production.MTLSClusterIssuer)
	}
}

func TestBuildSetupStepsProductionAnalyticsRunsTLSBeforeRegistry(t *testing.T) {
	steps := buildSetupSteps(&SetupContext{Plan: setupplan.Plan{DeployAnalytics: true}})
	got := make([]string, len(steps))
	for i, s := range steps {
		got[i] = s.Name()
	}
	want := []string{"preflight", "cluster", "catalog-namespace", "tls", "registry", "operator-image", "analytics-images", "operator-deploy", "analytics-deploy", "verify"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("steps = %v, want %v", got, want)
	}
}

func TestBuildSetupStepsOrderWithAnalytics(t *testing.T) {
	ctx := &SetupContext{
		Plan: setupplan.Plan{
			DeployAnalytics: true,
			TestMode:        true,
		},
	}
	steps := buildSetupSteps(ctx)

	got := make([]string, len(steps))
	for i, s := range steps {
		got[i] = s.Name()
	}
	want := []string{"preflight", "cluster", "catalog-namespace", "registry", "operator-image", "analytics-images", "operator-deploy", "analytics-deploy", "verify"}
	if len(got) != len(want) {
		t.Fatalf("steps = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("step %d: expected %q, got %q", i, want[i], got[i])
		}
	}
}

func TestOperatorImageStepSetsContext(t *testing.T) {
	ctx := &SetupContext{
		Plan: setupplan.Plan{},
		ExternalRegistry: &config.ExternalRegistryConfig{
			URL: "registry.example.com",
		},
		UsingExternalRegistry: true,
	}
	deps := SetupDeps{
		OperatorImageFor: func(_ *config.ExternalRegistryConfig) string {
			return "registry.example.com/mcp-runtime-operator:latest"
		},
		GatewayProxyImageFor: func(_ *config.ExternalRegistryConfig) string {
			return "registry.example.com/mcp-gateway:latest"
		},
		BuildOperatorImage:     func(string) error { return nil },
		PushOperatorImage:      func(string) error { return nil },
		BuildGatewayProxyImage: func(string) error { return nil },
		PushGatewayProxyImage:  func(string) error { return nil },
	}

	step := operatorImageStep{}
	if err := step.Run(zap.NewNop(), deps, ctx); err != nil {
		t.Fatalf("operator image step failed: %v", err)
	}
	if ctx.OperatorImage != "registry.example.com/mcp-runtime-operator:latest" {
		t.Fatalf("expected operator image to be set, got %q", ctx.OperatorImage)
	}
	if ctx.GatewayProxyImage != "registry.example.com/mcp-gateway:latest" {
		t.Fatalf("expected gateway proxy image to be set, got %q", ctx.GatewayProxyImage)
	}
}

func TestOperatorImageStepTestModeBuildsAndPushesToRegistry(t *testing.T) {
	const (
		operatorImage = "registry.example.com/mcp-runtime-operator:latest"
		gatewayImage  = "registry.example.com/mcp-gateway:latest"
	)
	var built, pushed []string
	ctx := &SetupContext{
		Plan:                  setupplan.Plan{TestMode: true},
		ExternalRegistry:      &config.ExternalRegistryConfig{URL: "registry.example.com"},
		UsingExternalRegistry: true,
	}
	deps := SetupDeps{
		OperatorImageFor:       func(_ *config.ExternalRegistryConfig) string { return operatorImage },
		GatewayProxyImageFor:   func(_ *config.ExternalRegistryConfig) string { return gatewayImage },
		BuildOperatorImage:     func(image string) error { built = append(built, image); return nil },
		PushOperatorImage:      func(image string) error { pushed = append(pushed, image); return nil },
		BuildGatewayProxyImage: func(image string) error { built = append(built, image); return nil },
		PushGatewayProxyImage:  func(image string) error { pushed = append(pushed, image); return nil },
	}

	if err := (operatorImageStep{}).Run(zap.NewNop(), deps, ctx); err != nil {
		t.Fatalf("operator image step failed: %v", err)
	}
	if ctx.OperatorImage != operatorImage || ctx.GatewayProxyImage != gatewayImage {
		t.Fatalf("context images = %q, %q; want the registry images", ctx.OperatorImage, ctx.GatewayProxyImage)
	}
	want := []string{gatewayImage, operatorImage}
	sort.Strings(built)
	sort.Strings(pushed)
	if !reflect.DeepEqual(built, want) {
		t.Errorf("built images = %v, want %v", built, want)
	}
	if !reflect.DeepEqual(pushed, want) {
		t.Errorf("pushed images = %v, want %v", pushed, want)
	}
}

func TestDeployOperatorStepCmdPassesOperatorArgs(t *testing.T) {
	ctx := &SetupContext{
		Plan: setupplan.Plan{
			OperatorArgs: []string{"--metrics-bind-address=:9090", "--leader-elect=false"},
		},
		OperatorImage:         "registry.example.com/mcp-runtime-operator:latest",
		GatewayProxyImage:     "registry.example.com/mcp-gateway:latest",
		UsingExternalRegistry: false,
	}
	var gotArgs []string
	var gotGatewayImage string
	deps := SetupDeps{
		DeployOperatorManifests: func(_ *zap.Logger, image, gatewayImage string, args []string, imagePullSecretName string) error {
			if image != ctx.OperatorImage {
				t.Fatalf("expected operator image %q, got %q", ctx.OperatorImage, image)
			}
			gotGatewayImage = gatewayImage
			gotArgs = append([]string(nil), args...)
			return nil
		},
		RestartDeployment: func(string, string) error { return nil },
	}

	step := deployOperatorStepCmd{}
	if err := step.Run(zap.NewNop(), deps, ctx); err != nil {
		t.Fatalf("deploy operator step failed: %v", err)
	}
	if len(gotArgs) != len(ctx.Plan.OperatorArgs) {
		t.Fatalf("expected %d operator args, got %d (%v)", len(ctx.Plan.OperatorArgs), len(gotArgs), gotArgs)
	}
	for i := range ctx.Plan.OperatorArgs {
		if gotArgs[i] != ctx.Plan.OperatorArgs[i] {
			t.Fatalf("expected operator arg %d to be %q, got %q", i, ctx.Plan.OperatorArgs[i], gotArgs[i])
		}
	}
	if gotGatewayImage != ctx.GatewayProxyImage {
		t.Fatalf("expected gateway image %q, got %q", ctx.GatewayProxyImage, gotGatewayImage)
	}
}

func TestDeployOperatorStepCmdCreatesOperatorPullSecretForExternalRegistry(t *testing.T) {
	ctx := &SetupContext{
		ExternalRegistry: &config.ExternalRegistryConfig{
			URL:      "registry.example.com",
			Username: "user",
			Password: "pass",
		},
		UsingExternalRegistry: true,
		RegistrySecretName:    defaultRegistrySecretName,
		OperatorImage:         "registry.example.com/mcp-runtime-operator:latest",
	}
	var ensuredNamespace string
	var ensuredName string
	var gotPullSecret string
	deps := SetupDeps{
		EnsureImagePullSecret: func(namespace, name, registryURL, username, password string) error {
			ensuredNamespace = namespace
			ensuredName = name
			if registryURL != ctx.ExternalRegistry.URL || username != "user" || password != "pass" {
				t.Fatalf("unexpected pull secret inputs: %q %q/%q", registryURL, username, password)
			}
			return nil
		},
		DeployOperatorManifests: func(_ *zap.Logger, image, gatewayImage string, args []string, imagePullSecretName string) error {
			gotPullSecret = imagePullSecretName
			return nil
		},
		ConfigureProvisionedRegistryEnv: func(*config.ExternalRegistryConfig, string) error { return nil },
		RestartDeployment:               func(string, string) error { return nil },
	}

	step := deployOperatorStepCmd{}
	if err := step.Run(zap.NewNop(), deps, ctx); err != nil {
		t.Fatalf("deploy operator step failed: %v", err)
	}
	wantName := defaultPlatformRegistryPullSecretName
	if ensuredNamespace != core.NamespaceMCPRuntime || ensuredName != wantName {
		t.Fatalf("expected operator pull secret %s/%s, got %s/%s", core.NamespaceMCPRuntime, wantName, ensuredNamespace, ensuredName)
	}
	if gotPullSecret != ensuredName {
		t.Fatalf("expected deployed operator pull secret %q, got %q", ensuredName, gotPullSecret)
	}
}

func TestClusterStepSelectsKubeconfigAndContext(t *testing.T) {
	// Real cluster manager over the kubectl exec boundary: the step must
	// export the chosen kubeconfig and switch kubectl to the chosen context.
	kubeconfig := filepath.Join(t.TempDir(), "kubeconfig")
	if err := os.WriteFile(kubeconfig, []byte("apiVersion: v1\nkind: Config\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("KUBECONFIG", "")

	exec := &core.MockExecutor{}
	deps := SetupDeps{
		ClusterManager: cluster.NewClusterManager(core.NewTestKubectlClient(exec), exec, zap.NewNop()),
	}
	ctx := &SetupContext{
		Plan: setupplan.Plan{
			Kubeconfig: kubeconfig,
			Context:    "k3s",
			Ingress: cluster.IngressOptions{
				Mode:     "traefik",
				Manifest: "config/ingress/overlays/http",
			},
		},
	}

	if err := (clusterStep{}).Run(zap.NewNop(), deps, ctx); err != nil {
		t.Fatalf("cluster step failed: %v", err)
	}
	if got := os.Getenv("KUBECONFIG"); got != kubeconfig {
		t.Fatalf("KUBECONFIG = %q, want %q", got, kubeconfig)
	}
	switched := false
	for _, spec := range exec.Commands {
		if reflect.DeepEqual(spec.Args, []string{"config", "use-context", "k3s"}) {
			switched = true
		}
	}
	if !switched {
		t.Fatalf("kubectl never switched to context k3s; commands = %v", exec.Commands)
	}
}

func TestClusterStepReportsUnreadableKubeconfig(t *testing.T) {
	t.Setenv("KUBECONFIG", "")
	exec := &core.MockExecutor{}
	deps := SetupDeps{
		ClusterManager: cluster.NewClusterManager(core.NewTestKubectlClient(exec), exec, zap.NewNop()),
	}
	ctx := &SetupContext{Plan: setupplan.Plan{Kubeconfig: filepath.Join(t.TempDir(), "missing")}}

	err := (clusterStep{}).Run(zap.NewNop(), deps, ctx)
	if !errors.Is(err, core.ErrClusterInitFailed) || !errors.Is(err, core.ErrKubeconfigNotReadable) {
		t.Fatalf("error = %v, want cluster init failure wrapping unreadable kubeconfig", err)
	}
	if len(exec.Commands) != 0 {
		t.Fatalf("kubectl ran against an unreadable kubeconfig: %v", exec.Commands)
	}
}

func TestRegistryStepDeploysInternalRegistry(t *testing.T) {
	deployErr := errors.New("apply refused")
	waitErr := errors.New("deadline exceeded")
	tests := []struct {
		name            string
		deployErr       error
		waitErr         error
		wantSentinel    error
		wantCause       error
		wantDiagnostics bool
	}{
		{name: "deploys and becomes ready"},
		{name: "deploy failure", deployErr: deployErr, wantSentinel: core.ErrDeployRegistryFailed, wantCause: deployErr},
		{name: "never becomes ready", waitErr: waitErr, wantSentinel: core.ErrRegistryNotReady, wantCause: waitErr, wantDiagnostics: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			swapKubernetesClientsForTest(t, platformTestClientsWithRegistryService(5000))
			exec := &core.MockExecutor{}
			ctx := &SetupContext{
				Plan: setupplan.Plan{
					RegistryType:        "docker",
					RegistryStorageSize: "1Gi",
					RegistryManifest:    "config/registry",
				},
			}
			diagnosticsShown := false
			deps := SetupDeps{
				DeployRegistry: func(_ *zap.Logger, namespace string, port int, registryType, registryStorageSize, manifestPath string) error {
					if namespace != "registry" || port != 5000 || registryType != "docker" || registryStorageSize != "1Gi" || manifestPath != "config/registry" {
						t.Errorf("unexpected deploy args: %s %d %s %s %s", namespace, port, registryType, registryStorageSize, manifestPath)
					}
					return tc.deployErr
				},
				WaitForDeploymentAvailable: func(_ *zap.Logger, name, namespace, selector string, _ time.Duration) error {
					if name != "registry" || namespace != "registry" || selector != "app=registry" {
						t.Errorf("unexpected wait args: %s %s %s", name, namespace, selector)
					}
					return tc.waitErr
				},
				PrintDeploymentDiagnostics: func(_, _, _ string) { diagnosticsShown = true },
				GetDeploymentTimeout:       func() time.Duration { return time.Second },
				GetRegistryPort:            func() int { return 5000 },
				RegistryManager:            registry.NewRegistryManager(core.NewTestKubectlClient(exec), exec, zap.NewNop()),
			}

			err := (registryStep{}).Run(zap.NewNop(), deps, ctx)
			if tc.wantSentinel == nil {
				if err != nil {
					t.Fatalf("registry step failed: %v", err)
				}
			} else if !errors.Is(err, tc.wantSentinel) || !errors.Is(err, tc.wantCause) {
				t.Fatalf("error = %v, want %v wrapping %v", err, tc.wantSentinel, tc.wantCause)
			}
			if diagnosticsShown != tc.wantDiagnostics {
				t.Fatalf("diagnostics shown = %v, want %v", diagnosticsShown, tc.wantDiagnostics)
			}
		})
	}
}

func TestVerifyStepChecksRegistryOperatorCRDAndSmoke(t *testing.T) {
	var availableDeployments, crds []string
	smokeRan := false
	deps := SetupDeps{
		WaitForDeploymentAvailable: func(_ *zap.Logger, name, _, _ string, _ time.Duration) error {
			availableDeployments = append(availableDeployments, name)
			return nil
		},
		PrintDeploymentDiagnostics: func(_, _, _ string) {},
		CheckCRDInstalled:          func(name string) error { crds = append(crds, name); return nil },
		RunPostSetupSmoke:          func() error { smokeRan = true; return nil },
		GetDeploymentTimeout:       func() time.Duration { return time.Second },
	}

	if err := (verifyStep{}).Run(zap.NewNop(), deps, &SetupContext{UsingExternalRegistry: false}); err != nil {
		t.Fatalf("verify step failed: %v", err)
	}
	sort.Strings(availableDeployments)
	if want := []string{"mcp-runtime-operator-controller-manager", "registry"}; !reflect.DeepEqual(availableDeployments, want) {
		t.Errorf("deployments verified = %v, want %v", availableDeployments, want)
	}
	if want := []string{"mcpservers.mcpruntime.org"}; !reflect.DeepEqual(crds, want) {
		t.Errorf("CRDs verified = %v, want %v", crds, want)
	}
	if !smokeRan {
		t.Error("post-setup smoke gate never ran")
	}
}

func TestVerifyStepWaitsForMCPAuthRolloutAfterOperatorRestart(t *testing.T) {
	// The operator re-reconciles mcp-auth after its restart, so the smoke gate
	// must not run until that rollout has been observed complete.
	prev := smokeSettleDelay
	smokeSettleDelay = time.Millisecond
	t.Cleanup(func() { smokeSettleDelay = prev })

	rolledOut := false
	deps := SetupDeps{
		WaitForDeploymentRolledOut: func(_ *zap.Logger, name, _, _ string, _ time.Duration) error {
			rolledOut = rolledOut || name == "mcp-auth-server"
			return nil
		},
		WaitForDeploymentAvailable: func(_ *zap.Logger, name, _, _ string, _ time.Duration) error { return nil },
		PrintDeploymentDiagnostics: func(_, _, _ string) {},
		CheckCRDInstalled:          func(string) error { return nil },
		RunPostSetupSmoke: func() error {
			if !rolledOut {
				return errors.New("smoke ran before the mcp-auth-server rollout settled")
			}
			return nil
		},
		GetDeploymentTimeout: func() time.Duration { return time.Second },
	}
	ctx := &SetupContext{Plan: setupplan.Plan{DeployMCPAuthServer: true}, UsingExternalRegistry: true}
	if err := (verifyStep{}).Run(zap.NewNop(), deps, ctx); err != nil {
		t.Fatalf("verify step failed: %v", err)
	}
}

// Rollouts started by setup itself (for example the operator re-reconciling the
// bundled auth server) can still be settling when the smoke gate first runs, so
// a transient failure must be retried, and a persistent one must still fail.
func TestVerifyStepRetriesSmokeUntilRolloutsSettle(t *testing.T) {
	prev := smokeSettleDelay
	smokeSettleDelay = time.Millisecond
	t.Cleanup(func() { smokeSettleDelay = prev })

	remainingFailures := 2
	deps := SetupDeps{
		WaitForDeploymentAvailable: func(_ *zap.Logger, _, _, _ string, _ time.Duration) error { return nil },
		PrintDeploymentDiagnostics: func(_, _, _ string) {},
		CheckCRDInstalled:          func(string) error { return nil },
		RunPostSetupSmoke: func() error {
			if remainingFailures > 0 {
				remainingFailures--
				return errors.New("deployment/mcp-auth-server unavailable=1")
			}
			return nil
		},
		GetDeploymentTimeout: func() time.Duration { return time.Second },
	}
	if err := (verifyStep{}).Run(zap.NewNop(), deps, &SetupContext{UsingExternalRegistry: true}); err != nil {
		t.Fatalf("verify step failed despite the rollout settling: %v", err)
	}
}

func TestVerifyStepFailsWhenSmokeNeverSettles(t *testing.T) {
	prev := smokeSettleDelay
	smokeSettleDelay = time.Millisecond
	t.Cleanup(func() { smokeSettleDelay = prev })

	persistent := errors.New("still broken")
	smokeCalls := 0
	deps := SetupDeps{
		WaitForDeploymentAvailable: func(_ *zap.Logger, _, _, _ string, _ time.Duration) error { return nil },
		PrintDeploymentDiagnostics: func(_, _, _ string) {},
		CheckCRDInstalled:          func(string) error { return nil },
		RunPostSetupSmoke:          func() error { smokeCalls++; return persistent },
		GetDeploymentTimeout:       func() time.Duration { return time.Second },
	}
	err := (verifyStep{}).Run(zap.NewNop(), deps, &SetupContext{UsingExternalRegistry: true})
	if !errors.Is(err, persistent) {
		t.Fatalf("error = %v, want the persistent smoke failure", err)
	}
	if smokeCalls > smokeSettleAttempts {
		t.Fatalf("smoke retried %d times, bound is %d", smokeCalls, smokeSettleAttempts)
	}
}
