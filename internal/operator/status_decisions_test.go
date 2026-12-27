package operator

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	mcpv1alpha1 "mcp-runtime/api/v1alpha1"
)

func statusTestScheme(t *testing.T) *runtime.Scheme {
	t.Helper()
	scheme := runtime.NewScheme()
	for _, add := range []func(*runtime.Scheme) error{corev1.AddToScheme, appsv1.AddToScheme, mcpv1alpha1.AddToScheme} {
		if err := add(scheme); err != nil {
			t.Fatal(err)
		}
	}
	return scheme
}

func statusTestReconciler(t *testing.T, objs ...client.Object) (*MCPServerReconciler, client.Client) {
	t.Helper()
	scheme := statusTestScheme(t)
	c := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(&mcpv1alpha1.MCPServer{}).WithObjects(objs...).Build()
	return &MCPServerReconciler{Client: c, Scheme: scheme}, c
}

func TestObservedServerError(t *testing.T) {
	longNotReady := "Deployment is not ready; " + strings.Repeat("x", 2*maxDeploymentDiagnosticText)
	longError := strings.Repeat("e", 2*maxDeploymentDiagnosticText)

	tests := []struct {
		name        string
		phase       string
		message     string
		readiness   resourceReadiness
		wantNil     bool
		wantReason  string
		wantMessage string
	}{
		{name: "error phase", phase: "Error", message: "boom", wantReason: "ReconcileError", wantMessage: "boom"},
		{name: "error phase is case and whitespace insensitive", phase: "  eRRor ", message: "boom", wantReason: "ReconcileError", wantMessage: "boom"},
		{name: "error phase wins over deployment-not-ready prefix", phase: "Error", message: "Deployment is not ready; pod crashing", wantReason: "ReconcileError", wantMessage: "Deployment is not ready; pod crashing"},
		{name: "message is trimmed", phase: "Error", message: "  boom \n", wantReason: "ReconcileError", wantMessage: "boom"},
		{name: "pending deployment not ready", phase: "Pending", message: "Deployment is not ready; pod crashing", wantReason: "DeploymentNotReady", wantMessage: "Deployment is not ready; pod crashing"},
		{name: "deployment ready suppresses not-ready message", phase: "Pending", message: "Deployment is not ready; pod crashing", readiness: resourceReadiness{Deployment: true}, wantNil: true},
		{name: "not-ready prefix must lead the message", phase: "Pending", message: "waiting: Deployment is not ready; pod crashing", wantNil: true},
		{name: "other pending message", phase: "Pending", message: "Waiting for ingress", wantNil: true},
		{name: "ready phase with message", phase: "Ready", message: "all good", readiness: resourceReadiness{Deployment: true}, wantNil: true},
		{name: "empty message on error phase", phase: "Error", message: "", wantNil: true},
		{name: "whitespace message on error phase", phase: "Error", message: " \t\n", wantNil: true},
		{name: "error message over the limit is truncated", phase: "Error", message: longError, wantReason: "ReconcileError", wantMessage: longError[:maxDeploymentDiagnosticText]},
		{name: "not-ready message over the limit is truncated", phase: "Pending", message: longNotReady, wantReason: "DeploymentNotReady", wantMessage: longNotReady[:maxDeploymentDiagnosticText]},
		{name: "message exactly at the limit is kept", phase: "Error", message: longError[:maxDeploymentDiagnosticText], wantReason: "ReconcileError", wantMessage: longError[:maxDeploymentDiagnosticText]},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := observedServerError(tc.phase, tc.message, tc.readiness)
			if tc.wantNil {
				if got != nil {
					t.Fatalf("observedServerError(%q, ...) = %+v; want nil", tc.phase, got)
				}
				return
			}
			if got == nil {
				t.Fatalf("observedServerError(%q, ...) = nil; want reason %q", tc.phase, tc.wantReason)
			}
			if got.Reason != tc.wantReason {
				t.Errorf("Reason = %q; want %q", got.Reason, tc.wantReason)
			}
			if got.Message != tc.wantMessage {
				t.Errorf("Message has length %d; want %d (message must equal the expected, truncated text)", len(got.Message), len(tc.wantMessage))
			}
			if got.ObservedAt.IsZero() {
				t.Error("ObservedAt is zero")
			}
			if got.ObservedAt.Location() != time.UTC {
				t.Errorf("ObservedAt location = %v; want UTC", got.ObservedAt.Location())
			}
		})
	}
}

