package platform

import (
	"encoding/json"
	"errors"
	"go.uber.org/zap"
	"io"
	"mcp-runtime/internal/cli/core"
	"os"
	"strings"
	"testing"
)

func TestBuildOperatorArgs(t *testing.T) {
	t.Run("omits defaults", func(t *testing.T) {
		if got := buildOperatorArgs("", "", false, false); len(got) != 0 {
			t.Fatalf("expected no operator args, got %v", got)
		}
	})

	t.Run("includes explicit overrides", func(t *testing.T) {
		got := buildOperatorArgs(":9090", ":9091", false, true)
		want := []string{
			"--metrics-bind-address=:9090",
			"--health-probe-bind-address=:9091",
			"--leader-elect=false",
		}
		if len(got) != len(want) {
			t.Fatalf("expected %d args, got %d (%v)", len(want), len(got), got)
		}
		for i := range want {
			if got[i] != want[i] {
				t.Fatalf("expected arg %d to be %q, got %q", i, want[i], got[i])
			}
		}
	})
}

func findOperatorEnvVar(envVars []operatorEnvVar, name string) *operatorEnvVar {
	for i := range envVars {
		if envVars[i].Name == name {
			return &envVars[i]
		}
	}
	return nil
}

func requireOperatorEnvVar(t *testing.T, envVars []operatorEnvVar, name, want string) {
	t.Helper()
	envVar := findOperatorEnvVar(envVars, name)
	if envVar == nil {
		t.Fatalf("expected operator env %s in %v", name, envVars)
	}
	if envVar.Value != want {
		t.Fatalf("operator env %s = %q, want %q", name, envVar.Value, want)
	}
}

func requireOperatorEnvVarNonEmpty(t *testing.T, envVars []operatorEnvVar, name string) {
	t.Helper()
	envVar := findOperatorEnvVar(envVars, name)
	if envVar == nil {
		t.Fatalf("expected operator env %s in %v", name, envVars)
	}
	if strings.TrimSpace(envVar.Value) == "" {
		t.Fatalf("operator env %s was empty in %v", name, envVars)
	}
}

