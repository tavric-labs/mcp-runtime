package operator

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	mcpv1alpha1 "mcp-runtime/api/v1alpha1"
)

func centralGatewayPod(name, ip string, ready bool) *corev1.Pod {
	status := corev1.ConditionFalse
	if ready {
		status = corev1.ConditionTrue
	}
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: CentralGatewayNamespace, Labels: map[string]string{LabelApp: CentralGatewayName}},
		Status: corev1.PodStatus{
			PodIP:      ip,
			Conditions: []corev1.PodCondition{{Type: corev1.PodReady, Status: status}},
		},
	}
}

// probeRevisions answers the status probe from a map of pod IP to revision,
// so no test opens a socket to a pod.
func probeRevisions(revisions map[string]string) CentralGatewayStatusProbe {
	return func(_ context.Context, podIP string) (string, error) {
		revision, ok := revisions[podIP]
		if !ok {
			return "", errors.New("connection refused")
		}
		return revision, nil
	}
}

func TestGateRequiresEveryReadyReplica(t *testing.T) {
	ctx := context.Background()
	c := fake.NewClientBuilder().WithScheme(centralScheme(t)).WithObjects(
		centralGatewayPod("gw-a", "10.0.0.1", true),
		centralGatewayPod("gw-b", "10.0.0.2", true),
		centralGatewayPod("gw-starting", "10.0.0.3", false),
	).Build()
	r := centralReconciler(c)

	r.CentralGatewayProbe = probeRevisions(map[string]string{"10.0.0.1": "sha256:new", "10.0.0.2": "sha256:old"})
	state := r.centralGatewayServes(ctx, "sha256:new")
	if state.served || state.reason != centralRouteReasonWaitingForTable {
		t.Fatalf("one replica still serves the old table: got %+v, want WaitingForRouteTable", state)
	}
	if !strings.Contains(state.message, "gw-b") {
		t.Fatalf("message should name the lagging pod: %q", state.message)
	}

	r.CentralGatewayProbe = probeRevisions(map[string]string{"10.0.0.1": "sha256:new"})
	if state := r.centralGatewayServes(ctx, "sha256:new"); state.served || state.reason != centralRouteReasonWaitingForTable {
		t.Fatalf("an unreachable Ready replica must hold the gate: %+v", state)
	}

	// A pod that is not Ready takes no traffic and is not asked.
	r.CentralGatewayProbe = probeRevisions(map[string]string{"10.0.0.1": "sha256:new", "10.0.0.2": "sha256:new"})
	if state := r.centralGatewayServes(ctx, "sha256:new"); !state.served {
		t.Fatalf("every Ready replica serves the revision: %+v", state)
	}
}

func TestGateFalseWithNoGatewayPods(t *testing.T) {
	ctx := context.Background()
	probed := false
	probe := func(context.Context, string) (string, error) {
		probed = true
		return "sha256:new", nil
	}
	for name, pods := range map[string][]client.Object{
		"no pods":       nil,
		"none ready":    {centralGatewayPod("gw-a", "10.0.0.1", false)},
		"no pod IP yet": {centralGatewayPod("gw-a", "", true)},
	} {
		c := fake.NewClientBuilder().WithScheme(centralScheme(t)).WithObjects(pods...).Build()
		r := centralReconciler(c)
		r.CentralGatewayProbe = probe
		state := r.centralGatewayServes(ctx, "sha256:new")
		if state.served || state.reason != centralRouteReasonGatewayUnavailable {
			t.Fatalf("%s: got %+v, want GatewayUnavailable", name, state)
		}
	}
	if probed {
		t.Fatal("no Ready pod means nothing to probe")
	}
}

