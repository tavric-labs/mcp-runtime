package integration

import (
	"context"
	"mcp-runtime/test/integration/harness"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/intstr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/metrics/server"

	mcpv1alpha1 "mcp-runtime/api/v1alpha1"
	"mcp-runtime/internal/operator"
)

const servingPortLabel = "mcpruntime.org/serving-port"

// Changing spec.port must not repoint the Service until a Ready Pod serving the
// new port exists. This runs the production reconciler against a real API server
// (no kubelet: the candidate Pod and its readiness are written by the test).
// It complements internal/operator/port_transition_test.go, which uses a fake.
func TestPortChangeRetainsRouteUntilCandidateReadyEnvtest(t *testing.T) {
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
	r := &operator.MCPServerReconciler{
		Client:            mgr.GetClient(),
		APIReader:         mgr.GetAPIReader(),
		Scheme:            mgr.GetScheme(),
		GatewayProxyImage: "example.com/mcp-gateway:test",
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

	const ns = "port-transition"
	if err := c.Create(ctx, nsObject(ns)); err != nil {
		t.Fatal(err)
	}
	srv := &mcpv1alpha1.MCPServer{
		ObjectMeta: metav1.ObjectMeta{Name: "demo", Namespace: ns},
		Spec: mcpv1alpha1.MCPServerSpec{
			Image: "registry.example.com/demo", ImageTag: "v1", Port: 8081, ServicePort: 80,
			IngressHost: "demo.example.com", IngressPath: "/demo/mcp",
			Gateway: &mcpv1alpha1.GatewayConfig{Enabled: mcpv1alpha1.BoolPtr(false)},
		},
	}
	if err := c.Create(ctx, srv); err != nil {
		t.Fatal(err)
	}
	key := client.ObjectKeyFromObject(srv)

	getService := func() (*corev1.Service, bool) {
		var svc corev1.Service
		if err := reader.Get(ctx, key, &svc); err != nil || len(svc.Spec.Ports) == 0 {
			return nil, false
		}
		return &svc, true
	}
	eventuallyTrue(t, 30*time.Second, "service routed to initial port 8081", func() bool {
		svc, ok := getService()
		return ok && svc.Spec.Ports[0].TargetPort == intstr.FromInt32(8081)
	})

	// Change the container port.
	if err := patchServerPort(ctx, reader, c, key, 9090); err != nil {
		t.Fatal(err)
	}
	eventuallyTrue(t, 30*time.Second, "deployment rolled to the new port with a surge-only strategy", func() bool {
		var d appsv1.Deployment
		if err := reader.Get(ctx, key, &d); err != nil {
			return false
		}
		cs := d.Spec.Template.Spec.Containers
		s := d.Spec.Strategy.RollingUpdate
		return len(cs) > 0 && len(cs[0].Ports) > 0 && cs[0].Ports[0].ContainerPort == 9090 &&
			s != nil && s.MaxUnavailable != nil && s.MaxUnavailable.IntVal == 0 && s.MaxSurge != nil && s.MaxSurge.IntVal == 1
	})

	// No Ready candidate exists: the Service must keep the previous route. Force
	// additional reconciles so a premature repoint would be observed.
	for i := 0; i < 3; i++ {
		touchServer(t, ctx, reader, c, key, i)
		time.Sleep(300 * time.Millisecond)
		svc, ok := getService()
		if !ok || svc.Spec.Ports[0].TargetPort != intstr.FromInt32(8081) || svc.Spec.Selector[servingPortLabel] != "8081" {
			t.Fatalf("route moved before a candidate was ready: %+v", svc)
		}
	}

	// A candidate that declares the port but is not Ready still must not win.
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "candidate", Namespace: ns, Labels: map[string]string{
			operator.LabelApp: srv.Name, operator.LabelManagedBy: operator.LabelManagedByValue,
			servingPortLabel: "9090", "mcpruntime.org/rollout-track": "stable",
		}},
		Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "mcp", Image: "registry.example.com/demo:v1", Ports: []corev1.ContainerPort{{ContainerPort: 9090}}}}},
	}
	if err := c.Create(ctx, pod); err != nil {
		t.Fatal(err)
	}
	setPodStatus(t, ctx, reader, c, key.Namespace, pod.Name, corev1.PodRunning, corev1.ConditionFalse)
	touchServer(t, ctx, reader, c, key, 10)
	time.Sleep(500 * time.Millisecond)
	if svc, ok := getService(); !ok || svc.Spec.Ports[0].TargetPort != intstr.FromInt32(8081) {
		t.Fatalf("not-ready candidate replaced the route: %+v", svc)
	}

	// Mark it Ready: the Service promotes to the new port and keeps its ClusterIP.
	before, _ := getService()
	setPodStatus(t, ctx, reader, c, key.Namespace, pod.Name, corev1.PodRunning, corev1.ConditionTrue)
	touchServer(t, ctx, reader, c, key, 20)
	eventuallyTrue(t, 30*time.Second, "service promoted to port 9090 after candidate ready", func() bool {
		svc, ok := getService()
		return ok && svc.Spec.Ports[0].TargetPort == intstr.FromInt32(9090) && svc.Spec.Selector[servingPortLabel] == "9090"
	})
	after, _ := getService()
	if before.Spec.ClusterIP == "" || after.Spec.ClusterIP != before.Spec.ClusterIP {
		t.Fatalf("ClusterIP changed across promotion: %q -> %q", before.Spec.ClusterIP, after.Spec.ClusterIP)
	}
}

func patchServerPort(ctx context.Context, reader client.Reader, c client.Client, key types.NamespacedName, port int32) error {
	var s mcpv1alpha1.MCPServer
	if err := reader.Get(ctx, key, &s); err != nil {
		return err
	}
	patch := client.MergeFrom(s.DeepCopy())
	s.Spec.Port = port
	return c.Patch(ctx, &s, patch)
}

// touchServer changes an annotation so the reconciler runs again; Pods are not
// watched, so readiness changes are observed on the next server reconcile.
func touchServer(t *testing.T, ctx context.Context, reader client.Reader, c client.Client, key types.NamespacedName, n int) {
	t.Helper()
	var s mcpv1alpha1.MCPServer
	if err := reader.Get(ctx, key, &s); err != nil {
		t.Fatal(err)
	}
	patch := client.MergeFrom(s.DeepCopy())
	if s.Annotations == nil {
		s.Annotations = map[string]string{}
	}
	s.Annotations["test/touch"] = time.Now().Format(time.RFC3339Nano) + string(rune('a'+n%26))
	if err := c.Patch(ctx, &s, patch); err != nil {
		t.Fatal(err)
	}
}

func setPodStatus(t *testing.T, ctx context.Context, reader client.Reader, c client.Client, ns, name string, phase corev1.PodPhase, ready corev1.ConditionStatus) {
	t.Helper()
	var pod corev1.Pod
	if err := reader.Get(ctx, types.NamespacedName{Namespace: ns, Name: name}, &pod); err != nil {
		t.Fatal(err)
	}
	pod.Status.Phase = phase
	pod.Status.Conditions = []corev1.PodCondition{{Type: corev1.PodReady, Status: ready}}
	if err := c.Status().Update(ctx, &pod); err != nil {
		t.Fatal(err)
	}
}

func eventuallyTrue(t *testing.T, timeout time.Duration, what string, fn func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for !fn() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(25 * time.Millisecond)
	}
}
