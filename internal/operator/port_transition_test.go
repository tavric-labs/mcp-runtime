package operator

import (
	"context"
	"errors"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/intstr"
	mcpv1alpha1 "mcp-runtime/api/v1alpha1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
)

// Pods are not watched, so readiness must come from the uncached APIReader
// rather than starting a cached Pod informer the RBAC cannot watch.
func TestPortTransitionReadsCandidatePodsFromAPIReader(t *testing.T) {
	ctx := context.Background()
	scheme := runtime.NewScheme()
	_ = corev1.AddToScheme(scheme)
	_ = mcpv1alpha1.AddToScheme(scheme)
	server := &mcpv1alpha1.MCPServer{ObjectMeta: metav1.ObjectMeta{Name: "demo", Namespace: "team"}, Spec: mcpv1alpha1.MCPServerSpec{Port: 8081, ServicePort: 80, Gateway: &mcpv1alpha1.GatewayConfig{Enabled: mcpv1alpha1.BoolPtr(true), Port: 8091}}}
	pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "candidate", Namespace: server.Namespace, Labels: map[string]string{LabelApp: server.Name, LabelManagedBy: LabelManagedByValue, servingPortLabel: "8091", "mcpruntime.org/rollout-track": "stable"}}, Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "gateway", Ports: []corev1.ContainerPort{{ContainerPort: 8091}}}}}, Status: corev1.PodStatus{Phase: corev1.PodRunning, Conditions: []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}}}}
	cached := fake.NewClientBuilder().WithScheme(scheme).Build()
	uncached := fake.NewClientBuilder().WithScheme(scheme).WithObjects(pod).Build()
	r := &MCPServerReconciler{Client: cached, APIReader: uncached, Scheme: scheme}
	ready, err := r.hasReadyServingPod(ctx, server)
	if err != nil || !ready {
		t.Fatalf("hasReadyServingPod = %v, %v; want ready candidate from APIReader", ready, err)
	}
}

func TestPortTransitionRetainsLastRouteAndPromotesReadyCandidate(t *testing.T) {
	ctx := context.Background()
	scheme := runtime.NewScheme()
	_ = corev1.AddToScheme(scheme)
	_ = mcpv1alpha1.AddToScheme(scheme)
	server := &mcpv1alpha1.MCPServer{ObjectMeta: metav1.ObjectMeta{Name: "demo", Namespace: "team"}, Spec: mcpv1alpha1.MCPServerSpec{Port: 8081, ServicePort: 80, Gateway: &mcpv1alpha1.GatewayConfig{Enabled: mcpv1alpha1.BoolPtr(true), Port: 8091}}}
	service := &corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: server.Name, Namespace: server.Namespace}, Spec: corev1.ServiceSpec{ClusterIP: "10.0.0.1", Selector: map[string]string{LabelApp: server.Name, LabelManagedBy: LabelManagedByValue}, Ports: []corev1.ServicePort{{Name: "http", Port: 80, TargetPort: intstr.FromInt(8081)}}}}
	pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "candidate", Namespace: server.Namespace, Labels: map[string]string{LabelApp: server.Name, LabelManagedBy: LabelManagedByValue, servingPortLabel: "8091", "mcpruntime.org/rollout-track": "stable"}}, Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "gateway", Ports: []corev1.ContainerPort{{ContainerPort: 8091}}}}}, Status: corev1.PodStatus{Phase: corev1.PodRunning, Conditions: []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionFalse}}}}
	c := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(pod).WithObjects(server, service, pod).Build()
	r := &MCPServerReconciler{Client: c, Scheme: scheme}
	for i := 0; i < 2; i++ { // a fresh reconciler simulates restart with no local transition state
		r = &MCPServerReconciler{Client: c, Scheme: scheme}
		strategy, err := r.servingDeploymentStrategy(ctx, server)
		if err != nil || strategy.RollingUpdate == nil || strategy.RollingUpdate.MaxUnavailable.IntVal != 0 || strategy.RollingUpdate.MaxSurge.IntVal != 1 {
			t.Fatalf("unsafe transition strategy: %+v, %v", strategy, err)
		}
		if err := r.reconcileService(ctx, server); err != nil {
			t.Fatal(err)
		}
		if err := c.Get(ctx, types.NamespacedName{Name: service.Name, Namespace: service.Namespace}, service); err != nil {
			t.Fatal(err)
		}
		if service.Spec.Ports[0].TargetPort.IntVal != 8081 || service.Spec.Selector[servingPortLabel] != "" {
			t.Fatalf("failed candidate replaced route: %+v", service.Spec)
		}
	}
	if err := c.Get(ctx, types.NamespacedName{Name: pod.Name, Namespace: pod.Namespace}, pod); err != nil {
		t.Fatal(err)
	}
	pod.Status.Conditions[0].Status = corev1.ConditionTrue
	if err := c.Status().Update(ctx, pod); err != nil {
		t.Fatal(err)
	}
	if err := r.reconcileService(ctx, server); err != nil {
		t.Fatal(err)
	}
	if err := c.Get(ctx, types.NamespacedName{Name: service.Name, Namespace: service.Namespace}, service); err != nil {
		t.Fatal(err)
	}
	if service.Spec.Ports[0].TargetPort.IntVal != 8091 || service.Spec.Selector[servingPortLabel] != "8091" || service.Spec.ClusterIP != "10.0.0.1" {
		t.Fatalf("candidate not safely promoted: %+v", service.Spec)
	}
}

