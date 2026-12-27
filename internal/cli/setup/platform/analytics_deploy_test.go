package platform

import (
	"errors"
	"go.uber.org/zap"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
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

func TestPrepareAnalyticsImagesUsesTestModeImageSet(t *testing.T) {
	// setupImageTag() reads MCP_RUNTIME_TEST_MODE, not the boolean testMode argument,
	// to decide between the "latest" tag and a git SHA. Opt into the test-mode tag
	// here so the expected ":latest" image refs line up.
	t.Setenv("MCP_RUNTIME_TEST_MODE", "1")

	var builtImages, pushedImages, buildContexts []string
	deps := SetupDeps{
		BuildAnalyticsImage: func(image, _, buildContext string) error {
			builtImages = append(builtImages, image)
			buildContexts = append(buildContexts, buildContext)
			return nil
		},
		PushAnalyticsImage: func(image string) error {
			pushedImages = append(pushedImages, image)
			return nil
		},
	}

	got, err := prepareAnalyticsImages(zap.NewNop(), &config.ExternalRegistryConfig{URL: "registry.example.com"}, true, true, false, deps)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	want := AnalyticsImageSet{
		Ingest:         "registry.example.com/mcp-ingest:latest",
		PlatformAPI:    "registry.example.com/mcp-platform-api:latest",
		RuntimeAPI:     "registry.example.com/mcp-runtime-api:latest",
		AnalyticsAPI:   "registry.example.com/mcp-analytics-api:latest",
		Processor:      "registry.example.com/mcp-processor:latest",
		UI:             "registry.example.com/mcp-ui:latest",
		DoctorSmoke:    "registry.example.com/mcp-runtime-doctor-smoke:latest",
		CentralGateway: "registry.example.com/mcp-central-gateway:latest",
	}
	if got != want {
		t.Fatalf("prepareAnalyticsImages() = %+v, want %+v", got, want)
	}
	wantImages := []string{
		"registry.example.com/mcp-analytics-api:latest",
		"registry.example.com/mcp-central-gateway:latest",
		"registry.example.com/mcp-ingest:latest",
		"registry.example.com/mcp-platform-api:latest",
		"registry.example.com/mcp-processor:latest",
		"registry.example.com/mcp-runtime-api:latest",
		"registry.example.com/mcp-runtime-doctor-smoke:latest",
		"registry.example.com/mcp-ui:latest",
	}
	slices.Sort(builtImages)
	slices.Sort(pushedImages)
	if !slices.Equal(builtImages, wantImages) {
		t.Errorf("built images = %v, want %v", builtImages, wantImages)
	}
	if !slices.Equal(pushedImages, wantImages) {
		t.Errorf("pushed images = %v, want %v", pushedImages, wantImages)
	}
	// Platform service Dockerfiles need the repo root context for shared packages and service modules.
	wantBuildContexts := []string{".", ".", ".", ".", ".", ".", ".", "."}
	if !slices.Equal(buildContexts, wantBuildContexts) {
		t.Errorf("build contexts = %v, want %v", buildContexts, wantBuildContexts)
	}
}

func TestPrepareAnalyticsImagesParallelBuildsStartsAllBuilds(t *testing.T) {
	started := make(chan string, len(analyticsComponentsForSetup(true)))
	release := make(chan struct{})
	errCh := make(chan error, 1)

	deps := SetupDeps{
		BuildAnalyticsImage: func(image, _, _ string) error {
			started <- image
			<-release
			return nil
		},
		PushAnalyticsImage: func(string) error { return nil },
	}

	go func() {
		_, err := prepareAnalyticsImages(zap.NewNop(), &config.ExternalRegistryConfig{URL: "registry.example.com"}, true, true, true, deps)
		errCh <- err
	}()

	seen := map[string]bool{}
	timeout := time.After(30 * time.Second) // hang guard only; the loop exits as soon as every build has started
	for len(seen) < len(analyticsComponentsForSetup(true)) {
		select {
		case image := <-started:
			seen[image] = true
		case <-timeout:
			t.Fatalf("timed out waiting for parallel analytics image builds, saw %d of %d", len(seen), len(analyticsComponentsForSetup(true)))
		}
	}

	close(release)
	if err := <-errCh; err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestPrepareAnalyticsImagesParallelBuildsPushesEveryImageToReadyInternalRegistry(t *testing.T) {
	t.Setenv("MCP_RUNTIME_TEST_MODE", "1")

	var mu sync.Mutex
	registryNamespaceReady := false
	var pushed []string
	deps := SetupDeps{
		BuildAnalyticsImage: func(string, string, string) error { return nil },
		EnsureNamespace: func(namespace string) error {
			mu.Lock()
			defer mu.Unlock()
			registryNamespaceReady = registryNamespaceReady || namespace == "registry"
			return nil
		},
		ResolvePlatformRegistryURL: func(*zap.Logger) string { return "registry.local:5000" },
		PushAnalyticsImageToInternal: func(_ *zap.Logger, _, target, _ string) error {
			mu.Lock()
			defer mu.Unlock()
			if !registryNamespaceReady {
				return errors.New("pushed " + target + " before the registry namespace existed")
			}
			pushed = append(pushed, target)
			return nil
		},
	}

	got, err := prepareAnalyticsImages(zap.NewNop(), &config.ExternalRegistryConfig{URL: "registry.example.com"}, false, true, true, deps)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	want := AnalyticsImageSet{
		Ingest:         "registry.local:5000/mcp-ingest:latest",
		PlatformAPI:    "registry.local:5000/mcp-platform-api:latest",
		RuntimeAPI:     "registry.local:5000/mcp-runtime-api:latest",
		AnalyticsAPI:   "registry.local:5000/mcp-analytics-api:latest",
		Processor:      "registry.local:5000/mcp-processor:latest",
		UI:             "registry.local:5000/mcp-ui:latest",
		DoctorSmoke:    "registry.local:5000/mcp-runtime-doctor-smoke:latest",
		CentralGateway: "registry.local:5000/mcp-central-gateway:latest",
	}
	if got != want {
		t.Fatalf("prepareAnalyticsImages() = %+v, want %+v", got, want)
	}
	wantPushed := []string{
		"registry.local:5000/mcp-analytics-api:latest",
		"registry.local:5000/mcp-central-gateway:latest",
		"registry.local:5000/mcp-ingest:latest",
		"registry.local:5000/mcp-platform-api:latest",
		"registry.local:5000/mcp-processor:latest",
		"registry.local:5000/mcp-runtime-api:latest",
		"registry.local:5000/mcp-runtime-doctor-smoke:latest",
		"registry.local:5000/mcp-ui:latest",
	}
	slices.Sort(pushed)
	if !slices.Equal(pushed, wantPushed) {
		t.Fatalf("pushed images = %v, want %v", pushed, wantPushed)
	}
}

func TestDeployAnalyticsManifestsWithKubectl_RecreatesInitializationJobs(t *testing.T) {
	orig := core.DefaultCLIConfig
	t.Cleanup(func() {
		core.DefaultCLIConfig = orig
	})
	core.DefaultCLIConfig = &core.CLIConfig{}
	one := int32(1)
	swapKubernetesClientsForTest(t, newPlatformKubernetesTestClients([]runtime.Object{
		&corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "mcp-shared-config", Namespace: "mcp-platform"}},
		&appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: "mcp-runtime-api", Namespace: "mcp-platform"}, Spec: appsv1.DeploymentSpec{Replicas: &one}, Status: appsv1.DeploymentStatus{Replicas: 1, UpdatedReplicas: 1, AvailableReplicas: 1, ReadyReplicas: 1}},
	}, nil))

	cwd, err := os.Getwd()
	if err != nil {
		t.Fatalf("failed to get working directory: %v", err)
	}
	root := t.TempDir()
	manifestDir := filepath.Join(root, "k8s")
	if err := os.MkdirAll(manifestDir, 0o755); err != nil {
		t.Fatalf("failed to create manifest dir: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(root, "services"), 0o755); err != nil {
		t.Fatalf("failed to create services dir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module example.com/test\n"), 0o644); err != nil {
		t.Fatalf("failed to write go.mod: %v", err)
	}
	manifestContent := "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: fixture\n  namespace: mcp-platform\n"
	for _, name := range []string{
		"00-namespace.yaml",
		"00-priority-classes.yaml",
		"01-config.yaml",
		"03-clickhouse.yaml",
		"04-clickhouse-init.yaml",
		"05-kafka.yaml",
		"05-kafka-networkpolicy.yaml",
		"05-kafka-topic-init.yaml",
		"06-ingest.yaml",
		"07-processor.yaml",
		"08-platform-api.yaml",
		"08-platform-api-rbac.yaml",
		"08-runtime-api.yaml",
		"08-runtime-api-rbac.yaml",
		"08-analytics-api.yaml",
		"22-split-api-networkpolicy.yaml",
		"23-scoped-observability-networkpolicy.yaml",
		"24-resource-history-networkpolicy.yaml",
		"25-mcp-central-gateway.yaml",
		"09-ui.yaml",
		"10-gateway.yaml",
		"11-prometheus.yaml",
		"12-grafana.yaml",
		"15-otel-collector.yaml",
		"16-tempo.yaml",
		"17-loki.yaml",
		"18-promtail.yaml",
		"19-grafana-datasources.yaml",
		"21-grafana-dashboards.yaml",
		"20-postgres.yaml",
	} {
		if err := os.WriteFile(filepath.Join(manifestDir, name), []byte(manifestContent), 0o644); err != nil {
			t.Fatalf("failed to write fixture manifest %s: %v", name, err)
		}
	}
	if err := os.Chdir(root); err != nil {
		t.Fatalf("failed to chdir to fixture root: %v", err)
	}
	t.Cleanup(func() {
		_ = os.Chdir(cwd)
	})

	clickhouseDeleteIndex := -1
	clickhouseWaitIndex := -1
	kafkaDeleteIndex := -1
	kafkaWaitIndex := -1
	var mock *core.MockExecutor
	mock = &core.MockExecutor{
		CommandFunc: func(spec core.ExecSpec) *core.MockCommand {
			cmd := &core.MockCommand{Args: spec.Args}
			if contains(spec.Args, "get") && contains(spec.Args, "secret") {
				cmd.OutputData = []byte("Error from server (NotFound): secrets \"mcp-platform-api-credentials\" not found")
				cmd.OutputErr = errors.New("not found")
			}
			if contains(spec.Args, "delete") && contains(spec.Args, "job/clickhouse-init") {
				clickhouseDeleteIndex = len(mock.Commands) - 1
				for _, want := range []string{"--ignore-not-found=true", "--wait=true", "--timeout=60s"} {
					if !contains(spec.Args, want) {
						t.Fatalf("delete job args missing %s: %v", want, spec.Args)
					}
				}
			}
			if contains(spec.Args, "wait") && contains(spec.Args, "job/clickhouse-init") {
				clickhouseWaitIndex = len(mock.Commands) - 1
			}
			if contains(spec.Args, "delete") && contains(spec.Args, "job/kafka-topic-init") {
				kafkaDeleteIndex = len(mock.Commands) - 1
			}
			if contains(spec.Args, "wait") && contains(spec.Args, "job/kafka-topic-init") {
				kafkaWaitIndex = len(mock.Commands) - 1
			}
			return cmd
		},
	}
	kubectl := core.NewTestKubectlClient(mock)

	err = deployAnalyticsManifestsWithKubectl(kubectl, zap.NewNop(), AnalyticsImageSet{
		Ingest:       "example.com/mcp-ingest:latest",
		PlatformAPI:  "example.com/mcp-platform-api:latest",
		RuntimeAPI:   "example.com/mcp-runtime-api:latest",
		AnalyticsAPI: "example.com/mcp-analytics-api:latest",
		Processor:    "example.com/mcp-processor:latest",
		UI:           "example.com/mcp-ui:latest",
	}, "", setupplan.PlatformModeOrg)
	if err != nil {
		t.Fatalf("deployAnalyticsManifestsWithKubectl returned error: %v", err)
	}
	if clickhouseDeleteIndex == -1 {
		t.Fatal("expected setup to delete any existing clickhouse-init job before reapplying it")
	}
	if clickhouseWaitIndex == -1 {
		t.Fatal("expected setup to wait for clickhouse-init job completion")
	}
	if clickhouseDeleteIndex > clickhouseWaitIndex {
		t.Fatalf("expected clickhouse-init delete before wait, got delete index %d wait index %d", clickhouseDeleteIndex, clickhouseWaitIndex)
	}
	if kafkaDeleteIndex == -1 {
		t.Fatal("expected setup to delete any existing kafka-topic-init job before reapplying it")
	}
	if kafkaWaitIndex == -1 {
		t.Fatal("expected setup to wait for kafka-topic-init job completion")
	}
	if kafkaDeleteIndex > kafkaWaitIndex {
		t.Fatalf("expected kafka-topic-init delete before wait, got delete index %d wait index %d", kafkaDeleteIndex, kafkaWaitIndex)
	}
}

