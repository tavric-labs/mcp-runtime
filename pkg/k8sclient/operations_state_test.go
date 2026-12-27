package k8sclient

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	kubernetesfake "k8s.io/client-go/kubernetes/fake"
	clienttesting "k8s.io/client-go/testing"
)

func apiDenied(resource string) error {
	return apierrors.NewForbidden(schema.GroupResource{Resource: resource}, "x", errors.New("denied"))
}

func unstructuredObj(apiVersion, kind, ns, name string, extra map[string]any) *unstructured.Unstructured {
	meta := map[string]any{"name": name}
	if ns != "" {
		meta["namespace"] = ns
	}
	obj := map[string]any{"apiVersion": apiVersion, "kind": kind, "metadata": meta}
	for k, v := range extra {
		obj[k] = v
	}
	return &unstructured.Unstructured{Object: obj}
}

func TestExistenceAndTerminationProbes(t *testing.T) {
	ctx := context.Background()
	now := metav1.Now()
	crd := unstructuredObj("apiextensions.k8s.io/v1", "CustomResourceDefinition", "", "terminating.example.com", nil)
	crd.SetDeletionTimestamp(&now)
	healthyCRD := unstructuredObj("apiextensions.k8s.io/v1", "CustomResourceDefinition", "", "healthy.example.com", nil)

	newClients := func(failResource string) *Clients {
		cs := kubernetesfake.NewSimpleClientset(
			&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "gone", DeletionTimestamp: &now}},
			&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "live"}},
			&corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "sec", Namespace: "ns"}},
			&appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: "dep", Namespace: "ns"}},
		)
		dyn := dynamicfake.NewSimpleDynamicClient(runtime.NewScheme(), crd, healthyCRD)
		if failResource != "" {
			cs.PrependReactor("get", failResource, func(clienttesting.Action) (bool, runtime.Object, error) {
				return true, nil, apiDenied(failResource)
			})
			dyn.PrependReactor("get", failResource, func(clienttesting.Action) (bool, runtime.Object, error) {
				return true, nil, apiDenied(failResource)
			})
		}
		return &Clients{Clientset: cs, Dynamic: dyn}
	}

	type probe func(*Clients) (bool, error)
	tests := []struct {
		name     string
		resource string // resource whose GET fails, "" for none
		probe    probe
		want     bool
		wantErr  bool
	}{
		{"namespace terminating", "", func(c *Clients) (bool, error) { return IsNamespaceTerminating(ctx, c, "gone") }, true, false},
		{"namespace live", "", func(c *Clients) (bool, error) { return IsNamespaceTerminating(ctx, c, "live") }, false, false},
		{"namespace absent", "", func(c *Clients) (bool, error) { return IsNamespaceTerminating(ctx, c, "nope") }, false, false},
		{"namespace API error", "namespaces", func(c *Clients) (bool, error) { return IsNamespaceTerminating(ctx, c, "live") }, false, true},
		{"crd terminating", "", func(c *Clients) (bool, error) { return IsCRDTerminating(ctx, c, "terminating.example.com") }, true, false},
		{"crd healthy", "", func(c *Clients) (bool, error) { return IsCRDTerminating(ctx, c, "healthy.example.com") }, false, false},
		{"crd absent", "", func(c *Clients) (bool, error) { return IsCRDTerminating(ctx, c, "none.example.com") }, false, false},
		{"crd API error", "customresourcedefinitions", func(c *Clients) (bool, error) { return IsCRDTerminating(ctx, c, "healthy.example.com") }, false, true},
		{"secret exists", "", func(c *Clients) (bool, error) { return SecretExists(ctx, c, "ns", "sec") }, true, false},
		{"secret absent", "", func(c *Clients) (bool, error) { return SecretExists(ctx, c, "ns", "nope") }, false, false},
		{"secret API error", "secrets", func(c *Clients) (bool, error) { return SecretExists(ctx, c, "ns", "sec") }, false, true},
		{"deployment exists", "", func(c *Clients) (bool, error) { return DeploymentExists(ctx, c, "ns", "dep") }, true, false},
		{"deployment absent", "", func(c *Clients) (bool, error) { return DeploymentExists(ctx, c, "ns", "nope") }, false, false},
		{"deployment API error", "deployments", func(c *Clients) (bool, error) { return DeploymentExists(ctx, c, "ns", "dep") }, false, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := tc.probe(newClients(tc.resource))
			if got != tc.want || (err != nil) != tc.wantErr {
				t.Fatalf("got (%v, %v), want (%v, err=%v)", got, err, tc.want, tc.wantErr)
			}
			if tc.wantErr && !apierrors.IsForbidden(err) {
				t.Fatalf("API error must propagate unchanged, got %v", err)
			}
		})
	}
}