func TestGateNudgesPodsOnTableChange(t *testing.T) {
	ctx := context.Background()
	stale := centralGatewayPod("gw-stale", "10.0.0.1", true)
	stale.Annotations = map[string]string{CentralRoutesRevisionAnnotation: "sha256:old"}
	starting := centralGatewayPod("gw-starting", "10.0.0.2", false)
	other := centralGatewayPod("unrelated", "10.0.0.3", true)
	other.Labels = map[string]string{LabelApp: "mcp-platform-api"}
	c := fake.NewClientBuilder().WithScheme(centralScheme(t)).WithObjects(stale, starting, other, centralServer("team-a", "demo")).Build()
	r := centralReconciler(c)
	r.CentralGatewayProbe = probeRevisions(nil)

	// Writing a new table asks the kubelet to resync every gateway pod.
	if err := r.reconcileCentralRouteTable(ctx); err != nil {
		t.Fatal(err)
	}
	_, configMap := storedRouteTable(t, c)
	revision := configMap.Annotations[CentralRoutesRevisionAnnotation]
	annotation := func(name string) string {
		pod := &corev1.Pod{}
		if err := c.Get(ctx, types.NamespacedName{Namespace: CentralGatewayNamespace, Name: name}, pod); err != nil {
			t.Fatal(err)
		}
		return pod.Annotations[CentralRoutesRevisionAnnotation]
	}
	for _, name := range []string{"gw-stale", "gw-starting"} {
		if got := annotation(name); got != revision {
			t.Fatalf("pod %s revision annotation = %q, want %q", name, got, revision)
		}
	}
	if got := annotation("unrelated"); got != "" {
		t.Fatalf("a pod of another component must not be annotated, got %q", got)
	}

	// The gate repeats the nudge for a pod that missed it.
	late := centralGatewayPod("gw-late", "10.0.0.4", true)
	if err := c.Create(ctx, late); err != nil {
		t.Fatal(err)
	}
	r.centralGatewayServes(ctx, revision)
	if got := annotation("gw-late"); got != revision {
		t.Fatalf("gate did not nudge the new pod: %q", got)
	}
}