func newStatusTestServer() *mcpv1alpha1.MCPServer {
	return &mcpv1alpha1.MCPServer{
		ObjectMeta: metav1.ObjectMeta{Name: "demo", Namespace: "team", Generation: 3},
		Spec:       mcpv1alpha1.MCPServerSpec{Port: 8081, ServicePort: 80, IngressPath: "/team/demo/mcp"},
	}
}

func getStatusServer(t *testing.T, c client.Client) *mcpv1alpha1.MCPServer {
	t.Helper()
	got := &mcpv1alpha1.MCPServer{}
	if err := c.Get(context.Background(), types.NamespacedName{Name: "demo", Namespace: "team"}, got); err != nil {
		t.Fatalf("get MCPServer: %v", err)
	}
	return got
}

func conditionByType(t *testing.T, conditions []metav1.Condition, condType ConditionType) metav1.Condition {
	t.Helper()
	for _, c := range conditions {
		if c.Type == string(condType) {
			return c
		}
	}
	t.Fatalf("condition %s not found in %+v", condType, conditions)
	return metav1.Condition{}
}

func TestUpdateStatusWritesPhaseReadinessAndConditions(t *testing.T) {
	stored := newStatusTestServer()
	r, c := statusTestReconciler(t, stored)

	readiness := resourceReadiness{Deployment: true, Service: true, Ingress: false, Gateway: true, Policy: false, Canary: true}
	r.updateStatus(context.Background(), newStatusTestServer(), "Pending", "Waiting for ingress", readiness)

	got := getStatusServer(t, c)
	if got.Status.Phase != "Pending" || got.Status.Message != "Waiting for ingress" {
		t.Errorf("phase/message = %q/%q; want Pending/Waiting for ingress", got.Status.Phase, got.Status.Message)
	}
	wantReady := map[ConditionType]struct {
		field bool
		want  bool
	}{
		DeploymentReady: {got.Status.DeploymentReady, true},
		ServiceReady:    {got.Status.ServiceReady, true},
		IngressReady:    {got.Status.IngressReady, false},
		GatewayReady:    {got.Status.GatewayReady, true},
		PolicyReady:     {got.Status.PolicyReady, false},
		CanaryReady:     {got.Status.CanaryReady, true},
	}
	for condType, w := range wantReady {
		if w.field != w.want {
			t.Errorf("status boolean for %s = %v; want %v", condType, w.field, w.want)
		}
		cond := conditionByType(t, got.Status.Conditions, condType)
		wantStatus := metav1.ConditionFalse
		if w.want {
			wantStatus = metav1.ConditionTrue
		}
		if cond.Status != wantStatus {
			t.Errorf("condition %s status = %s; want %s", condType, cond.Status, wantStatus)
		}
		wantReason, wantMessage := "Pending", "Waiting for ingress"
		if condType == CanaryReady { // test server has no canary rollout configured
			wantReason, wantMessage = "CanaryNotConfigured", "No canary rollout is configured for this server"
		}
		if cond.Reason != wantReason || cond.Message != wantMessage {
			t.Errorf("condition %s reason/message = %q/%q; want %s/%s", condType, cond.Reason, cond.Message, wantReason, wantMessage)
		}
	}
	if got.Status.LastError != nil {
		t.Errorf("LastError = %+v; want nil for a non-error phase", got.Status.LastError)
	}
}

func TestUpdateStatusStampsReconciledGenerationNotLatest(t *testing.T) {
	stored := newStatusTestServer()
	stored.Generation = 5 // the spec was edited after this reconcile started
	r, c := statusTestReconciler(t, stored)

	reconciled := newStatusTestServer() // generation 3
	r.updateStatus(context.Background(), reconciled, "Ready", "ok", resourceReadiness{Deployment: true})

	got := getStatusServer(t, c)
	if len(got.Status.Conditions) == 0 {
		t.Fatal("no conditions written")
	}
	for _, cond := range got.Status.Conditions {
		if cond.ObservedGeneration != 3 {
			t.Errorf("condition %s ObservedGeneration = %d; want reconciled generation 3, not latest 5", cond.Type, cond.ObservedGeneration)
		}
	}
}

