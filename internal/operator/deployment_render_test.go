package operator

import (
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	"k8s.io/apimachinery/pkg/util/intstr"

	mcpv1alpha1 "mcp-runtime/api/v1alpha1"
)

func int32Ptr(v int32) *int32 { return &v }

func TestDesiredStableReplicas(t *testing.T) {
	tests := []struct {
		name string
		spec mcpv1alpha1.MCPServerSpec
		want int32
	}{
		{name: "nil replicas defaults to one", spec: mcpv1alpha1.MCPServerSpec{}, want: 1},
		{name: "plain replicas without rollout", spec: mcpv1alpha1.MCPServerSpec{Replicas: int32Ptr(3)}, want: 3},
		{
			name: "canary replicas are carved out of the total",
			spec: mcpv1alpha1.MCPServerSpec{Replicas: int32Ptr(3), Rollout: &mcpv1alpha1.RolloutConfig{Strategy: mcpv1alpha1.RolloutStrategyCanary, CanaryReplicas: int32Ptr(1)}},
			want: 2,
		},
		{
			name: "canary larger than total clamps to zero",
			spec: mcpv1alpha1.MCPServerSpec{Replicas: int32Ptr(1), Rollout: &mcpv1alpha1.RolloutConfig{Strategy: mcpv1alpha1.RolloutStrategyCanary, CanaryReplicas: int32Ptr(4)}},
			want: 0,
		},
		{
			name: "canary strategy without canaryReplicas keeps the total",
			spec: mcpv1alpha1.MCPServerSpec{Replicas: int32Ptr(3), Rollout: &mcpv1alpha1.RolloutConfig{Strategy: mcpv1alpha1.RolloutStrategyCanary}},
			want: 3,
		},
		{
			name: "canaryReplicas ignored under RollingUpdate",
			spec: mcpv1alpha1.MCPServerSpec{Replicas: int32Ptr(3), Rollout: &mcpv1alpha1.RolloutConfig{Strategy: mcpv1alpha1.RolloutStrategyRollingUpdate, CanaryReplicas: int32Ptr(2)}},
			want: 3,
		},
		{
			name: "nil replicas ignores canary settings",
			spec: mcpv1alpha1.MCPServerSpec{Rollout: &mcpv1alpha1.RolloutConfig{Strategy: mcpv1alpha1.RolloutStrategyCanary, CanaryReplicas: int32Ptr(1)}},
			want: 1,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			server := &mcpv1alpha1.MCPServer{Spec: tc.spec}
			if got := desiredStableReplicas(server); got != tc.want {
				t.Fatalf("desiredStableReplicas() = %d, want %d", got, tc.want)
			}
		})
	}
}

