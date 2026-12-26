package operator

import (
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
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

func TestBuildImagePullSecretsSelection(t *testing.T) {
	registry := func(mutate func(*RegistryConfig)) *RegistryConfig {
		cfg := &RegistryConfig{URL: "reg.example.com", Username: "bot", Password: "not-a-real-password"}
		mutate(cfg)
		return cfg
	}
	tests := []struct {
		name     string
		specs    []string
		registry *RegistryConfig
		want     []string
	}{
		{name: "user list is honoured", specs: []string{"a", "b"}, registry: nil, want: []string{"a", "b"}},
		{name: "user list wins over provisioned registry", specs: []string{"mine"}, registry: registry(func(*RegistryConfig) {}), want: []string{"mine"}},
		{name: "empty names are skipped", specs: []string{"", "a", ""}, registry: nil, want: []string{"a"}},
		{name: "all-empty user list yields none even with provisioned registry", specs: []string{"", ""}, registry: registry(func(*RegistryConfig) {}), want: nil},
		{name: "provisioned registry uses default secret name", registry: registry(func(*RegistryConfig) {}), want: []string{"mcp-runtime-registry-pull"}},
		{name: "provisioned registry honours custom secret name", registry: registry(func(c *RegistryConfig) { c.SecretName = "custom-pull" }), want: []string{"custom-pull"}},
		{name: "no registry configured", registry: nil, want: nil},
		{name: "registry without URL", registry: registry(func(c *RegistryConfig) { c.URL = "" }), want: nil},
		{name: "registry without username", registry: registry(func(c *RegistryConfig) { c.Username = "" }), want: nil},
		{name: "registry without password", registry: registry(func(c *RegistryConfig) { c.Password = "" }), want: nil},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			r := &MCPServerReconciler{ProvisionedRegistry: tc.registry}
			server := &mcpv1alpha1.MCPServer{Spec: mcpv1alpha1.MCPServerSpec{ImagePullSecrets: tc.specs}}
			got := r.buildImagePullSecrets(server)
			if len(got) != len(tc.want) {
				t.Fatalf("buildImagePullSecrets() = %v, want names %v", got, tc.want)
			}
			for i, name := range tc.want {
				if got[i].Name != name {
					t.Errorf("secret[%d] = %q, want %q", i, got[i].Name, name)
				}
			}
		})
	}
}

func TestBuildEnvVarsMapping(t *testing.T) {
	secretRef := func(name, key string) *mcpv1alpha1.SecretKeyRef {
		return &mcpv1alpha1.SecretKeyRef{Name: name, Key: key}
	}
	tests := []struct {
		name    string
		plain   []mcpv1alpha1.EnvVar
		secrets []mcpv1alpha1.SecretEnvVar
		want    []corev1.EnvVar
	}{
		{name: "empty inputs", want: []corev1.EnvVar{}},
		{
			name:  "plain values keep order",
			plain: []mcpv1alpha1.EnvVar{{Name: "A", Value: "1"}, {Name: "B", Value: ""}},
			want:  []corev1.EnvVar{{Name: "A", Value: "1"}, {Name: "B", Value: ""}},
		},
		{
			name:    "secret refs become secretKeyRef with no literal value",
			secrets: []mcpv1alpha1.SecretEnvVar{{Name: "TOKEN", SecretKeyRef: secretRef("creds", "token")}},
			want: []corev1.EnvVar{{Name: "TOKEN", ValueFrom: &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{
				LocalObjectReference: corev1.LocalObjectReference{Name: "creds"}, Key: "token",
			}}}},
		},
		{
			name:    "secret entry without a ref is dropped",
			plain:   []mcpv1alpha1.EnvVar{{Name: "A", Value: "1"}},
			secrets: []mcpv1alpha1.SecretEnvVar{{Name: "ORPHAN"}},
			want:    []corev1.EnvVar{{Name: "A", Value: "1"}},
		},
		{
			name:    "plain precede secret-backed",
			plain:   []mcpv1alpha1.EnvVar{{Name: "A", Value: "1"}},
			secrets: []mcpv1alpha1.SecretEnvVar{{Name: "S", SecretKeyRef: secretRef("creds", "k")}},
			want: []corev1.EnvVar{{Name: "A", Value: "1"}, {Name: "S", ValueFrom: &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{
				LocalObjectReference: corev1.LocalObjectReference{Name: "creds"}, Key: "k",
			}}}},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := (&MCPServerReconciler{}).buildEnvVars(tc.plain, tc.secrets)
			if len(got) != len(tc.want) {
				t.Fatalf("buildEnvVars() = %+v, want %d entries", got, len(tc.want))
			}
			for i, want := range tc.want {
				if got[i].Name != want.Name || got[i].Value != want.Value {
					t.Errorf("env[%d] = %s=%q, want %s=%q", i, got[i].Name, got[i].Value, want.Name, want.Value)
				}
				if (got[i].ValueFrom == nil) != (want.ValueFrom == nil) {
					t.Fatalf("env[%d] ValueFrom = %+v, want %+v", i, got[i].ValueFrom, want.ValueFrom)
				}
				if want.ValueFrom == nil {
					continue
				}
				gotRef, wantRef := got[i].ValueFrom.SecretKeyRef, want.ValueFrom.SecretKeyRef
				if gotRef == nil || gotRef.Name != wantRef.Name || gotRef.Key != wantRef.Key {
					t.Errorf("env[%d] secretKeyRef = %+v, want %+v", i, gotRef, wantRef)
				}
			}
		})
	}
}

