package k8sclient

import (
	"context"
	"errors"
	"strings"
	"testing"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	discoveryfake "k8s.io/client-go/discovery/fake"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	clienttesting "k8s.io/client-go/testing"
)

var configMapGVR = schema.GroupVersionResource{Version: "v1", Resource: "configmaps"}

func TestApplyManifestYAMLNamespaceDefaulting(t *testing.T) {
	const cm = "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: demo\n"
	const cmNS = "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: demo\n  namespace: from-manifest\n"
	tests := []struct {
		name       string
		manifest   string
		namespace  string
		clientNS   string
		wantNS     string
		wantResult string
	}{
		{"argument wins over manifest", cmNS, "from-arg", "from-client", "from-arg", "configmap/demo created"},
		{"manifest wins over client namespace", cmNS, "", "from-client", "from-manifest", "configmap/demo created"},
		{"client namespace when nothing else", cm, "  ", "from-client", "from-client", "configmap/demo created"},
		{"falls back to default", cm, "", "", "default", "configmap/demo created"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			clients := newApplyTestClients()
			clients.Namespace = tc.clientNS
			results, err := ApplyManifestYAML(context.Background(), clients, []byte(tc.manifest), tc.namespace)
			if err != nil || len(results) != 1 {
				t.Fatalf("results=%v err=%v", results, err)
			}
			if results[0].Namespace != tc.wantNS || results[0].String() != tc.wantResult {
				t.Fatalf("result = %+v (%s), want ns %q", results[0], results[0], tc.wantNS)
			}
			if _, err := clients.Dynamic.Resource(configMapGVR).Namespace(tc.wantNS).Get(context.Background(), "demo", metav1.GetOptions{}); err != nil {
				t.Fatalf("object not stored in %s: %v", tc.wantNS, err)
			}
		})
	}
	t.Run("cluster scoped kind ignores namespace", func(t *testing.T) {
		clients := newApplyTestClients()
		results, err := ApplyManifestYAML(context.Background(), clients, []byte("apiVersion: v1\nkind: Namespace\nmetadata:\n  name: team-a\n"), "ignored")
		if err != nil || len(results) != 1 || results[0].Namespace != "" {
			t.Fatalf("results=%+v err=%v", results, err)
		}
		got, err := clients.Dynamic.Resource(schema.GroupVersionResource{Version: "v1", Resource: "namespaces"}).Get(context.Background(), "team-a", metav1.GetOptions{})
		if err != nil || got.GetNamespace() != "" {
			t.Fatalf("namespace object = %v err=%v", got, err)
		}
	})
}

func TestApplyManifestYAMLDocumentHandling(t *testing.T) {
	t.Run("multi-document applies each in order and skips empty documents", func(t *testing.T) {
		clients := newApplyTestClients()
		manifest := "---\napiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: one\n---\n---\napiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: two\n---\n"
		results, err := ApplyManifestYAML(context.Background(), clients, []byte(manifest), "ns")
		if err != nil {
			t.Fatal(err)
		}
		if len(results) != 2 || results[0].Name != "one" || results[1].Name != "two" {
			t.Fatalf("results = %+v", results)
		}
	})
	t.Run("empty manifest applies nothing", func(t *testing.T) {
		results, err := ApplyManifestYAML(context.Background(), newApplyTestClients(), nil, "ns")
		if err != nil || len(results) != 0 {
			t.Fatalf("results=%v err=%v", results, err)
		}
	})
	t.Run("results before a failing document are returned", func(t *testing.T) {
		manifest := "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: ok\n---\napiVersion: v1\nkind: ConfigMap\nmetadata: {}\n"
		results, err := ApplyManifestYAML(context.Background(), newApplyTestClients(), []byte(manifest), "ns")
		if err == nil || !strings.Contains(err.Error(), "missing metadata.name") {
			t.Fatalf("err = %v", err)
		}
		if len(results) != 1 || results[0].Name != "ok" {
			t.Fatalf("partial results = %+v", results)
		}
	})
}

func TestApplyManifestYAMLRejectsInvalidInputs(t *testing.T) {
	tests := []struct {
		name     string
		clients  func() *Clients
		manifest string
		wantErr  string
	}{
		{"nil clients", func() *Clients { return nil }, "", "clients cannot be nil"},
		{"nil dynamic", func() *Clients { return &Clients{} }, "", "dynamic Kubernetes client cannot be nil"},
		{"nil discovery", func() *Clients {
			return &Clients{Dynamic: dynamicfake.NewSimpleDynamicClient(runtime.NewScheme())}
		}, "", "discovery client cannot be nil"},
		{"missing kind", func() *Clients { return newApplyTestClients() }, "apiVersion: v1\nmetadata:\n  name: x\n", "Object 'Kind' is missing"},
		{"missing name", func() *Clients { return newApplyTestClients() }, "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: \"  \"\n", "missing metadata.name"},
		{"unknown kind", func() *Clients { return newApplyTestClients() }, "apiVersion: v1\nkind: Widget\nmetadata:\n  name: x\n", "no matches for kind \"Widget\""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ApplyManifestYAML(context.Background(), tc.clients(), []byte(tc.manifest), "ns")
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("err = %v, want containing %q", err, tc.wantErr)
			}
		})
	}
}