func TestOperatorEnvOverrides(t *testing.T) {
	orig := core.DefaultCLIConfig
	t.Cleanup(func() {
		core.DefaultCLIConfig = orig
	})
	t.Setenv("OAUTH_INTERNAL_ISSUER_URL", "")
	t.Setenv("MCP_DEFAULT_INGRESS_TLS_SECRET_NAMESPACE", "")
	origAuthPresent := bundledMCPAuthServicePresent
	bundledMCPAuthServicePresent = func() bool { return false }
	t.Cleanup(func() { bundledMCPAuthServicePresent = origAuthPresent })

	t.Run("derives internal OAuth issuer from bundled mcp-auth Service in test mode", func(t *testing.T) {
		bundledMCPAuthServicePresent = func() bool { return true }
		prevTestMode := operatorSetupTestMode
		operatorSetupTestMode = func() bool { return true }
		t.Cleanup(func() {
			bundledMCPAuthServicePresent = func() bool { return false }
			operatorSetupTestMode = prevTestMode
		})
		core.DefaultCLIConfig = &core.CLIConfig{}
		got := operatorEnvOverrides("", "")
		requireOperatorEnvVar(t, got, "OAUTH_INTERNAL_ISSUER_URL", mcpAuthInternalIssuerURLForCluster())
	})

	t.Run("omits derived internal OAuth issuer outside test mode even when mcp-auth Service exists", func(t *testing.T) {
		bundledMCPAuthServicePresent = func() bool { return true }
		prevTestMode := operatorSetupTestMode
		operatorSetupTestMode = func() bool { return false }
		t.Cleanup(func() {
			bundledMCPAuthServicePresent = func() bool { return false }
			operatorSetupTestMode = prevTestMode
		})
		core.DefaultCLIConfig = &core.CLIConfig{}
		for _, envVar := range operatorEnvOverrides("", "") {
			if envVar.Name == "OAUTH_INTERNAL_ISSUER_URL" {
				t.Fatalf("OAUTH_INTERNAL_ISSUER_URL = %q, want unset outside --test-mode", envVar.Value)
			}
		}
	})

	t.Run("omits internal OAuth issuer without bundled mcp-auth or explicit env", func(t *testing.T) {
		core.DefaultCLIConfig = &core.CLIConfig{}
		for _, envVar := range operatorEnvOverrides("", "") {
			if envVar.Name == "OAUTH_INTERNAL_ISSUER_URL" {
				t.Fatalf("OAUTH_INTERNAL_ISSUER_URL = %q, want unset", envVar.Value)
			}
		}
	})

	t.Run("includes explicit internal OAuth issuer outside test mode", func(t *testing.T) {
		t.Setenv("OAUTH_INTERNAL_ISSUER_URL", "http://mcp-auth-server.mcp-platform.svc.cluster.local:8080")
		prevTestMode := operatorSetupTestMode
		operatorSetupTestMode = func() bool { return false }
		t.Cleanup(func() { operatorSetupTestMode = prevTestMode })
		core.DefaultCLIConfig = &core.CLIConfig{}
		got := operatorEnvOverrides("", "")
		requireOperatorEnvVar(t, got, "OAUTH_INTERNAL_ISSUER_URL", "http://mcp-auth-server.mcp-platform.svc.cluster.local:8080")
	})

	t.Run("returns empty when no gateway override is set", func(t *testing.T) {
		core.DefaultCLIConfig = &core.CLIConfig{}
		got := operatorEnvOverrides("", "")
		if len(got) != 3 {
			t.Fatalf("expected gateway otel, default analytics ingest, and registry endpoint env only, got %v", got)
		}
		requireOperatorEnvVar(t, got, "MCP_GATEWAY_OTEL_EXPORTER_OTLP_ENDPOINT", defaultGatewayOTELExporterOTLPEndpoint)
		requireOperatorEnvVar(t, got, "MCP_ANALYTICS_INGEST_URL", defaultAnalyticsIngestURL)
		requireOperatorEnvVarNonEmpty(t, got, "MCP_REGISTRY_ENDPOINT")
	})

	t.Run("returns gateway proxy image override", func(t *testing.T) {
		core.DefaultCLIConfig = &core.CLIConfig{GatewayProxyImage: "example.com/mcp-gateway:latest"}
		got := operatorEnvOverrides("", "")
		if len(got) != 4 {
			t.Fatalf("expected gateway, analytics, and registry endpoint env overrides, got %d (%v)", len(got), got)
		}
		requireOperatorEnvVar(t, got, "MCP_GATEWAY_PROXY_IMAGE", "example.com/mcp-gateway:latest")
		requireOperatorEnvVar(t, got, "MCP_GATEWAY_OTEL_EXPORTER_OTLP_ENDPOINT", defaultGatewayOTELExporterOTLPEndpoint)
		requireOperatorEnvVar(t, got, "MCP_ANALYTICS_INGEST_URL", defaultAnalyticsIngestURL)
		requireOperatorEnvVarNonEmpty(t, got, "MCP_REGISTRY_ENDPOINT")
	})

	t.Run("prefers explicit setup image over config override", func(t *testing.T) {
		core.DefaultCLIConfig = &core.CLIConfig{
			GatewayProxyImage:  "example.com/mcp-gateway:config",
			AnalyticsIngestURL: "http://custom-analytics-ingest",
		}
		got := operatorEnvOverrides("example.com/mcp-gateway:setup", "")
		if len(got) != 4 {
			t.Fatalf("expected gateway, analytics, and registry endpoint env overrides, got %d (%v)", len(got), got)
		}
		requireOperatorEnvVar(t, got, "MCP_GATEWAY_PROXY_IMAGE", "example.com/mcp-gateway:setup")
		requireOperatorEnvVar(t, got, "MCP_GATEWAY_OTEL_EXPORTER_OTLP_ENDPOINT", defaultGatewayOTELExporterOTLPEndpoint)
		requireOperatorEnvVar(t, got, "MCP_ANALYTICS_INGEST_URL", "http://custom-analytics-ingest")
		requireOperatorEnvVarNonEmpty(t, got, "MCP_REGISTRY_ENDPOINT")
	})

	t.Run("preserves existing gateway otel endpoint when configured", func(t *testing.T) {
		core.DefaultCLIConfig = &core.CLIConfig{}
		got := operatorEnvOverrides("", "http://custom-collector.mcp-observability.svc.cluster.local:4318")
		if len(got) != 3 {
			t.Fatalf("expected gateway otel, default analytics ingest, and registry endpoint env only, got %v", got)
		}
		requireOperatorEnvVar(t, got, "MCP_GATEWAY_OTEL_EXPORTER_OTLP_ENDPOINT", "http://custom-collector.mcp-observability.svc.cluster.local:4318")
		requireOperatorEnvVar(t, got, "MCP_ANALYTICS_INGEST_URL", defaultAnalyticsIngestURL)
		requireOperatorEnvVarNonEmpty(t, got, "MCP_REGISTRY_ENDPOINT")
	})

	t.Run("prefers explicit gateway otel endpoint over existing operator value", func(t *testing.T) {
		core.DefaultCLIConfig = &core.CLIConfig{GatewayOTLPEndpoint: "https://otel.example.com/v1/traces"}
		got := operatorEnvOverrides("", "http://custom-collector.mcp-observability.svc.cluster.local:4318")
		if len(got) != 3 {
			t.Fatalf("expected gateway otel, default analytics ingest, and registry endpoint env only, got %v", got)
		}
		requireOperatorEnvVar(t, got, "MCP_GATEWAY_OTEL_EXPORTER_OTLP_ENDPOINT", "https://otel.example.com/v1/traces")
		requireOperatorEnvVar(t, got, "MCP_ANALYTICS_INGEST_URL", defaultAnalyticsIngestURL)
		requireOperatorEnvVarNonEmpty(t, got, "MCP_REGISTRY_ENDPOINT")
	})

	t.Run("uses analytics ingest override when configured", func(t *testing.T) {
		core.DefaultCLIConfig = &core.CLIConfig{AnalyticsIngestURL: "http://custom-analytics-ingest"}
		got := operatorEnvOverrides("", "")
		if len(got) != 3 {
			t.Fatalf("expected gateway otel, analytics ingest, and registry endpoint env only, got %d (%v)", len(got), got)
		}
		requireOperatorEnvVar(t, got, "MCP_GATEWAY_OTEL_EXPORTER_OTLP_ENDPOINT", defaultGatewayOTELExporterOTLPEndpoint)
		requireOperatorEnvVar(t, got, "MCP_ANALYTICS_INGEST_URL", "http://custom-analytics-ingest")
		requireOperatorEnvVarNonEmpty(t, got, "MCP_REGISTRY_ENDPOINT")
	})

	t.Run("includes ingress readiness mode when configured", func(t *testing.T) {
		core.DefaultCLIConfig = &core.CLIConfig{IngressReadinessMode: "permissive"}
		got := operatorEnvOverrides("", "")
		if len(got) != 4 {
			t.Fatalf("expected analytics, ingress readiness, and registry endpoint env overrides, got %v", got)
		}
		requireOperatorEnvVar(t, got, "MCP_GATEWAY_OTEL_EXPORTER_OTLP_ENDPOINT", defaultGatewayOTELExporterOTLPEndpoint)
		requireOperatorEnvVar(t, got, "MCP_ANALYTICS_INGEST_URL", defaultAnalyticsIngestURL)
		requireOperatorEnvVar(t, got, "MCP_INGRESS_READINESS_MODE", "permissive")
		requireOperatorEnvVarNonEmpty(t, got, "MCP_REGISTRY_ENDPOINT")
	})

	t.Run("includes registry endpoint and ingress host when configured", func(t *testing.T) {
		core.DefaultCLIConfig = &core.CLIConfig{
			RegistryEndpoint:    "10.43.39.164:5000",
			RegistryIngressHost: "registry.local",
		}
		got := operatorEnvOverrides("", "")
		if len(got) != 4 {
			t.Fatalf("expected analytics plus registry env overrides, got %v", got)
		}
		requireOperatorEnvVar(t, got, "MCP_GATEWAY_OTEL_EXPORTER_OTLP_ENDPOINT", defaultGatewayOTELExporterOTLPEndpoint)
		requireOperatorEnvVar(t, got, "MCP_ANALYTICS_INGEST_URL", defaultAnalyticsIngestURL)
		requireOperatorEnvVar(t, got, "MCP_REGISTRY_ENDPOINT", "10.43.39.164:5000")
		requireOperatorEnvVar(t, got, "MCP_REGISTRY_INGRESS_HOST", "registry.local")
	})

	t.Run("uses websecure ingress defaults when mcp host has tls issuer", func(t *testing.T) {
		core.DefaultCLIConfig = &core.CLIConfig{
			McpIngressHost:            "mcp.mcpruntime.org",
			RegistryClusterIssuerName: "letsencrypt-prod",
		}
		got := operatorEnvOverrides("", "")
		requireOperatorEnvVar(t, got, "MCP_DEFAULT_INGRESS_HOST", "mcp.mcpruntime.org")
		requireOperatorEnvVar(t, got, "MCP_DEFAULT_INGRESS_ENTRYPOINTS", "websecure")
		requireOperatorEnvVar(t, got, "MCP_DEFAULT_INGRESS_TLS", "true")
	})

	t.Run("passes through platform ingress TLS namespace", func(t *testing.T) {
		t.Setenv("MCP_DEFAULT_INGRESS_TLS_SECRET_NAMESPACE", "mcp-platform")
		core.DefaultCLIConfig = &core.CLIConfig{}
		got := operatorEnvOverrides("", "")
		requireOperatorEnvVar(t, got, "MCP_DEFAULT_INGRESS_TLS_SECRET_NAMESPACE", "mcp-platform")
	})
}

