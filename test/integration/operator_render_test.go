package integration

import (
	"context"
	"encoding/json"
	"fmt"
	"mcp-runtime/test/integration/harness"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	networkingv1 "k8s.io/api/networking/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/envtest"
	"sigs.k8s.io/controller-runtime/pkg/log/zap"
	"sigs.k8s.io/controller-runtime/pkg/metrics/server"

	mcpv1alpha1 "mcp-runtime/api/v1alpha1"
	"mcp-runtime/internal/operator"
	"mcp-runtime/pkg/policy"
)

// renderEnv is one envtest API server plus one manager running the production
// MCPServer reconciler (and its grant field index). Every test uses its own
// namespace, so the tests below run in parallel against the shared server.
//
// envtest has no kubelet and no garbage collector: tests assert what the
// operator renders (objects, ownerReferences, labels, policy content), never
// rollout, and never that owned objects disappear after their owner is deleted.
type renderEnv struct {
	client     client.Client
	apiReader  client.Reader
	reconciler *operator.MCPServerReconciler
}

// policyFileName is the data key the operator mounts into the gateway.
const policyFileName = "policy.json"

var renderNamespaceSeq atomic.Int64

// TestOperatorRenderEnvtest starts the render environment once and runs the
// MCPServer and grant-to-policy render tests as parallel subtests. The parallel
// subtests all finish before the wrapper subtest returns, so the API server is
// stopped exactly once, with no TestMain required.
func TestOperatorRenderEnvtest(t *testing.T) {
	assetsDir := os.Getenv("KUBEBUILDER_ASSETS")
	if assetsDir == "" {
		t.Skip("KUBEBUILDER_ASSETS is not set; skipping envtest integration")
	}
	if _, err := os.Stat(filepath.Join(assetsDir, "etcd")); err != nil {
		t.Skipf("envtest binaries not found in KUBEBUILDER_ASSETS: %v", err)
	}
	ctrl.SetLogger(zap.New(zap.WriteTo(os.Stderr)))

	testEnv := &envtest.Environment{
		CRDDirectoryPaths:     []string{filepath.Join("..", "..", "config", "crd", "bases")},
		ErrorIfCRDPathMissing: true,
		BinaryAssetsDirectory: assetsDir,
		// Shared laptops and CI runners can be slow to bring up the API server.
		ControlPlaneStartTimeout: 2 * time.Minute,
	}
	cfg, err := testEnv.Start()
	if err != nil {
		t.Fatalf("start envtest: %v", err)
	}
	t.Cleanup(func() {
		if err := testEnv.Stop(); err != nil {
			t.Errorf("stop envtest: %v", err)
		}
	})

	scheme := runtime.NewScheme()
	for _, add := range []func(*runtime.Scheme) error{
		mcpv1alpha1.AddToScheme, appsv1.AddToScheme, corev1.AddToScheme, networkingv1.AddToScheme, discoveryv1.AddToScheme,
	} {
		if err := add(scheme); err != nil {
			t.Fatal(err)
		}
	}
	mgr, err := ctrl.NewManager(cfg, ctrl.Options{
		Scheme:     scheme,
		Metrics:    server.Options{BindAddress: "0"},
		Controller: harness.SkipNameValidation(),
	})
	if err != nil {
		t.Fatalf("create manager: %v", err)
	}
	reconciler := &operator.MCPServerReconciler{
		Client:            mgr.GetClient(),
		Scheme:            mgr.GetScheme(),
		APIReader:         mgr.GetAPIReader(),
		GatewayProxyImage: "example.com/mcp-gateway:test",
	}
	if err := reconciler.SetupWithManager(mgr); err != nil {
		t.Fatalf("SetupWithManager: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		if err := mgr.Start(ctx); err != nil {
			t.Logf("manager stopped: %v", err)
		}
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})
	syncCtx, syncCancel := context.WithTimeout(ctx, 30*time.Second)
	defer syncCancel()
	if !mgr.GetCache().WaitForCacheSync(syncCtx) {
		t.Fatal("manager cache did not sync")
	}
	env := &renderEnv{client: mgr.GetClient(), apiReader: mgr.GetAPIReader(), reconciler: reconciler}

	t.Run("group", func(t *testing.T) {
		t.Run("ServerRendersOwnedObjects", func(t *testing.T) { t.Parallel(); env.testServerRendersOwnedObjects(t) })
		t.Run("ServerUpdateRerenders", func(t *testing.T) { t.Parallel(); env.testServerUpdateRerenders(t) })
		t.Run("ReconcileIsIdempotent", func(t *testing.T) { t.Parallel(); env.testReconcileIsIdempotent(t) })
		t.Run("ServerDeletionHasNoFinalizer", func(t *testing.T) { t.Parallel(); env.testServerDeletion(t) })
		t.Run("GrantRendersIntoPolicy", func(t *testing.T) { t.Parallel(); env.testGrantRendersIntoPolicy(t) })
		t.Run("GrantUpdateAndDeleteRerender", func(t *testing.T) { t.Parallel(); env.testGrantUpdateAndDelete(t) })
		t.Run("GrantRenderingFilters", func(t *testing.T) { t.Parallel(); env.testGrantRenderingFilters(t) })
	})
}

