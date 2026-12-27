package platform

import (
	"encoding/base64"
	"io"
	"mcp-runtime/internal/cli/core"
	"mcp-runtime/internal/cli/registry/config"
	setupplan "mcp-runtime/internal/cli/setup/plan"
	"strings"
	"testing"
)

func TestConfigureProvisionedRegistryEnv(t *testing.T) {
	t.Setenv("MCP_PLATFORM_MODE", setupplan.PlatformModeOrg)
	t.Run("returns nil when registry not set", func(t *testing.T) {
		mock := &core.MockExecutor{}
		kubectl := core.NewTestKubectlClient(mock)

		if err := configureProvisionedRegistryEnvWithKubectl(kubectl, nil, ""); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(mock.Commands) > 0 {
			t.Fatalf("expected no kubectl calls, got %v", mock.Commands)
		}
	})

	t.Run("sets URL only when no credentials", func(t *testing.T) {
		mock := &core.MockExecutor{}
		kubectl := core.NewTestKubectlClient(mock)
		ext := &config.ExternalRegistryConfig{URL: "registry.example.com"}

		if err := configureProvisionedRegistryEnvWithKubectl(kubectl, ext, ""); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(mock.Commands) != 1 {
			t.Fatalf("expected 1 kubectl call, got %d", len(mock.Commands))
		}
		cmd := mock.LastCommand()
		if !contains(cmd.Args, "set") || !contains(cmd.Args, "env") || !contains(cmd.Args, "deployment/mcp-runtime-operator-controller-manager") {
			t.Fatalf("unexpected args: %v", cmd.Args)
		}
		if !contains(cmd.Args, "PROVISIONED_REGISTRY_URL=registry.example.com") {
			t.Fatalf("expected URL env in args: %v", cmd.Args)
		}
		if contains(cmd.Args, "PROVISIONED_REGISTRY_SECRET_NAME="+defaultRegistrySecretName) {
			t.Fatalf("did not expect secret name when no creds: %v", cmd.Args)
		}
	})

	t.Run("creates operator secret and sets secret env when credentials provided in org mode", func(t *testing.T) {
		var envData string
		var applyInputs []string
		mock := &core.MockExecutor{
			CommandFunc: func(spec core.ExecSpec) *core.MockCommand {
				cmd := &core.MockCommand{Args: spec.Args}
				if contains(spec.Args, "create") && contains(spec.Args, "secret") {
					cmd.RunFunc = func() error {
						if cmd.StdinR != nil {
							data, _ := io.ReadAll(cmd.StdinR)
							envData = string(data)
						}
						if cmd.StdoutW != nil {
							_, _ = cmd.StdoutW.Write([]byte("apiVersion: v1\nkind: Secret\n"))
						}
						return nil
					}
				}
				if contains(spec.Args, "apply") && contains(spec.Args, "-f") && contains(spec.Args, "-") {
					cmd.RunFunc = func() error {
						if cmd.StdinR != nil {
							data, _ := io.ReadAll(cmd.StdinR)
							applyInputs = append(applyInputs, string(data))
						}
						return nil
					}
				}
				return cmd
			},
		}
		kubectl := core.NewTestKubectlClient(mock)
		ext := &config.ExternalRegistryConfig{
			URL:      "registry.example.com",
			Username: "user",
			Password: "pass",
		}

		if err := configureProvisionedRegistryEnvWithKubectl(kubectl, ext, ""); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(mock.Commands) != 5 {
			t.Fatalf("expected 5 kubectl calls, got %d", len(mock.Commands))
		}
		if !strings.Contains(envData, "PROVISIONED_REGISTRY_USERNAME=user") || !strings.Contains(envData, "PROVISIONED_REGISTRY_PASSWORD=pass") {
			t.Fatalf("unexpected env data: %q", envData)
		}
		foundDockerConfig := false
		for _, input := range applyInputs {
			if strings.Contains(input, "kubernetes.io/dockerconfigjson") {
				foundDockerConfig = true
				break
			}
		}
		if !foundDockerConfig {
			t.Fatalf("expected org catalog image pull secret")
		}

		setEnv := mock.Commands[len(mock.Commands)-1]
		if !contains(setEnv.Args, "PROVISIONED_REGISTRY_SECRET_NAME="+defaultRegistrySecretName) {
			t.Fatalf("expected secret name env, got %v", setEnv.Args)
		}
		if !contains(setEnv.Args, "--from=secret/"+defaultRegistrySecretName) {
			t.Fatalf("expected from=secret arg, got %v", setEnv.Args)
		}
	})

	t.Run("creates catalog image pull secret when credentials provided in shared mode", func(t *testing.T) {
		t.Setenv("MCP_PLATFORM_MODE", setupplan.PlatformModePublic)
		var applyInputs []string
		mock := &core.MockExecutor{
			CommandFunc: func(spec core.ExecSpec) *core.MockCommand {
				cmd := &core.MockCommand{Args: spec.Args}
				if contains(spec.Args, "create") && contains(spec.Args, "secret") {
					cmd.RunFunc = func() error {
						if cmd.StdoutW != nil {
							_, _ = cmd.StdoutW.Write([]byte("apiVersion: v1\nkind: Secret\n"))
						}
						return nil
					}
				}
				if contains(spec.Args, "apply") && contains(spec.Args, "-f") && contains(spec.Args, "-") {
					cmd.RunFunc = func() error {
						if cmd.StdinR != nil {
							data, _ := io.ReadAll(cmd.StdinR)
							applyInputs = append(applyInputs, string(data))
						}
						return nil
					}
				}
				return cmd
			},
		}
		kubectl := core.NewTestKubectlClient(mock)
		ext := &config.ExternalRegistryConfig{
			URL:      "registry.example.com",
			Username: "user",
			Password: "pass",
		}

		if err := configureProvisionedRegistryEnvWithKubectl(kubectl, ext, ""); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(mock.Commands) != 5 {
			t.Fatalf("expected 5 kubectl calls, got %d", len(mock.Commands))
		}
		foundDockerConfig := false
		var namespaceLabels map[string]string
		for _, input := range applyInputs {
			if labels, ok := namespaceLabelsFromManifest(t, input, setupplan.DefaultOrgCatalogNamespace); ok {
				namespaceLabels = labels
			}
			if strings.Contains(input, "kubernetes.io/dockerconfigjson") && strings.Contains(input, "namespace: mcp-servers-org") {
				foundDockerConfig = true
			}
		}
		if namespaceLabels == nil {
			t.Fatalf("expected catalog namespace manifest in apply inputs")
		}
		wantLabels := map[string]string{
			"platform.mcpruntime.org/managed":    "true",
			"mcpruntime.org/scope":               setupplan.PlatformModeOrg,
			"pod-security.kubernetes.io/enforce": "restricted",
			"pod-security.kubernetes.io/audit":   "restricted",
			"pod-security.kubernetes.io/warn":    "restricted",
			core.LabelManagedBy:                  core.LabelManagedByValue,
		}
		for key, want := range wantLabels {
			if got := namespaceLabels[key]; got != want {
				t.Fatalf("catalog namespace label %s = %q, want %q", key, got, want)
			}
		}
		if !foundDockerConfig {
			t.Fatalf("expected dockerconfigjson secret manifest in org catalog apply inputs")
		}
	})
}