func TestDeploymentRevisionReadinessRejectsOldReplicas(t *testing.T) {
	one := int32(1)
	d := &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Generation: 2}, Spec: appsv1.DeploymentSpec{Replicas: &one}, Status: appsv1.DeploymentStatus{ObservedGeneration: 1, Replicas: 1, ReadyReplicas: 1, AvailableReplicas: 1}}
	if deploymentRevisionReady(d, 1) {
		t.Fatal("old generation reported ready")
	}
	d.Status.ObservedGeneration = 2
	if deploymentRevisionReady(d, 1) {
		t.Fatal("old ready replica reported current template ready")
	}
	d.Status.UpdatedReplicas = 1
	if !deploymentRevisionReady(d, 1) {
		t.Fatal("complete current generation not ready")
	}
	d.Status.Replicas = 2
	if deploymentRevisionReady(d, 1) {
		t.Fatal("overlapping old revision reported complete")
	}
}

func TestServiceReadinessRequiresServingEndpointOnDesiredPort(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = corev1.AddToScheme(scheme)
	_ = discoveryv1.AddToScheme(scheme)
	server := &mcpv1alpha1.MCPServer{ObjectMeta: metav1.ObjectMeta{Name: "demo", Namespace: "team"}, Spec: mcpv1alpha1.MCPServerSpec{Port: 8081, Gateway: &mcpv1alpha1.GatewayConfig{Enabled: mcpv1alpha1.BoolPtr(true), Port: 8091}}}
	service := &corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: "demo", Namespace: "team"}, Spec: corev1.ServiceSpec{ClusterIP: "10.0.0.1", Ports: []corev1.ServicePort{{Name: "http", TargetPort: intstr.FromInt(8091)}}}}
	name, port, ready := "http", int32(8081), true
	slice := &discoveryv1.EndpointSlice{ObjectMeta: metav1.ObjectMeta{Name: "demo-1", Namespace: "team", Labels: map[string]string{discoveryv1.LabelServiceName: "demo"}}, Ports: []discoveryv1.EndpointPort{{Name: &name, Port: &port}}, Endpoints: []discoveryv1.Endpoint{{Addresses: []string{"10.1.0.1"}, Conditions: discoveryv1.EndpointConditions{Ready: &ready}}}}
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(service, slice).Build()
	r := &MCPServerReconciler{Client: c, Scheme: scheme}
	check := func(want bool) {
		t.Helper()
		got, err := r.checkServiceReady(context.Background(), server)
		if err != nil || got != want {
			t.Fatalf("ready=%v want %v: %v", got, want, err)
		}
	}
	check(false)
	slice.Ports[0].Port = new(int32)
	*slice.Ports[0].Port = 8091
	if err := c.Update(context.Background(), slice); err != nil {
		t.Fatal(err)
	}
	check(true)
	slice.Endpoints[0].Conditions.Ready = new(bool)
	if err := c.Update(context.Background(), slice); err != nil {
		t.Fatal(err)
	}
	check(false)
	slice.Endpoints[0].Conditions.Ready = &ready
	slice.Endpoints[0].Conditions.Terminating = &ready
	if err := c.Update(context.Background(), slice); err != nil {
		t.Fatal(err)
	}
	check(false)
}