var nsSanitizer = regexp.MustCompile(`[^a-z0-9]+`)

// newRenderNamespace creates a unique namespace named after the test.
func (e *renderEnv) newRenderNamespace(t *testing.T, label string) string {
	t.Helper()
	name := fmt.Sprintf("r%d-%s", renderNamespaceSeq.Add(1), nsSanitizer.ReplaceAllString(strings.ToLower(label), "-"))
	if len(name) > 50 {
		name = name[:50]
	}
	name = strings.TrimRight(name, "-")
	ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: name}}
	if err := e.client.Create(context.Background(), ns); err != nil {
		t.Fatalf("create namespace %s: %v", name, err)
	}
	t.Cleanup(func() { _ = e.client.Delete(context.Background(), ns) })
	return name
}

// eventually polls every 25ms until fn reports done or the timeout elapses.
func eventually(t *testing.T, timeout time.Duration, what string, fn func() (bool, string)) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	last := ""
	for {
		ok, detail := fn()
		if ok {
			return
		}
		last = detail
		if time.Now().After(deadline) {
			t.Fatalf("timed out after %s waiting for %s: %s", timeout, what, last)
		}
		time.Sleep(25 * time.Millisecond)
	}
}

const renderTimeout = 30 * time.Second

func (e *renderEnv) renderServer(ns, name string) *mcpv1alpha1.MCPServer {
	replicas := int32(2)
	return &mcpv1alpha1.MCPServer{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns},
		Spec: mcpv1alpha1.MCPServerSpec{
			Image:       "registry.example.com/team/" + name,
			ImageTag:    "v1",
			Port:        8088,
			ServicePort: 80,
			Replicas:    &replicas,
			IngressHost: name + "." + ns + ".example.com",
			IngressPath: "/" + ns + "/" + name,
		},
	}
}

// waitFor fetches obj until it exists through the API server.
func (e *renderEnv) waitFor(t *testing.T, obj client.Object, key types.NamespacedName) {
	t.Helper()
	eventually(t, renderTimeout, fmt.Sprintf("%T %s", obj, key), func() (bool, string) {
		err := e.client.Get(context.Background(), key, obj)
		if err != nil {
			return false, err.Error()
		}
		return true, ""
	})
}

func (e *renderEnv) policyDocument(t *testing.T, ns, server string) (*policy.Document, map[string]any, *corev1.ConfigMap) {
	t.Helper()
	cm := &corev1.ConfigMap{}
	e.waitFor(t, cm, types.NamespacedName{Namespace: ns, Name: policy.ConfigMapName(server)})
	raw := cm.Data[policyFileName]
	if raw == "" {
		t.Fatalf("policy ConfigMap has no %q key: %v", policyFileName, cm.Data)
	}
	var doc policy.Document
	if err := json.Unmarshal([]byte(raw), &doc); err != nil {
		t.Fatalf("policy JSON: %v", err)
	}
	var generic map[string]any
	if err := json.Unmarshal([]byte(raw), &generic); err != nil {
		t.Fatal(err)
	}
	return &doc, generic, cm
}

