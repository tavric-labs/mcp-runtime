package platform

import (
	"errors"
	"go.uber.org/zap"
	"gopkg.in/yaml.v3"
	appsv1 "k8s.io/api/apps/v1"
	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"mcp-runtime/internal/cli/cluster"
	"mcp-runtime/internal/cli/core"
	"mcp-runtime/internal/cli/registry/config"
	setupplan "mcp-runtime/internal/cli/setup/plan"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

type helperFakeClusterManager struct{}

func (f *helperFakeClusterManager) InitCluster(_, _ string) error { return nil }

func (f *helperFakeClusterManager) ConfigureCluster(_ cluster.IngressOptions) error { return nil }

type helperFakeRegistryManager struct{}

func (f *helperFakeRegistryManager) ShowRegistryInfo() error { return nil }

func (f *helperFakeRegistryManager) PushInCluster(_, _, _ string) error {
	return nil
}

func secretStringDataFromManifest(t *testing.T, manifest string) map[string]string {
	t.Helper()
	var payload struct {
		StringData map[string]string `yaml:"stringData"`
	}
	if err := yaml.Unmarshal([]byte(manifest), &payload); err != nil {
		t.Fatalf("unmarshal secret manifest: %v", err)
	}
	if payload.StringData == nil {
		t.Fatalf("secret manifest missing stringData: %q", manifest)
	}
	return payload.StringData
}

func namespaceLabelsFromManifest(t *testing.T, manifest, name string) (map[string]string, bool) {
	t.Helper()
	var payload struct {
		Kind     string `yaml:"kind"`
		Metadata struct {
			Name   string            `yaml:"name"`
			Labels map[string]string `yaml:"labels"`
		} `yaml:"metadata"`
	}
	if err := yaml.Unmarshal([]byte(manifest), &payload); err != nil {
		t.Fatalf("unmarshal namespace manifest: %v", err)
	}
	if payload.Kind != "Namespace" || payload.Metadata.Name != name {
		return nil, false
	}
	return payload.Metadata.Labels, true
}

func csvHasValue(csv, value string) bool {
	value = strings.TrimSpace(value)
	for _, part := range strings.Split(csv, ",") {
		if strings.TrimSpace(part) == value {
			return true
		}
	}
	return false
}

func TestResolveSetupImagePlatformUsesNodeArchitecture(t *testing.T) {
	orig := core.DefaultCLIConfig
	t.Cleanup(func() { core.DefaultCLIConfig = orig })
	t.Cleanup(resetSetupImagePlatformCacheForTest)
	core.DefaultCLIConfig = &core.CLIConfig{}
	kubectl := core.NewTestKubectlClient(&core.MockExecutor{DefaultOutput: []byte("amd64\namd64\n")})

	got, err := resolveSetupImagePlatform(kubectl)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got != "linux/amd64" {
		t.Fatalf("expected linux/amd64, got %q", got)
	}
}

func TestResolveSetupImagePlatformCachesNodeArchitecture(t *testing.T) {
	orig := core.DefaultCLIConfig
	t.Cleanup(func() { core.DefaultCLIConfig = orig })
	t.Cleanup(resetSetupImagePlatformCacheForTest)
	core.DefaultCLIConfig = &core.CLIConfig{}
	mock := &core.MockExecutor{DefaultOutput: []byte("arm64\n")}
	kubectl := core.NewTestKubectlClient(mock)

	for i := 0; i < 3; i++ {
		got, err := resolveSetupImagePlatform(kubectl)
		if err != nil {
			t.Fatalf("resolveSetupImagePlatform call %d returned error: %v", i+1, err)
		}
		if got != "linux/arm64" {
			t.Fatalf("resolveSetupImagePlatform call %d = %q, want linux/arm64", i+1, got)
		}
	}
	if len(mock.Commands) != 1 {
		t.Fatalf("expected one kubectl architecture lookup, got %d", len(mock.Commands))
	}
}

func TestResolveSetupImagePlatformRejectsMixedNodeArchitectures(t *testing.T) {
	orig := core.DefaultCLIConfig
	t.Cleanup(func() { core.DefaultCLIConfig = orig })
	t.Cleanup(resetSetupImagePlatformCacheForTest)
	core.DefaultCLIConfig = &core.CLIConfig{}
	kubectl := core.NewTestKubectlClient(&core.MockExecutor{DefaultOutput: []byte("amd64\narm64\n")})

	_, err := resolveSetupImagePlatform(kubectl)
	if err == nil || !strings.Contains(err.Error(), "mixed Kubernetes node architectures") {
		t.Fatalf("expected mixed architecture error, got %v", err)
	}
}

func TestResolveSetupImagePlatformRejectsExplicitMismatch(t *testing.T) {
	orig := core.DefaultCLIConfig
	t.Cleanup(func() { core.DefaultCLIConfig = orig })
	t.Cleanup(resetSetupImagePlatformCacheForTest)
	core.DefaultCLIConfig = &core.CLIConfig{ImagePlatform: "linux/arm64"}
	kubectl := core.NewTestKubectlClient(&core.MockExecutor{DefaultOutput: []byte("amd64\n")})

	_, err := resolveSetupImagePlatform(kubectl)
	if err == nil || !strings.Contains(err.Error(), "does not match Kubernetes node architecture") {
		t.Fatalf("expected explicit mismatch error, got %v", err)
	}
}

func TestResolveSetupImagePlatformIncludesKubectlStderr(t *testing.T) {
	orig := core.DefaultCLIConfig
	t.Cleanup(func() { core.DefaultCLIConfig = orig })
	t.Cleanup(resetSetupImagePlatformCacheForTest)
	core.DefaultCLIConfig = &core.CLIConfig{}
	kubectl := core.NewTestKubectlClient(&core.MockExecutor{
		DefaultOutput: []byte("Error from server (Forbidden): nodes is forbidden"),
		DefaultErr:    errors.New("exit status 1"),
	})

	_, err := resolveSetupImagePlatform(kubectl)
	if err == nil || !strings.Contains(err.Error(), "nodes is forbidden") {
		t.Fatalf("expected kubectl stderr in error, got %v", err)
	}
}

func TestBuildOperatorImagePassesDockerPlatform(t *testing.T) {
	orig := core.DefaultCLIConfig
	t.Cleanup(func() { core.DefaultCLIConfig = orig })
	core.DefaultCLIConfig = &core.CLIConfig{ImagePlatform: "linux/amd64"}
	swapKubernetesClientsForTest(t, platformTestClientsWithNodeArchitectures("amd64"))
	mockExec := &core.MockExecutor{}
	restoreExec := core.SwapExecExecutor(mockExec)
	t.Cleanup(restoreExec)

	if err := buildOperatorImage("registry.example.com/mcp-runtime-operator:test"); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(mockExec.Commands) != 2 {
		t.Fatalf("expected buildx check and make command, got %#v", mockExec.Commands)
	}
	cmd := mockExec.Commands[1]
	if cmd.Name != "make" || !contains(cmd.Args, "DOCKER_PLATFORM=linux/amd64") {
		t.Fatalf("expected make command with DOCKER_PLATFORM, got %s %#v", cmd.Name, cmd.Args)
	}
}

func TestGetOperatorImage(t *testing.T) {
	origOverride := core.DefaultCLIConfig.OperatorImage
	origTagResolver := setupImageTagResolver
	t.Cleanup(func() {
		core.DefaultCLIConfig.OperatorImage = origOverride
		setupImageTagResolver = origTagResolver
	})

	t.Setenv("MCP_RUNTIME_TEST_MODE", "1")
	setupImageTagResolver = func() string { return "deadbeef" }

	t.Run("uses override when set", func(t *testing.T) {
		core.DefaultCLIConfig.OperatorImage = "override/operator:v1"
		got := getOperatorImage(nil)
		if got != "override/operator:v1" {
			t.Fatalf("expected override image, got %q", got)
		}
	})

	t.Run("uses external registry URL", func(t *testing.T) {
		core.DefaultCLIConfig.OperatorImage = ""
		ext := &config.ExternalRegistryConfig{URL: "registry.example.com/"}
		got := getOperatorImage(ext)
		if got != "registry.example.com/mcp-runtime-operator:latest" {
			t.Fatalf("unexpected external registry image: %q", got)
		}
	})

	t.Run("uses platform registry URL when external not set", func(t *testing.T) {
		core.DefaultCLIConfig.OperatorImage = ""
		swapKubernetesClientsForTest(t, platformTestClientsWithRegistryService(5000))
		got := getOperatorImage(nil)
		if got != "registry.registry.svc.cluster.local:5000/mcp-runtime-operator:latest" {
			t.Fatalf("unexpected platform registry image: %q", got)
		}
	})

	t.Run("uses versioned tag outside test mode", func(t *testing.T) {
		core.DefaultCLIConfig.OperatorImage = ""
		t.Setenv("MCP_RUNTIME_TEST_MODE", "")
		ext := &config.ExternalRegistryConfig{URL: "registry.example.com/"}
		got := getOperatorImage(ext)
		if got != "registry.example.com/mcp-runtime-operator:deadbeef" {
			t.Fatalf("unexpected versioned image: %q", got)
		}
	})
}

func TestGetGatewayProxyImage(t *testing.T) {
	origOverride := core.DefaultCLIConfig.GatewayProxyImage
	origTagResolver := setupImageTagResolver
	t.Cleanup(func() {
		core.DefaultCLIConfig.GatewayProxyImage = origOverride
		setupImageTagResolver = origTagResolver
	})

	t.Setenv("MCP_RUNTIME_TEST_MODE", "1")
	setupImageTagResolver = func() string { return "deadbeef" }

	t.Run("uses override when set", func(t *testing.T) {
		core.DefaultCLIConfig.GatewayProxyImage = "override/mcp-gateway:v1"
		got := getGatewayProxyImage(nil)
		if got != "override/mcp-gateway:v1" {
			t.Fatalf("expected override image, got %q", got)
		}
	})

	t.Run("uses external registry URL", func(t *testing.T) {
		core.DefaultCLIConfig.GatewayProxyImage = ""
		ext := &config.ExternalRegistryConfig{URL: "registry.example.com/"}
		got := getGatewayProxyImage(ext)
		if got != "registry.example.com/mcp-gateway:latest" {
			t.Fatalf("unexpected external registry image: %q", got)
		}
	})

	t.Run("uses platform registry URL when external not set", func(t *testing.T) {
		core.DefaultCLIConfig.GatewayProxyImage = ""
		swapKubernetesClientsForTest(t, platformTestClientsWithRegistryService(5000))
		got := getGatewayProxyImage(nil)
		if got != "registry.registry.svc.cluster.local:5000/mcp-gateway:latest" {
			t.Fatalf("unexpected platform registry image: %q", got)
		}
	})

	t.Run("uses versioned tag outside test mode", func(t *testing.T) {
		core.DefaultCLIConfig.GatewayProxyImage = ""
		t.Setenv("MCP_RUNTIME_TEST_MODE", "")
		ext := &config.ExternalRegistryConfig{URL: "registry.example.com/"}
		got := getGatewayProxyImage(ext)
		if got != "registry.example.com/mcp-gateway:deadbeef" {
			t.Fatalf("unexpected versioned image: %q", got)
		}
	})
}

func TestPlatformImageDefaultsUseInternalRegistryWithPlatformDomain(t *testing.T) {
	origConfig := core.DefaultCLIConfig
	origTagResolver := setupImageTagResolver
	t.Cleanup(func() {
		core.DefaultCLIConfig = origConfig
		setupImageTagResolver = origTagResolver
	})

	for _, key := range []string{
		"MCP_REGISTRY_ENDPOINT",
		"MCP_REGISTRY_HOST",
		"MCP_REGISTRY_INGRESS_HOST",
		"MCP_PLATFORM_DOMAIN",
	} {
		t.Setenv(key, "")
	}
	t.Setenv("MCP_RUNTIME_TEST_MODE", "1")
	t.Setenv("MCP_PLATFORM_DOMAIN", "mcpruntime.org")
	setupImageTagResolver = func() string { return "deadbeef" }
	core.DefaultCLIConfig = core.LoadCLIConfig()
	swapKubernetesClientsForTest(t, platformTestClientsWithRegistryService(5000))

	gotOperator := getOperatorImage(nil)
	if gotOperator != "registry.registry.svc.cluster.local:5000/mcp-runtime-operator:latest" {
		t.Fatalf("operator image = %q, want internal registry service DNS", gotOperator)
	}
	gotGateway := getGatewayProxyImage(nil)
	if gotGateway != "registry.registry.svc.cluster.local:5000/mcp-gateway:latest" {
		t.Fatalf("gateway image = %q, want internal registry service DNS", gotGateway)
	}
	gotAPI := analyticsImageFor(nil, "mcp-platform-api")
	if gotAPI != "registry.registry.svc.cluster.local:5000/mcp-platform-api:latest" {
		t.Fatalf("analytics image = %q, want internal registry service DNS", gotAPI)
	}
}

func TestApplyPlatformIngressPrunesPathBasedPlatformIngresses(t *testing.T) {
	origConfig := core.DefaultCLIConfig
	t.Cleanup(func() { core.DefaultCLIConfig = origConfig })
	core.DefaultCLIConfig = &core.CLIConfig{PlatformIngressHost: "platform.example.com"}

	objects := make([]runtime.Object, 0, len(pathBasedPlatformIngresses))
	for _, ingress := range pathBasedPlatformIngresses {
		objects = append(objects, &networkingv1.Ingress{
			ObjectMeta: metav1.ObjectMeta{Name: ingress.name, Namespace: core.ComponentNamespace(ingress.component)},
		})
	}
	clients := newPlatformKubernetesTestClients(objects, nil)
	swapKubernetesClientsForTest(t, clients)

	if err := applyPlatformIngressIfConfigured(); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	assertPlatformIngressAppliedForTest(t, clients, "platform.example.com")
	for _, ingress := range pathBasedPlatformIngresses {
		assertIngressDeletedForTest(t, clients, core.ComponentNamespace(ingress.component), ingress.name)
	}
}

func TestApplyPlatformIngressSkipsWhenHostUnset(t *testing.T) {
	origConfig := core.DefaultCLIConfig
	t.Cleanup(func() { core.DefaultCLIConfig = origConfig })
	core.DefaultCLIConfig = &core.CLIConfig{}

	if err := applyPlatformIngressIfConfigured(); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestPrepareDeploymentImagesParallelBuildsStartsBothBuilds(t *testing.T) {
	started := make(chan string, 2)
	release := make(chan struct{})
	errCh := make(chan error, 1)

	deps := SetupDeps{
		OperatorImageFor: func(_ *config.ExternalRegistryConfig) string {
			return "registry.example.com/mcp-runtime-operator:latest"
		},
		GatewayProxyImageFor: func(_ *config.ExternalRegistryConfig) string {
			return "registry.example.com/mcp-gateway:latest"
		},
		BuildOperatorImage: func(string) error {
			started <- "operator"
			<-release
			return nil
		},
		PushOperatorImage: func(string) error { return nil },
		BuildGatewayProxyImage: func(string) error {
			started <- "gateway"
			<-release
			return nil
		},
		PushGatewayProxyImage: func(string) error { return nil },
	}

	go func() {
		_, _, err := prepareDeploymentImages(zap.NewNop(), &config.ExternalRegistryConfig{URL: "registry.example.com"}, true, true, true, deps)
		errCh <- err
	}()

	seen := map[string]bool{}
	timeout := time.After(30 * time.Second) // hang guard only; the loop exits as soon as every build has started
	for len(seen) < 2 {
		select {
		case name := <-started:
			seen[name] = true
		case <-timeout:
			t.Fatalf("timed out waiting for parallel runtime image builds, saw %v", seen)
		}
	}

	close(release)
	if err := <-errCh; err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestPrepareDeploymentImagesParallelBuildsPushesBothImagesToReadyInternalRegistry(t *testing.T) {
	var mu sync.Mutex
	registryNamespaceReady := false
	var pushed []string
	pushToInternal := func(_ *zap.Logger, _, target, _ string) error {
		mu.Lock()
		defer mu.Unlock()
		if !registryNamespaceReady {
			return errors.New("pushed " + target + " before the registry namespace existed")
		}
		pushed = append(pushed, target)
		return nil
	}

	deps := SetupDeps{
		OperatorImageFor: func(_ *config.ExternalRegistryConfig) string {
			return "registry.example.com/mcp-runtime-operator:latest"
		},
		GatewayProxyImageFor: func(_ *config.ExternalRegistryConfig) string {
			return "registry.example.com/mcp-gateway:latest"
		},
		BuildOperatorImage:     func(string) error { return nil },
		BuildGatewayProxyImage: func(string) error { return nil },
		EnsureNamespace: func(namespace string) error {
			mu.Lock()
			defer mu.Unlock()
			registryNamespaceReady = registryNamespaceReady || namespace == "registry"
			return nil
		},
		ResolvePlatformRegistryURL:      func(*zap.Logger) string { return "registry.local:5000" },
		PushOperatorImageToInternal:     pushToInternal,
		PushGatewayProxyImageToInternal: pushToInternal,
	}

	operatorImage, gatewayProxyImage, err := prepareDeploymentImages(zap.NewNop(), &config.ExternalRegistryConfig{URL: "registry.example.com"}, false, true, true, deps)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if operatorImage != "registry.local:5000/mcp-runtime-operator:latest" {
		t.Fatalf("operator image = %q, want internal registry image", operatorImage)
	}
	if gatewayProxyImage != "registry.local:5000/mcp-gateway:latest" {
		t.Fatalf("gateway proxy image = %q, want internal registry image", gatewayProxyImage)
	}
	slices.Sort(pushed)
	want := []string{"registry.local:5000/mcp-gateway:latest", "registry.local:5000/mcp-runtime-operator:latest"}
	if !slices.Equal(pushed, want) {
		t.Fatalf("pushed images = %v, want %v", pushed, want)
	}
}

func TestGrafanaPrometheusDatasourceUsesRoutePrefix(t *testing.T) {
	content, err := os.ReadFile("../../../../k8s/19-grafana-datasources.yaml")
	if err != nil {
		t.Fatalf("failed to read grafana datasource manifest: %v", err)
	}

	rendered, err := renderAnalyticsManifest(string(content), AnalyticsImageSet{}, "", setupplan.PlatformModeOrg)
	if err != nil {
		t.Fatalf("renderAnalyticsManifest returned error: %v", err)
	}
	if !strings.Contains(rendered, "url: http://prometheus:9090/prometheus") {
		t.Fatalf("expected Prometheus datasource URL to include route prefix, got:\n%s", rendered)
	}
	if strings.Contains(rendered, "url: http://prometheus:9090\n") {
		t.Fatalf("Prometheus datasource URL is missing route prefix:\n%s", rendered)
	}
}

// TestGrafanaProvisioningContract pins the identifiers that server-card
// Grafana deep links depend on (runtime-api emits /grafana/d/mcp-server/...):
// the dashboard uid, the Prometheus datasource uid its panels reference, and
// the Grafana mounts that provision both.
func TestGrafanaProvisioningContract(t *testing.T) {
	read := func(name string) string {
		t.Helper()
		b, err := os.ReadFile("../../../../k8s/" + name)
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		return string(b)
	}
	if !strings.Contains(read("19-grafana-datasources.yaml"), "type: prometheus\n        uid: prometheus\n") {
		t.Errorf("Prometheus datasource must pin uid: prometheus")
	}
	dashboards := read("21-grafana-dashboards.yaml")
	if !strings.Contains(dashboards, `"uid": "mcp-server"`) {
		t.Errorf("dashboard must declare uid mcp-server")
	}
	if !strings.Contains(dashboards, `"uid": "prometheus"`) {
		t.Errorf("dashboard panels must reference datasource uid prometheus")
	}
	grafana := read("12-grafana.yaml")
	for _, want := range []string{"name: grafana-datasources", "key: dashboard-provider.yaml", "key: mcp-server.json"} {
		if !strings.Contains(grafana, want) {
			t.Errorf("grafana deployment missing %q", want)
		}
	}
	manifests := analyticsServiceManifests("k8s/04-postgres.yaml")
	for _, want := range []string{"k8s/19-grafana-datasources.yaml", "k8s/21-grafana-dashboards.yaml", "k8s/12-grafana.yaml"} {
		found := false
		for _, m := range manifests {
			found = found || m == want
		}
		if !found {
			t.Errorf("analyticsServiceManifests missing %s", want)
		}
	}
}

func TestAnalyticsMessagingManifestsInstallKafkaPolicyBeforeClients(t *testing.T) {
	for _, kafkaManifest := range []string{"k8s/05-kafka.yaml", "k8s/05-kafka-hostpath.yaml"} {
		got := analyticsMessagingManifests(kafkaManifest)
		want := []string{"k8s/05-kafka-networkpolicy.yaml", kafkaManifest}
		if !slices.Equal(got, want) {
			t.Errorf("analyticsMessagingManifests(%q) = %v, want %v", kafkaManifest, got, want)
		}
	}
}

func TestPrometheusScrapesProcessorMetricsPort(t *testing.T) {
	content, err := os.ReadFile("../../../../k8s/11-prometheus.yaml")
	if err != nil {
		t.Fatalf("failed to read prometheus manifest: %v", err)
	}
	if !strings.Contains(string(content), `targets: ["mcp-processor:9102"]`) {
		t.Fatalf("expected Prometheus to scrape processor metrics port 9102, got:\n%s", content)
	}
	if strings.Contains(string(content), `targets: ["mcp-processor:9092"]`) {
		t.Fatalf("Prometheus still scrapes stale processor port 9092:\n%s", content)
	}
}

func TestPrometheusScrapesClickHouseMetricsPort(t *testing.T) {
	content, err := os.ReadFile("../../../../k8s/11-prometheus.yaml")
	if err != nil {
		t.Fatalf("failed to read prometheus manifest: %v", err)
	}
	if !strings.Contains(string(content), `job_name: clickhouse`) {
		t.Fatalf("expected Prometheus to define a ClickHouse scrape job, got:\n%s", content)
	}
	if !strings.Contains(string(content), `targets: ["clickhouse:9363"]`) {
		t.Fatalf("expected Prometheus to scrape ClickHouse metrics port 9363, got:\n%s", content)
	}
}

func TestPrometheusScrapesSplitAPIJobs(t *testing.T) {
	content, err := os.ReadFile("../../../../k8s/11-prometheus.yaml")
	if err != nil {
		t.Fatalf("failed to read prometheus manifest: %v", err)
	}
	text := string(content)
	for _, want := range []string{
		"job_name: mcp-platform-api",
		`targets: ["mcp-platform-api.mcp-platform.svc.cluster.local:9090"]`,
		"job_name: mcp-runtime-api",
		`targets: ["mcp-runtime-api.mcp-platform.svc.cluster.local:9094"]`,
		"job_name: mcp-analytics-api",
		`targets: ["mcp-analytics-api:9095"]`,
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("expected Prometheus config to include %q, got:\n%s", want, text)
		}
	}
	if strings.Contains(text, `job_name: mcp-api`) {
		t.Fatalf("Prometheus still references monolith mcp-api scrape job:\n%s", text)
	}
}

func TestPrometheusDiscoversGatewaySidecarMetrics(t *testing.T) {
	content, err := os.ReadFile("../../../../k8s/11-prometheus.yaml")
	if err != nil {
		t.Fatalf("failed to read prometheus manifest: %v", err)
	}
	text := string(content)
	for _, want := range []string{
		"kind: ServiceAccount",
		"name: prometheus",
		"name: mcp-prometheus-discovery",
		"resources: [\"endpoints\", \"pods\", \"services\"]",
		"job_name: mcp-gateway-sidecars",
		"role: endpoints",
		"__meta_kubernetes_service_annotation_prometheus_io_scrape",
		"__meta_kubernetes_service_label_app_kubernetes_io_managed_by",
		"__meta_kubernetes_service_annotation_prometheus_io_port",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("expected Prometheus manifest to contain %q, got:\n%s", want, text)
		}
	}
}

func TestClickHouseExposesPrometheusMetrics(t *testing.T) {
	for _, path := range []string{"../../../../k8s/03-clickhouse.yaml", "../../../../k8s/03-clickhouse-hostpath.yaml"} {
		content, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("failed to read clickhouse manifest %s: %v", path, err)
		}
		text := string(content)
		for _, want := range []string{
			"name: clickhouse-prometheus-config",
			"<endpoint>/metrics</endpoint>",
			"<port>9363</port>",
			"name: metrics",
			"port: 9363",
			"containerPort: 9363",
			"mountPath: /etc/clickhouse-server/config.d/prometheus.xml",
		} {
			if !strings.Contains(text, want) {
				t.Fatalf("expected %s to contain %q, got:\n%s", path, want, text)
			}
		}
	}
}