func TestUpdateStatusLastError(t *testing.T) {
	previous := &mcpv1alpha1.MCPServerErrorEvent{Reason: "ReconcileError", Message: "old failure", ObservedAt: metav1.NewTime(time.Unix(1_700_000_000, 0).UTC())}

	t.Run("error phase records the error", func(t *testing.T) {
		r, c := statusTestReconciler(t, newStatusTestServer())
		r.updateStatus(context.Background(), newStatusTestServer(), "Error", "boom", resourceReadiness{})
		got := getStatusServer(t, c).Status.LastError
		if got == nil || got.Reason != "ReconcileError" || got.Message != "boom" {
			t.Fatalf("LastError = %+v; want ReconcileError/boom", got)
		}
	})

	t.Run("later healthy status keeps the previous error", func(t *testing.T) {
		stored := newStatusTestServer()
		stored.Status.LastError = previous.DeepCopy()
		r, c := statusTestReconciler(t, stored)
		r.updateStatus(context.Background(), newStatusTestServer(), "Ready", "ok", resourceReadiness{Deployment: true})
		got := getStatusServer(t, c).Status.LastError
		if got == nil || got.Message != "old failure" || got.Reason != "ReconcileError" {
			t.Fatalf("LastError = %+v; want previous error untouched", got)
		}
	})

	t.Run("a new error replaces the previous one", func(t *testing.T) {
		stored := newStatusTestServer()
		stored.Status.LastError = previous.DeepCopy()
		r, c := statusTestReconciler(t, stored)
		r.updateStatus(context.Background(), newStatusTestServer(), "Error", "new failure", resourceReadiness{})
		got := getStatusServer(t, c).Status.LastError
		if got == nil || got.Message != "new failure" {
			t.Fatalf("LastError = %+v; want new failure", got)
		}
	})
}

func TestUpdateStatusSkipsDeletedServer(t *testing.T) {
	r, c := statusTestReconciler(t)
	r.updateStatus(context.Background(), newStatusTestServer(), "Ready", "ok", resourceReadiness{Deployment: true})

	list := &mcpv1alpha1.MCPServerList{}
	if err := c.List(context.Background(), list); err != nil {
		t.Fatal(err)
	}
	if len(list.Items) != 0 {
		t.Fatalf("updateStatus created %d MCPServer objects for a deleted server; want 0", len(list.Items))
	}
}

func readyDeployment(name string, replicas int32) *appsv1.Deployment {
	return &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "team", Generation: 1},
		Spec:       appsv1.DeploymentSpec{Replicas: int32Ptr(replicas)},
		Status: appsv1.DeploymentStatus{
			ObservedGeneration: 1,
			Replicas:           replicas,
			UpdatedReplicas:    replicas,
			ReadyReplicas:      replicas,
			AvailableReplicas:  replicas,
		},
	}
}

func TestCheckCanaryDeploymentReady(t *testing.T) {
	canaryServer := newStatusTestServer()
	canaryServer.Spec.Rollout = &mcpv1alpha1.RolloutConfig{Strategy: mcpv1alpha1.RolloutStrategyCanary}

	oldReplicas := readyDeployment("demo-canary", 2)
	oldReplicas.Status.UpdatedReplicas = 1 // one pod still runs the previous template
	notObserved := readyDeployment("demo-canary", 1)
	notObserved.Generation = 2

	tests := []struct {
		name   string
		server *mcpv1alpha1.MCPServer
		objs   []client.Object
		want   bool
	}{
		{name: "rollout not canary needs no canary deployment", server: newStatusTestServer(), want: true},
		{name: "rolling update strategy needs no canary deployment", server: func() *mcpv1alpha1.MCPServer {
			s := newStatusTestServer()
			s.Spec.Rollout = &mcpv1alpha1.RolloutConfig{Strategy: mcpv1alpha1.RolloutStrategyRollingUpdate}
			return s
		}(), want: true},
		{name: "canary deployment missing", server: canaryServer, want: false},
		{name: "canary deployment with old replicas", server: canaryServer, objs: []client.Object{oldReplicas}, want: false},
		{name: "canary deployment generation not observed", server: canaryServer, objs: []client.Object{notObserved}, want: false},
		{name: "canary deployment ready", server: canaryServer, objs: []client.Object{readyDeployment("demo-canary", 1)}, want: true},
		{name: "stable deployment alone does not satisfy canary", server: canaryServer, objs: []client.Object{readyDeployment("demo", 1)}, want: false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			r, _ := statusTestReconciler(t, tc.objs...)
			got, err := r.checkCanaryDeploymentReady(context.Background(), tc.server)
			if err != nil {
				t.Fatalf("checkCanaryDeploymentReady error: %v", err)
			}
			if got != tc.want {
				t.Fatalf("checkCanaryDeploymentReady = %v; want %v", got, tc.want)
			}
		})
	}
}

