package operator

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/intstr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	mcpv1alpha1 "mcp-runtime/api/v1alpha1"
	"mcp-runtime/pkg/kubeworkload"
)

func int32Ptr(v int32) *int32 { return &v }

func ptrValue(v *int32) any {
	if v == nil {
		return "nil"
	}
	return *v
}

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

func newDeploymentTestReconciler(t *testing.T, registry *RegistryConfig, objs ...client.Object) (*MCPServerReconciler, client.Client) {
	t.Helper()
	return newInterceptedDeploymentTestReconciler(t, registry, interceptor.Funcs{}, objs...)
}

// newInterceptedDeploymentTestReconciler injects API-server failures through the
// fake client's interceptor; the returned client reads the same underlying store.
func newInterceptedDeploymentTestReconciler(t *testing.T, registry *RegistryConfig, funcs interceptor.Funcs, objs ...client.Object) (*MCPServerReconciler, client.Client) {
	t.Helper()
	scheme := runtime.NewScheme()
	for _, add := range []func(*runtime.Scheme) error{mcpv1alpha1.AddToScheme, appsv1.AddToScheme, corev1.AddToScheme} {
		if err := add(scheme); err != nil {
			t.Fatalf("scheme: %v", err)
		}
	}
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(objs...).WithInterceptorFuncs(funcs).Build()
	return &MCPServerReconciler{Client: c, Scheme: scheme, ProvisionedRegistry: registry}, c
}

func canaryTestServer(rollout *mcpv1alpha1.RolloutConfig) *mcpv1alpha1.MCPServer {
	disabled := false
	return &mcpv1alpha1.MCPServer{
		ObjectMeta: metav1.ObjectMeta{Name: "demo", Namespace: "team", UID: types.UID("uid-demo")},
		Spec: mcpv1alpha1.MCPServerSpec{
			Image: "example.com/org/demo", ImageTag: "v1", Port: 8088,
			Replicas: int32Ptr(3), Rollout: rollout,
			Gateway: &mcpv1alpha1.GatewayConfig{Enabled: &disabled},
		},
	}
}