func TestTempoLocalBlocksDoNotShareWALPath(t *testing.T) {
	content, err := os.ReadFile("../../../../k8s/16-tempo.yaml")
	if err != nil {
		t.Fatalf("failed to read tempo manifest: %v", err)
	}
	if !strings.Contains(string(content), "path: /var/tempo/blocks") {
		t.Fatalf("expected Tempo local block storage under /var/tempo/blocks, got:\n%s", content)
	}
	if !strings.Contains(string(content), "path: /var/tempo/wal") {
		t.Fatalf("expected Tempo WAL storage under /var/tempo/wal, got:\n%s", content)
	}
	if strings.Contains(string(content), "local:\n          path: /var/tempo\n") {
		t.Fatalf("Tempo local block storage must not share the WAL parent path:\n%s", content)
	}
}

func TestAPIManifestIncludesPlatformAdminBootstrapEnv(t *testing.T) {
	content, err := os.ReadFile("../../../../k8s/08-platform-api.yaml")
	if err != nil {
		t.Fatalf("failed to read platform-api manifest: %v", err)
	}
	text := string(content)
	for _, want := range []string{
		"key: PLATFORM_ADMIN_EMAIL",
		"key: PLATFORM_ADMIN_PASSWORD",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("expected api manifest to contain %q, got:\n%s", want, text)
		}
	}
}