func TestDeployOperatorManifestsWithKubectlPreservesExistingGatewayOTLPEndpoint(t *testing.T) {
	orig := core.DefaultCLIConfig
	core.DefaultCLIConfig = &core.CLIConfig{}
	t.Cleanup(func() {
		core.DefaultCLIConfig = orig
	})

	root := repoRootForTest(t)
	origDir, err := os.Getwd()
	if err != nil {
		t.Fatalf("get working dir: %v", err)
	}
	if err := os.Chdir(root); err != nil {
		t.Fatalf("chdir to repo root: %v", err)
	}
	t.Cleanup(func() {
		_ = os.Chdir(origDir)
	})

	const customEndpoint = "http://custom-collector.mcp-observability.svc.cluster.local:4318"
	var managerManifest string
	mock := &core.MockExecutor{
		CommandFunc: func(spec core.ExecSpec) *core.MockCommand {
			cmd := &core.MockCommand{Args: spec.Args}
			if commandHasArgs(spec, "get", "deployment/"+core.OperatorDeploymentName, "-n", core.NamespaceMCPRuntime) && strings.Contains(strings.Join(spec.Args, " "), gatewayOTELExporterOTLPEndpointEnv) {
				cmd.OutputData = []byte(customEndpoint)
			}
			if isOperatorManagerApplyArgs(spec.Args) {
				cmd.RunFunc = func() error {
					data, err := io.ReadAll(cmd.StdinR)
					if err != nil {
						return err
					}
					managerManifest = string(data)
					return nil
				}
			}
			return cmd
		},
	}
	kubectl := core.NewTestKubectlClient(mock)
	swapDefaultKubectlClientForTest(t, kubectl)

	if err := deployOperatorManifestsWithKubectl(kubectl, zap.NewNop(), "registry.example.com/mcp-runtime-operator:dev", "", nil, ""); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.Contains(managerManifest, "name: MCP_GATEWAY_OTEL_EXPORTER_OTLP_ENDPOINT") ||
		!strings.Contains(managerManifest, "value: "+customEndpoint) {
		t.Fatalf("expected manager manifest to preserve existing gateway OTLP endpoint, got:\n%s", managerManifest)
	}
	if strings.Contains(managerManifest, "value: "+defaultGatewayOTELExporterOTLPEndpoint) {
		t.Fatalf("expected manager manifest not to overwrite custom gateway OTLP endpoint with default, got:\n%s", managerManifest)
	}
}