func TestEnsureProvisionedRegistrySecret(t *testing.T) {
	t.Run("returns nil when no credentials", func(t *testing.T) {
		mock := &core.MockExecutor{}
		kubectl := core.NewTestKubectlClient(mock)

		if err := ensureProvisionedRegistrySecretWithKubectl(kubectl, "name", "", ""); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(mock.Commands) > 0 {
			t.Fatalf("expected no kubectl calls, got %v", mock.Commands)
		}
	})

	t.Run("creates and applies secret with env data", func(t *testing.T) {
		var envData string
		mock := &core.MockExecutor{
			CommandFunc: func(spec core.ExecSpec) *core.MockCommand {
				cmd := &core.MockCommand{Args: spec.Args}
				if contains(spec.Args, "create") && contains(spec.Args, "secret") {
					cmd.RunFunc = func() error {
						if cmd.StdinR != nil {
							data, _ := io.ReadAll(cmd.StdinR)
							envData = string(data)
						}
						if cmd.StdoutW != nil {
							_, _ = cmd.StdoutW.Write([]byte("apiVersion: v1\nkind: Secret\n"))
						}
						return nil
					}
				}
				return cmd
			},
		}
		kubectl := core.NewTestKubectlClient(mock)

		if err := ensureProvisionedRegistrySecretWithKubectl(kubectl, "custom-secret", "user", "pass"); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(mock.Commands) != 2 {
			t.Fatalf("expected 2 kubectl calls, got %d", len(mock.Commands))
		}
		if !strings.Contains(envData, "PROVISIONED_REGISTRY_USERNAME=user") || !strings.Contains(envData, "PROVISIONED_REGISTRY_PASSWORD=pass") {
			t.Fatalf("unexpected env data: %q", envData)
		}
	})
}