func TestIsJobFailed(t *testing.T) {
	ctx := context.Background()
	job := func(name string, status batchv1.JobStatus) *batchv1.Job {
		return &batchv1.Job{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "ns"}, Status: status}
	}
	cond := func(typ batchv1.JobConditionType, s corev1.ConditionStatus) []batchv1.JobCondition {
		return []batchv1.JobCondition{{Type: typ, Status: s}}
	}
	cs := kubernetesfake.NewSimpleClientset(
		job("failed-cond", batchv1.JobStatus{Conditions: cond(batchv1.JobFailed, corev1.ConditionTrue)}),
		job("failed-cond-false", batchv1.JobStatus{Conditions: cond(batchv1.JobFailed, corev1.ConditionFalse)}),
		job("complete", batchv1.JobStatus{Conditions: cond(batchv1.JobComplete, corev1.ConditionTrue)}),
		job("no-status", batchv1.JobStatus{}),
		job("failed-pods-idle", batchv1.JobStatus{Failed: 2}),
		job("failed-pods-active", batchv1.JobStatus{Failed: 2, Active: 1}),
		job("failed-pods-but-succeeded", batchv1.JobStatus{Failed: 1, Succeeded: 1}),
	)
	clients := &Clients{Clientset: cs}
	tests := []struct {
		name string
		job  string
		want bool
	}{
		{"Failed condition true", "failed-cond", true},
		{"Failed condition false", "failed-cond-false", false},
		{"Complete job", "complete", false},
		{"no status", "no-status", false},
		{"failed pods and nothing running", "failed-pods-idle", true},
		{"failed pods but one still active", "failed-pods-active", false},
		{"failed pods but one succeeded", "failed-pods-but-succeeded", false},
		{"job absent", "nope", false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := IsJobFailed(ctx, clients, "ns", tc.job)
			if err != nil || got != tc.want {
				t.Fatalf("got (%v, %v), want %v", got, err, tc.want)
			}
		})
	}
	t.Run("API error propagates", func(t *testing.T) {
		cs := kubernetesfake.NewSimpleClientset()
		cs.PrependReactor("get", "jobs", func(clienttesting.Action) (bool, runtime.Object, error) { return true, nil, apiDenied("jobs") })
		got, err := IsJobFailed(ctx, &Clients{Clientset: cs}, "ns", "x")
		if got || !apierrors.IsForbidden(err) {
			t.Fatalf("got (%v, %v)", got, err)
		}
	})
}