// A route only moves to a new serving port once a pod that really serves it is
// running and Ready; every other candidate leaves the persisted route alone.
func TestPortTransitionPromotesOnlyReallyServingCandidates(t *testing.T) {
	const newPort = int32(8091)
	servingPod := func(mutate func(*corev1.Pod)) *corev1.Pod {
		pod := &corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{Name: "candidate", Namespace: "team", Labels: map[string]string{
				LabelApp: "demo", LabelManagedBy: LabelManagedByValue, servingPortLabel: "8091", "mcpruntime.org/rollout-track": "stable",
			}},
			Spec:   corev1.PodSpec{Containers: []corev1.Container{{Name: "gateway", Ports: []corev1.ContainerPort{{ContainerPort: newPort}}}}},
			Status: corev1.PodStatus{Phase: corev1.PodRunning, Conditions: []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}}},
		}
		if mutate != nil {
			mutate(pod)
		}
		return pod
	}
	tests := []struct {
		name        string
		pod         *corev1.Pod
		wantPromote bool
	}{
		{name: "running ready pod on the new port", pod: servingPod(nil), wantPromote: true},
		{name: "no candidate pod", pod: nil, wantPromote: false},
		{name: "terminating pod is not counted", pod: servingPod(func(p *corev1.Pod) {
			now := metav1.Now()
			p.DeletionTimestamp = &now
			p.Finalizers = []string{"example.org/hold"}
		}), wantPromote: false},
		{name: "pending pod with a stale Ready condition is not counted", pod: servingPod(func(p *corev1.Pod) { p.Status.Phase = corev1.PodPending }), wantPromote: false},
		{name: "pod without a Ready condition is not counted", pod: servingPod(func(p *corev1.Pod) { p.Status.Conditions = nil }), wantPromote: false},
		{name: "pod that does not declare the new port is not counted", pod: servingPod(func(p *corev1.Pod) {
			p.Spec.Containers[0].Ports[0].ContainerPort = 8081
		}), wantPromote: false},
		{name: "canary pod does not serve a stable-only server", pod: servingPod(func(p *corev1.Pod) { p.Labels["mcpruntime.org/rollout-track"] = "canary" }), wantPromote: false},
		{name: "pod for another server is not counted", pod: servingPod(func(p *corev1.Pod) { p.Labels[LabelApp] = "other" }), wantPromote: false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			scheme := runtime.NewScheme()
			_ = corev1.AddToScheme(scheme)
			_ = mcpv1alpha1.AddToScheme(scheme)
			server := &mcpv1alpha1.MCPServer{ObjectMeta: metav1.ObjectMeta{Name: "demo", Namespace: "team"}, Spec: mcpv1alpha1.MCPServerSpec{Port: 8081, ServicePort: 80, Gateway: &mcpv1alpha1.GatewayConfig{Enabled: mcpv1alpha1.BoolPtr(true), Port: newPort}}}
			service := &corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: "demo", Namespace: "team"}, Spec: corev1.ServiceSpec{ClusterIP: "10.0.0.1", Selector: map[string]string{LabelApp: "demo", LabelManagedBy: LabelManagedByValue}, Ports: []corev1.ServicePort{{Name: "http", Port: 80, TargetPort: intstr.FromInt(8081)}}}}
			objs := []client.Object{server, service}
			if tc.pod != nil {
				objs = append(objs, tc.pod)
			}
			c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(objs...).Build()
			r := &MCPServerReconciler{Client: c, Scheme: scheme}
			if err := r.reconcileService(ctx, server); err != nil {
				t.Fatalf("reconcileService: %v", err)
			}
			got := &corev1.Service{}
			if err := c.Get(ctx, types.NamespacedName{Name: "demo", Namespace: "team"}, got); err != nil {
				t.Fatal(err)
			}
			wantTarget := int32(8081)
			if tc.wantPromote {
				wantTarget = newPort
			}
			if got.Spec.Ports[0].TargetPort.IntVal != wantTarget {
				t.Fatalf("service targetPort = %d; want %d", got.Spec.Ports[0].TargetPort.IntVal, wantTarget)
			}
		})
	}
}