func TestDeployOperatorManifestsWithKubectl(t *testing.T) {

	root := repoRootForTest(t)
	origDir, err := os.Getwd()
	if err != nil {
		t.Fatalf("get working dir: %v", err)
	}
	if err := os.Chdir(root); err != nil {
		t.Fatalf("chdir to repo root: %v", err)
	}
	t.Cleanup(func() {
		_ = os.Chdir(origDir)
	})

	var managerManifest string
	var webhookTLSSecretManifest string
	var webhookServiceManifest string
	var webhookConfigManifest string
	mock := &core.MockExecutor{
		CommandFunc: func(spec core.ExecSpec) *core.MockCommand {
			cmd := &core.MockCommand{Args: spec.Args}
			if isOperatorManagerApplyArgs(spec.Args) {
				cmd.RunFunc = func() error {
					data, err := io.ReadAll(cmd.StdinR)
					if err != nil {
						return err
					}
					managerManifest = string(data)
					return nil
				}
			} else if commandHasArgs(spec, "apply", "-f", "-") {
				cmd.RunFunc = func() error {
					data, err := io.ReadAll(cmd.StdinR)
					if err != nil {
						return err
					}
					manifest := string(data)
					switch {
					case strings.Contains(manifest, "name: "+operatorWebhookSecretName):
						webhookTLSSecretManifest = manifest
					case strings.Contains(manifest, "kind: Service") && strings.Contains(manifest, operatorWebhookServiceName):
						webhookServiceManifest = manifest
					case strings.Contains(manifest, "MutatingWebhookConfiguration") || strings.Contains(manifest, "ValidatingWebhookConfiguration"):
						webhookConfigManifest = manifest
					}
					return nil
				}
			}
			return cmd
		},
	}
	kubectl := core.NewTestKubectlClient(mock)
	swapDefaultKubectlClientForTest(t, kubectl)

	operatorImage := "registry.example.com/mcp-runtime-operator:dev"
	gatewayProxyImage := "registry.example.com/mcp-gateway:dev"
	operatorArgs := []string{
		"--metrics-bind-address=:9090",
		"--health-probe-bind-address=:9091",
	}
	if err := deployOperatorManifestsWithKubectl(kubectl, zap.NewNop(), operatorImage, gatewayProxyImage, operatorArgs, ""); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if managerManifest == "" {
		t.Fatal("expected manager manifest to be captured")
	}
	if !strings.Contains(managerManifest, "image: "+operatorImage) {
		t.Fatalf("expected manager manifest to include image %q", operatorImage)
	}
	if !strings.Contains(managerManifest, "imagePullPolicy: Always") {
		t.Fatalf("expected non-test operator image to preserve imagePullPolicy Always, got:\n%s", managerManifest)
	}
	if !strings.Contains(managerManifest, "- --leader-elect") {
		t.Fatalf("expected manager manifest to preserve leader election flag, got:\n%s", managerManifest)
	}
	if !strings.Contains(managerManifest, "- --metrics-bind-address=:9090") {
		t.Fatalf("expected manager manifest to include custom metrics arg, got:\n%s", managerManifest)
	}
	if !strings.Contains(managerManifest, "- --health-probe-bind-address=:9091") {
		t.Fatalf("expected manager manifest to include custom probe arg, got:\n%s", managerManifest)
	}
	if !strings.Contains(managerManifest, "name: MCP_GATEWAY_PROXY_IMAGE") || !strings.Contains(managerManifest, "value: "+gatewayProxyImage) {
		t.Fatalf("expected manager manifest to include gateway proxy image env, got:\n%s", managerManifest)
	}
	if !strings.Contains(managerManifest, "name: MCP_ANALYTICS_INGEST_URL") || !strings.Contains(managerManifest, "value: "+defaultAnalyticsIngestURL) {
		t.Fatalf("expected manager manifest to include analytics ingest env, got:\n%s", managerManifest)
	}
	if !strings.Contains(managerManifest, "name: MCP_ENABLE_WEBHOOKS") || !strings.Contains(managerManifest, "value: \"true\"") {
		t.Fatalf("expected manager manifest to enable webhooks, got:\n%s", managerManifest)
	}
	if !strings.Contains(managerManifest, "secretName: "+operatorWebhookSecretName) ||
		!strings.Contains(managerManifest, "mountPath: "+operatorWebhookCertDir) {
		t.Fatalf("expected manager manifest to mount webhook cert secret, got:\n%s", managerManifest)
	}
	if !strings.Contains(managerManifest, operatorWebhookCertHashAnnotation+":") {
		t.Fatalf("expected manager manifest to include webhook cert hash annotation, got:\n%s", managerManifest)
	}
	if !strings.Contains(webhookTLSSecretManifest, "name: "+operatorWebhookSecretName) ||
		!strings.Contains(webhookTLSSecretManifest, "tls.crt:") ||
		!strings.Contains(webhookTLSSecretManifest, "tls.key:") {
		t.Fatalf("expected webhook TLS secret manifest, got:\n%s", webhookTLSSecretManifest)
	}
	if !strings.Contains(webhookServiceManifest, "name: "+operatorWebhookServiceName) {
		t.Fatalf("expected webhook service manifest, got:\n%s", webhookServiceManifest)
	}
	if !strings.Contains(webhookConfigManifest, "caBundle:") ||
		!strings.Contains(webhookConfigManifest, "name: "+operatorWebhookServiceName) {
		t.Fatalf("expected webhook configuration with caBundle, got:\n%s", webhookConfigManifest)
	}

	var (
		hasCRD          bool
		hasRBAC         bool
		hasManagerApply bool
		hasNamespace    bool
	)
	for _, cmd := range mock.Commands {
		if commandHasArgs(cmd, "apply", "--validate=false", "-f", "config/crd/bases") {
			hasCRD = true
		}
		if commandHasArgs(cmd, "apply", "-k", "config/rbac/") {
			hasRBAC = true
		}
		if commandHasArgs(cmd, "delete", "deployment/"+core.OperatorDeploymentName, "-n", core.NamespaceMCPRuntime, "--ignore-not-found") {
			t.Fatalf("operator setup must not delete the existing deployment before apply: %v", cmd.Args)
		}
		if isOperatorManagerApplyArgs(cmd.Args) {
			hasManagerApply = true
		}
		if idx := argIndex(cmd.Args, "-f"); idx != -1 && idx+1 < len(cmd.Args) {
			path := cmd.Args[idx+1]
			if path == "-" {
				hasNamespace = true
			}
		}
	}
	if !hasCRD || !hasRBAC || !hasManagerApply || !hasNamespace {
		t.Fatalf("missing expected kubectl commands: crd=%t rbac=%t manager=%t namespace=%t", hasCRD, hasRBAC, hasManagerApply, hasNamespace)
	}
}