func TestConditionReasons(t *testing.T) {
	ctx := context.Background()
	condition := func(c client.Client, server *mcpv1alpha1.MCPServer) *metav1.Condition {
		stored := &mcpv1alpha1.MCPServer{}
		if err := c.Get(ctx, client.ObjectKeyFromObject(server), stored); err != nil {
			t.Fatal(err)
		}
		return meta.FindStatusCondition(stored.Status.Conditions, CentralRouteReadyCondition)
	}
	build := func(objs ...client.Object) client.Client {
		return fake.NewClientBuilder().WithScheme(centralScheme(t)).WithStatusSubresource(&mcpv1alpha1.MCPServer{}).WithObjects(objs...).Build()
	}
	reconcileRoute := func(r *MCPServerReconciler, server *mcpv1alpha1.MCPServer) {
		t.Helper()
		if err := r.reconcileCentralRouteTable(ctx); err != nil {
			t.Fatal(err)
		}
		if err := r.reconcileIngress(ctx, server); err != nil {
			t.Fatal(err)
		}
	}
	expect := func(got *metav1.Condition, status metav1.ConditionStatus, reason string) {
		t.Helper()
		if got == nil || got.Status != status || got.Reason != reason {
			t.Fatalf("CentralRouteReady = %+v, want %s/%s", got, status, reason)
		}
	}

	t.Run("GatewayUnavailable", func(t *testing.T) {
		server := centralServer("team-a", "demo")
		c := build(server)
		reconcileRoute(centralReconciler(c), server)
		expect(condition(c, server), metav1.ConditionFalse, "GatewayUnavailable")
	})

	t.Run("WaitingForRouteTable then RouteServed", func(t *testing.T) {
		server := centralServer("team-a", "demo")
		c := build(server, centralGatewayPod("gw-a", "10.0.0.1", true))
		r := centralReconciler(c)
		r.CentralGatewayProbe = probeRevisions(map[string]string{"10.0.0.1": "sha256:old"})
		reconcileRoute(r, server)
		expect(condition(c, server), metav1.ConditionFalse, "WaitingForRouteTable")

		_, configMap := storedRouteTable(t, c)
		r.CentralGatewayProbe = probeRevisions(map[string]string{"10.0.0.1": configMap.Annotations[CentralRoutesRevisionAnnotation]})
		reconcileRoute(r, server)
		expect(condition(c, server), metav1.ConditionTrue, "RouteServed")
	})

	t.Run("WaitingForSidecarRollout", func(t *testing.T) {
		server := centralServer("team-a", "demo")
		server.Spec.Auth = &mcpv1alpha1.AuthConfig{}
		c := build(server, centralGatewayPod("gw-a", "10.0.0.1", true))
		r := centralReconciler(c)
		r.AdapterCertificatesEnabled, r.AdapterTrustDomain, r.MTLSClusterIssuer = true, "example.org", "mcp-runtime-ca"
		r.CentralGatewayProbe = func(context.Context, string) (string, error) {
			t.Fatal("the route table is not checked before the sidecars pin the central gateway")
			return "", nil
		}
		// No Deployment has rolled out with the central gateway pin yet.
		reconcileRoute(r, server)
		expect(condition(c, server), metav1.ConditionFalse, "WaitingForSidecarRollout")
	})

	t.Run("Disabled for a server the central gateway cannot carry", func(t *testing.T) {
		server := centralServer("team-a", "demo")
		server.Spec.IngressClass = "nginx"
		c := build(server)
		reconcileRoute(centralReconciler(c), server)
		got := condition(c, server)
		expect(got, metav1.ConditionFalse, "Disabled")
		if !strings.Contains(got.Message, "nginx") {
			t.Fatalf("message should say why: %q", got.Message)
		}
	})

	t.Run("Disabled after the setting is switched off", func(t *testing.T) {
		server := centralServer("team-a", "demo")
		c := build(server, centralGatewayPod("gw-a", "10.0.0.1", true))
		r := centralReconciler(c)
		r.CentralGatewayProbe = func(context.Context, string) (string, error) {
			_, configMap := storedRouteTable(t, c)
			return configMap.Annotations[CentralRoutesRevisionAnnotation], nil
		}
		reconcileRoute(r, server)
		expect(condition(c, server), metav1.ConditionTrue, "RouteServed")

		r.CentralGatewayEnabled = false
		stored := &mcpv1alpha1.MCPServer{}
		if err := c.Get(ctx, client.ObjectKeyFromObject(server), stored); err != nil {
			t.Fatal(err)
		}
		reconcileRoute(r, stored)
		expect(condition(c, server), metav1.ConditionFalse, "Disabled")
	})

	t.Run("no condition for an install that never used the central gateway", func(t *testing.T) {
		server := centralServer("team-a", "demo")
		c := build(server)
		r := centralReconciler(c)
		r.CentralGatewayEnabled = false
		reconcileRoute(r, server)
		if got := condition(c, server); got != nil {
			t.Fatalf("the setting off must not add a condition, got %+v", got)
		}
	})
}