func TestSetupDepsWithDefaultsSetsNil(t *testing.T) {
	// Avoid importing internal/cli/cluster from this package's tests (import cycle:
	// cli_test -> cluster -> cli). Supply a fake cluster manager; other defaults still apply.
	deps := SetupDeps{ClusterManager: &helperFakeClusterManager{}}.withDefaults(zap.NewNop())
	if deps.ResolveExternalRegistryConfig == nil {
		t.Fatal("expected ResolveExternalRegistryConfig default")
	}
	if _, ok := deps.ClusterManager.(*helperFakeClusterManager); !ok {
		t.Fatal("expected ClusterManager to remain the injected fake")
	}
	if deps.RegistryManager == nil {
		t.Fatal("expected RegistryManager default")
	}
	if deps.LoginRegistry == nil {
		t.Fatal("expected LoginRegistry default")
	}
	if deps.DeployRegistry == nil {
		t.Fatal("expected DeployRegistry default")
	}
	if deps.WaitForDeploymentAvailable == nil {
		t.Fatal("expected WaitForDeploymentAvailable default")
	}
	if deps.WaitForDeploymentRolledOut == nil {
		t.Fatal("expected WaitForDeploymentRolledOut default")
	}
	if deps.PrintDeploymentDiagnostics == nil {
		t.Fatal("expected PrintDeploymentDiagnostics default")
	}
	if deps.SetupTLS == nil {
		t.Fatal("expected SetupTLS default")
	}
	if deps.BuildOperatorImage == nil {
		t.Fatal("expected BuildOperatorImage default")
	}
	if deps.PushOperatorImage == nil {
		t.Fatal("expected PushOperatorImage default")
	}
	if deps.BuildGatewayProxyImage == nil {
		t.Fatal("expected BuildGatewayProxyImage default")
	}
	if deps.PushGatewayProxyImage == nil {
		t.Fatal("expected PushGatewayProxyImage default")
	}
	if deps.EnsureNamespace == nil {
		t.Fatal("expected EnsureNamespace default")
	}
	if deps.EnsureCatalogNamespace == nil {
		t.Fatal("expected EnsureCatalogNamespace default")
	}
	if deps.ResolvePlatformRegistryURL == nil {
		t.Fatal("expected ResolvePlatformRegistryURL default")
	}
	if deps.PushOperatorImageToInternal == nil {
		t.Fatal("expected PushOperatorImageToInternal default")
	}
	if deps.PushGatewayProxyImageToInternal == nil {
		t.Fatal("expected PushGatewayProxyImageToInternal default")
	}
	if deps.DeployOperatorManifests == nil {
		t.Fatal("expected DeployOperatorManifests default")
	}
	if deps.EnsureImagePullSecret == nil {
		t.Fatal("expected EnsureImagePullSecret default")
	}
	if deps.ConfigureProvisionedRegistryEnv == nil {
		t.Fatal("expected ConfigureProvisionedRegistryEnv default")
	}
	if deps.RestartDeployment == nil {
		t.Fatal("expected RestartDeployment default")
	}
	if deps.CheckCRDInstalled == nil {
		t.Fatal("expected CheckCRDInstalled default")
	}
	if deps.GetDeploymentTimeout == nil {
		t.Fatal("expected core.GetDeploymentTimeout default")
	}
	if deps.GetRegistryPort == nil {
		t.Fatal("expected core.GetRegistryPort default")
	}
	if deps.OperatorImageFor == nil {
		t.Fatal("expected OperatorImageFor default")
	}
	if deps.GatewayProxyImageFor == nil {
		t.Fatal("expected GatewayProxyImageFor default")
	}
}