func TestGatewayAndAnalyticsEnabled(t *testing.T) {
	disabled := false
	enabled := true
	tests := []struct {
		name          string
		server        *mcpv1alpha1.MCPServer
		defaultIngest string
		wantGateway   bool
		wantAnalytics bool
	}{
		{name: "nil server", server: nil, defaultIngest: "http://ingest.example", wantGateway: false, wantAnalytics: false},
		{name: "gateway defaults on, analytics needs an ingest URL", server: &mcpv1alpha1.MCPServer{}, wantGateway: true, wantAnalytics: false},
		{name: "operator default ingest URL turns analytics on", server: &mcpv1alpha1.MCPServer{}, defaultIngest: "http://ingest.example", wantGateway: true, wantAnalytics: true},
		{
			name:        "spec ingest URL turns analytics on",
			server:      &mcpv1alpha1.MCPServer{Spec: mcpv1alpha1.MCPServerSpec{Analytics: &mcpv1alpha1.AnalyticsConfig{IngestURL: "https://spec.example/ingest"}}},
			wantGateway: true, wantAnalytics: true,
		},
		{
			name:          "analytics.disabled opts out",
			server:        &mcpv1alpha1.MCPServer{Spec: mcpv1alpha1.MCPServerSpec{Analytics: &mcpv1alpha1.AnalyticsConfig{Disabled: true}}},
			defaultIngest: "http://ingest.example", wantGateway: true, wantAnalytics: false,
		},
		{
			name:          "gateway explicitly disabled disables analytics",
			server:        &mcpv1alpha1.MCPServer{Spec: mcpv1alpha1.MCPServerSpec{Gateway: &mcpv1alpha1.GatewayConfig{Enabled: &disabled}}},
			defaultIngest: "http://ingest.example", wantGateway: false, wantAnalytics: false,
		},
		{
			name:          "gateway explicitly enabled",
			server:        &mcpv1alpha1.MCPServer{Spec: mcpv1alpha1.MCPServerSpec{Gateway: &mcpv1alpha1.GatewayConfig{Enabled: &enabled}}},
			defaultIngest: "http://ingest.example", wantGateway: true, wantAnalytics: true,
		},
		{
			name:          "gateway config with unset enabled stays on",
			server:        &mcpv1alpha1.MCPServer{Spec: mcpv1alpha1.MCPServerSpec{Gateway: &mcpv1alpha1.GatewayConfig{}}},
			defaultIngest: "http://ingest.example", wantGateway: true, wantAnalytics: true,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := gatewayEnabled(tc.server); got != tc.wantGateway {
				t.Errorf("gatewayEnabled() = %v, want %v", got, tc.wantGateway)
			}
			r := &MCPServerReconciler{DefaultAnalyticsIngestURL: tc.defaultIngest}
			if got := r.analyticsEnabled(tc.server); got != tc.wantAnalytics {
				t.Errorf("analyticsEnabled() = %v, want %v", got, tc.wantAnalytics)
			}
		})
	}
}