func TestDeployOperatorManifestsWithKubectlInjectsImagePullSecret(t *testing.T) {
	root := repoRootForTest(t)
	origDir, err := os.Getwd()
	if err != nil {
		t.Fatalf("get working dir: %v", err)
	}
	if err := os.Chdir(root); err != nil {
		t.Fatalf("chdir to repo root: %v", err)
	}
	t.Cleanup(func() {
		_ = os.Chdir(origDir)
	})

	var managerManifest string
	mock := &core.MockExecutor{
		CommandFunc: func(spec core.ExecSpec) *core.MockCommand {
			cmd := &core.MockCommand{Args: spec.Args}
			if isOperatorManagerApplyArgs(spec.Args) {
				cmd.RunFunc = func() error {
					data, err := io.ReadAll(cmd.StdinR)
					if err != nil {
						return err
					}
					managerManifest = string(data)
					return nil
				}
			}
			return cmd
		},
	}
	kubectl := core.NewTestKubectlClient(mock)
	swapDefaultKubectlClientForTest(t, kubectl)

	if err := deployOperatorManifestsWithKubectl(kubectl, zap.NewNop(), "registry.example.com/mcp-runtime-operator:dev", "", nil, "platform-pull-secret"); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.Contains(managerManifest, "imagePullSecrets:") || !strings.Contains(managerManifest, "name: platform-pull-secret") {
		t.Fatalf("expected manager manifest to include imagePullSecrets, got:\n%s", managerManifest)
	}
}