func requireControllerOwner(t *testing.T, kind string, obj metav1.Object, owner *mcpv1alpha1.MCPServer) {
	t.Helper()
	for _, ref := range obj.GetOwnerReferences() {
		if ref.Controller != nil && *ref.Controller {
			if ref.Kind != "MCPServer" || ref.Name != owner.Name || ref.UID != owner.UID {
				t.Errorf("%s controller ownerReference = %s/%s uid=%s, want MCPServer/%s uid=%s",
					kind, ref.Kind, ref.Name, ref.UID, owner.Name, owner.UID)
			}
			if ref.BlockOwnerDeletion == nil || !*ref.BlockOwnerDeletion {
				t.Errorf("%s ownerReference must set blockOwnerDeletion", kind)
			}
			return
		}
	}
	t.Errorf("%s %s has no controller ownerReference to the MCPServer: %v", kind, obj.GetName(), obj.GetOwnerReferences())
}

func (e *renderEnv) testServerRendersOwnedObjects(t *testing.T) {
	ns := e.newRenderNamespace(t, t.Name())
	ctx := context.Background()
	srv := e.renderServer(ns, "render")
	if err := e.client.Create(ctx, srv); err != nil {
		t.Fatal(err)
	}
	key := types.NamespacedName{Namespace: ns, Name: "render"}

	var dep appsv1.Deployment
	var svc corev1.Service
	var ing networkingv1.Ingress
	e.waitFor(t, &dep, key)
	e.waitFor(t, &svc, key)
	e.waitFor(t, &ing, key)
	doc, generic, cm := e.policyDocument(t, ns, "render")
	e.waitFor(t, srv, key)

	requireControllerOwner(t, "Deployment", &dep, srv)
	requireControllerOwner(t, "Service", &svc, srv)
	requireControllerOwner(t, "Ingress", &ing, srv)
	requireControllerOwner(t, "policy ConfigMap", cm, srv)

	for kind, labels := range map[string]map[string]string{
		"Deployment": dep.Labels, "Service": svc.Labels, "policy ConfigMap": cm.Labels,
	} {
		if labels["app"] != "render" || labels["app.kubernetes.io/managed-by"] != "mcp-runtime" {
			t.Errorf("%s labels = %v, want app=render and managed-by=mcp-runtime", kind, labels)
		}
	}
	if got := dep.Spec.Template.Labels["app"]; got != "render" {
		t.Errorf("pod template app label = %q", got)
	}
	if got := dep.Spec.Template.Labels["mcpruntime.org/server-uid"]; got != "" && got != string(srv.UID) {
		t.Errorf("pod template server-uid label = %q, want %q", got, srv.UID)
	}
	if dep.Spec.Replicas == nil || *dep.Spec.Replicas != 2 {
		t.Errorf("deployment replicas = %v, want 2", dep.Spec.Replicas)
	}
	var images []string
	for _, c := range dep.Spec.Template.Spec.Containers {
		images = append(images, c.Image)
	}
	if !containsString(images, "registry.example.com/team/render:v1") {
		t.Errorf("deployment images = %v, want the server image", images)
	}
	if len(svc.Spec.Ports) == 0 || svc.Spec.Ports[0].Port != 80 {
		t.Errorf("service ports = %#v, want port 80", svc.Spec.Ports)
	}
	if len(ing.Spec.Rules) == 0 || ing.Spec.Rules[0].Host != srv.Spec.IngressHost {
		t.Errorf("ingress rules = %#v, want host %s", ing.Spec.Rules, srv.Spec.IngressHost)
	}

	if string(doc.Server.Name) != "render" || string(doc.Server.Namespace) != ns {
		t.Errorf("policy server = %s/%s, want %s/render", doc.Server.Namespace, doc.Server.Name, ns)
	}
	if doc.Server.UID != string(srv.UID) {
		t.Errorf("policy server uid = %q, want %q", doc.Server.UID, srv.UID)
	}
	if err := policy.Validate(doc); err != nil {
		t.Errorf("rendered policy is invalid: %v", err)
	}
	if _, ok := generic["sessions"]; ok {
		t.Errorf("policy must not contain a sessions key; sessions are platform-owned")
	}
}