func TestApplyManifestYAMLUpdateErrorPolicy(t *testing.T) {
	existingCM := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "v1", "kind": "ConfigMap",
		"metadata": map[string]any{"name": "demo", "namespace": "ns"},
		"data":     map[string]any{"k": "old"},
	}}
	const manifest = "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: demo\ndata:\n  k: new\n"
	invalid := func(kind string) error {
		return apierrors.NewInvalid(schema.GroupKind{Kind: kind}, "demo", nil)
	}
	tests := []struct {
		name       string
		updateErr  error
		wantErrIs  func(error) bool
		wantDelete bool
	}{
		{"immutable error on non-StatefulSet is returned, not recreated", invalid("ConfigMap"), apierrors.IsInvalid, false},
		{"forbidden update is returned", apierrors.NewForbidden(schema.GroupResource{Resource: "configmaps"}, "demo", errors.New("denied")), apierrors.IsForbidden, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			clients := newApplyTestClients(existingCM.DeepCopy())
			dyn := clients.Dynamic.(*dynamicfake.FakeDynamicClient)
			deleted := false
			dyn.PrependReactor("update", "configmaps", func(clienttesting.Action) (bool, runtime.Object, error) { return true, nil, tc.updateErr })
			dyn.PrependReactor("delete", "configmaps", func(clienttesting.Action) (bool, runtime.Object, error) { deleted = true; return false, nil, nil })
			results, err := ApplyManifestYAML(context.Background(), clients, []byte(manifest), "ns")
			if err == nil || !tc.wantErrIs(err) {
				t.Fatalf("err = %v", err)
			}
			if len(results) != 0 {
				t.Fatalf("results = %+v, want none", results)
			}
			if deleted != tc.wantDelete {
				t.Fatalf("deleted = %v, want %v", deleted, tc.wantDelete)
			}
			got, getErr := clients.Dynamic.Resource(configMapGVR).Namespace("ns").Get(context.Background(), "demo", metav1.GetOptions{})
			if getErr != nil {
				t.Fatalf("existing object must still exist: %v", getErr)
			}
			if v, _, _ := unstructured.NestedString(got.Object, "data", "k"); v != "old" {
				t.Fatalf("data.k = %q, want old", v)
			}
		})
	}
	t.Run("StatefulSet recreate fails when delete is refused", func(t *testing.T) {
		sts := &unstructured.Unstructured{Object: map[string]any{
			"apiVersion": "apps/v1", "kind": "StatefulSet",
			"metadata": map[string]any{"name": "kafka", "namespace": "ns"},
		}}
		clients := newApplyTestClientsWithApps(sts)
		dyn := clients.Dynamic.(*dynamicfake.FakeDynamicClient)
		dyn.PrependReactor("update", "statefulsets", func(clienttesting.Action) (bool, runtime.Object, error) { return true, nil, invalid("StatefulSet") })
		dyn.PrependReactor("delete", "statefulsets", func(clienttesting.Action) (bool, runtime.Object, error) {
			return true, nil, apierrors.NewForbidden(schema.GroupResource{Resource: "statefulsets"}, "kafka", errors.New("denied"))
		})
		_, err := ApplyManifestYAML(context.Background(), clients, []byte("apiVersion: apps/v1\nkind: StatefulSet\nmetadata:\n  name: kafka\n"), "ns")
		if err == nil || !strings.Contains(err.Error(), "for recreate") || !apierrors.IsForbidden(err) {
			t.Fatalf("err = %v", err)
		}
	})
}

func TestApplyManifestYAMLRegistryIngressGuard(t *testing.T) {
	// The base manifest carries the placeholder rule host; the live Ingress
	// already serves a public host via TLS. Applying would 404 the registry.
	const placeholder = `apiVersion: networking.k8s.io/v1
kind: Ingress
metadata:
  name: registry
  namespace: registry
spec:
  rules:
    - host: registry.local
`
	live := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "networking.k8s.io/v1", "kind": "Ingress",
		"metadata": map[string]any{"name": "registry", "namespace": "registry"},
		"spec": map[string]any{
			"rules": []any{map[string]any{"host": "registry.example.org"}},
			"tls":   []any{map[string]any{"hosts": []any{"registry.example.org"}}},
		},
	}}
	ingressGVR := schema.GroupVersionResource{Group: "networking.k8s.io", Version: "v1", Resource: "ingresses"}
	newClients := func(objs ...runtime.Object) *Clients {
		c := newApplyTestClients(objs...)
		c.Discovery.(*discoveryfake.FakeDiscovery).Resources = append(c.Discovery.(*discoveryfake.FakeDiscovery).Resources, &metav1.APIResourceList{
			GroupVersion: "networking.k8s.io/v1",
			APIResources: []metav1.APIResource{{Name: "ingresses", Namespaced: true, Kind: "Ingress", Verbs: []string{"get", "create", "update"}}},
		})
		return c
	}
	t.Run("placeholder host over live public TLS is refused and live object untouched", func(t *testing.T) {
		clients := newClients(live.DeepCopy())
		_, err := ApplyManifestYAML(context.Background(), clients, []byte(placeholder), "registry")
		if err == nil {
			t.Fatal("expected the downgrade guard to refuse the apply")
		}
		got, getErr := clients.Dynamic.Resource(ingressGVR).Namespace("registry").Get(context.Background(), "registry", metav1.GetOptions{})
		if getErr != nil {
			t.Fatal(getErr)
		}
		rules, _, _ := unstructured.NestedSlice(got.Object, "spec", "rules")
		if host := rules[0].(map[string]any)["host"]; host != "registry.example.org" {
			t.Fatalf("live rule host = %v, want unchanged", host)
		}
	})
	t.Run("placeholder host on a fresh install is allowed", func(t *testing.T) {
		clients := newClients()
		results, err := ApplyManifestYAML(context.Background(), clients, []byte(placeholder), "registry")
		if err != nil || len(results) != 1 || results[0].Action != "created" {
			t.Fatalf("results=%+v err=%v", results, err)
		}
	})
}
