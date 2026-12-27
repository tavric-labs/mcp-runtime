package runtimeapi

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

func TestAdapterPreflightRejectsConfigurationAndActualRouteFailuresBeforeSessionCreation(t *testing.T) {
	for _, scenario := range []struct{ name, reason string }{
		{"missing issuer", "issuer is not configured"},
		{"missing trust domain", "trust domain is not configured"},
		{"operator drift", "configuration differs"},
		{"issuer not Ready", "issuer is not Ready"},
		{"plain route", "no TLS configuration"},
		{"wrong TLSOption", "does not request and verify"},
		{"old route owner", "current MCP server"},
		{"stale server readiness", "route is not Ready"},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			fx := newAdapterTestFixture(t, adapterTestGrant())
			dyn := fx.server.k8sClients.Dynamic
			update := func(gvr schema.GroupVersionResource, namespace, name string, mutate func(*unstructured.Unstructured)) {
				resource := dyn.Resource(gvr).Namespace(namespace)
				object, err := resource.Get(t.Context(), name, metav1.GetOptions{})
				if err != nil {
					t.Fatal(err)
				}
				mutate(object)
				if _, err := resource.Update(t.Context(), object, metav1.UpdateOptions{}); err != nil {
					t.Fatal(err)
				}
			}
			switch scenario.name {
			case "missing issuer":
				t.Setenv("MCP_MTLS_CLUSTER_ISSUER", "")
			case "missing trust domain":
				t.Setenv("MCP_TRUST_DOMAIN", "")
			case "operator drift":
				t.Setenv("MCP_TRUST_DOMAIN", "different.example")
			case "issuer not Ready":
				update(clusterIssuerGVR, "", "mcp-runtime-ca", func(obj *unstructured.Unstructured) {
					_ = unstructured.SetNestedSlice(obj.Object, []any{map[string]any{"type": "Ready", "status": "False"}}, "status", "conditions")
				})
			case "plain route":
				update(schema.GroupVersionResource{Group: "traefik.io", Version: "v1alpha1", Resource: "ingressroutes"}, "mcp-team-acme", "demo", func(obj *unstructured.Unstructured) { unstructured.RemoveNestedField(obj.Object, "spec", "tls") })
			case "wrong TLSOption":
				option := &unstructured.Unstructured{Object: map[string]any{"apiVersion": "traefik.io/v1alpha1", "kind": "TLSOption", "metadata": map[string]any{"name": "no-client-auth", "namespace": "mcp-team-acme"}, "spec": map[string]any{"clientAuth": map[string]any{"clientAuthType": "NoClientCert"}}}}
				if _, err := dyn.Resource(schema.GroupVersionResource{Group: "traefik.io", Version: "v1alpha1", Resource: "tlsoptions"}).Namespace("mcp-team-acme").Create(t.Context(), option, metav1.CreateOptions{}); err != nil {
					t.Fatal(err)
				}
				update(schema.GroupVersionResource{Group: "traefik.io", Version: "v1alpha1", Resource: "ingressroutes"}, "mcp-team-acme", "demo", func(obj *unstructured.Unstructured) {
					_ = unstructured.SetNestedField(obj.Object, "no-client-auth", "spec", "tls", "options", "name")
				})
			case "old route owner":
				update(schema.GroupVersionResource{Group: "traefik.io", Version: "v1alpha1", Resource: "ingressroutes"}, "mcp-team-acme", "demo", func(obj *unstructured.Unstructured) {
					owners := obj.GetOwnerReferences()
					owners[0].UID = "old-server"
					obj.SetOwnerReferences(owners)
				})
			case "stale server readiness":
				update(adapterMCPServerGVR, "mcp-team-acme", "demo", func(obj *unstructured.Unstructured) {
					obj.SetGeneration(2)
					_ = unstructured.SetNestedSlice(obj.Object, []any{map[string]any{"type": "IngressReady", "status": "True", "observedGeneration": int64(1)}}, "status", "conditions")
				})
			}
			req := adapterRequest(t, adapterSessionRequest{ServerName: "demo", Namespace: "mcp-team-acme", AgentID: "agt_01arz3ndektsv4rrffq69g5fav"})
			req = req.WithContext(withPrincipal(req.Context(), fx.principal))
			out := httptest.NewRecorder()
			fx.server.Access().HandleAdapterSession(out, req)
			if out.Code != http.StatusServiceUnavailable || !strings.Contains(out.Body.String(), scenario.reason) {
				t.Fatalf("status=%d body=%s", out.Code, out.Body.String())
			}
			sessions, err := fx.server.accessMgr.ListSessions(t.Context(), "mcp-team-acme")
			if err != nil || len(sessions.Items) != 0 {
				t.Fatalf("orphan sessions=%v err=%v", sessions, err)
			}
		})
	}
}