func TestDeployAnalyticsManifestsReturnsRolloutFailures(t *testing.T) {
	orig := core.DefaultCLIConfig
	t.Cleanup(func() {
		core.DefaultCLIConfig = orig
	})
	core.DefaultCLIConfig = &core.CLIConfig{}
	swapKubernetesClientsForTest(t, newPlatformKubernetesTestClients(nil, nil))

	cwd, err := os.Getwd()
	if err != nil {
		t.Fatalf("failed to get working directory: %v", err)
	}
	root := t.TempDir()
	manifestDir := filepath.Join(root, "k8s")
	if err := os.MkdirAll(manifestDir, 0o755); err != nil {
		t.Fatalf("failed to create manifest dir: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(root, "services"), 0o755); err != nil {
		t.Fatalf("failed to create services dir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module example.com/test\n"), 0o644); err != nil {
		t.Fatalf("failed to write go.mod: %v", err)
	}
	manifestContent := "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: fixture\n  namespace: mcp-platform\n"
	for _, name := range []string{
		"00-namespace.yaml",
		"00-priority-classes.yaml",
		"01-config.yaml",
		"03-clickhouse.yaml",
		"03-clickhouse-hostpath.yaml",
		"04-clickhouse-init.yaml",
		"05-kafka.yaml",
		"05-kafka-hostpath.yaml",
		"05-kafka-networkpolicy.yaml",
		"05-kafka-topic-init.yaml",
		"06-ingest.yaml",
		"07-processor.yaml",
		"08-platform-api.yaml",
		"08-platform-api-rbac.yaml",
		"08-runtime-api.yaml",
		"08-runtime-api-rbac.yaml",
		"08-analytics-api.yaml",
		"22-split-api-networkpolicy.yaml",
		"23-scoped-observability-networkpolicy.yaml",
		"24-resource-history-networkpolicy.yaml",
		"25-mcp-central-gateway.yaml",
		"09-ui.yaml",
		"10-gateway.yaml",
		"11-prometheus.yaml",
		"12-grafana.yaml",
		"15-otel-collector.yaml",
		"16-tempo.yaml",
		"17-loki.yaml",
		"18-promtail.yaml",
		"19-grafana-datasources.yaml",
		"21-grafana-dashboards.yaml",
		"20-postgres.yaml",
		"20-postgres-hostpath.yaml",
	} {
		if err := os.WriteFile(filepath.Join(manifestDir, name), []byte(manifestContent), 0o644); err != nil {
			t.Fatalf("failed to write fixture manifest %s: %v", name, err)
		}
	}
	if err := os.Chdir(root); err != nil {
		t.Fatalf("failed to chdir to fixture root: %v", err)
	}
	t.Cleanup(func() {
		_ = os.Chdir(cwd)
	})

	var applied []string
	mock := &core.MockExecutor{
		CommandFunc: func(spec core.ExecSpec) *core.MockCommand {
			cmd := &core.MockCommand{Args: spec.Args}
			switch {
			case contains(spec.Args, "apply") && contains(spec.Args, "-f"):
				for i := 0; i+1 < len(spec.Args); i++ {
					if spec.Args[i] == "-f" {
						applied = append(applied, spec.Args[i+1])
					}
				}
			case contains(spec.Args, "get") && contains(spec.Args, "secret"):
				cmd.OutputData = []byte("Error from server (NotFound): secrets \"mcp-platform-api-credentials\" not found")
				cmd.OutputErr = errors.New("not found")
			case contains(spec.Args, "rollout") && contains(spec.Args, "deployment/mcp-platform-api"):
				cmd.RunErr = errors.New("image pull failed")
			}
			return cmd
		},
	}
	kubectl := core.NewTestKubectlClient(mock)

	err = deployAnalyticsManifestsWithKubectl(kubectl, zap.NewNop(), AnalyticsImageSet{
		Ingest:       "example.com/mcp-ingest:latest",
		PlatformAPI:  "example.com/mcp-platform-api:latest",
		RuntimeAPI:   "example.com/mcp-runtime-api:latest",
		AnalyticsAPI: "example.com/mcp-analytics-api:latest",
		Processor:    "example.com/mcp-processor:latest",
		UI:           "example.com/mcp-ui:latest",
	}, "", setupplan.PlatformModeOrg)
	if err == nil {
		t.Fatal("expected rollout failure")
	}
	if !strings.Contains(err.Error(), "deployment/mcp-platform-api") {
		t.Fatalf("expected failing workload in error, got %v", err)
	}
}

func TestDeployAnalyticsManifestsWithKubectl_HostpathUsesHostpathManifests(t *testing.T) {
	orig := core.DefaultCLIConfig
	t.Cleanup(func() { core.DefaultCLIConfig = orig })
	core.DefaultCLIConfig = &core.CLIConfig{}
	swapKubernetesClientsForTest(t, newPlatformKubernetesTestClients(nil, nil))

	cwd, err := os.Getwd()
	if err != nil {
		t.Fatalf("failed to get working directory: %v", err)
	}
	root := t.TempDir()
	manifestDir := filepath.Join(root, "k8s")
	if err := os.MkdirAll(manifestDir, 0o755); err != nil {
		t.Fatalf("failed to create manifest dir: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(root, "services"), 0o755); err != nil {
		t.Fatalf("failed to create services dir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module example.com/test\n"), 0o644); err != nil {
		t.Fatalf("failed to write go.mod: %v", err)
	}
	manifestContent := "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: fixture\n  namespace: mcp-platform\n"
	for _, name := range []string{
		"00-namespace.yaml",
		"00-priority-classes.yaml",
		"01-config.yaml",
		"03-clickhouse-hostpath.yaml",
		"04-clickhouse-init.yaml",
		"05-kafka-hostpath.yaml",
		"05-kafka-topic-init.yaml",
		"20-postgres-hostpath.yaml",
	} {
		if err := os.WriteFile(filepath.Join(manifestDir, name), []byte(manifestContent), 0o644); err != nil {
			t.Fatalf("failed to write fixture manifest %s: %v", name, err)
		}
	}
	if err := os.Chdir(root); err != nil {
		t.Fatalf("failed to chdir to fixture root: %v", err)
	}
	t.Cleanup(func() { _ = os.Chdir(cwd) })

	mock := &core.MockExecutor{
		CommandFunc: func(spec core.ExecSpec) *core.MockCommand {
			cmd := &core.MockCommand{Args: spec.Args}
			if contains(spec.Args, "get") && contains(spec.Args, "secret") {
				cmd.OutputData = []byte("Error from server (NotFound): secrets \"mcp-platform-api-credentials\" not found")
				cmd.OutputErr = errors.New("not found")
			}
			if contains(spec.Args, "rollout") && contains(spec.Args, "statefulset") && contains(spec.Args, "clickhouse") {
				cmd.RunErr = errors.New("rollout timeout")
			}
			return cmd
		},
	}
	kubectl := core.NewTestKubectlClient(mock)

	err = deployAnalyticsManifestsWithKubectl(kubectl, zap.NewNop(), AnalyticsImageSet{
		Ingest:       "example.com/mcp-ingest:latest",
		PlatformAPI:  "example.com/mcp-platform-api:latest",
		RuntimeAPI:   "example.com/mcp-runtime-api:latest",
		AnalyticsAPI: "example.com/mcp-analytics-api:latest",
		Processor:    "example.com/mcp-processor:latest",
		UI:           "example.com/mcp-ui:latest",
	}, setupplan.StorageModeHostpath, setupplan.PlatformModeOrg)
	if err == nil {
		t.Fatal("expected failure from rollout timeout")
	}
	if strings.Contains(err.Error(), "03-clickhouse.yaml") || strings.Contains(err.Error(), "05-kafka.yaml") {
		t.Fatalf("expected hostpath manifests to be used (default manifests are not present), got err=%v", err)
	}
}

func TestDeployAnalyticsManifestsWithKubectl_WaitsForPostgresStatefulSet(t *testing.T) {
	orig := core.DefaultCLIConfig
	t.Cleanup(func() { core.DefaultCLIConfig = orig })
	core.DefaultCLIConfig = &core.CLIConfig{}
	swapKubernetesClientsForTest(t, newPlatformKubernetesTestClients(nil, nil))

	cwd, err := os.Getwd()
	if err != nil {
		t.Fatalf("failed to get working directory: %v", err)
	}
	root := t.TempDir()
	manifestDir := filepath.Join(root, "k8s")
	if err := os.MkdirAll(manifestDir, 0o755); err != nil {
		t.Fatalf("failed to create manifest dir: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(root, "services"), 0o755); err != nil {
		t.Fatalf("failed to create services dir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module example.com/test\n"), 0o644); err != nil {
		t.Fatalf("failed to write go.mod: %v", err)
	}
	manifestContent := "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: fixture\n  namespace: mcp-platform\n"
	for _, name := range []string{
		"00-namespace.yaml",
		"00-priority-classes.yaml",
		"01-config.yaml",
		"03-clickhouse.yaml",
		"04-clickhouse-init.yaml",
		"05-kafka.yaml",
		"05-kafka-networkpolicy.yaml",
		"05-kafka-topic-init.yaml",
		"06-ingest.yaml",
		"07-processor.yaml",
		"08-platform-api.yaml",
		"08-platform-api-rbac.yaml",
		"08-runtime-api.yaml",
		"08-runtime-api-rbac.yaml",
		"08-analytics-api.yaml",
		"22-split-api-networkpolicy.yaml",
		"23-scoped-observability-networkpolicy.yaml",
		"24-resource-history-networkpolicy.yaml",
		"25-mcp-central-gateway.yaml",
		"09-ui.yaml",
		"10-gateway.yaml",
		"11-prometheus.yaml",
		"12-grafana.yaml",
		"15-otel-collector.yaml",
		"16-tempo.yaml",
		"17-loki.yaml",
		"18-promtail.yaml",
		"19-grafana-datasources.yaml",
		"21-grafana-dashboards.yaml",
		"20-postgres.yaml",
	} {
		if err := os.WriteFile(filepath.Join(manifestDir, name), []byte(manifestContent), 0o644); err != nil {
			t.Fatalf("failed to write fixture manifest %s: %v", name, err)
		}
	}
	if err := os.Chdir(root); err != nil {
		t.Fatalf("failed to chdir to fixture root: %v", err)
	}
	t.Cleanup(func() { _ = os.Chdir(cwd) })

	var sawPostgresStatefulSet bool
	mock := &core.MockExecutor{
		CommandFunc: func(spec core.ExecSpec) *core.MockCommand {
			cmd := &core.MockCommand{Args: spec.Args}
			if contains(spec.Args, "get") && contains(spec.Args, "secret") {
				cmd.OutputData = []byte("Error from server (NotFound): secrets \"mcp-platform-api-credentials\" not found")
				cmd.OutputErr = errors.New("not found")
			}
			if contains(spec.Args, "rollout") && contains(spec.Args, "statefulset/mcp-postgres") {
				sawPostgresStatefulSet = true
				cmd.RunErr = errors.New("rollout timeout")
			}
			return cmd
		},
	}
	kubectl := core.NewTestKubectlClient(mock)

	err = deployAnalyticsManifestsWithKubectl(kubectl, zap.NewNop(), AnalyticsImageSet{
		Ingest:       "example.com/mcp-ingest:latest",
		PlatformAPI:  "example.com/mcp-platform-api:latest",
		RuntimeAPI:   "example.com/mcp-runtime-api:latest",
		AnalyticsAPI: "example.com/mcp-analytics-api:latest",
		Processor:    "example.com/mcp-processor:latest",
		UI:           "example.com/mcp-ui:latest",
	}, "", setupplan.PlatformModeOrg)
	if err == nil {
		t.Fatal("expected failure from postgres rollout timeout")
	}
	if !sawPostgresStatefulSet {
		t.Fatal("expected setup to wait on statefulset/mcp-postgres")
	}
	if !strings.Contains(err.Error(), "statefulset/mcp-postgres") {
		t.Fatalf("expected statefulset postgres in error, got %v", err)
	}
}