func (e *renderEnv) testServerUpdateRerenders(t *testing.T) {
	ns := e.newRenderNamespace(t, t.Name())
	ctx := context.Background()
	srv := e.renderServer(ns, "upd")
	if err := e.client.Create(ctx, srv); err != nil {
		t.Fatal(err)
	}
	key := types.NamespacedName{Namespace: ns, Name: "upd"}
	var dep appsv1.Deployment
	e.waitFor(t, &dep, key)
	before, _, _ := e.policyDocument(t, ns, "upd")

	// Retry on conflict: the controller also writes status on this object.
	eventually(t, renderTimeout, "update MCPServer spec", func() (bool, string) {
		var cur mcpv1alpha1.MCPServer
		if err := e.apiReader.Get(ctx, key, &cur); err != nil {
			return false, err.Error()
		}
		replicas := int32(3)
		cur.Spec.ImageTag = "v2"
		cur.Spec.Replicas = &replicas
		cur.Spec.Tools = []mcpv1alpha1.ToolConfig{{Name: "lookup", Description: "look up a record", SideEffect: mcpv1alpha1.ToolSideEffect("read")}}
		if err := e.client.Update(ctx, &cur); err != nil {
			return false, err.Error()
		}
		return true, ""
	})

	eventually(t, renderTimeout, "deployment to carry the v2 image and 3 replicas", func() (bool, string) {
		var d appsv1.Deployment
		if err := e.client.Get(ctx, key, &d); err != nil {
			return false, err.Error()
		}
		img := ""
		if len(d.Spec.Template.Spec.Containers) > 0 {
			img = d.Spec.Template.Spec.Containers[0].Image
		}
		ok := d.Spec.Replicas != nil && *d.Spec.Replicas == 3 && strings.HasSuffix(img, ":v2")
		return ok, fmt.Sprintf("image=%s replicas=%v", img, d.Spec.Replicas)
	})
	eventually(t, renderTimeout, "policy ConfigMap to list the new tool", func() (bool, string) {
		var cm corev1.ConfigMap
		if err := e.client.Get(ctx, types.NamespacedName{Namespace: ns, Name: policy.ConfigMapName("upd")}, &cm); err != nil {
			return false, err.Error()
		}
		var doc policy.Document
		_ = json.Unmarshal([]byte(cm.Data[policyFileName]), &doc)
		return len(doc.Tools) == 1 && doc.Revision != before.Revision, fmt.Sprintf("tools=%d revision=%s", len(doc.Tools), doc.Revision)
	})
	// Ownership survives an update.
	var after appsv1.Deployment
	e.waitFor(t, &after, key)
	var owner mcpv1alpha1.MCPServer
	e.waitFor(t, &owner, key)
	requireControllerOwner(t, "Deployment after update", &after, &owner)
}