func TestEnsureImagePullSecret(t *testing.T) {
	t.Run("returns nil when no credentials", func(t *testing.T) {
		mock := &core.MockExecutor{}
		kubectl := core.NewTestKubectlClient(mock)

		if err := ensureImagePullSecretWithKubectl(kubectl, "ns", "name", "registry.example.com", "", ""); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(mock.Commands) > 0 {
			t.Fatalf("expected no kubectl calls, got %v", mock.Commands)
		}
	})

	t.Run("applies dockerconfigjson secret manifest", func(t *testing.T) {
		var manifest string
		mock := &core.MockExecutor{
			CommandFunc: func(spec core.ExecSpec) *core.MockCommand {
				cmd := &core.MockCommand{Args: spec.Args}
				if contains(spec.Args, "apply") && contains(spec.Args, "-f") && contains(spec.Args, "-") {
					cmd.RunFunc = func() error {
						if cmd.StdinR != nil {
							data, _ := io.ReadAll(cmd.StdinR)
							manifest = string(data)
						}
						return nil
					}
				}
				return cmd
			},
		}
		kubectl := core.NewTestKubectlClient(mock)

		if err := ensureImagePullSecretWithKubectl(kubectl, "ns", "name", "registry.example.com", "user", "pass"); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !strings.Contains(manifest, "kubernetes.io/dockerconfigjson") || !strings.Contains(manifest, ".dockerconfigjson:") {
			t.Fatalf("unexpected secret manifest: %q", manifest)
		}

		var encoded string
		for _, line := range strings.Split(manifest, "\n") {
			line = strings.TrimSpace(line)
			if strings.HasPrefix(line, ".dockerconfigjson:") {
				encoded = strings.TrimSpace(strings.TrimPrefix(line, ".dockerconfigjson:"))
				break
			}
		}
		if encoded == "" {
			t.Fatalf("missing dockerconfigjson payload")
		}
		decoded, err := base64.StdEncoding.DecodeString(encoded)
		if err != nil {
			t.Fatalf("failed to decode dockerconfigjson: %v", err)
		}
		if !strings.Contains(string(decoded), "registry.example.com") {
			t.Fatalf("decoded docker config missing registry: %s", string(decoded))
		}
	})
}

func TestEnsureAnalyticsImagePullSecret(t *testing.T) {
	orig := core.DefaultCLIConfig
	t.Cleanup(func() {
		core.DefaultCLIConfig = orig
	})

	core.DefaultCLIConfig = &core.CLIConfig{
		ProvisionedRegistryURL:      "registry.example.com",
		ProvisionedRegistryUsername: "user",
		ProvisionedRegistryPassword: "pass",
	}

	var manifest string
	mock := &core.MockExecutor{
		CommandFunc: func(spec core.ExecSpec) *core.MockCommand {
			cmd := &core.MockCommand{Args: spec.Args}
			if contains(spec.Args, "apply") && contains(spec.Args, "-f") && contains(spec.Args, "-") {
				cmd.RunFunc = func() error {
					if cmd.StdinR != nil {
						data, _ := io.ReadAll(cmd.StdinR)
						manifest += string(data)
					}
					return nil
				}
			}
			return cmd
		},
	}
	kubectl := core.NewTestKubectlClient(mock)

	secretName, err := ensureAnalyticsImagePullSecret(kubectl, AnalyticsImageSet{})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if secretName != defaultRegistrySecretName {
		t.Fatalf("expected secret name %q, got %q", defaultRegistrySecretName, secretName)
	}
	if !strings.Contains(manifest, "namespace: "+core.ComponentNamespace("platform-api")) || !strings.Contains(manifest, "namespace: "+core.ComponentNamespace("analytics-api")) {
		t.Fatalf("expected platform and observability namespaces in secret manifests, got %q", manifest)
	}
	// promtail in the log collector namespace references the same secret.
	if !strings.Contains(manifest, "namespace: "+core.LogCollectorNamespace) {
		t.Fatalf("expected log collector namespace in secret manifests, got %q", manifest)
	}
	if !strings.Contains(manifest, "kubernetes.io/dockerconfigjson") {
		t.Fatalf("expected dockerconfigjson secret manifest, got %q", manifest)
	}
}