func TestSetupDepsWithDefaultsPreservesNonNil(t *testing.T) {
	clusterMgr := &helperFakeClusterManager{}
	registryMgr := &helperFakeRegistryManager{}
	deps := SetupDeps{
		ClusterManager:  clusterMgr,
		RegistryManager: registryMgr,
		GetRegistryPort: func() int { return 123 },
		OperatorImageFor: func(_ *config.ExternalRegistryConfig) string {
			return "custom-image"
		},
		GatewayProxyImageFor: func(_ *config.ExternalRegistryConfig) string {
			return "custom-gateway-image"
		},
	}

	got := deps.withDefaults(zap.NewNop())
	if got.ClusterManager != clusterMgr {
		t.Fatal("expected ClusterManager to be preserved")
	}
	if got.RegistryManager != registryMgr {
		t.Fatal("expected RegistryManager to be preserved")
	}
	if got.GetRegistryPort() != 123 {
		t.Fatal("expected core.GetRegistryPort to be preserved")
	}
	if got.OperatorImageFor(nil) != "custom-image" {
		t.Fatal("expected OperatorImageFor to be preserved")
	}
	if got.GatewayProxyImageFor(nil) != "custom-gateway-image" {
		t.Fatal("expected GatewayProxyImageFor to be preserved")
	}
}