func TestDeploymentStrategy(t *testing.T) {
	rolling := func(unavailable, surge intstr.IntOrString) appsv1.DeploymentStrategy {
		return appsv1.DeploymentStrategy{
			Type:          appsv1.RollingUpdateDeploymentStrategyType,
			RollingUpdate: &appsv1.RollingUpdateDeployment{MaxUnavailable: &unavailable, MaxSurge: &surge},
		}
	}
	pct25 := intstr.FromString("25%")
	tests := []struct {
		name    string
		rollout *mcpv1alpha1.RolloutConfig
		want    appsv1.DeploymentStrategy
	}{
		{name: "no rollout uses 25 percent defaults", rollout: nil, want: rolling(pct25, pct25)},
		{name: "empty strategy uses defaults", rollout: &mcpv1alpha1.RolloutConfig{}, want: rolling(pct25, pct25)},
		{name: "RollingUpdate uses defaults", rollout: &mcpv1alpha1.RolloutConfig{Strategy: mcpv1alpha1.RolloutStrategyRollingUpdate}, want: rolling(pct25, pct25)},
		{name: "Canary serving deployment rolls", rollout: &mcpv1alpha1.RolloutConfig{Strategy: mcpv1alpha1.RolloutStrategyCanary}, want: rolling(pct25, pct25)},
		{
			name:    "explicit integers honoured",
			rollout: &mcpv1alpha1.RolloutConfig{MaxUnavailable: "0", MaxSurge: "2"},
			want:    rolling(intstr.FromInt32(0), intstr.FromInt32(2)),
		},
		{
			name:    "explicit percentages honoured",
			rollout: &mcpv1alpha1.RolloutConfig{MaxUnavailable: "10%", MaxSurge: "50%"},
			want:    rolling(intstr.FromString("10%"), intstr.FromString("50%")),
		},
		{
			name:    "only surge set keeps default unavailable",
			rollout: &mcpv1alpha1.RolloutConfig{MaxSurge: "1"},
			want:    rolling(pct25, intstr.FromInt32(1)),
		},
		{
			name:    "Recreate has no rolling parameters",
			rollout: &mcpv1alpha1.RolloutConfig{Strategy: mcpv1alpha1.RolloutStrategyRecreate, MaxSurge: "3"},
			want:    appsv1.DeploymentStrategy{Type: appsv1.RecreateDeploymentStrategyType},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := deploymentStrategy(&mcpv1alpha1.MCPServer{Spec: mcpv1alpha1.MCPServerSpec{Rollout: tc.rollout}})
			if got.Type != tc.want.Type {
				t.Fatalf("Type = %q, want %q", got.Type, tc.want.Type)
			}
			if (got.RollingUpdate == nil) != (tc.want.RollingUpdate == nil) {
				t.Fatalf("RollingUpdate = %+v, want %+v", got.RollingUpdate, tc.want.RollingUpdate)
			}
			if tc.want.RollingUpdate == nil {
				return
			}
			if *got.RollingUpdate.MaxUnavailable != *tc.want.RollingUpdate.MaxUnavailable {
				t.Errorf("MaxUnavailable = %v, want %v", got.RollingUpdate.MaxUnavailable, tc.want.RollingUpdate.MaxUnavailable)
			}
			if *got.RollingUpdate.MaxSurge != *tc.want.RollingUpdate.MaxSurge {
				t.Errorf("MaxSurge = %v, want %v", got.RollingUpdate.MaxSurge, tc.want.RollingUpdate.MaxSurge)
			}
		})
	}
}

func TestRewriteRegistryRules(t *testing.T) {
	tests := []struct {
		name     string
		image    string
		registry string
		want     string
	}{
		{name: "empty registry passes image through", image: "ghcr.io/org/app:1", registry: "", want: "ghcr.io/org/app:1"},
		{name: "bare name is prefixed", image: "app", registry: "reg.example.com", want: "reg.example.com/app"},
		{name: "source host with dot is replaced", image: "ghcr.io/org/app:1", registry: "reg.example.com", want: "reg.example.com/org/app:1"},
		{name: "source host with port is replaced", image: "registry:5000/app", registry: "reg.example.com", want: "reg.example.com/app"},
		{name: "localhost with port is replaced", image: "localhost:5000/org/app", registry: "reg.example.com", want: "reg.example.com/org/app"},
		{name: "bare localhost is replaced", image: "localhost/app", registry: "reg.example.com", want: "reg.example.com/app"},
		{name: "organisation segment is kept", image: "org/app", registry: "reg.example.com", want: "reg.example.com/org/app"},
		{name: "digest survives", image: "app@sha256:abc123", registry: "reg.example.com", want: "reg.example.com/app@sha256:abc123"},
		{name: "registry with port is used verbatim", image: "docker.io/lib/app:2", registry: "10.0.0.1:5000", want: "10.0.0.1:5000/lib/app:2"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := rewriteRegistry(tc.image, tc.registry); got != tc.want {
				t.Fatalf("rewriteRegistry(%q, %q) = %q, want %q", tc.image, tc.registry, got, tc.want)
			}
		})
	}
}

func TestImageHasTagOrDigest(t *testing.T) {
	tests := []struct {
		name  string
		image string
		want  bool
	}{
		{name: "bare name", image: "app", want: false},
		{name: "organisation without tag", image: "org/app", want: false},
		{name: "tag", image: "app:1.2", want: true},
		{name: "tag with host and org", image: "ghcr.io/org/app:v3", want: true},
		{name: "digest", image: "app@sha256:abc123", want: true},
		{name: "digest with host", image: "ghcr.io/org/app@sha256:abc123", want: true},
		{name: "registry port is not a tag", image: "host:5000/img", want: false},
		{name: "registry port with tag", image: "host:5000/img:v1", want: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := imageHasTagOrDigest(tc.image); got != tc.want {
				t.Fatalf("imageHasTagOrDigest(%q) = %v, want %v", tc.image, got, tc.want)
			}
		})
	}
}
