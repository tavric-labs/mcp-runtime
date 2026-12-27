package main

import (
	"flag"
	"io"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"

	"mcp-runtime/internal/operator"
)

func TestRegistryConfigFromEnv(t *testing.T) {
	t.Run("missing_url_returns_nil", func(t *testing.T) {
		getenv := func(string) string { return "" }
		if got := registryConfigFromEnv(getenv); got != nil {
			t.Fatalf("expected nil config when url is missing")
		}
	})

	t.Run("builds_config_from_env", func(t *testing.T) {
		env := map[string]string{
			"PROVISIONED_REGISTRY_URL":         "registry.example.com",
			"PROVISIONED_REGISTRY_USERNAME":    "user",
			"PROVISIONED_REGISTRY_PASSWORD":    "pass",
			"PROVISIONED_REGISTRY_SECRET_NAME": "secret",
		}
		getenv := func(key string) string { return env[key] }

		got := registryConfigFromEnv(getenv)
		if got == nil {
			t.Fatalf("expected config")
		}

		want := &operator.RegistryConfig{
			URL:        "registry.example.com",
			Username:   "user",
			Password:   "pass",
			SecretName: "secret",
		}

		if *got != *want {
			t.Fatalf("unexpected config: got %+v want %+v", *got, *want)
		}
	})
}

func TestGatewayProxyImageFromEnv(t *testing.T) {
	t.Run("returns empty when unset", func(t *testing.T) {
		getenv := func(string) string { return "" }
		if got := gatewayProxyImageFromEnv(getenv); got != "" {
			t.Fatalf("expected empty gateway proxy image, got %q", got)
		}
	})

	t.Run("returns configured image", func(t *testing.T) {
		env := map[string]string{
			"MCP_GATEWAY_PROXY_IMAGE": "example.com/mcp-gateway:latest",
		}
		getenv := func(key string) string { return env[key] }
		if got := gatewayProxyImageFromEnv(getenv); got != "example.com/mcp-gateway:latest" {
			t.Fatalf("unexpected gateway proxy image: %q", got)
		}
	})
}

func TestGatewayOTLPEndpointFromEnv(t *testing.T) {
	t.Run("returns empty when unset", func(t *testing.T) {
		getenv := func(string) string { return "" }
		if got := gatewayOTLPEndpointFromEnv(getenv); got != "" {
			t.Fatalf("expected empty gateway otel endpoint, got %q", got)
		}
	})

	t.Run("returns configured endpoint", func(t *testing.T) {
		env := map[string]string{
			"MCP_GATEWAY_OTEL_EXPORTER_OTLP_ENDPOINT": "http://otel-collector.mcp-observability.svc.cluster.local:4318",
		}
		getenv := func(key string) string { return env[key] }
		if got := gatewayOTLPEndpointFromEnv(getenv); got != "http://otel-collector.mcp-observability.svc.cluster.local:4318" {
			t.Fatalf("unexpected gateway otel endpoint: %q", got)
		}
	})
}

func TestAnalyticsIngestURLFromEnv(t *testing.T) {
	t.Run("returns empty when unset", func(t *testing.T) {
		getenv := func(string) string { return "" }
		if got := analyticsIngestURLFromEnv(getenv); got != "" {
			t.Fatalf("expected empty analytics ingest url, got %q", got)
		}
	})

	t.Run("returns configured ingest url", func(t *testing.T) {
		env := map[string]string{
			"MCP_ANALYTICS_INGEST_URL": "http://mcp-ingest.mcp-observability.svc.cluster.local:8081/events",
		}
		getenv := func(key string) string { return env[key] }
		if got := analyticsIngestURLFromEnv(getenv); got != "http://mcp-ingest.mcp-observability.svc.cluster.local:8081/events" {
			t.Fatalf("unexpected analytics ingest url: %q", got)
		}
	})
}

func TestIngressReadinessModeFromEnv(t *testing.T) {
	t.Run("defaults to strict when unset", func(t *testing.T) {
		getenv := func(string) string { return "" }
		got, valid := ingressReadinessModeFromEnv(getenv)
		if got != operator.IngressReadinessModeStrict || !valid {
			t.Fatalf("unexpected readiness mode: %q valid=%v", got, valid)
		}
	})

	t.Run("returns permissive when configured", func(t *testing.T) {
		env := map[string]string{
			"MCP_INGRESS_READINESS_MODE": "permissive",
		}
		getenv := func(key string) string { return env[key] }
		got, valid := ingressReadinessModeFromEnv(getenv)
		if got != operator.IngressReadinessModePermissive || !valid {
			t.Fatalf("unexpected readiness mode: %q valid=%v", got, valid)
		}
	})

	t.Run("invalid falls back to strict", func(t *testing.T) {
		env := map[string]string{
			"MCP_INGRESS_READINESS_MODE": "dev",
		}
		getenv := func(key string) string { return env[key] }
		got, valid := ingressReadinessModeFromEnv(getenv)
		if got != operator.IngressReadinessModeStrict || valid {
			t.Fatalf("unexpected readiness mode: %q valid=%v", got, valid)
		}
	})
}