func TestAdapterPreflightUsesOperatorChoiceWithoutRuntimeFlagMigration(t *testing.T) {
	fx := newAdapterTestFixture(t, adapterTestGrant())
	t.Setenv("MCP_ADAPTER_CERTIFICATES", "")
	state := fx.server.Access().adapterCertificateReadiness(t.Context(), "mcp-team-acme", "demo")
	if !state.Ready || !state.AdapterCertificates {
		t.Fatalf("state=%+v", state)
	}
}

// With the central gateway on, the operator replaces the per-server
// IngressRoute with one labelled route in the platform namespace.
func TestAdapterPreflightValidatesCentralRoute(t *testing.T) {
	routeGVR := schema.GroupVersionResource{Group: "traefik.io", Version: "v1alpha1", Resource: "ingressroutes"}
	optionGVR := schema.GroupVersionResource{Group: "traefik.io", Version: "v1alpha1", Resource: "tlsoptions"}
	const routeName = "mcp-route-mcp-team-acme-demo-ec4dcb49"
	centralRoute := func() *unstructured.Unstructured {
		rule := map[string]any{
			"kind": "Rule", "match": "PathPrefix(`/demo/mcp`)",
			"middlewares": []any{map[string]any{"name": "mcp-central-spiffe-identity"}},
			"services":    []any{map[string]any{"name": "mcp-central-gateway", "port": int64(8092), "scheme": "https", "serversTransport": "mcp-central-gateway"}},
		}
		return &unstructured.Unstructured{Object: map[string]any{
			"apiVersion": "traefik.io/v1alpha1", "kind": "IngressRoute",
			"metadata": map[string]any{"name": routeName, "namespace": "mcp-platform", "labels": map[string]any{
				"mcpruntime.org/central-route":    "true",
				"mcpruntime.org/server-name":      "demo",
				"mcpruntime.org/server-namespace": "mcp-team-acme",
				"mcpruntime.org/server-uid":       "server-uid",
			}},
			"spec": map[string]any{
				"routes": []any{rule},
				"tls":    map[string]any{"options": map[string]any{"name": "mcp-central-gateway-mtls", "namespace": "mcp-platform"}},
			},
		}}
	}
	centralOption := func(secret string) *unstructured.Unstructured {
		return &unstructured.Unstructured{Object: map[string]any{
			"apiVersion": "traefik.io/v1alpha1", "kind": "TLSOption",
			"metadata": map[string]any{"name": "mcp-central-gateway-mtls", "namespace": "mcp-platform"},
			"spec":     map[string]any{"clientAuth": map[string]any{"clientAuthType": "VerifyClientCertIfGiven", "secretNames": []any{secret}}},
		}}
	}
	for _, scenario := range []struct {
		name, reason string
		keepDirect   bool
		option       string
		mutate       func(*unstructured.Unstructured)
	}{
		{name: "central route replaces the per-server route"},
		{name: "central route wins while the per-server route still exists", keepDirect: true},
		{name: "route of a deleted server with the same name", reason: "different MCP server UID", keepDirect: true, mutate: func(route *unstructured.Unstructured) {
			labels := route.GetLabels()
			labels["mcpruntime.org/server-uid"] = "old-server"
			route.SetLabels(labels)
		}},
		{name: "unlabelled object under the central route name", reason: "not labelled as the central route", mutate: func(route *unstructured.Unstructured) {
			labels := route.GetLabels()
			delete(labels, "mcpruntime.org/central-route")
			route.SetLabels(labels)
		}},
		{name: "backend is not the central gateway", reason: "central gateway over mutual TLS", mutate: func(route *unstructured.Unstructured) {
			_ = unstructured.SetNestedSlice(route.Object, []any{map[string]any{"kind": "Rule", "match": "PathPrefix(`/demo/mcp`)", "services": []any{map[string]any{"name": "demo", "port": int64(80)}}}}, "spec", "routes")
		}},
		{name: "identity middleware missing", reason: "mcp-central-spiffe-identity", mutate: func(route *unstructured.Unstructured) {
			routes, _, _ := unstructured.NestedSlice(route.Object, "spec", "routes")
			delete(routes[0].(map[string]any), "middlewares")
			_ = unstructured.SetNestedSlice(route.Object, routes, "spec", "routes")
		}},
		{name: "plain central route", reason: "no TLS configuration", mutate: func(route *unstructured.Unstructured) {
			unstructured.RemoveNestedField(route.Object, "spec", "tls")
		}},
		{name: "TLSOption trusts another bundle", reason: "configured workload CA bundle", option: "demo-mtls-ca"},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			fx := newAdapterTestFixture(t, adapterTestGrant())
			dyn := fx.server.k8sClients.Dynamic
			if !scenario.keepDirect {
				if err := dyn.Resource(routeGVR).Namespace("mcp-team-acme").Delete(t.Context(), "demo", metav1.DeleteOptions{}); err != nil {
					t.Fatal(err)
				}
			}
			route := centralRoute()
			if scenario.mutate != nil {
				scenario.mutate(route)
			}
			if _, err := dyn.Resource(routeGVR).Namespace("mcp-platform").Create(t.Context(), route, metav1.CreateOptions{}); err != nil {
				t.Fatal(err)
			}
			secret := "mcp-central-gateway-traefik-client-mtls"
			if scenario.option != "" {
				secret = scenario.option
			}
			if _, err := dyn.Resource(optionGVR).Namespace("mcp-platform").Create(t.Context(), centralOption(secret), metav1.CreateOptions{}); err != nil {
				t.Fatal(err)
			}
			state := fx.server.Access().adapterCertificateReadiness(t.Context(), "mcp-team-acme", "demo")
			if scenario.reason == "" {
				if !state.Ready || !state.RouteReady || state.Reason != "" {
					t.Fatalf("state=%+v", state)
				}
				return
			}
			if state.Ready || state.RouteReady || !strings.Contains(state.Reason, scenario.reason) {
				t.Fatalf("state=%+v, want reason containing %q", state, scenario.reason)
			}
		})
	}
}