func TestEnsureRepoManagedTraefikMiddlewareResourcesAppliesMiddlewareSupportToRepoManagedController(t *testing.T) {
	root := repoRootForTest(t)
	origDir, err := os.Getwd()
	if err != nil {
		t.Fatalf("get working dir: %v", err)
	}
	if err := os.Chdir(root); err != nil {
		t.Fatalf("chdir to repo root: %v", err)
	}
	t.Cleanup(func() {
		_ = os.Chdir(origDir)
	})

	var created []*core.MockCommand
	mock := &core.MockExecutor{
		CommandFunc: func(spec core.ExecSpec) *core.MockCommand {
			cmd := &core.MockCommand{Args: spec.Args}
			created = append(created, cmd)
			switch {
			case commandHasArgs(spec, "get", "deployment", "-A", "--no-headers", "-o", "custom-columns=NS:.metadata.namespace,NAME:.metadata.name"):
				cmd.OutputData = []byte("traefik traefik\n")
			case commandHasArgs(spec, "get", "deployment", "traefik", "-n", "traefik", "-o", "json"):
				cmd.OutputData = []byte(`{"spec":{"template":{"spec":{"containers":[{"name":"traefik","args":["--providers.kubernetesingress=true"],"volumeMounts":[]}],"volumes":[]}}}}`)
			}
			return cmd
		},
	}
	kubectl := core.NewTestKubectlClient(mock)

	if err := ensureRepoManagedTraefikMiddlewareResources(kubectl, zap.NewNop()); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	var (
		hasLookup       bool
		hasDynamicApply bool
		hasPluginApply  bool
		hasPatch        bool
	)
	for _, cmd := range mock.Commands {
		if commandHasArgs(cmd, "get", "deployment", "-A", "--no-headers", "-o", "custom-columns=NS:.metadata.namespace,NAME:.metadata.name") {
			hasLookup = true
		}
		if commandHasArgs(cmd, "patch", "deployment", "traefik", "-n", "traefik", "--type=json") {
			hasPatch = true
		}
	}
	for _, cmd := range created {
		if cmd.StdinR == nil {
			continue
		}
		data, err := io.ReadAll(cmd.StdinR)
		if err != nil {
			t.Fatalf("read stdin: %v", err)
		}
		body := string(data)
		if strings.Contains(body, "name: traefik-dynamic") && strings.Contains(body, "namespace: traefik") {
			hasDynamicApply = true
			if !strings.Contains(body, "preserveLocationHeader: true") {
				t.Fatal("Grafana sign-in redirects must keep their relative public Location header")
			}
		}
		if strings.Contains(body, "name: traefik-plugin-pii-redactor") && strings.Contains(body, "namespace: traefik") {
			hasPluginApply = true
		}
	}
	if !hasLookup {
		t.Fatal("expected active traefik deployment lookup")
	}
	if !hasDynamicApply {
		t.Fatal("expected traefik dynamic-config apply")
	}
	if !hasPluginApply {
		t.Fatal("expected traefik plugin-source apply")
	}
	if !hasPatch {
		t.Fatal("expected traefik deployment patch")
	}
}

func TestEnsureRepoManagedTraefikMiddlewareResourcesAppliesMiddlewareSupportToExternalController(t *testing.T) {
	var created []*core.MockCommand
	mock := &core.MockExecutor{
		CommandFunc: func(spec core.ExecSpec) *core.MockCommand {
			cmd := &core.MockCommand{Args: spec.Args}
			created = append(created, cmd)
			switch {
			case commandHasArgs(spec, "get", "deployment", "-A", "--no-headers", "-o", "custom-columns=NS:.metadata.namespace,NAME:.metadata.name"):
				cmd.OutputData = []byte("kube-system traefik\n")
			case commandHasArgs(spec, "get", "deployment", "traefik", "-n", "kube-system", "-o", "json"):
				cmd.OutputData = []byte(`{"spec":{"template":{"spec":{"containers":[{"name":"sidecar","args":[],"volumeMounts":[]},{"name":"traefik","args":["--providers.kubernetesingress"],"volumeMounts":[{"name":"data","mountPath":"/data"}]}],"volumes":[{"name":"data"}]}}}}`)
			}
			return cmd
		},
	}
	kubectl := core.NewTestKubectlClient(mock)

	if err := ensureRepoManagedTraefikMiddlewareResources(kubectl, zap.NewNop()); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	var (
		hasDynamicApply bool
		hasPluginApply  bool
		hasPatch        bool
	)
	for _, cmd := range mock.Commands {
		if commandHasArgs(cmd, "patch", "deployment", "traefik", "-n", "kube-system", "--type=json") {
			hasPatch = true
			if idx := argIndex(cmd.Args, "-p"); idx != -1 && idx+1 < len(cmd.Args) {
				patchBody := cmd.Args[idx+1]
				if !strings.Contains(patchBody, "/spec/template/spec/containers/1/") {
					t.Fatalf("expected patch to target traefik container index, got %s", patchBody)
				}
			}
		}
	}
	for _, cmd := range created {
		if cmd.StdinR == nil {
			continue
		}
		data, err := io.ReadAll(cmd.StdinR)
		if err != nil {
			t.Fatalf("read stdin: %v", err)
		}
		body := string(data)
		if strings.Contains(body, "name: traefik-dynamic") && strings.Contains(body, "namespace: kube-system") {
			hasDynamicApply = true
			if !strings.Contains(body, "preserveLocationHeader: true") {
				t.Fatal("external Traefik must preserve the public Grafana sign-in redirect")
			}
		}
		if strings.Contains(body, "name: traefik-plugin-pii-redactor") && strings.Contains(body, "namespace: kube-system") {
			hasPluginApply = true
		}
	}
	if !hasDynamicApply {
		t.Fatal("expected external traefik dynamic-config apply")
	}
	if !hasPluginApply {
		t.Fatal("expected external traefik plugin-source apply")
	}
	if !hasPatch {
		t.Fatal("expected external traefik deployment patch")
	}
}