func TestGetFirstReadyPodName(t *testing.T) {
	ctx := context.Background()
	now := metav1.Now()
	pod := func(name string, labels map[string]string, deleting bool, ready corev1.ConditionStatus) *corev1.Pod {
		p := &corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "ns", Labels: labels},
			Status:     corev1.PodStatus{Conditions: []corev1.PodCondition{{Type: corev1.PodReady, Status: ready}}},
		}
		if deleting {
			p.DeletionTimestamp = &now
		}
		return p
	}
	app := map[string]string{"app": "db"}
	tests := []struct {
		name string
		pods []runtime.Object
		want string
	}{
		{"no pods", nil, ""},
		{"only unready pod", []runtime.Object{pod("a", app, false, corev1.ConditionFalse)}, ""},
		{"ready but terminating is skipped", []runtime.Object{pod("a", app, true, corev1.ConditionTrue)}, ""},
		{"picks the ready one", []runtime.Object{pod("a", app, false, corev1.ConditionFalse), pod("b", app, false, corev1.ConditionTrue)}, "b"},
		{"label selector excludes other apps", []runtime.Object{pod("a", map[string]string{"app": "other"}, false, corev1.ConditionTrue)}, ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			clients := &Clients{Clientset: kubernetesfake.NewSimpleClientset(tc.pods...)}
			got, err := GetFirstReadyPodName(ctx, clients, "ns", "app=db")
			if err != nil || got != tc.want {
				t.Fatalf("got (%q, %v), want %q", got, err, tc.want)
			}
		})
	}
	t.Run("list error propagates", func(t *testing.T) {
		cs := kubernetesfake.NewSimpleClientset()
		cs.PrependReactor("list", "pods", func(clienttesting.Action) (bool, runtime.Object, error) { return true, nil, apiDenied("pods") })
		if _, err := GetFirstReadyPodName(ctx, &Clients{Clientset: cs}, "ns", ""); !apierrors.IsForbidden(err) {
			t.Fatalf("err = %v", err)
		}
	})
}

func TestEnsureNamespace(t *testing.T) {
	ctx := context.Background()
	tests := []struct {
		name       string
		existing   *corev1.Namespace
		input      string
		labels     map[string]string
		wantLabels map[string]string
		wantErr    bool
	}{
		{"creates with labels", nil, "team-a", map[string]string{"x": "1"}, map[string]string{"x": "1"}, false},
		{"merges labels and overrides same key", &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "team-a", Labels: map[string]string{"x": "old", "keep": "k"}}}, "team-a", map[string]string{"x": "1", "y": "2"}, map[string]string{"x": "1", "y": "2", "keep": "k"}, false},
		{"existing namespace with nil labels", &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "team-a"}}, "team-a", map[string]string{"x": "1"}, map[string]string{"x": "1"}, false},
		{"no labels leaves existing untouched", &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "team-a", Labels: map[string]string{"keep": "k"}}}, "team-a", nil, map[string]string{"keep": "k"}, false},
		{"name is trimmed", nil, "  team-a  ", nil, nil, false},
		{"blank name rejected", nil, "   ", nil, nil, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			cs := kubernetesfake.NewSimpleClientset()
			if tc.existing != nil {
				cs = kubernetesfake.NewSimpleClientset(tc.existing)
			}
			err := EnsureNamespace(ctx, &Clients{Clientset: cs}, tc.input, tc.labels)
			if (err != nil) != tc.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, tc.wantErr)
			}
			if tc.wantErr {
				return
			}
			got, err := cs.CoreV1().Namespaces().Get(ctx, "team-a", metav1.GetOptions{})
			if err != nil {
				t.Fatal(err)
			}
			if len(got.Labels) != len(tc.wantLabels) {
				t.Fatalf("labels = %v, want %v", got.Labels, tc.wantLabels)
			}
			for k, v := range tc.wantLabels {
				if got.Labels[k] != v {
					t.Fatalf("labels = %v, want %v", got.Labels, tc.wantLabels)
				}
			}
		})
	}
	t.Run("nil clients rejected", func(t *testing.T) {
		if err := EnsureNamespace(ctx, nil, "x", nil); err == nil {
			t.Fatal("expected error")
		}
		if err := EnsureNamespace(ctx, &Clients{}, "x", nil); err == nil {
			t.Fatal("expected error for nil clientset")
		}
	})
	t.Run("get error is wrapped not treated as missing", func(t *testing.T) {
		cs := kubernetesfake.NewSimpleClientset()
		cs.PrependReactor("get", "namespaces", func(clienttesting.Action) (bool, runtime.Object, error) { return true, nil, apiDenied("namespaces") })
		err := EnsureNamespace(ctx, &Clients{Clientset: cs}, "x", nil)
		if !apierrors.IsForbidden(err) {
			t.Fatalf("err = %v", err)
		}
		if list, _ := cs.CoreV1().Namespaces().List(ctx, metav1.ListOptions{}); len(list.Items) != 0 {
			t.Fatal("namespace must not be created after a non-NotFound error")
		}
	})
}