// With a platform-wide client-auth TLSOption the central route selects the
// default option, exactly as the per-server route does.
func TestAdapterPreflightCentralRouteUsesPlatformDefaultTLSOption(t *testing.T) {
	routeGVR := schema.GroupVersionResource{Group: "traefik.io", Version: "v1alpha1", Resource: "ingressroutes"}
	optionGVR := schema.GroupVersionResource{Group: "traefik.io", Version: "v1alpha1", Resource: "tlsoptions"}
	fx := newAdapterTestFixture(t, adapterTestGrant())
	dyn := fx.server.k8sClients.Dynamic
	if err := dyn.Resource(routeGVR).Namespace("mcp-team-acme").Delete(t.Context(), "demo", metav1.DeleteOptions{}); err != nil {
		t.Fatal(err)
	}
	route := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "traefik.io/v1alpha1", "kind": "IngressRoute",
		"metadata": map[string]any{"name": "mcp-route-mcp-team-acme-demo-ec4dcb49", "namespace": "mcp-platform", "labels": map[string]any{
			"mcpruntime.org/central-route": "true", "mcpruntime.org/server-name": "demo",
			"mcpruntime.org/server-namespace": "mcp-team-acme", "mcpruntime.org/server-uid": "server-uid",
		}},
		"spec": map[string]any{
			"routes": []any{map[string]any{
				"kind": "Rule", "match": "PathPrefix(`/demo/mcp`)",
				"middlewares": []any{map[string]any{"name": "mcp-central-spiffe-identity"}},
				"services":    []any{map[string]any{"name": "mcp-central-gateway", "port": int64(8092), "scheme": "https", "serversTransport": "mcp-central-gateway"}},
			}},
			"tls": map[string]any{},
		},
	}}
	option := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "traefik.io/v1alpha1", "kind": "TLSOption",
		"metadata": map[string]any{"name": "default", "namespace": "traefik"},
		"spec":     map[string]any{"clientAuth": map[string]any{"clientAuthType": "VerifyClientCertIfGiven", "secretNames": []any{"mcp-adapter-client-ca"}}},
	}}
	if _, err := dyn.Resource(routeGVR).Namespace("mcp-platform").Create(t.Context(), route, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, err := dyn.Resource(optionGVR).Namespace("traefik").Create(t.Context(), option, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	if err := fx.server.Access().adapterRouteClientAuthReady(t.Context(), adapterTestServer(t, fx), "traefik"); err != nil {
		t.Fatal(err)
	}
}

func adapterTestServer(t *testing.T, fx adapterTestFixture) *unstructured.Unstructured {
	t.Helper()
	server, err := fx.server.k8sClients.Dynamic.Resource(adapterMCPServerGVR).Namespace("mcp-team-acme").Get(t.Context(), "demo", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	return server
}