func TestCheckDeploymentReadyRequiresCurrentRevision(t *testing.T) {
	stale := readyDeployment("demo", 1)
	stale.Status.UpdatedReplicas = 0

	tests := []struct {
		name string
		objs []client.Object
		want bool
	}{
		{name: "missing deployment is not ready", want: false},
		{name: "deployment with stale revision is not ready", objs: []client.Object{stale}, want: false},
		{name: "complete deployment is ready", objs: []client.Object{readyDeployment("demo", 1)}, want: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			r, _ := statusTestReconciler(t, tc.objs...)
			got, err := r.checkDeploymentReady(context.Background(), newStatusTestServer())
			if err != nil || got != tc.want {
				t.Fatalf("checkDeploymentReady = %v, %v; want %v, nil", got, err, tc.want)
			}
		})
	}
}

func TestCheckPolicyConfigMapReady(t *testing.T) {
	gatewayServer := newStatusTestServer()
	gatewayServer.Spec.Gateway = &mcpv1alpha1.GatewayConfig{Enabled: mcpv1alpha1.BoolPtr(true), Port: 8091}
	noGateway := newStatusTestServer()
	noGateway.Spec.Gateway = &mcpv1alpha1.GatewayConfig{Enabled: mcpv1alpha1.BoolPtr(false)}
	policyName := gatewayPolicyConfigMapName("demo")

	tests := []struct {
		name   string
		server *mcpv1alpha1.MCPServer
		objs   []client.Object
		want   bool
	}{
		{name: "gateway disabled ignores a leftover policy configmap", server: noGateway, objs: []client.Object{&corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: policyName, Namespace: "team"}, Data: map[string]string{gatewayPolicyFileName: "{}"}}}, want: false},
		{name: "policy configmap missing", server: gatewayServer, want: false},
		{name: "configmap without policy file", server: gatewayServer, objs: []client.Object{&corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: policyName, Namespace: "team"}, Data: map[string]string{"other": "x"}}}, want: false},
		{name: "configmap with policy file", server: gatewayServer, objs: []client.Object{&corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: policyName, Namespace: "team"}, Data: map[string]string{gatewayPolicyFileName: "{}"}}}, want: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			r, _ := statusTestReconciler(t, tc.objs...)
			got, err := r.checkPolicyConfigMapReady(context.Background(), tc.server)
			if err != nil || got != tc.want {
				t.Fatalf("checkPolicyConfigMapReady = %v, %v; want %v, nil", got, err, tc.want)
			}
		})
	}
}

func TestSetConditionFlipsStatusAndRefreshesTransitionTime(t *testing.T) {
	seeded := metav1.NewTime(time.Unix(1_700_000_000, 0).UTC())
	conditions := []metav1.Condition{
		{Type: string(IngressReady), Status: metav1.ConditionTrue, Reason: "Ready", Message: "ok", LastTransitionTime: seeded, ObservedGeneration: 1},
		{Type: string(ServiceReady), Status: metav1.ConditionTrue, Reason: "Ready", Message: "ok", LastTransitionTime: seeded, ObservedGeneration: 1},
	}

	SetCondition(&conditions, IngressReady, false, "Pending", "waiting for ingress", 4)

	if len(conditions) != 2 {
		t.Fatalf("conditions = %d; want 2 (updated in place, not appended)", len(conditions))
	}
	flipped := conditionByType(t, conditions, IngressReady)
	if flipped.Status != metav1.ConditionFalse {
		t.Errorf("status = %s; want False", flipped.Status)
	}
	if !flipped.LastTransitionTime.After(seeded.Time) {
		t.Errorf("LastTransitionTime = %v; want refreshed to a time after the seeded %v", flipped.LastTransitionTime, seeded)
	}
	if flipped.Reason != "Pending" || flipped.Message != "waiting for ingress" || flipped.ObservedGeneration != 4 {
		t.Errorf("reason/message/generation = %q/%q/%d; want Pending/waiting for ingress/4", flipped.Reason, flipped.Message, flipped.ObservedGeneration)
	}
	untouched := conditionByType(t, conditions, ServiceReady)
	if !untouched.LastTransitionTime.Equal(&seeded) || untouched.Reason != "Ready" {
		t.Errorf("unrelated condition changed: %+v", untouched)
	}
}