func TestEnsureAnalyticsImagePullSecretForBundledPublicRegistry(t *testing.T) {
	orig := core.DefaultCLIConfig
	t.Cleanup(func() {
		core.DefaultCLIConfig = orig
	})
	t.Setenv("MCP_REGISTRY_ENDPOINT", "registry.mcpruntime.org")
	t.Setenv("MCP_REGISTRY_INGRESS_HOST", "registry.mcpruntime.org")
	core.DefaultCLIConfig = &core.CLIConfig{
		RegistryEndpoint:    "registry.mcpruntime.org",
		RegistryIngressHost: "registry.mcpruntime.org",
	}

	var manifest string
	mock := &core.MockExecutor{
		CommandFunc: func(spec core.ExecSpec) *core.MockCommand {
			cmd := &core.MockCommand{Args: spec.Args}
			if contains(spec.Args, "get") && contains(spec.Args, "secret") && contains(spec.Args, "mcp-ui-credentials") {
				cmd.OutputData = []byte(base64.StdEncoding.EncodeToString([]byte("admin-key")))
				return cmd
			}
			if contains(spec.Args, "apply") && contains(spec.Args, "-f") && contains(spec.Args, "-") {
				cmd.RunFunc = func() error {
					if cmd.StdinR != nil {
						data, _ := io.ReadAll(cmd.StdinR)
						manifest += string(data)
					}
					return nil
				}
			}
			return cmd
		},
	}
	kubectl := core.NewTestKubectlClient(mock)

	secretName, err := ensureAnalyticsImagePullSecret(kubectl, AnalyticsImageSet{
		PlatformAPI: "registry.mcpruntime.org/mcp-platform-api:dev",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if secretName != defaultRegistrySecretName {
		t.Fatalf("expected secret name %q, got %q", defaultRegistrySecretName, secretName)
	}
	if !strings.Contains(manifest, "namespace: "+core.ComponentNamespace("platform-api")) || !strings.Contains(manifest, "namespace: "+core.ComponentNamespace("analytics-api")) {
		t.Fatalf("expected platform and observability namespaces in secret manifests, got %q", manifest)
	}
	// promtail in the log collector namespace references the same secret.
	if !strings.Contains(manifest, "namespace: "+core.LogCollectorNamespace) {
		t.Fatalf("expected log collector namespace in secret manifests, got %q", manifest)
	}
	if !strings.Contains(manifest, "kubernetes.io/dockerconfigjson") {
		t.Fatalf("expected public registry dockerconfigjson secret, got %q", manifest)
	}
	encoded := ""
	for _, line := range strings.Split(manifest, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), ".dockerconfigjson:") {
			encoded = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), ".dockerconfigjson:"))
		}
	}
	decoded, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		t.Fatalf("failed to decode dockerconfigjson: %v", err)
	}
	if !strings.Contains(string(decoded), "registry.mcpruntime.org") || !strings.Contains(string(decoded), "platform-service") {
		t.Fatalf("unexpected dockerconfigjson payload: %s", string(decoded))
	}
}

func TestBundledPublicRegistryPullSecretHostSkipsClusterDNS(t *testing.T) {
	orig := core.DefaultCLIConfig
	t.Cleanup(func() {
		core.DefaultCLIConfig = orig
	})
	t.Setenv("MCP_REGISTRY_ENDPOINT", "registry.registry.svc.cluster.local:5000")
	core.DefaultCLIConfig = &core.CLIConfig{
		RegistryEndpoint:    "registry.registry.svc.cluster.local:5000",
		RegistryIngressHost: "registry.local",
	}

	got := bundledPublicRegistryPullSecretHost([]string{"registry.registry.svc.cluster.local:5000/mcp-platform-api:dev"})
	if got != "" {
		t.Fatalf("expected no public pull secret host for cluster DNS, got %q", got)
	}
}