func TestBoolFromEnv(t *testing.T) {
	if !boolFromEnv(" true ") {
		t.Fatal("expected true value")
	}
	if boolFromEnv("nope") {
		t.Fatal("expected invalid value to be false")
	}
}

func TestIngressControllerPodLabelsFromEnv(t *testing.T) {
	t.Run("unset labels", func(t *testing.T) {
		labels, err := ingressControllerPodLabelsFromEnv(func(string) string { return "" })
		if err != nil || labels != nil {
			t.Fatalf("labels,error = %v,%v; want nil,nil", labels, err)
		}
	})

	t.Run("valid selector", func(t *testing.T) {
		labels, err := ingressControllerPodLabelsFromEnv(func(string) string { return "app.kubernetes.io/name=traefik" })
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if labels["app.kubernetes.io/name"] != "traefik" {
			t.Fatalf("labels = %v; want app.kubernetes.io/name=traefik", labels)
		}
	})

	t.Run("malformed selector is an error", func(t *testing.T) {
		labels, err := ingressControllerPodLabelsFromEnv(func(string) string { return "app in (traefik)" })
		if err == nil || labels != nil {
			t.Fatalf("labels,error = %v,%v; want nil and a configuration error", labels, err)
		}
		if !strings.Contains(err.Error(), "MCP_INGRESS_CONTROLLER_POD_LABELS") {
			t.Fatalf("error = %q; want actionable environment variable name", err)
		}
	})
}

func TestParseConfig(t *testing.T) {
	t.Run("defaults", func(t *testing.T) {
		fs := flag.NewFlagSet("test", flag.ContinueOnError)
		fs.SetOutput(io.Discard)

		cfg, err := parseConfig(fs, nil)
		if err != nil {
			t.Fatalf("parseConfig() error: %v", err)
		}

		if cfg.metricsAddr != ":8080" {
			t.Fatalf("unexpected metricsAddr: %q", cfg.metricsAddr)
		}
		if cfg.probeAddr != ":8081" {
			t.Fatalf("unexpected probeAddr: %q", cfg.probeAddr)
		}
		if cfg.enableLeaderElection {
			t.Fatalf("expected leader election disabled by default")
		}
		if !cfg.zapOptions.Development {
			t.Fatalf("expected development logging default")
		}
	})

	t.Run("overrides", func(t *testing.T) {
		fs := flag.NewFlagSet("test", flag.ContinueOnError)
		fs.SetOutput(io.Discard)

		args := []string{
			"--metrics-bind-address=localhost:9090",
			"--health-probe-bind-address=localhost:9091",
			"--leader-elect",
		}
		cfg, err := parseConfig(fs, args)
		if err != nil {
			t.Fatalf("parseConfig() error: %v", err)
		}

		if cfg.metricsAddr != "localhost:9090" {
			t.Fatalf("unexpected metricsAddr: %q", cfg.metricsAddr)
		}
		if cfg.probeAddr != "localhost:9091" {
			t.Fatalf("unexpected probeAddr: %q", cfg.probeAddr)
		}
		if !cfg.enableLeaderElection {
			t.Fatalf("expected leader election enabled")
		}
	})
}

func TestNewManagerOptions(t *testing.T) {
	cfg := &operatorConfig{
		metricsAddr:          "localhost:9999",
		probeAddr:            "localhost:9998",
		enableLeaderElection: true,
	}

	opts := newManagerOptions(cfg)

	if opts.Scheme != scheme {
		t.Fatalf("expected scheme to be set")
	}
	if opts.Metrics.BindAddress != "localhost:9999" {
		t.Fatalf("unexpected metrics bind address: %q", opts.Metrics.BindAddress)
	}
	if opts.HealthProbeBindAddress != "localhost:9998" {
		t.Fatalf("unexpected probe addr: %q", opts.HealthProbeBindAddress)
	}
	if !opts.LeaderElection {
		t.Fatalf("expected leader election enabled")
	}
	if opts.LeaderElectionID != "mcp-runtime-operator.mcpruntime.org" {
		t.Fatalf("unexpected leader election id: %q", opts.LeaderElectionID)
	}
}

