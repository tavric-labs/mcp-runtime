package platform

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	"go.uber.org/zap"

	"mcp-runtime/internal/cli/core"
	setupplan "mcp-runtime/internal/cli/setup/plan"
)

// Regression for #1098: setup must widen namespace pull credentials before it
// creates a workload from a repository the release adds.
func TestBuildSetupStepsWidensPullScopeBeforeDeploying(t *testing.T) {
	clearPublicHostEnv(t)
	t.Setenv("MCP_PLATFORM_DOMAIN", "example.com")
	withPlatformIngressHost(t, "platform.example.com")

	var names []string
	for _, step := range buildSetupSteps(&SetupContext{Plan: productionRegistryPlan()}) {
		names = append(names, step.Name())
	}
	if joined := strings.Join(names, ","); !strings.Contains(joined, "analytics-images,registry-pull-scope,operator-deploy,analytics-deploy") {
		t.Fatalf("pull scope must be widened after images are known and before any workload is deployed: %s", joined)
	}

	for _, ctx := range []*SetupContext{
		{Plan: setupplan.Plan{TestMode: true, TLSEnabled: true, DeployAnalytics: true}},
		{Plan: productionRegistryPlan(), UsingExternalRegistry: true},
	} {
		for _, step := range buildSetupSteps(ctx) {
			if step.Name() == "registry-pull-scope" {
				t.Fatalf("pull scope step must not run for %+v", ctx.Plan)
			}
		}
	}
}

func TestSetupRegistryPullImagesPlacesImagesInWorkloadNamespaces(t *testing.T) {
	const host = "registry.example.com/"
	required := setupRegistryPullImages(host+"mcp-runtime-operator:v2", AnalyticsImageSet{
		Ingest:         host + "mcp-ingest:v2",
		PlatformAPI:    host + "mcp-platform-api:v2",
		AnalyticsAPI:   host + "mcp-analytics-api:v2",
		CentralGateway: host + "mcp-central-gateway:v2",
		Grafana:        host + "grafana:11",
	})
	for image, namespace := range map[string]string{
		host + "mcp-runtime-operator:v2": core.NamespaceMCPRuntime,
		host + "mcp-platform-api:v2":     core.ComponentNamespace("platform-api"),
		host + "mcp-central-gateway:v2":  core.ComponentNamespace("platform-api"),
		host + "mcp-ingest:v2":           core.ComponentNamespace("ingest"),
		host + "mcp-analytics-api:v2":    core.ComponentNamespace("analytics-api"),
		host + "grafana:11":              core.ComponentNamespace("grafana"),
	} {
		if namespace == "" || !containsString(required[namespace], image) {
			t.Fatalf("%s must be required in namespace %q: %v", image, namespace, required)
		}
	}
	for namespace, images := range required {
		for _, image := range images {
			if strings.TrimSpace(image) == "" {
				t.Fatalf("namespace %s requires an empty image", namespace)
			}
		}
	}
}

func TestRegistryPullScopeStepPassesImagesAndFailsBeforeDeploying(t *testing.T) {
	ctx := &SetupContext{OperatorImage: "registry.example.com/mcp-runtime-operator:v2", AnalyticsImages: AnalyticsImageSet{CentralGateway: "registry.example.com/mcp-central-gateway:v2"}}
	var got map[string][]string
	deps := SetupDeps{EnsureRegistryPullScope: func(_ *zap.Logger, required map[string][]string) error {
		got = required
		return nil
	}}
	if err := (registryPullScopeStep{}).Run(zap.NewNop(), deps, ctx); err != nil {
		t.Fatal(err)
	}
	if want := setupRegistryPullImages(ctx.OperatorImage, ctx.AnalyticsImages); !reflect.DeepEqual(got, want) {
		t.Fatalf("required = %v, want %v", got, want)
	}

	deps.EnsureRegistryPullScope = func(*zap.Logger, map[string][]string) error {
		return errors.New("run `mcp-runtime registry enable-auth --pull-namespace mcp-platform`")
	}
	err := (registryPullScopeStep{}).Run(zap.NewNop(), deps, ctx)
	if err == nil || !errors.Is(err, core.ErrSetupStepFailed) || !strings.Contains(err.Error(), "--pull-namespace mcp-platform") {
		t.Fatalf("a credential that cannot be widened must fail setup with the rotation command, got %v", err)
	}
}
