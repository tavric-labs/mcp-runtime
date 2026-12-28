package update

import (
	"context"
	"fmt"
	"strings"

	"k8s.io/client-go/kubernetes"

	"mcp-runtime/internal/cli/registry"
)

// updatePullScope reads an unrecorded credential scope as covering what the
// namespace already runs: update only moves existing workloads to new images,
// so only a repository no workload uses yet is a known gap.
var updatePullScope = registry.PullScopeOptions{UnrecordedCoversWorkloads: true}

// pullScopeImages maps each namespace to the images this plan will make its
// Deployments pull. Images passed through an env var (the gateway sidecar)
// are pulled elsewhere and are in every namespace's shared scope.
func pullScopeImages(plan *Plan) map[string][]string {
	required := map[string][]string{}
	for _, row := range plan.Changed() {
		if row.EnvVar != "" || row.Namespace == "" || strings.TrimSpace(row.TargetImage) == "" {
			continue
		}
		required[row.Namespace] = append(required[row.Namespace], row.TargetImage)
	}
	return required
}

// planPullScope reports, read-only, the namespaces whose scoped registry pull
// credential does not cover a target image (#1098) and returns the images to
// widen for, or nil when nothing needs widening. A scope that cannot be read
// is reported as a warning and leaves the update as it was before.
func planPullScope(ctx context.Context, cs kubernetes.Interface, plan *Plan) map[string][]string {
	required := pullScopeImages(plan)
	if len(required) == 0 {
		return nil
	}
	gaps, err := registry.PullScopeGaps(ctx, cs, required, updatePullScope)
	if err != nil {
		plan.Warnings = append(plan.Warnings, fmt.Sprintf("registry pull credential scope could not be checked (%v); a target image outside a namespace's scope fails to pull", err))
		return nil
	}
	if len(gaps) == 0 {
		return nil
	}
	for _, gap := range gaps {
		plan.Warnings = append(plan.Warnings, fmt.Sprintf("the %s registry pull credential does not cover %s; update issues a wider credential before rolling images", gap.Namespace, strings.Join(gap.Missing, ", ")))
	}
	return required
}

func ensurePullScopeDefault(ctx context.Context, cs kubernetes.Interface, required map[string][]string) error {
	_, err := registry.EnsurePullScope(ctx, cs, required, updatePullScope)
	return err
}