func TestNodeArchitecturesDedupesAndSorts(t *testing.T) {
	ctx := context.Background()
	node := func(name, arch string) *corev1.Node {
		return &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: name}, Status: corev1.NodeStatus{NodeInfo: corev1.NodeSystemInfo{Architecture: arch}}}
	}
	tests := []struct {
		name  string
		nodes []runtime.Object
		want  []string
	}{
		{"none", nil, []string{}},
		{"dedupe and sort", []runtime.Object{node("a", "arm64"), node("b", "amd64"), node("c", "arm64")}, []string{"amd64", "arm64"}},
		{"blank architecture ignored", []runtime.Object{node("a", " "), node("b", "amd64")}, []string{"amd64"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := NodeArchitectures(ctx, &Clients{Clientset: kubernetesfake.NewSimpleClientset(tc.nodes...)})
			if err != nil || !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("got (%v, %v), want %v", got, err, tc.want)
			}
		})
	}
	t.Run("list error wrapped", func(t *testing.T) {
		cs := kubernetesfake.NewSimpleClientset()
		cs.PrependReactor("list", "nodes", func(clienttesting.Action) (bool, runtime.Object, error) { return true, nil, apiDenied("nodes") })
		if _, err := NodeArchitectures(ctx, &Clients{Clientset: cs}); !apierrors.IsForbidden(err) {
			t.Fatalf("err = %v", err)
		}
	})
}