func TestCheckCRDInstalledWithKubectl(t *testing.T) {
	mock := &core.MockExecutor{}
	kubectl := core.NewTestKubectlClient(mock)

	if err := checkCRDInstalledWithKubectl(kubectl, "example.crd.io"); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(mock.Commands) != 1 {
		t.Fatalf("expected 1 kubectl command, got %d", len(mock.Commands))
	}
	if !commandHasArgs(mock.Commands[0], "get", "crd", "example.crd.io") {
		t.Fatalf("unexpected command args: %v", mock.Commands[0].Args)
	}
}

func TestCheckCRDInstalledUsesDefaultKubernetesClient(t *testing.T) {
	swapKubernetesClientsForTest(t, platformTestClientsWithCRD("example.crd.io"))
	mock := &core.MockExecutor{}
	swapDefaultKubectlClientForTest(t, core.NewTestKubectlClient(mock))

	if err := checkCRDInstalled("example.crd.io"); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(mock.Commands) != 0 {
		t.Fatalf("expected client-go CRD check to avoid kubectl commands, got %v", mock.Commands)
	}
}

func TestCheckCRDInstalledWithKubectlError(t *testing.T) {
	mock := &core.MockExecutor{DefaultRunErr: errors.New("kubectl failed")}
	kubectl := core.NewTestKubectlClient(mock)

	if err := checkCRDInstalledWithKubectl(kubectl, "example.crd.io"); err == nil {
		t.Fatal("expected error")
	}
}

