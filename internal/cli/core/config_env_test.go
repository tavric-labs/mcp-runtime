package core

import (
	"testing"
	"time"
)

// cliConfigEnvKeys are the variables LoadCLIConfig reads for the fields asserted
// below. Each test blanks them with t.Setenv first so an ambient value cannot
// leak in, and t.Setenv restores the original (set or unset) state afterwards.
var cliConfigEnvKeys = []string{
	"MCP_DEPLOYMENT_TIMEOUT", "MCP_CERT_TIMEOUT", "MCP_HELPER_POD_TIMEOUT",
	"MCP_REGISTRY_PORT", "MCP_KUBERNETES_API_PORT", "MCP_SKOPEO_IMAGE",
	"MCP_OPERATOR_IMAGE", "MCP_DEFAULT_SERVER_PORT", "MCP_CLUSTER_NAME",
	"PROVISIONED_REGISTRY_URL", "PROVISIONED_REGISTRY_USERNAME", "PROVISIONED_REGISTRY_PASSWORD",
}

func clearCLIConfigEnv(t *testing.T) {
	t.Helper()
	for _, key := range cliConfigEnvKeys {
		t.Setenv(key, "")
	}
}

func TestLoadCLIConfig(t *testing.T) {
	defaults := cliConfigExpectation{
		deploymentTimeout: defaultDeploymentTimeout,
		certTimeout:       defaultCertTimeout,
		helperPodTimeout:  defaultHelperPodTimeout,
		registryPort:      defaultRegistryPort,
		skopeoImage:       defaultSkopeoImage,
		operatorImage:     "",
		defaultServerPort: defaultServerPort,
	}

	for _, tc := range []struct {
		name string
		env  map[string]string
		want cliConfigExpectation
	}{
		{name: "uses defaults when env vars not set", env: nil, want: defaults},
		{
			name: "reads env vars when set",
			env: map[string]string{
				"MCP_DEPLOYMENT_TIMEOUT":  "10m",
				"MCP_CERT_TIMEOUT":        "2m",
				"MCP_HELPER_POD_TIMEOUT":  "4m",
				"MCP_REGISTRY_PORT":       "5001",
				"MCP_SKOPEO_IMAGE":        "custom/skopeo:v2",
				"MCP_OPERATOR_IMAGE":      "custom/operator:v1",
				"MCP_DEFAULT_SERVER_PORT": "9000",
			},
			want: cliConfigExpectation{
				deploymentTimeout: 10 * time.Minute,
				certTimeout:       2 * time.Minute,
				helperPodTimeout:  4 * time.Minute,
				registryPort:      5001,
				skopeoImage:       "custom/skopeo:v2",
				operatorImage:     "custom/operator:v1",
				defaultServerPort: 9000,
			},
		},
		{
			name: "invalid values fall back to defaults",
			env: map[string]string{
				"MCP_DEPLOYMENT_TIMEOUT":  "invalid",
				"MCP_CERT_TIMEOUT":        "invalid",
				"MCP_HELPER_POD_TIMEOUT":  "invalid",
				"MCP_REGISTRY_PORT":       "not-a-number",
				"MCP_DEFAULT_SERVER_PORT": "-1",
			},
			want: defaults,
		},
		{
			name: "zero port falls back to the default",
			env:  map[string]string{"MCP_REGISTRY_PORT": "0", "MCP_DEFAULT_SERVER_PORT": "0"},
			want: defaults,
		},
		{
			name: "duration without a unit falls back to the default",
			env:  map[string]string{"MCP_CERT_TIMEOUT": "30"},
			want: defaults,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			clearCLIConfigEnv(t)
			for key, value := range tc.env {
				t.Setenv(key, value)
			}
			cfg := LoadCLIConfig()
			if cfg == nil {
				t.Fatal("LoadCLIConfig returned nil")
			}
			assertCLIConfig(t, *cfg, tc.want)
		})
	}
}