func TestPatchTraefikDeploymentForFileMiddlewareSupportTreatsMountPathAsIdempotent(t *testing.T) {
	mock := &core.MockExecutor{
		CommandFunc: func(spec core.ExecSpec) *core.MockCommand {
			cmd := &core.MockCommand{Args: spec.Args}
			switch {
			case commandHasArgs(spec, "get", "deployment", "traefik", "-n", "traefik", "-o", "json"):
				cmd.OutputData = []byte(`{"spec":{"template":{"spec":{"containers":[{"name":"traefik","args":["--providers.file.filename=/etc/traefik/dynamic/dynamic.yml","--providers.file.watch=true","--experimental.localplugins.pii-redactor.modulename=github.com/Agent-Hellboy/mcp-runtime/traefik-plugins/pii-redactor","--experimental.localPlugins.spiffe-identity.moduleName=github.com/Agent-Hellboy/mcp-runtime/traefik-plugins/spiffe-identity"],"volumeMounts":[{"name":"traefik-dynamic","mountPath":"/etc/traefik/dynamic"},{"name":"traefik-plugin-source","mountPath":"/plugins-local/src/github.com/Agent-Hellboy/mcp-runtime/traefik-plugins/pii-redactor"},{"name":"spiffe-identity-plugin","mountPath":"/plugins-local/src/github.com/Agent-Hellboy/mcp-runtime/traefik-plugins/spiffe-identity"},{"name":"traefik-plugin-storage","mountPath":"/plugins-storage"}]}],"volumes":[{"name":"traefik-dynamic"},{"name":"traefik-plugin-source"},{"name":"spiffe-identity-plugin"},{"name":"traefik-plugin-storage"}]}}}}`)
			case commandHasArgs(spec, "patch", "deployment", "traefik", "-n", "traefik", "--type=json"):
				t.Fatalf("did not expect duplicate patch when middleware mount paths already exist: %v", spec.Args)
			}
			return cmd
		},
	}
	kubectl := core.NewTestKubectlClient(mock)

	if err := patchTraefikDeploymentForFileMiddlewareSupport(kubectl, "traefik"); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestEnsureRepoManagedTraefikMiddlewareResourcesSkipsWhenMissing(t *testing.T) {
	mock := &core.MockExecutor{
		CommandFunc: func(spec core.ExecSpec) *core.MockCommand {
			cmd := &core.MockCommand{Args: spec.Args}
			if commandHasArgs(spec, "get", "deployment", "-A", "--no-headers", "-o", "custom-columns=NS:.metadata.namespace,NAME:.metadata.name") {
				cmd.OutputData = []byte("")
			}
			return cmd
		},
	}
	kubectl := core.NewTestKubectlClient(mock)

	if err := ensureRepoManagedTraefikMiddlewareResources(kubectl, zap.NewNop()); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	for _, cmd := range mock.Commands {
		if idx := argIndex(cmd.Args, "-f"); idx != -1 && idx+1 < len(cmd.Args) {
			t.Fatalf("did not expect manifest apply when repo-managed traefik is absent, got %v", cmd.Args)
		}
	}
}

func TestDeployOperatorManifestsWithKubectlUsesIfNotPresentForTestModeImage(t *testing.T) {

	root := repoRootForTest(t)
	origDir, err := os.Getwd()
	if err != nil {
		t.Fatalf("get working dir: %v", err)
	}
	if err := os.Chdir(root); err != nil {
		t.Fatalf("chdir to repo root: %v", err)
	}
	t.Cleanup(func() {
		_ = os.Chdir(origDir)
	})

	var managerManifest string
	mock := &core.MockExecutor{
		CommandFunc: func(spec core.ExecSpec) *core.MockCommand {
			cmd := &core.MockCommand{Args: spec.Args}
			if isOperatorManagerApplyArgs(spec.Args) {
				cmd.RunFunc = func() error {
					data, err := io.ReadAll(cmd.StdinR)
					if err != nil {
						return err
					}
					managerManifest = string(data)
					return nil
				}
			}
			return cmd
		},
	}
	kubectl := core.NewTestKubectlClient(mock)
	swapDefaultKubectlClientForTest(t, kubectl)

	if err := deployOperatorManifestsWithKubectl(kubectl, zap.NewNop(), testModeOperatorImage, "", nil, ""); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if managerManifest == "" {
		t.Fatal("expected manager manifest to be captured")
	}
	if !strings.Contains(managerManifest, "imagePullPolicy: IfNotPresent") {
		t.Fatalf("expected test mode operator image to use IfNotPresent, got:\n%s", managerManifest)
	}
}

func TestDeployOperatorManifestsWithKubectlCRDError(t *testing.T) {
	mockErr := errors.New("apply crd failed")
	mock := &core.MockExecutor{
		CommandFunc: func(spec core.ExecSpec) *core.MockCommand {
			cmd := &core.MockCommand{Args: spec.Args}
			if commandHasArgs(spec, "apply", "--validate=false", "-f", "config/crd/bases") {
				cmd.RunErr = mockErr
			}
			return cmd
		},
	}
	kubectl := core.NewTestKubectlClient(mock)

	if err := deployOperatorManifestsWithKubectl(kubectl, zap.NewNop(), "example", "", nil, ""); err == nil {
		t.Fatal("expected error")
	}
}

func TestDeployOperatorManifestsWithKubectlRBACError(t *testing.T) {

	mockErr := errors.New("apply rbac failed")
	mock := &core.MockExecutor{
		CommandFunc: func(spec core.ExecSpec) *core.MockCommand {
			cmd := &core.MockCommand{Args: spec.Args}
			if commandHasArgs(spec, "apply", "-k", "config/rbac/") {
				cmd.RunErr = mockErr
			}
			return cmd
		},
	}
	kubectl := core.NewTestKubectlClient(mock)
	swapDefaultKubectlClientForTest(t, kubectl)

	if err := deployOperatorManifestsWithKubectl(kubectl, zap.NewNop(), "example", "", nil, ""); err == nil {
		t.Fatal("expected error")
	}
}

func TestDeployOperatorManifestsWithKubectlManagerApplyError(t *testing.T) {

	root := repoRootForTest(t)
	origDir, err := os.Getwd()
	if err != nil {
		t.Fatalf("get working dir: %v", err)
	}
	if err := os.Chdir(root); err != nil {
		t.Fatalf("chdir to repo root: %v", err)
	}
	t.Cleanup(func() {
		_ = os.Chdir(origDir)
	})

	mockErr := errors.New("apply manager failed")
	mock := &core.MockExecutor{
		CommandFunc: func(spec core.ExecSpec) *core.MockCommand {
			cmd := &core.MockCommand{Args: spec.Args}
			if isOperatorManagerApplyArgs(spec.Args) {
				cmd.RunErr = mockErr
			}
			return cmd
		},
	}
	kubectl := core.NewTestKubectlClient(mock)
	swapDefaultKubectlClientForTest(t, kubectl)

	if err := deployOperatorManifestsWithKubectl(kubectl, zap.NewNop(), "example", "", nil, ""); err == nil {
		t.Fatal("expected error")
	}
}

// An external Traefik (k3s kube-system) patched by an older setup has only the
// pii-redactor plugin; rerunning setup must add spiffe-identity, or the OAuth
// IngressRoutes that reference it are dropped by Traefik.
func TestTraefikMiddlewarePatchAddsSpiffeIdentityToExistingInstall(t *testing.T) {
	var spec traefikDeploymentSpec
	raw := `{"spec":{"template":{"spec":{"containers":[{"name":"traefik","args":["--providers.file.filename=/etc/traefik/dynamic/dynamic.yml","--providers.file.watch=true","--experimental.localplugins.pii-redactor.modulename=github.com/Agent-Hellboy/mcp-runtime/traefik-plugins/pii-redactor"],"volumeMounts":[{"name":"traefik-dynamic","mountPath":"/etc/traefik/dynamic"},{"name":"traefik-plugin-source","mountPath":"/plugins-local/src/github.com/Agent-Hellboy/mcp-runtime/traefik-plugins/pii-redactor"},{"name":"traefik-plugins","mountPath":"/plugins-storage"}]}],"volumes":[{"name":"traefik-dynamic"},{"name":"traefik-plugin-source"},{"name":"traefik-plugins"}]}}}}`
	if err := json.Unmarshal([]byte(raw), &spec); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	patch, err := traefikMiddlewarePatch(spec, "kube-system")
	if err != nil {
		t.Fatalf("traefikMiddlewarePatch: %v", err)
	}
	var ops []jsonPatchOperation
	if err := json.Unmarshal(patch, &ops); err != nil {
		t.Fatalf("unmarshal patch: %v", err)
	}
	if len(ops) != 3 {
		t.Fatalf("ops = %+v, want only the spiffe-identity arg, mount, and volume", ops)
	}
	if arg, _ := ops[0].Value.(string); !strings.Contains(arg, "localplugins.spiffe-identity.modulename=") {
		t.Fatalf("first op = %+v, want the spiffe-identity plugin arg", ops[0])
	}
	volume, _ := ops[2].Value.(map[string]any)
	if configMap, _ := volume["configMap"].(map[string]any); configMap["name"] != "traefik-plugin-spiffe-identity" {
		t.Fatalf("volume op = %+v, want the spiffe-identity plugin ConfigMap", ops[2])
	}
}