// Readiness is fail-closed: an API error is returned to the caller together
// with "not ready", never swallowed as ready.
func TestReadinessChecksSurfaceAPIErrors(t *testing.T) {
	scheme := statusTestScheme(t)
	failingReconciler := func(failOn func(client.Object) bool) *MCPServerReconciler {
		c := fake.NewClientBuilder().WithScheme(scheme).WithInterceptorFuncs(interceptor.Funcs{
			Get: func(ctx context.Context, cl client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
				if failOn(obj) {
					return errors.New("api unavailable")
				}
				return cl.Get(ctx, key, obj, opts...)
			},
		}).Build()
		return &MCPServerReconciler{Client: c, Scheme: scheme}
	}
	canaryServer := newStatusTestServer()
	canaryServer.Spec.Rollout = &mcpv1alpha1.RolloutConfig{Strategy: mcpv1alpha1.RolloutStrategyCanary}
	gatewayServer := newStatusTestServer()
	gatewayServer.Spec.Gateway = &mcpv1alpha1.GatewayConfig{Enabled: mcpv1alpha1.BoolPtr(true), Port: 8091}

	tests := []struct {
		name  string
		check func(*MCPServerReconciler) (bool, error)
		fail  func(client.Object) bool
	}{
		{
			name: "canary deployment lookup",
			check: func(r *MCPServerReconciler) (bool, error) {
				return r.checkCanaryDeploymentReady(context.Background(), canaryServer)
			},
			fail: func(o client.Object) bool { _, ok := o.(*appsv1.Deployment); return ok },
		},
		{
			name: "stable deployment lookup",
			check: func(r *MCPServerReconciler) (bool, error) {
				return r.checkDeploymentReady(context.Background(), newStatusTestServer())
			},
			fail: func(o client.Object) bool { _, ok := o.(*appsv1.Deployment); return ok },
		},
		{
			name: "policy configmap lookup",
			check: func(r *MCPServerReconciler) (bool, error) {
				return r.checkPolicyConfigMapReady(context.Background(), gatewayServer)
			},
			fail: func(o client.Object) bool { _, ok := o.(*corev1.ConfigMap); return ok },
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ready, err := tc.check(failingReconciler(tc.fail))
			if err == nil {
				t.Fatal("error = nil; want the API error to be returned")
			}
			if ready {
				t.Fatal("ready = true; want false when the API call failed")
			}
		})
	}
}

func TestUpdateStatusCanaryConditionExplainsNotConfigured(t *testing.T) {
	stored := newStatusTestServer() // no canary rollout configured
	r, c := statusTestReconciler(t, stored)

	r.updateStatus(context.Background(), newStatusTestServer(), "Ready", "All resources reconciled",
		resourceReadiness{Deployment: true, Service: true, Ingress: true})

	got := getStatusServer(t, c)
	canary := conditionByType(t, got.Status.Conditions, CanaryReady)
	if canary.Status != metav1.ConditionFalse {
		t.Errorf("CanaryReady status = %s; want False (no canary is running)", canary.Status)
	}
	if canary.Reason != "CanaryNotConfigured" || !strings.Contains(canary.Message, "No canary") {
		t.Errorf("CanaryReady reason/message = %q/%q; want CanaryNotConfigured explaining no canary rollout is configured", canary.Reason, canary.Message)
	}
	// Other conditions keep the shared phase/message.
	if dep := conditionByType(t, got.Status.Conditions, DeploymentReady); dep.Reason != "Ready" {
		t.Errorf("DeploymentReady reason = %q; want Ready", dep.Reason)
	}
}