func TestLoadCLIConfigKubernetesAPIPortAndClusterName(t *testing.T) {
	for _, tc := range []struct {
		name        string
		env         map[string]string
		wantAPIPort int
		wantCluster string
	}{
		{name: "defaults", env: nil, wantAPIPort: 6443, wantCluster: "local"},
		{name: "configured", env: map[string]string{"MCP_KUBERNETES_API_PORT": "16443", "MCP_CLUSTER_NAME": "prod-eu"}, wantAPIPort: 16443, wantCluster: "prod-eu"},
		{name: "invalid port keeps default", env: map[string]string{"MCP_KUBERNETES_API_PORT": "https"}, wantAPIPort: 6443, wantCluster: "local"},
		{name: "negative port keeps default", env: map[string]string{"MCP_KUBERNETES_API_PORT": "-6443"}, wantAPIPort: 6443, wantCluster: "local"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			clearCLIConfigEnv(t)
			for key, value := range tc.env {
				t.Setenv(key, value)
			}
			cfg := LoadCLIConfig()
			if cfg.KubernetesAPIPort != tc.wantAPIPort {
				t.Errorf("KubernetesAPIPort = %d, want %d", cfg.KubernetesAPIPort, tc.wantAPIPort)
			}
			if cfg.ClusterName != tc.wantCluster {
				t.Errorf("ClusterName = %q, want %q", cfg.ClusterName, tc.wantCluster)
			}
		})
	}
}

func TestProvisionedRegistryConfig(t *testing.T) {
	clearCLIConfigEnv(t)
	t.Setenv("PROVISIONED_REGISTRY_URL", "registry.example.com")
	t.Setenv("PROVISIONED_REGISTRY_USERNAME", "user")
	t.Setenv("PROVISIONED_REGISTRY_PASSWORD", "pass")

	cfg := LoadCLIConfig()

	if cfg.ProvisionedRegistryURL != "registry.example.com" {
		t.Errorf("ProvisionedRegistryURL = %v, want %v", cfg.ProvisionedRegistryURL, "registry.example.com")
	}
	if cfg.ProvisionedRegistryUsername != "user" {
		t.Errorf("ProvisionedRegistryUsername = %v, want %v", cfg.ProvisionedRegistryUsername, "user")
	}
	if cfg.ProvisionedRegistryPassword != "pass" {
		t.Errorf("ProvisionedRegistryPassword = %v, want %v", cfg.ProvisionedRegistryPassword, "pass")
	}
}

type cliConfigExpectation struct {
	deploymentTimeout time.Duration
	certTimeout       time.Duration
	helperPodTimeout  time.Duration
	registryPort      int
	skopeoImage       string
	operatorImage     string
	defaultServerPort int
}

func assertCLIConfig(t *testing.T, cfg CLIConfig, want cliConfigExpectation) {
	t.Helper()
	if cfg.DeploymentTimeout != want.deploymentTimeout {
		t.Errorf("DeploymentTimeout = %v, want %v", cfg.DeploymentTimeout, want.deploymentTimeout)
	}
	if cfg.CertTimeout != want.certTimeout {
		t.Errorf("CertTimeout = %v, want %v", cfg.CertTimeout, want.certTimeout)
	}
	if cfg.HelperPodTimeout != want.helperPodTimeout {
		t.Errorf("HelperPodTimeout = %v, want %v", cfg.HelperPodTimeout, want.helperPodTimeout)
	}
	if cfg.RegistryPort != want.registryPort {
		t.Errorf("RegistryPort = %v, want %v", cfg.RegistryPort, want.registryPort)
	}
	if cfg.SkopeoImage != want.skopeoImage {
		t.Errorf("SkopeoImage = %v, want %v", cfg.SkopeoImage, want.skopeoImage)
	}
	if cfg.OperatorImage != want.operatorImage {
		t.Errorf("OperatorImage = %v, want %v", cfg.OperatorImage, want.operatorImage)
	}
	if cfg.DefaultServerPort != want.defaultServerPort {
		t.Errorf("DefaultServerPort = %v, want %v", cfg.DefaultServerPort, want.defaultServerPort)
	}
}

func TestLoadCLIConfigHelperPodTerminationGrace(t *testing.T) {
	for _, tc := range []struct {
		name string
		env  string
		want time.Duration
	}{
		{name: "unset keeps the Kubernetes default", env: "", want: 0},
		{name: "configured", env: "1s", want: time.Second},
		{name: "invalid keeps the Kubernetes default", env: "soon", want: 0},
		{name: "unitless keeps the Kubernetes default", env: "1", want: 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			clearCLIConfigEnv(t)
			t.Setenv("MCP_HELPER_POD_TERMINATION_GRACE", tc.env)
			if got := LoadCLIConfig().HelperPodTerminationGrace; got != tc.want {
				t.Fatalf("HelperPodTerminationGrace = %v, want %v", got, tc.want)
			}
		})
	}
}