func TestPersistentVolumeClaimStorage(t *testing.T) {
	ctx := context.Background()
	pvc := func(name string, req corev1.ResourceList) *corev1.PersistentVolumeClaim {
		return &corev1.PersistentVolumeClaim{
			ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "ns"},
			Spec:       corev1.PersistentVolumeClaimSpec{Resources: corev1.VolumeResourceRequirements{Requests: req}},
		}
	}
	cs := kubernetesfake.NewSimpleClientset(
		pvc("sized", corev1.ResourceList{corev1.ResourceStorage: resource.MustParse("5Gi")}),
		pvc("unsized", nil),
	)
	clients := &Clients{Clientset: cs}
	t.Run("reads requested size", func(t *testing.T) {
		got, err := PersistentVolumeClaimStorage(ctx, clients, "ns", "sized")
		if err != nil || got != "5Gi" {
			t.Fatalf("got (%q, %v)", got, err)
		}
	})
	t.Run("no requests is empty", func(t *testing.T) {
		got, err := PersistentVolumeClaimStorage(ctx, clients, "ns", "unsized")
		if err != nil || got != "" {
			t.Fatalf("got (%q, %v)", got, err)
		}
	})
	t.Run("missing pvc errors", func(t *testing.T) {
		if _, err := PersistentVolumeClaimStorage(ctx, clients, "ns", "nope"); !apierrors.IsNotFound(err) {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("update sets requested storage", func(t *testing.T) {
		if err := UpdatePersistentVolumeClaimStorage(ctx, clients, "ns", "sized", "10Gi"); err != nil {
			t.Fatal(err)
		}
		if err := UpdatePersistentVolumeClaimStorage(ctx, clients, "ns", "unsized", "1Gi"); err != nil {
			t.Fatal(err)
		}
		for name, want := range map[string]string{"sized": "10Gi", "unsized": "1Gi"} {
			if got, _ := PersistentVolumeClaimStorage(ctx, clients, "ns", name); got != want {
				t.Fatalf("%s storage = %q, want %q", name, got, want)
			}
		}
	})
	t.Run("invalid quantity rejected before any write", func(t *testing.T) {
		err := UpdatePersistentVolumeClaimStorage(ctx, clients, "ns", "sized", "ten gigs")
		if err == nil {
			t.Fatal("expected parse error")
		}
		if got, _ := PersistentVolumeClaimStorage(ctx, clients, "ns", "sized"); got != "10Gi" {
			t.Fatalf("storage changed to %q after rejected update", got)
		}
	})
	t.Run("update of missing pvc errors", func(t *testing.T) {
		if err := UpdatePersistentVolumeClaimStorage(ctx, clients, "ns", "nope", "1Gi"); !apierrors.IsNotFound(err) {
			t.Fatalf("err = %v", err)
		}
	})
}

func TestIngressAnnotationHelpers(t *testing.T) {
	ctx := context.Background()
	cs := kubernetesfake.NewSimpleClientset(
		&networkingv1.Ingress{ObjectMeta: metav1.ObjectMeta{Name: "bare", Namespace: "ns"}},
		&networkingv1.Ingress{ObjectMeta: metav1.ObjectMeta{Name: "annotated", Namespace: "ns", Annotations: map[string]string{"a": "1", "b": "2"}}},
	)
	clients := &Clients{Clientset: cs}
	get := func(name string) map[string]string {
		ing, err := cs.NetworkingV1().Ingresses("ns").Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			t.Fatal(err)
		}
		return ing.Annotations
	}
	if err := SetIngressAnnotation(ctx, clients, "ns", "bare", "k", "v"); err != nil {
		t.Fatal(err)
	}
	if got := get("bare"); got["k"] != "v" || len(got) != 1 {
		t.Fatalf("bare annotations = %v", got)
	}
	if err := SetIngressAnnotation(ctx, clients, "ns", "annotated", "a", "changed"); err != nil {
		t.Fatal(err)
	}
	if got := get("annotated"); got["a"] != "changed" || got["b"] != "2" {
		t.Fatalf("annotated = %v", got)
	}
	if err := RemoveIngressAnnotation(ctx, clients, "ns", "annotated", "a"); err != nil {
		t.Fatal(err)
	}
	if got := get("annotated"); len(got) != 1 || got["b"] != "2" {
		t.Fatalf("after remove = %v", got)
	}
	if err := RemoveIngressAnnotation(ctx, clients, "ns", "bare", "missing-key"); err != nil {
		t.Fatalf("removing an absent key must succeed: %v", err)
	}
	t.Run("missing ingress is a no-op", func(t *testing.T) {
		if err := SetIngressAnnotation(ctx, clients, "ns", "absent", "k", "v"); err != nil {
			t.Fatalf("err = %v", err)
		}
		if _, err := cs.NetworkingV1().Ingresses("ns").Get(ctx, "absent", metav1.GetOptions{}); !apierrors.IsNotFound(err) {
			t.Fatalf("ingress must not be created: %v", err)
		}
	})
	t.Run("non-NotFound get error propagates", func(t *testing.T) {
		failing := kubernetesfake.NewSimpleClientset()
		failing.PrependReactor("get", "ingresses", func(clienttesting.Action) (bool, runtime.Object, error) { return true, nil, apiDenied("ingresses") })
		if err := SetIngressAnnotation(ctx, &Clients{Clientset: failing}, "ns", "x", "k", "v"); !apierrors.IsForbidden(err) {
			t.Fatalf("err = %v", err)
		}
	})
}

func TestCertManagerProbes(t *testing.T) {
	ctx := context.Background()
	condition := func(typ, status string) map[string]any {
		return map[string]any{"type": typ, "status": status}
	}
	cr := func(name string, conds ...any) *unstructured.Unstructured {
		return unstructuredObj("cert-manager.io/v1", "CertificateRequest", "ns", name, map[string]any{
			"status": map[string]any{"conditions": conds},
		})
	}
	cert := func(name, secret string, dns ...any) *unstructured.Unstructured {
		return unstructuredObj("cert-manager.io/v1", "Certificate", "ns", name, map[string]any{
			"spec": map[string]any{"secretName": secret, "dnsNames": dns},
		})
	}
	issuer := func(name, server string) *unstructured.Unstructured {
		spec := map[string]any{"selfSigned": map[string]any{}}
		if server != "" {
			spec = map[string]any{"acme": map[string]any{"server": server}}
		}
		return unstructuredObj("cert-manager.io/v1", "ClusterIssuer", "", name, map[string]any{"spec": spec})
	}
	newClients := func() *Clients {
		return &Clients{Dynamic: dynamicfake.NewSimpleDynamicClient(runtime.NewScheme(),
			cr("failed", condition("Ready", "False")),
			cr("ready", condition("Ready", "True")),
			cr("approved-only", condition("Approved", "True")),
			cr("failed-after-other", condition("Approved", "True"), condition("Ready", "False")),
			cr("no-status"),
			cert("zeta", "tls-a", "a.example.test", "b.example.test"),
			cert("alpha", "tls-a"),
			cert("other", "tls-b"),
			issuer("le", " https://acme.example.test/dir "),
			issuer("ss", ""),
		)}
	}
	t.Run("failed certificate requests", func(t *testing.T) {
		got, err := ListFailedCertificateRequestNames(ctx, newClients(), "ns")
		if err != nil {
			t.Fatal(err)
		}
		seen := map[string]bool{}
		for _, n := range got {
			seen[n] = true
		}
		if len(got) != 2 || !seen["failed"] || !seen["failed-after-other"] {
			t.Fatalf("failed = %v, want failed and failed-after-other", got)
		}
	})
	t.Run("list error is swallowed to nil", func(t *testing.T) {
		c := newClients()
		c.Dynamic.(*dynamicfake.FakeDynamicClient).PrependReactor("list", "certificaterequests", func(clienttesting.Action) (bool, runtime.Object, error) {
			return true, nil, apiDenied("certificaterequests")
		})
		got, err := ListFailedCertificateRequestNames(ctx, c, "ns")
		if got != nil || err != nil {
			t.Fatalf("got (%v, %v), want (nil, nil)", got, err)
		}
	})
	t.Run("certificate owners sorted and filtered", func(t *testing.T) {
		got, err := CertificateOwnersForSecret(ctx, newClients(), "ns", "tls-a")
		if err != nil || !reflect.DeepEqual(got, []string{"alpha", "zeta"}) {
			t.Fatalf("got (%v, %v)", got, err)
		}
		none, err := CertificateOwnersForSecret(ctx, newClients(), "ns", "unowned")
		if err != nil || len(none) != 0 {
			t.Fatalf("got (%v, %v)", none, err)
		}
	})
	t.Run("certificate owners propagates list error", func(t *testing.T) {
		c := newClients()
		c.Dynamic.(*dynamicfake.FakeDynamicClient).PrependReactor("list", "certificates", func(clienttesting.Action) (bool, runtime.Object, error) { return true, nil, apiDenied("certificates") })
		if _, err := CertificateOwnersForSecret(ctx, c, "ns", "tls-a"); !apierrors.IsForbidden(err) {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("clusterissuer ACME detection", func(t *testing.T) {
		for name, want := range map[string]bool{"le": true, "ss": false} {
			got, err := ClusterIssuerUsesACME(ctx, newClients(), name)
			if err != nil || got != want {
				t.Fatalf("%s: got (%v, %v), want %v", name, got, err, want)
			}
		}
		if _, err := ClusterIssuerUsesACME(ctx, newClients(), "absent"); !apierrors.IsNotFound(err) {
			t.Fatalf("missing issuer err = %v", err)
		}
	})
	t.Run("certificate DNS names", func(t *testing.T) {
		got, err := GetCertificateDNSNames(ctx, newClients(), "ns", "zeta")
		if err != nil || !reflect.DeepEqual(got, []string{"a.example.test", "b.example.test"}) {
			t.Fatalf("got (%v, %v)", got, err)
		}
		missing, err := GetCertificateDNSNames(ctx, newClients(), "ns", "absent")
		if missing != nil || err != nil {
			t.Fatalf("absent cert must be (nil, nil), got (%v, %v)", missing, err)
		}
	})
	t.Run("existence checks", func(t *testing.T) {
		c := newClients()
		if err := CheckClusterIssuer(ctx, c, "le"); err != nil {
			t.Fatal(err)
		}
		if err := CheckClusterIssuer(ctx, c, "absent"); !apierrors.IsNotFound(err) {
			t.Fatalf("err = %v", err)
		}
		if err := CheckCertificate(ctx, c, "ns", "zeta"); err != nil {
			t.Fatal(err)
		}
		if err := CheckCertificate(ctx, c, "ns", "absent"); !apierrors.IsNotFound(err) {
			t.Fatalf("err = %v", err)
		}
		if err := CheckCRDExists(ctx, c, "absent.example.com"); !apierrors.IsNotFound(err) {
			t.Fatalf("err = %v", err)
		}
	})
}

func TestWaitHelpersTimeoutAndErrorPaths(t *testing.T) {
	ctx := context.Background()
	short := 20 * time.Millisecond
	one := int32(1)
	failGet := func(resource string, cs *kubernetesfake.Clientset, err error) {
		cs.PrependReactor("get", resource, func(clienttesting.Action) (bool, runtime.Object, error) { return true, nil, err })
	}
	t.Run("deployment absent times out", func(t *testing.T) {
		c := &Clients{Clientset: kubernetesfake.NewSimpleClientset()}
		if err := WaitForDeploymentAvailable(ctx, c, "ns", "d", short); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("deployment with no available replicas times out and with one succeeds", func(t *testing.T) {
		cs := kubernetesfake.NewSimpleClientset(&appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: "d", Namespace: "ns"}})
		if err := WaitForDeploymentAvailable(ctx, &Clients{Clientset: cs}, "ns", "d", short); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("err = %v", err)
		}
		cs = kubernetesfake.NewSimpleClientset(&appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: "d", Namespace: "ns"}, Status: appsv1.DeploymentStatus{AvailableReplicas: 1}})
		if err := WaitForDeploymentAvailable(ctx, &Clients{Clientset: cs}, "ns", "d", short); err != nil {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("permanent API error stops the deployment wait immediately", func(t *testing.T) {
		cs := kubernetesfake.NewSimpleClientset()
		failGet("deployments", cs, apiDenied("deployments"))
		if err := WaitForDeploymentAvailable(ctx, &Clients{Clientset: cs}, "ns", "d", time.Minute); !apierrors.IsForbidden(err) {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("rollout fails fast on ProgressDeadlineExceeded", func(t *testing.T) {
		cs := kubernetesfake.NewSimpleClientset(&appsv1.Deployment{
			ObjectMeta: metav1.ObjectMeta{Name: "d", Namespace: "ns"},
			Status: appsv1.DeploymentStatus{Conditions: []appsv1.DeploymentCondition{{
				Type: appsv1.DeploymentProgressing, Status: corev1.ConditionFalse, Reason: "ProgressDeadlineExceeded"}}},
		})
		err := WaitForDeploymentRolledOut(ctx, &Clients{Clientset: cs}, "ns", "d", time.Minute)
		if err == nil || errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("err = %v, want immediate progress deadline error", err)
		}
	})
	t.Run("rollout waits for old replicas to drain", func(t *testing.T) {
		cs := kubernetesfake.NewSimpleClientset(&appsv1.Deployment{
			ObjectMeta: metav1.ObjectMeta{Name: "d", Namespace: "ns", Generation: 1},
			Spec:       appsv1.DeploymentSpec{Replicas: &one},
			Status:     appsv1.DeploymentStatus{ObservedGeneration: 1, Replicas: 2, UpdatedReplicas: 1, AvailableReplicas: 1},
		})
		if err := WaitForDeploymentRolledOut(ctx, &Clients{Clientset: cs}, "ns", "d", short); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("rollout waits for observed generation", func(t *testing.T) {
		cs := kubernetesfake.NewSimpleClientset(&appsv1.Deployment{
			ObjectMeta: metav1.ObjectMeta{Name: "d", Namespace: "ns", Generation: 3},
			Status:     appsv1.DeploymentStatus{ObservedGeneration: 2, Replicas: 1, UpdatedReplicas: 1, AvailableReplicas: 1},
		})
		if err := WaitForDeploymentRolledOut(ctx, &Clients{Clientset: cs}, "ns", "d", short); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("statefulset ready vs not ready vs error", func(t *testing.T) {
		ready := &appsv1.StatefulSet{ObjectMeta: metav1.ObjectMeta{Name: "s", Namespace: "ns", Generation: 1}, Spec: appsv1.StatefulSetSpec{Replicas: &one}, Status: appsv1.StatefulSetStatus{ReadyReplicas: 1, UpdatedReplicas: 1, ObservedGeneration: 1}}
		if err := WaitForStatefulSetReady(ctx, &Clients{Clientset: kubernetesfake.NewSimpleClientset(ready)}, "ns", "s", short); err != nil {
			t.Fatalf("ready: %v", err)
		}
		notReady := ready.DeepCopy()
		notReady.Status.ReadyReplicas = 0
		if err := WaitForStatefulSetReady(ctx, &Clients{Clientset: kubernetesfake.NewSimpleClientset(notReady)}, "ns", "s", short); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("not ready: %v", err)
		}
		cs := kubernetesfake.NewSimpleClientset()
		failGet("statefulsets", cs, apiDenied("statefulsets"))
		if err := WaitForStatefulSetReady(ctx, &Clients{Clientset: cs}, "ns", "s", time.Minute); !apierrors.IsForbidden(err) {
			t.Fatalf("error: %v", err)
		}
	})
	t.Run("daemonset with zero desired is not ready", func(t *testing.T) {
		ds := &appsv1.DaemonSet{ObjectMeta: metav1.ObjectMeta{Name: "d", Namespace: "ns"}}
		if err := WaitForDaemonSetReady(ctx, &Clients{Clientset: kubernetesfake.NewSimpleClientset(ds)}, "ns", "d", short); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("err = %v", err)
		}
		cs := kubernetesfake.NewSimpleClientset()
		failGet("daemonsets", cs, apiDenied("daemonsets"))
		if err := WaitForDaemonSetReady(ctx, &Clients{Clientset: cs}, "ns", "d", time.Minute); !apierrors.IsForbidden(err) {
			t.Fatalf("error: %v", err)
		}
	})
	t.Run("unsupported workload kind", func(t *testing.T) {
		err := WaitForWorkloadRollout(ctx, &Clients{Clientset: kubernetesfake.NewSimpleClientset()}, "ns", "cronjob", "x", short)
		if err == nil || errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("job complete failed and pending", func(t *testing.T) {
		job := func(name string, typ batchv1.JobConditionType) *batchv1.Job {
			return &batchv1.Job{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "ns"}, Status: batchv1.JobStatus{Conditions: []batchv1.JobCondition{{Type: typ, Status: corev1.ConditionTrue}}}}
		}
		c := &Clients{Clientset: kubernetesfake.NewSimpleClientset(job("ok", batchv1.JobComplete), job("bad", batchv1.JobFailed), &batchv1.Job{ObjectMeta: metav1.ObjectMeta{Name: "pending", Namespace: "ns"}})}
		if err := WaitForJobComplete(ctx, c, "ns", "ok", short); err != nil {
			t.Fatalf("complete: %v", err)
		}
		if err := WaitForJobComplete(ctx, c, "ns", "bad", time.Minute); err == nil || errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("failed job err = %v", err)
		}
		if err := WaitForJobComplete(ctx, c, "ns", "pending", short); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("pending: %v", err)
		}
	})
	t.Run("certificate not ready times out", func(t *testing.T) {
		c := &Clients{Dynamic: dynamicfake.NewSimpleDynamicClient(runtime.NewScheme(),
			unstructuredObj("cert-manager.io/v1", "Certificate", "ns", "c", map[string]any{"status": map[string]any{"conditions": []any{map[string]any{"type": "Ready", "status": "False"}}}}))}
		if err := WaitForCertificateReady(ctx, c, "ns", "c", short); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("err = %v", err)
		}
	})
}

func TestListDeploymentNamespacesByName(t *testing.T) {
	d := func(ns, name string) *appsv1.Deployment {
		return &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns}}
	}
	c := &Clients{Clientset: kubernetesfake.NewSimpleClientset(d("z", "api"), d("a", "api"), d("m", "other"))}
	got, err := ListDeploymentNamespacesByName(context.Background(), c, "api")
	if err != nil || !reflect.DeepEqual(got, []string{"a", "z"}) {
		t.Fatalf("got (%v, %v)", got, err)
	}
}