func TestReconcileCanaryDeployment(t *testing.T) {
	ctx := context.Background()
	key := types.NamespacedName{Namespace: "team", Name: "demo-canary"}
	canaryRollout := func(replicas *int32) *mcpv1alpha1.RolloutConfig {
		return &mcpv1alpha1.RolloutConfig{Strategy: mcpv1alpha1.RolloutStrategyCanary, CanaryReplicas: replicas}
	}

	t.Run("enabled creates a canary track deployment", func(t *testing.T) {
		r, c := newDeploymentTestReconciler(t, nil)
		server := canaryTestServer(canaryRollout(int32Ptr(1)))
		if err := r.reconcileCanaryDeployment(ctx, server); err != nil {
			t.Fatalf("reconcileCanaryDeployment() error = %v", err)
		}
		got := &appsv1.Deployment{}
		if err := c.Get(ctx, key, got); err != nil {
			t.Fatalf("canary deployment not created: %v", err)
		}
		if got.Spec.Replicas == nil || *got.Spec.Replicas != 1 {
			t.Errorf("replicas = %v, want 1", ptrValue(got.Spec.Replicas))
		}
		if got.Labels["mcpruntime.org/rollout-track"] != "canary" || got.Labels["app"] != "demo" {
			t.Errorf("labels = %v, want app=demo and track=canary", got.Labels)
		}
		if got.Spec.Selector.MatchLabels["mcpruntime.org/rollout-track"] != "canary" {
			t.Errorf("selector = %v, want canary track", got.Spec.Selector.MatchLabels)
		}
		if got.Spec.Template.Labels["mcpruntime.org/rollout-track"] != "canary" {
			t.Errorf("pod labels = %v, want canary track", got.Spec.Template.Labels)
		}
		if len(got.Spec.Template.Spec.Containers) != 1 || got.Spec.Template.Spec.Containers[0].Image != "example.com/org/demo:v1" {
			t.Errorf("containers = %+v, want single container with image example.com/org/demo:v1", got.Spec.Template.Spec.Containers)
		}
		if len(got.OwnerReferences) != 1 || got.OwnerReferences[0].Name != "demo" {
			t.Errorf("ownerReferences = %+v, want controller owner demo", got.OwnerReferences)
		}
		sa := &corev1.ServiceAccount{}
		if err := c.Get(ctx, types.NamespacedName{Namespace: "team", Name: kubeworkload.ServiceAccount("team").Name}, sa); err != nil {
			t.Errorf("workload service account not ensured: %v", err)
		}
	})

	t.Run("canaryReplicas unset runs zero canary pods", func(t *testing.T) {
		r, c := newDeploymentTestReconciler(t, nil)
		if err := r.reconcileCanaryDeployment(ctx, canaryTestServer(canaryRollout(nil))); err != nil {
			t.Fatalf("reconcileCanaryDeployment() error = %v", err)
		}
		got := &appsv1.Deployment{}
		if err := c.Get(ctx, key, got); err != nil {
			t.Fatal(err)
		}
		if got.Spec.Replicas == nil || *got.Spec.Replicas != 0 {
			t.Errorf("replicas = %v, want 0", ptrValue(got.Spec.Replicas))
		}
	})

	t.Run("changed canaryReplicas updates the existing deployment", func(t *testing.T) {
		r, c := newDeploymentTestReconciler(t, nil)
		if err := r.reconcileCanaryDeployment(ctx, canaryTestServer(canaryRollout(int32Ptr(1)))); err != nil {
			t.Fatal(err)
		}
		if err := r.reconcileCanaryDeployment(ctx, canaryTestServer(canaryRollout(int32Ptr(2)))); err != nil {
			t.Fatal(err)
		}
		got := &appsv1.Deployment{}
		if err := c.Get(ctx, key, got); err != nil {
			t.Fatal(err)
		}
		if got.Spec.Replicas == nil || *got.Spec.Replicas != 2 {
			t.Errorf("replicas = %v, want 2", ptrValue(got.Spec.Replicas))
		}
	})

	t.Run("disabled deletes a leftover canary deployment", func(t *testing.T) {
		stale := &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: "demo-canary", Namespace: "team"}}
		r, c := newDeploymentTestReconciler(t, nil, stale)
		rolling := &mcpv1alpha1.RolloutConfig{Strategy: mcpv1alpha1.RolloutStrategyRollingUpdate}
		if err := r.reconcileCanaryDeployment(ctx, canaryTestServer(rolling)); err != nil {
			t.Fatalf("reconcileCanaryDeployment() error = %v", err)
		}
		if err := c.Get(ctx, key, &appsv1.Deployment{}); !apierrors.IsNotFound(err) {
			t.Fatalf("canary deployment still present, Get error = %v", err)
		}
	})

	t.Run("disabled without a canary deployment is a no-op", func(t *testing.T) {
		r, c := newDeploymentTestReconciler(t, nil)
		if err := r.reconcileCanaryDeployment(ctx, canaryTestServer(nil)); err != nil {
			t.Fatalf("reconcileCanaryDeployment() error = %v", err)
		}
		list := &appsv1.DeploymentList{}
		if err := c.List(ctx, list); err != nil || len(list.Items) != 0 {
			t.Fatalf("deployments = %v (err %v), want none", list.Items, err)
		}
	})

	t.Run("disabled propagates a failed lookup of the leftover canary", func(t *testing.T) {
		boom := errors.New("apiserver unavailable")
		r, _ := newInterceptedDeploymentTestReconciler(t, nil, interceptor.Funcs{
			Get: func(context.Context, client.WithWatch, client.ObjectKey, client.Object, ...client.GetOption) error {
				return boom
			},
		})
		if err := r.reconcileCanaryDeployment(ctx, canaryTestServer(nil)); !errors.Is(err, boom) {
			t.Fatalf("reconcileCanaryDeployment() error = %v, want %v", err, boom)
		}
	})

	t.Run("disabled propagates a failed delete of the leftover canary", func(t *testing.T) {
		stale := &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: "demo-canary", Namespace: "team"}}
		boom := errors.New("delete forbidden")
		r, c := newInterceptedDeploymentTestReconciler(t, nil, interceptor.Funcs{
			Delete: func(context.Context, client.WithWatch, client.Object, ...client.DeleteOption) error { return boom },
		}, stale)
		if err := r.reconcileCanaryDeployment(ctx, canaryTestServer(nil)); !errors.Is(err, boom) {
			t.Fatalf("reconcileCanaryDeployment() error = %v, want %v", err, boom)
		}
		if err := c.Get(ctx, key, &appsv1.Deployment{}); err != nil {
			t.Fatalf("leftover canary must remain after a failed delete: %v", err)
		}
	})

	t.Run("enabled propagates a failed service account provisioning", func(t *testing.T) {
		boom := errors.New("sa create forbidden")
		r, c := newInterceptedDeploymentTestReconciler(t, nil, interceptor.Funcs{
			Create: func(ctx context.Context, w client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
				if _, ok := obj.(*corev1.ServiceAccount); ok {
					return boom
				}
				return w.Create(ctx, obj, opts...)
			},
		})
		if err := r.reconcileCanaryDeployment(ctx, canaryTestServer(canaryRollout(int32Ptr(1)))); !errors.Is(err, boom) {
			t.Fatalf("reconcileCanaryDeployment() error = %v, want %v", err, boom)
		}
		if err := c.Get(ctx, key, &appsv1.Deployment{}); !apierrors.IsNotFound(err) {
			t.Fatalf("canary deployment exists after failed prerequisite, Get error = %v", err)
		}
	})

	t.Run("invalid resource quantity surfaces as an error and creates nothing", func(t *testing.T) {
		r, c := newDeploymentTestReconciler(t, nil)
		server := canaryTestServer(canaryRollout(int32Ptr(1)))
		server.Spec.Resources.Requests = &mcpv1alpha1.ResourceList{CPU: "not-a-quantity"}
		if err := r.reconcileCanaryDeployment(ctx, server); err == nil {
			t.Fatal("reconcileCanaryDeployment() error = nil, want invalid CPU request error")
		}
		if err := c.Get(ctx, key, &appsv1.Deployment{}); !apierrors.IsNotFound(err) {
			t.Fatalf("canary deployment exists after failed reconcile, Get error = %v", err)
		}
	})
}