func TestClusterNameFromEnv(t *testing.T) {
	for _, tc := range []struct {
		name  string
		value string
		want  string
	}{
		{name: "unset defaults to local", value: "", want: "local"},
		{name: "configured name wins", value: "prod-eu", want: "prod-eu"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			getenv := func(key string) string {
				if key == "MCP_CLUSTER_NAME" {
					return tc.value
				}
				return ""
			}
			if got := clusterNameFromEnv(getenv); got != tc.want {
				t.Fatalf("clusterNameFromEnv() = %q, want %q", got, tc.want)
			}
		})
	}
}

// Webhooks are opt-in: only the exact values "true" and "1" enable them, so a
// typo leaves the admission webhooks off rather than half-configured.
func TestWebhooksEnabledFromEnv(t *testing.T) {
	for _, tc := range []struct {
		name  string
		value string
		want  bool
	}{
		{name: "unset", value: "", want: false},
		{name: "true", value: "true", want: true},
		{name: "one", value: "1", want: true},
		{name: "false", value: "false", want: false},
		{name: "zero", value: "0", want: false},
		{name: "upper case is not accepted", value: "TRUE", want: false},
		{name: "yes is not accepted", value: "yes", want: false},
		{name: "padded value is not accepted", value: " true", want: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			getenv := func(key string) string {
				if key == "MCP_ENABLE_WEBHOOKS" {
					return tc.value
				}
				return ""
			}
			if got := webhooksEnabledFromEnv(getenv); got != tc.want {
				t.Fatalf("webhooksEnabledFromEnv(%q) = %v, want %v", tc.value, got, tc.want)
			}
		})
	}
}

func TestBoolFromEnvTable(t *testing.T) {
	for _, tc := range []struct {
		name  string
		value string
		want  bool
	}{
		{name: "empty", value: "", want: false},
		{name: "true", value: "true", want: true},
		{name: "upper case TRUE", value: "TRUE", want: true},
		{name: "one", value: "1", want: true},
		{name: "padded true", value: "  true\n", want: true},
		{name: "false", value: "false", want: false},
		{name: "zero", value: "0", want: false},
		{name: "unparseable fails closed", value: "enabled", want: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := boolFromEnv(tc.value); got != tc.want {
				t.Fatalf("boolFromEnv(%q) = %v, want %v", tc.value, got, tc.want)
			}
		})
	}
}

func TestParseConfigRejectsBadFlags(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
	}{
		{name: "unknown flag", args: []string{"--no-such-flag"}},
		{name: "non boolean leader-elect value", args: []string{"--leader-elect=maybe"}},
		{name: "address flag without value", args: []string{"--metrics-bind-address"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fs := flag.NewFlagSet("test", flag.ContinueOnError)
			fs.SetOutput(io.Discard)
			cfg, err := parseConfig(fs, tc.args)
			if err == nil || cfg != nil {
				t.Fatalf("parseConfig(%v) = %v, %v; want nil config and an error", tc.args, cfg, err)
			}
		})
	}
}

// Secrets hold signing keys and application credentials, so the manager must
// read them directly instead of keeping a cluster-wide informer cache.
func TestNewManagerOptionsBypassesSecretCache(t *testing.T) {
	opts := newManagerOptions(&operatorConfig{})
	if opts.Client.Cache == nil {
		t.Fatal("expected a client cache configuration")
	}
	found := false
	for _, obj := range opts.Client.Cache.DisableFor {
		if _, ok := obj.(*corev1.Secret); ok {
			found = true
		}
	}
	if !found {
		t.Fatalf("Secrets must be excluded from the cache, DisableFor = %v", opts.Client.Cache.DisableFor)
	}
}

func TestRegistryConfigFromEnvKeepsOptionalFieldsEmpty(t *testing.T) {
	getenv := func(key string) string {
		if key == "PROVISIONED_REGISTRY_URL" {
			return "registry.example.com"
		}
		return ""
	}
	got := registryConfigFromEnv(getenv)
	if got == nil {
		t.Fatal("expected config when only the URL is set")
	}
	if got.URL != "registry.example.com" || got.Username != "" || got.Password != "" || got.SecretName != "" {
		t.Fatalf("unexpected config: URL=%q user=%q secret=%q", got.URL, got.Username, got.SecretName)
	}
}

func TestCentralGatewayEnabledFromEnv(t *testing.T) {
	for value, want := range map[string]bool{"": false, "false": false, "0": false, "maybe": false, "true": true, " true ": true, "1": true} {
		getenv := func(key string) string {
			if key != "MCP_CENTRAL_GATEWAY" {
				t.Fatalf("read unexpected variable %q", key)
			}
			return value
		}
		if got := centralGatewayEnabledFromEnv(getenv); got != want {
			t.Errorf("MCP_CENTRAL_GATEWAY=%q -> %v, want %v (unset must keep direct routing)", value, got, want)
		}
	}
}
