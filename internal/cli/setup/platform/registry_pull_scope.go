package platform

import (
	"context"
	"fmt"
	"strings"

	"go.uber.org/zap"

	"mcp-runtime/internal/cli/core"
	"mcp-runtime/internal/cli/registry"
)

// registryPullScopeStep widens namespace pull credentials on an install whose
// registry already enforces repository-scoped tokens, before setup deploys a
// workload from a repository this release adds (#1098). Activation at the end
// of setup leaves an active registry unchanged, so without this step the new
// workload stays in ImagePullBackOff until the rollout times out. It is a
// no-op on a first install, where authentication is not active yet.
type registryPullScopeStep struct{}

func (s registryPullScopeStep) Name() string { return "registry-pull-scope" }
func (s registryPullScopeStep) Run(logger *zap.Logger, deps SetupDeps, ctx *SetupContext) error {
	if err := deps.EnsureRegistryPullScope(logger, setupRegistryPullImages(ctx.OperatorImage, ctx.AnalyticsImages)); err != nil {
		wrappedErr := core.WrapWithBaseAndContext(
			core.ErrSetupStepFailed,
			err,
			fmt.Sprintf("widen registry pull credentials for this release: %v", err),
			map[string]any{"component": "registry"},
		)
		core.Error("Registry pull credentials could not be widened")
		core.LogStructuredError(logger, wrappedErr, "Registry pull credentials could not be widened")
		return wrappedErr
	}
	return nil
}

// setupRegistryPullImages maps each namespace to the images setup is about to
// run there. The registry package keeps only those the bundled registry serves.
func setupRegistryPullImages(operatorImage string, images AnalyticsImageSet) map[string][]string {
	required := map[string][]string{}
	for _, placed := range []struct{ component, image string }{
		{"operator", operatorImage},
		{"ingest", images.Ingest},
		{"platform-api", images.PlatformAPI},
		{"runtime-api", images.RuntimeAPI},
		{"analytics-api", images.AnalyticsAPI},
		{"processor", images.Processor},
		{"ui", images.UI},
		{centralGatewayName, images.CentralGateway},
		{"clickhouse", images.ClickHouse},
		{"kafka", images.Kafka},
		{"prometheus", images.Prometheus},
		{"otel-collector", images.OTelCollector},
		{"tempo", images.Tempo},
		{"loki", images.Loki},
		{"promtail", images.Promtail},
		{"grafana", images.Grafana},
	} {
		namespace := workloadNamespace(placed.component)
		if namespace == "" || strings.TrimSpace(placed.image) == "" {
			continue
		}
		required[namespace] = append(required[namespace], placed.image)
	}
	return required
}

// ensureRegistryPullScopeClientGo widens the credentials with the
// administrator key and token realm the cluster already holds.
func ensureRegistryPullScopeClientGo(_ *zap.Logger, required map[string][]string) error {
	clients, err := platformKubernetesClients()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), nativeRegistryAuthTimeout)
	defer cancel()
	widened, err := registry.EnsurePullScope(ctx, clients.Clientset, required, registry.PullScopeOptions{})
	for _, gap := range widened {
		core.Info(fmt.Sprintf("Widened the %s registry pull credential to include %s", gap.Namespace, strings.Join(gap.Missing, ", ")))
	}
	return err
}