func TestWaitForDeploymentAvailableWithKubectl(t *testing.T) {
	mock := &core.MockExecutor{
		CommandFunc: func(spec core.ExecSpec) *core.MockCommand {
			return &core.MockCommand{Args: spec.Args, OutputData: []byte("1")}
		},
	}
	kubectl := core.NewTestKubectlClient(mock)

	if err := waitForDeploymentAvailableWithKubectl(kubectl, zap.NewNop(), "registry", "registry", "app=registry", time.Second); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(mock.Commands) != 1 {
		t.Fatalf("expected 1 kubectl command, got %d", len(mock.Commands))
	}
	if !commandHasArgs(mock.Commands[0], "get", "deployment", "registry", "-n", "registry", "-o", "jsonpath={.status.availableReplicas}") {
		t.Fatalf("unexpected command args: %v", mock.Commands[0].Args)
	}
}

func TestWaitForDeploymentAvailableWithKubectlTimeout(t *testing.T) {
	mock := &core.MockExecutor{
		CommandFunc: func(spec core.ExecSpec) *core.MockCommand {
			return &core.MockCommand{Args: spec.Args, OutputData: []byte("0")}
		},
	}
	kubectl := core.NewTestKubectlClient(mock)

	if err := waitForDeploymentAvailableWithKubectl(kubectl, zap.NewNop(), "registry", "registry", "app=registry", -time.Second); err == nil {
		t.Fatal("expected timeout error")
	}
}

