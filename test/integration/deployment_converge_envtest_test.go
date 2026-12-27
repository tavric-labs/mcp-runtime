package integration

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/metrics/server"

	mcpv1alpha1 "mcp-runtime/api/v1alpha1"
	"mcp-runtime/internal/operator"
	"mcp-runtime/test/integration/harness"
)

// deploymentUpdateCounter counts Deployment Update requests sent through it.
type deploymentUpdateCounter struct {
	client.Client
	updates atomic.Int64
}

func (c *deploymentUpdateCounter) Update(ctx context.Context, obj client.Object, opts ...client.UpdateOption) error {
	if _, ok := obj.(*appsv1.Deployment); ok {
		c.updates.Add(1)
	}
	return c.Client.Update(ctx, obj, opts...)
}

// A converged reconcile must not send a Deployment Update. The fake client used
// by unit tests applies no defaults, so this runs the production reconciler
// against a real API server, whose defaulting is what made every reconcile
// differ from the stored object. It also pins that a template annotation added
// by another actor (kubectl rollout restart) is kept, while an operator-owned
// field changed out of band is still reverted.
func TestDeploymentReconcileConvergesAgainstAPIServerDefaults(t *testing.T) {
	cfg := startCRDEnv(t)
	scheme := crdTestScheme()
	_ = appsv1.AddToScheme(scheme)
	_ = networkingv1.AddToScheme(scheme)
	mgr, err := ctrl.NewManager(cfg, ctrl.Options{
		Scheme:         scheme,
		LeaderElection: false,
		Metrics:        server.Options{BindAddress: "0"},
		Controller:     harness.SkipNameValidation(),
	})
	if err != nil {
		t.Fatal(err)
	}
	counting := &deploymentUpdateCounter{Client: mgr.GetClient()}
	r := &operator.MCPServerReconciler{
		Client:                    counting,
		APIReader:                 mgr.GetAPIReader(),
		Scheme:                    mgr.GetScheme(),
		GatewayProxyImage:         harness.GatewayProxyImage,
		DefaultAnalyticsIngestURL: "https://ingest.example.com/events",
		GatewayOTLPEndpoint:       "http://otel-collector.example.svc:4318",
	}
	if err := r.SetupWithManager(mgr); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = mgr.Start(ctx) }()
	if !mgr.GetCache().WaitForCacheSync(ctx) {
		t.Fatal("cache did not sync")
	}
	c := mgr.GetClient()
	reader := mgr.GetAPIReader()

	const ns = "deployment-converge"
	if err := c.Create(ctx, nsObject(ns)); err != nil {
		t.Fatal(err)
	}
	canaryReplicas := int32(1)
	replicas := int32(3)
	srv := &mcpv1alpha1.MCPServer{
		ObjectMeta: metav1.ObjectMeta{Name: "demo", Namespace: ns},
		Spec: mcpv1alpha1.MCPServerSpec{
			Image: "registry.example.com/demo", ImageTag: "v1", Port: 8088, ServicePort: 80,
			IngressHost: "demo.example.com", IngressPath: "/demo/mcp",
			Replicas: &replicas,
			Rollout:  &mcpv1alpha1.RolloutConfig{Strategy: mcpv1alpha1.RolloutStrategyCanary, CanaryReplicas: &canaryReplicas},
			EnvVars:  []mcpv1alpha1.EnvVar{{Name: "MODE", Value: "test"}},
			SecretEnvVars: []mcpv1alpha1.SecretEnvVar{{
				Name: "TOKEN", SecretKeyRef: &mcpv1alpha1.SecretKeyRef{Name: "demo-secret", Key: "token"},
			}},
			Resources: mcpv1alpha1.ResourceRequirements{Limits: &mcpv1alpha1.ResourceList{CPU: "1", Memory: "1Gi"}},
			Gateway:   &mcpv1alpha1.GatewayConfig{Enabled: mcpv1alpha1.BoolPtr(true)},
		},
	}
	if err := c.Create(ctx, srv); err != nil {
		t.Fatal(err)
	}
	stableKey := client.ObjectKeyFromObject(srv)
	canaryKey := types.NamespacedName{Namespace: ns, Name: srv.Name + "-canary"}
	get := func(key types.NamespacedName) *appsv1.Deployment {
		t.Helper()
		var d appsv1.Deployment
		if err := reader.Get(ctx, key, &d); err != nil {
			t.Fatalf("get deployment %s: %v", key, err)
		}
		return &d
	}
	// forceReconciles touches the server so the reconciler runs again, and
	// returns how many Deployment updates those reconciles sent.
	forceReconciles := func(n int) int64 {
		t.Helper()
		time.Sleep(500 * time.Millisecond)
		before := counting.updates.Load()
		for i := 0; i < n; i++ {
			touchServer(t, ctx, reader, c, stableKey, i)
			time.Sleep(400 * time.Millisecond)
		}
		return counting.updates.Load() - before
	}

	eventuallyTrue(t, 30*time.Second, "stable and canary deployments created", func() bool {
		var stable, canary appsv1.Deployment
		return reader.Get(ctx, stableKey, &stable) == nil && reader.Get(ctx, canaryKey, &canary) == nil
	})
	stable, canary := get(stableKey), get(canaryKey)
	if len(stable.Spec.Template.Spec.Containers) != 2 {
		t.Fatalf("stable deployment has %d containers, want the server and its gateway", len(stable.Spec.Template.Spec.Containers))
	}
	if stable.Spec.Template.Spec.DNSPolicy == "" || stable.Spec.Template.Spec.Containers[0].TerminationMessagePath == "" {
		t.Fatal("the API server did not default the stored Deployment; this test would prove nothing")
	}

	if got := forceReconciles(3); got != 0 {
		t.Errorf("converged reconciles sent %d Deployment updates, want 0", got)
	}
	for _, before := range []*appsv1.Deployment{stable, canary} {
		after := get(client.ObjectKeyFromObject(before))
		if after.ResourceVersion != before.ResourceVersion || after.Generation != before.Generation {
			t.Errorf("deployment %s changed on a converged reconcile: resourceVersion %s -> %s, generation %d -> %d",
				before.Name, before.ResourceVersion, after.ResourceVersion, before.Generation, after.Generation)
		}
	}

	// kubectl rollout restart: the annotation and the rollout it starts are kept.
	restarted := get(stableKey)
	restarted.Spec.Template.Annotations = map[string]string{"kubectl.kubernetes.io/restartedAt": time.Now().Format(time.RFC3339)}
	if err := c.Update(ctx, restarted); err != nil {
		t.Fatal(err)
	}
	updates := forceReconciles(2)
	after := get(stableKey)
	if after.Spec.Template.Annotations["kubectl.kubernetes.io/restartedAt"] == "" {
		t.Error("the restartedAt template annotation was removed by a reconcile")
	}
	if after.Generation != restarted.Generation || updates != 0 {
		t.Errorf("reconciles after a rollout restart sent %d updates and moved generation %d -> %d, want none",
			updates, restarted.Generation, after.Generation)
	}

	// Operator-owned fields changed out of band are still reverted.
	tampered := get(stableKey)
	tampered.Spec.Template.Spec.Containers[0].Image = "registry.example.com/other:v9"
	tampered.Spec.Template.Spec.HostNetwork = true
	if err := c.Update(ctx, tampered); err != nil {
		t.Fatal(err)
	}
	eventuallyTrue(t, 30*time.Second, "out-of-band image and hostNetwork changes reverted", func() bool {
		d := get(stableKey)
		return d.Spec.Template.Spec.Containers[0].Image == "registry.example.com/demo:v1" && !d.Spec.Template.Spec.HostNetwork
	})
	if got := forceReconciles(2); got != 0 {
		t.Errorf("reconciles after the revert sent %d Deployment updates, want 0", got)
	}
	if got := get(stableKey).Spec.Template.Annotations["kubectl.kubernetes.io/restartedAt"]; got == "" {
		t.Error("reverting an owned field removed the restartedAt template annotation")
	}
}