// testReconcileIsIdempotent drives the production Reconcile directly once the
// manager has settled, so no fixed sleep is needed to "wait for another pass".
func (e *renderEnv) testReconcileIsIdempotent(t *testing.T) {
	ns := e.newRenderNamespace(t, t.Name())
	ctx := context.Background()
	srv := e.renderServer(ns, "idem")
	if err := e.client.Create(ctx, srv); err != nil {
		t.Fatal(err)
	}
	key := types.NamespacedName{Namespace: ns, Name: "idem"}
	var dep appsv1.Deployment
	e.waitFor(t, &dep, key)
	_, _, _ = e.policyDocument(t, ns, "idem")
	var svc corev1.Service
	var ing networkingv1.Ingress
	e.waitFor(t, &svc, key)
	e.waitFor(t, &ing, key)

	snapshot := func() map[string]string {
		out := map[string]string{}
		var d appsv1.Deployment
		var s corev1.Service
		var i networkingv1.Ingress
		var cm corev1.ConfigMap
		for name, pair := range map[string]struct {
			obj client.Object
			key types.NamespacedName
		}{
			"deployment": {&d, key},
			"service":    {&s, key},
			"ingress":    {&i, key},
			"policy":     {&cm, types.NamespacedName{Namespace: ns, Name: policy.ConfigMapName("idem")}},
		} {
			if err := e.apiReader.Get(ctx, pair.key, pair.obj); err != nil {
				t.Fatalf("get %s: %v", name, err)
			}
			out[name] = pair.obj.GetResourceVersion()
		}
		out["policy-data"] = cm.Data[policyFileName]
		return out
	}
	reconcileOnce := func() {
		t.Helper()
		// The manager's own loop may race this call; a conflict just means retry.
		eventually(t, renderTimeout, "direct reconcile", func() (bool, string) {
			_, err := e.reconciler.Reconcile(ctx, ctrl.Request{NamespacedName: key})
			if err != nil {
				return false, err.Error()
			}
			return true, ""
		})
	}
	reconcileOnce()
	first := snapshot()
	reconcileOnce()
	reconcileOnce()
	second := snapshot()
	for name, want := range first {
		if second[name] != want {
			t.Errorf("%s changed across no-op reconciles: %q -> %q", name, want, second[name])
		}
	}
}

// testServerDeletion pins the deletion contract the operator actually has: no
// finalizer, so the MCPServer disappears as soon as it is deleted, and each
// owned object is bound to it by a controller ownerReference so the real
// garbage collector (absent in envtest) removes it.
func (e *renderEnv) testServerDeletion(t *testing.T) {
	ns := e.newRenderNamespace(t, t.Name())
	ctx := context.Background()
	srv := e.renderServer(ns, "gone")
	if err := e.client.Create(ctx, srv); err != nil {
		t.Fatal(err)
	}
	key := types.NamespacedName{Namespace: ns, Name: "gone"}
	var dep appsv1.Deployment
	var svc corev1.Service
	var ing networkingv1.Ingress
	e.waitFor(t, &dep, key)
	e.waitFor(t, &svc, key)
	e.waitFor(t, &ing, key)
	_, _, cm := e.policyDocument(t, ns, "gone")
	e.waitFor(t, srv, key)

	if len(srv.Finalizers) != 0 {
		t.Fatalf("operator added finalizers %v; deletion contract is ownerReference garbage collection", srv.Finalizers)
	}
	for kind, obj := range map[string]metav1.Object{"Deployment": &dep, "Service": &svc, "Ingress": &ing, "policy ConfigMap": cm} {
		requireControllerOwner(t, kind, obj, srv)
	}

	if err := e.client.Delete(ctx, srv); err != nil {
		t.Fatal(err)
	}
	eventually(t, renderTimeout, "MCPServer to be removed", func() (bool, string) {
		var cur mcpv1alpha1.MCPServer
		err := e.apiReader.Get(ctx, key, &cur)
		if apierrors.IsNotFound(err) {
			return true, ""
		}
		return false, fmt.Sprintf("err=%v finalizers=%v", err, cur.Finalizers)
	})
	// A reconcile for the vanished server must succeed and not recreate anything.
	if _, err := e.reconciler.Reconcile(ctx, ctrl.Request{NamespacedName: key}); err != nil {
		t.Errorf("reconcile of deleted server: %v", err)
	}
	var stillThere mcpv1alpha1.MCPServer
	if err := e.apiReader.Get(ctx, key, &stillThere); !apierrors.IsNotFound(err) {
		t.Errorf("MCPServer reappeared after reconcile: %v", err)
	}
}

func containsString(list []string, want string) bool {
	for _, s := range list {
		if s == want {
			return true
		}
	}
	return false
}