func TestServingDeploymentStrategy(t *testing.T) {
	newServer := func(rollout *mcpv1alpha1.RolloutConfig) *mcpv1alpha1.MCPServer {
		return &mcpv1alpha1.MCPServer{ObjectMeta: metav1.ObjectMeta{Name: "demo", Namespace: "team"}, Spec: mcpv1alpha1.MCPServerSpec{Port: 8081, ServicePort: 80, Rollout: rollout, Gateway: &mcpv1alpha1.GatewayConfig{Enabled: mcpv1alpha1.BoolPtr(false)}}}
	}
	serviceTargeting := func(port int) *corev1.Service {
		return &corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: "demo", Namespace: "team"}, Spec: corev1.ServiceSpec{Ports: []corev1.ServicePort{{Name: "http", Port: 80, TargetPort: intstr.FromInt(port)}}}}
	}
	recreate := &mcpv1alpha1.RolloutConfig{Strategy: mcpv1alpha1.RolloutStrategyRecreate}
	tests := []struct {
		name         string
		server       *mcpv1alpha1.MCPServer
		service      *corev1.Service
		wantType     appsv1.DeploymentStrategyType
		wantSurge    string
		wantMaxUnavl string
	}{
		{name: "no service yet keeps the rolling default", server: newServer(nil), wantType: appsv1.RollingUpdateDeploymentStrategyType, wantSurge: "25%", wantMaxUnavl: "25%"},
		{name: "no service yet keeps an explicit Recreate", server: newServer(recreate), wantType: appsv1.RecreateDeploymentStrategyType},
		{name: "service already on the serving port keeps Recreate", server: newServer(recreate), service: serviceTargeting(8081), wantType: appsv1.RecreateDeploymentStrategyType},
		{name: "service with no ports keeps the default", server: newServer(nil), service: &corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: "demo", Namespace: "team"}}, wantType: appsv1.RollingUpdateDeploymentStrategyType, wantSurge: "25%", wantMaxUnavl: "25%"},
		{name: "port change forces surge-only rollout", server: newServer(nil), service: serviceTargeting(9000), wantType: appsv1.RollingUpdateDeploymentStrategyType, wantSurge: "1", wantMaxUnavl: "0"},
		{name: "port change overrides Recreate", server: newServer(recreate), service: serviceTargeting(9000), wantType: appsv1.RollingUpdateDeploymentStrategyType, wantSurge: "1", wantMaxUnavl: "0"},
		{name: "port change overrides explicit maxUnavailable", server: newServer(&mcpv1alpha1.RolloutConfig{Strategy: mcpv1alpha1.RolloutStrategyRollingUpdate, MaxUnavailable: "50%", MaxSurge: "50%"}), service: serviceTargeting(9000), wantType: appsv1.RollingUpdateDeploymentStrategyType, wantSurge: "1", wantMaxUnavl: "0"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			scheme := runtime.NewScheme()
			_ = corev1.AddToScheme(scheme)
			_ = mcpv1alpha1.AddToScheme(scheme)
			builder := fake.NewClientBuilder().WithScheme(scheme)
			if tc.service != nil {
				builder = builder.WithObjects(tc.service)
			}
			r := &MCPServerReconciler{Client: builder.Build(), Scheme: scheme}
			got, err := r.servingDeploymentStrategy(context.Background(), tc.server)
			if err != nil {
				t.Fatalf("servingDeploymentStrategy: %v", err)
			}
			if got.Type != tc.wantType {
				t.Fatalf("strategy type = %q; want %q", got.Type, tc.wantType)
			}
			if tc.wantType == appsv1.RecreateDeploymentStrategyType {
				if got.RollingUpdate != nil {
					t.Fatalf("Recreate strategy carries rollingUpdate: %+v", got.RollingUpdate)
				}
				return
			}
			if got.RollingUpdate == nil || got.RollingUpdate.MaxSurge.String() != tc.wantSurge || got.RollingUpdate.MaxUnavailable.String() != tc.wantMaxUnavl {
				t.Fatalf("rollingUpdate = %+v; want maxSurge %s maxUnavailable %s", got.RollingUpdate, tc.wantSurge, tc.wantMaxUnavl)
			}
		})
	}
}

func TestServingDeploymentStrategyReturnsServiceLookupError(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = corev1.AddToScheme(scheme)
	apiErr := errors.New("api unavailable")
	c := fake.NewClientBuilder().WithScheme(scheme).WithInterceptorFuncs(interceptor.Funcs{
		Get: func(ctx context.Context, cl client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
			return apiErr
		},
	}).Build()
	r := &MCPServerReconciler{Client: c, Scheme: scheme}
	server := &mcpv1alpha1.MCPServer{ObjectMeta: metav1.ObjectMeta{Name: "demo", Namespace: "team"}, Spec: mcpv1alpha1.MCPServerSpec{Port: 8081, Gateway: &mcpv1alpha1.GatewayConfig{Enabled: mcpv1alpha1.BoolPtr(false)}}}

	if _, err := r.servingDeploymentStrategy(context.Background(), server); !errors.Is(err, apiErr) {
		t.Fatalf("servingDeploymentStrategy error = %v; want it to wrap %v", err, apiErr)
	}
}