func commandHasArgs(cmd core.ExecSpec, args ...string) bool {
	for _, arg := range args {
		if !contains(cmd.Args, arg) {
			return false
		}
	}
	return true
}

func contains(slice []string, val string) bool {
	for _, item := range slice {
		if item == val {
			return true
		}
	}
	return false
}

func isOperatorManagerApplyArgs(args []string) bool {
	return contains(args, "apply") &&
		contains(args, "--server-side") &&
		contains(args, "--force-conflicts") &&
		contains(args, "--field-manager=mcp-runtime-setup") &&
		contains(args, "-f") &&
		contains(args, "-")
}

func swapDefaultKubectlClientForTest(t *testing.T, kubectl *core.KubectlClient) {
	t.Helper()
	t.Cleanup(core.SwapDefaultKubectlClient(kubectl))
}

func argIndex(args []string, target string) int {
	for i, arg := range args {
		if arg == target {
			return i
		}
	}
	return -1
}

func repoRootForTest(t *testing.T) string {
	t.Helper()

	dir, err := os.Getwd()
	if err != nil {
		t.Fatalf("get working dir: %v", err)
	}

	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("repo root not found")
		}
		dir = parent
	}
}

func chdirRepoRootForTest(t *testing.T) {
	t.Helper()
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
}