func TestCentralRouteRequeuesWhileWaiting(t *testing.T) {
	server := centralServer("team-a", "demo")
	c := fake.NewClientBuilder().WithScheme(centralScheme(t)).WithStatusSubresource(&mcpv1alpha1.MCPServer{}).WithObjects(server).Build()
	r := centralReconciler(c)
	runPass := func() *reconcilePass {
		t.Helper()
		ctx, pass := withReconcilePass(context.Background())
		if err := r.reconcileCentralRouteTable(ctx); err != nil {
			t.Fatal(err)
		}
		if err := r.reconcileIngress(ctx, server); err != nil {
			t.Fatal(err)
		}
		return pass
	}

	if pass := runPass(); pass.requeueAfter != centralGatewayUnavailableRequeue {
		t.Fatalf("requeueAfter = %s, want %s while no gateway pod is Ready", pass.requeueAfter, centralGatewayUnavailableRequeue)
	}

	if err := c.Create(context.Background(), centralGatewayPod("gw-a", "10.0.0.1", true)); err != nil {
		t.Fatal(err)
	}
	r.CentralGatewayProbe = probeRevisions(map[string]string{"10.0.0.1": "sha256:previous-table"})
	if pass := runPass(); pass.requeueAfter != centralRouteWaitRequeue {
		t.Fatalf("requeueAfter = %s, want the short backoff %s while the gateway loads the table", pass.requeueAfter, centralRouteWaitRequeue)
	}
	// The result of a Reconcile call takes the earlier of both requeues.
	ready := ctrl.Result{}
	notReady := ctrl.Result{RequeueAfter: 10 * time.Second}
	pass := runPass()
	if got := pass.result(ready).RequeueAfter; got != centralRouteWaitRequeue {
		t.Fatalf("ready server requeue = %s, want %s", got, centralRouteWaitRequeue)
	}
	if got := pass.result(notReady).RequeueAfter; got != centralRouteWaitRequeue {
		t.Fatalf("not-ready server requeue = %s, want the earlier %s", got, centralRouteWaitRequeue)
	}
	var none *reconcilePass
	if got := none.result(notReady); got != notReady {
		t.Fatalf("without a pending central route the result is unchanged, got %+v", got)
	}
}

func TestRouteTableWriteSurvivesStaleCache(t *testing.T) {
	ctx := context.Background()
	server := centralServer("team-a", "demo")
	fresh := fake.NewClientBuilder().WithScheme(centralScheme(t)).WithObjects(server).Build()
	// The cached client still answers "not found" after another reconcile
	// created the table; the write must not fail on AlreadyExists or Conflict.
	stale := interceptor.NewClient(fresh, interceptor.Funcs{
		Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
			if _, ok := obj.(*corev1.ConfigMap); ok {
				return apierrors.NewNotFound(corev1.Resource("configmaps"), key.Name)
			}
			return c.Get(ctx, key, obj, opts...)
		},
	})
	seed := &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Namespace: CentralGatewayNamespace, Name: CentralRouteTableConfigMap},
		Data:       map[string]string{CentralRouteTableKey: `{"version":1,"routes":[]}`},
	}
	if err := fresh.Create(ctx, seed); err != nil {
		t.Fatal(err)
	}
	r := centralReconciler(stale)
	r.APIReader = fresh

	if err := r.reconcileCentralRouteTable(ctx); err != nil {
		t.Fatalf("a stale cache must not fail the reconcile: %v", err)
	}
	if table, _ := storedRouteTable(t, fresh); len(table.Routes) != 1 {
		t.Fatalf("routes = %v, want the server written over the seed", routeNames(table))
	}
}

func TestProbeCentralGatewayRoutesStatus(t *testing.T) {
	var path string
	status := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		path = req.URL.Path
		_, _ = w.Write([]byte(`{"revision":"sha256:abc","routes":3}`))
	}))
	defer status.Close()
	host, portText, err := net.SplitHostPort(strings.TrimPrefix(status.URL, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.Atoi(portText)
	if err != nil {
		t.Fatal(err)
	}

	revision, err := probeCentralGatewayRoutesStatus(context.Background(), status.Client(), host, port)
	if err != nil {
		t.Fatal(err)
	}
	if revision != "sha256:abc" || path != "/routes/status" {
		t.Fatalf("revision = %q from path %q", revision, path)
	}

	failing := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer failing.Close()
	host, portText, _ = net.SplitHostPort(strings.TrimPrefix(failing.URL, "http://"))
	port, _ = strconv.Atoi(portText)
	if _, err := probeCentralGatewayRoutesStatus(context.Background(), failing.Client(), host, port); err == nil {
		t.Fatal("a non-200 status must be an error, not an empty revision")
	}
}