func TestEnsureRegistryPullSecret(t *testing.T) {
	ctx := context.Background()
	type dockerConfig struct {
		Auths map[string]struct {
			Username string `json:"username"`
			Password string `json:"password"`
			Auth     string `json:"auth"`
		} `json:"auths"`
	}
	cfg := func(mutate func(*RegistryConfig)) *RegistryConfig {
		c := &RegistryConfig{URL: "reg.example.com", Username: "bot", Password: "fake-password-1"}
		mutate(c)
		return c
	}

	t.Run("creates a dockerconfigjson secret under the default name", func(t *testing.T) {
		r, c := newDeploymentTestReconciler(t, cfg(func(*RegistryConfig) {}))
		if err := r.ensureRegistryPullSecret(ctx, "team"); err != nil {
			t.Fatalf("ensureRegistryPullSecret() error = %v", err)
		}
		secret := &corev1.Secret{}
		if err := c.Get(ctx, types.NamespacedName{Namespace: "team", Name: "mcp-runtime-registry-pull"}, secret); err != nil {
			t.Fatalf("pull secret not created: %v", err)
		}
		if secret.Type != corev1.SecretTypeDockerConfigJson {
			t.Errorf("type = %q, want %q", secret.Type, corev1.SecretTypeDockerConfigJson)
		}
		var parsed dockerConfig
		if err := json.Unmarshal(secret.Data[corev1.DockerConfigJsonKey], &parsed); err != nil {
			t.Fatalf("invalid docker config JSON: %v", err)
		}
		entry, ok := parsed.Auths["reg.example.com"]
		if !ok || entry.Username != "bot" || entry.Password != "fake-password-1" {
			t.Fatalf("auths = %+v, want credentials for reg.example.com", parsed.Auths)
		}
		// base64("bot:fake-password-1")
		if entry.Auth != "Ym90OmZha2UtcGFzc3dvcmQtMQ==" {
			t.Errorf("auth = %q, want Ym90OmZha2UtcGFzc3dvcmQtMQ==", entry.Auth)
		}
	})

	t.Run("honours a custom secret name", func(t *testing.T) {
		r, c := newDeploymentTestReconciler(t, cfg(func(c *RegistryConfig) { c.SecretName = "custom-pull" }))
		if err := r.ensureRegistryPullSecret(ctx, "team"); err != nil {
			t.Fatal(err)
		}
		if err := c.Get(ctx, types.NamespacedName{Namespace: "team", Name: "custom-pull"}, &corev1.Secret{}); err != nil {
			t.Fatalf("custom-named secret not created: %v", err)
		}
	})

	t.Run("rotated password overwrites the existing secret", func(t *testing.T) {
		old := &corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{Name: "mcp-runtime-registry-pull", Namespace: "team"},
			Data:       map[string][]byte{corev1.DockerConfigJsonKey: []byte(`{"auths":{}}`)},
		}
		r, c := newDeploymentTestReconciler(t, cfg(func(*RegistryConfig) {}), old)
		if err := r.ensureRegistryPullSecret(ctx, "team"); err != nil {
			t.Fatal(err)
		}
		secret := &corev1.Secret{}
		if err := c.Get(ctx, types.NamespacedName{Namespace: "team", Name: "mcp-runtime-registry-pull"}, secret); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(secret.Data[corev1.DockerConfigJsonKey]), "fake-password-1") {
			t.Errorf("secret data was not refreshed")
		}
		if secret.Type != corev1.SecretTypeDockerConfigJson {
			t.Errorf("type = %q, want %q", secret.Type, corev1.SecretTypeDockerConfigJson)
		}
	})

	noop := []struct {
		name     string
		registry *RegistryConfig
	}{
		{name: "no registry configured", registry: nil},
		{name: "missing URL", registry: cfg(func(c *RegistryConfig) { c.URL = "" })},
		{name: "missing username", registry: cfg(func(c *RegistryConfig) { c.Username = "" })},
		{name: "missing password", registry: cfg(func(c *RegistryConfig) { c.Password = "" })},
	}
	for _, tc := range noop {
		t.Run("no-op with "+tc.name, func(t *testing.T) {
			r, c := newDeploymentTestReconciler(t, tc.registry)
			if err := r.ensureRegistryPullSecret(ctx, "team"); err != nil {
				t.Fatalf("ensureRegistryPullSecret() error = %v", err)
			}
			list := &corev1.SecretList{}
			if err := c.List(ctx, list); err != nil || len(list.Items) != 0 {
				t.Fatalf("created %d secrets (list err %v), want none", len(list.Items), err)
			}
		})
	}
}