func TestIsKafkaClusterIDMismatchLog(t *testing.T) {
	if !isKafkaClusterIDMismatchLog(`kafka.common.InconsistentClusterIdException: The Cluster ID a doesn't match stored clusterId Some(b) in meta.properties`) {
		t.Fatal("expected cluster ID mismatch log to be detected")
	}
	if isKafkaClusterIDMismatchLog(`ordinary startup log without kafka storage mismatch`) {
		t.Fatal("did not expect non-mismatch log to be detected")
	}
}

func TestRecoverKafkaClusterIDMismatchWithKubectlRefusesDestructiveReset(t *testing.T) {
	var commands [][]string
	mock := &core.MockExecutor{
		CommandFunc: func(spec core.ExecSpec) *core.MockCommand {
			commands = append(commands, append([]string(nil), spec.Args...))
			cmd := &core.MockCommand{Args: spec.Args}
			switch {
			case slices.Equal(spec.Args, []string{"logs", kafkaPodName, "-n", core.ComponentNamespace("kafka"), "-c", kafkaPodContainer}):
				cmd.OutputData = []byte(`kafka.common.InconsistentClusterIdException: The Cluster ID a doesn't match stored clusterId Some(b) in meta.properties`)
			}
			return cmd
		},
	}
	kubectl := core.NewTestKubectlClient(mock)

	recovered, err := recoverKafkaClusterIDMismatchWithKubectl(kubectl, "")
	if err == nil {
		t.Fatal("expected destructive recovery to be refused")
	}
	if recovered {
		t.Fatal("did not expect Kafka state to be reset")
	}
	if !strings.Contains(err.Error(), "will not delete persistent volume") {
		t.Fatalf("unexpected error: %v", err)
	}
	want := [][]string{{"logs", kafkaPodName, "-n", core.ComponentNamespace("kafka"), "-c", kafkaPodContainer}}
	if !slices.EqualFunc(commands, want, func(got, want []string) bool {
		return slices.Equal(got, want)
	}) {
		t.Fatalf("kubectl commands = %#v, want %#v", commands, want)
	}
}

func TestKafkaStatefulSetNeedsKRaftRecreateDetectsLegacyLayout(t *testing.T) {
	replicas := int32(1)
	legacy := &appsv1.StatefulSet{
		Spec: appsv1.StatefulSetSpec{
			ServiceName: "kafka",
			Replicas:    &replicas,
		},
	}
	if !kafkaStatefulSetNeedsKRaftRecreate(legacy) {
		t.Fatal("expected legacy single-broker Kafka layout to require recreate")
	}

	currentReplicas := kafkaKRaftReplicaCount
	current := &appsv1.StatefulSet{
		ObjectMeta: metav1.ObjectMeta{
			Annotations: map[string]string{"mcpruntime.org/kafka-mode": "kraft"},
		},
		Spec: appsv1.StatefulSetSpec{
			ServiceName:         kafkaHeadlessServiceName,
			PodManagementPolicy: appsv1.ParallelPodManagement,
			Replicas:            &currentReplicas,
		},
	}
	if kafkaStatefulSetNeedsKRaftRecreate(current) {
		t.Fatal("did not expect current KRaft layout to require recreate")
	}
}
