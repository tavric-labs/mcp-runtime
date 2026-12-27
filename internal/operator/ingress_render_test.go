package operator

import (
	"context"
	"testing"

	"github.com/google/go-cmp/cmp"
	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	mcpv1alpha1 "mcp-runtime/api/v1alpha1"
)

func TestNormalizeIngressPath(t *testing.T) {
	tests := []struct {
		name  string
		input string
		want  string
	}{
		{name: "empty", input: "", want: "/"},
		{name: "whitespace only", input: "  \t", want: "/"},
		{name: "root", input: "/", want: "/"},
		{name: "root with whitespace", input: " / ", want: "/"},
		{name: "missing leading slash", input: "team/demo/mcp", want: "/team/demo/mcp"},
		{name: "already absolute", input: "/team/demo/mcp", want: "/team/demo/mcp"},
		{name: "surrounding whitespace is trimmed", input: "  /team/demo/mcp\n", want: "/team/demo/mcp"},
		{name: "trailing slash is preserved", input: "/team/demo/", want: "/team/demo/"},
		{name: "double leading slash is preserved", input: "//team", want: "//team"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := normalizeIngressPath(tc.input); got != tc.want {
				t.Fatalf("normalizeIngressPath(%q) = %q; want %q", tc.input, got, tc.want)
			}
		})
	}
}

func TestBuildIngressAnnotationsByIngressClass(t *testing.T) {
	tests := []struct {
		name       string
		reconciler MCPServerReconciler
		class      string
		user       map[string]string
		want       map[string]string
	}{
		{
			name: "default class is traefik with web entrypoint",
			want: map[string]string{"traefik.ingress.kubernetes.io/router.entrypoints": "web"},
		},
		{
			name:       "traefik uses configured default entrypoints",
			reconciler: MCPServerReconciler{DefaultIngressEntryPoints: " websecure "},
			class:      "traefik",
			want:       map[string]string{"traefik.ingress.kubernetes.io/router.entrypoints": "websecure"},
		},
		{
			name:       "blank configured entrypoints fall back to web",
			reconciler: MCPServerReconciler{DefaultIngressEntryPoints: "   "},
			class:      "traefik",
			want:       map[string]string{"traefik.ingress.kubernetes.io/router.entrypoints": "web"},
		},
		{
			name:       "traefik default TLS adds router.tls",
			reconciler: MCPServerReconciler{DefaultIngressTLS: true, DefaultIngressEntryPoints: "websecure"},
			class:      "traefik",
			want: map[string]string{
				"traefik.ingress.kubernetes.io/router.entrypoints": "websecure",
				"traefik.ingress.kubernetes.io/router.tls":         "true",
			},
		},
		{
			name:       "user entrypoints and tls override operator defaults",
			reconciler: MCPServerReconciler{DefaultIngressTLS: true, DefaultIngressEntryPoints: "websecure"},
			class:      "traefik",
			user: map[string]string{
				"traefik.ingress.kubernetes.io/router.entrypoints": "internal",
				"traefik.ingress.kubernetes.io/router.tls":         "false",
			},
			want: map[string]string{
				"traefik.ingress.kubernetes.io/router.entrypoints": "internal",
				"traefik.ingress.kubernetes.io/router.tls":         "false",
			},
		},
		{
			name:  "traefik keeps unrelated user annotations",
			class: "traefik",
			user:  map[string]string{"example.org/owner": "team-a"},
			want: map[string]string{
				"example.org/owner": "team-a",
				"traefik.ingress.kubernetes.io/router.entrypoints": "web",
			},
		},
		{
			name:  "nginx disables ssl redirect",
			class: "nginx",
			want:  map[string]string{"nginx.ingress.kubernetes.io/ssl-redirect": "false"},
		},
		{
			name:       "nginx ignores traefik defaults",
			reconciler: MCPServerReconciler{DefaultIngressTLS: true, DefaultIngressEntryPoints: "websecure"},
			class:      "nginx",
			want:       map[string]string{"nginx.ingress.kubernetes.io/ssl-redirect": "false"},
		},
		{
			name:  "nginx user ssl-redirect wins",
			class: "nginx",
			user:  map[string]string{"nginx.ingress.kubernetes.io/ssl-redirect": "true"},
			want:  map[string]string{"nginx.ingress.kubernetes.io/ssl-redirect": "true"},
		},
		{
			name:  "istio sets the ingress class annotation",
			class: "istio",
			want:  map[string]string{"kubernetes.io/ingress.class": "istio"},
		},
		{
			name:  "istio user class annotation wins",
			class: "istio",
			user:  map[string]string{"kubernetes.io/ingress.class": "custom"},
			want:  map[string]string{"kubernetes.io/ingress.class": "custom"},
		},
		{
			name:  "unknown class gets generic rewrite-target",
			class: "haproxy",
			want:  map[string]string{"ingress.kubernetes.io/rewrite-target": "/"},
		},
		{
			name:  "unknown class user rewrite-target wins",
			class: "haproxy",
			user:  map[string]string{"ingress.kubernetes.io/rewrite-target": "/v1"},
			want:  map[string]string{"ingress.kubernetes.io/rewrite-target": "/v1"},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			server := newStatusTestServer()
			server.Spec.IngressClass = tc.class
			server.Spec.IngressAnnotations = tc.user
			got := tc.reconciler.buildIngressAnnotations(server)
			if diff := cmp.Diff(tc.want, got); diff != "" {
				t.Fatalf("annotations mismatch (-want +got):\n%s", diff)
			}
		})
	}

	t.Run("user annotation map is not mutated", func(t *testing.T) {
		user := map[string]string{"example.org/owner": "team-a"}
		server := newStatusTestServer()
		server.Spec.IngressAnnotations = user
		(&MCPServerReconciler{}).buildIngressAnnotations(server)
		if len(user) != 1 {
			t.Fatalf("spec annotations mutated: %v", user)
		}
	})
}

func newIngressTestServer() *mcpv1alpha1.MCPServer {
	return &mcpv1alpha1.MCPServer{
		ObjectMeta: metav1.ObjectMeta{Name: "demo", Namespace: "team", UID: "uid-demo"},
		Spec: mcpv1alpha1.MCPServerSpec{
			Image:       "registry.example.com/demo:1",
			Port:        8081,
			ServicePort: 8088,
			IngressHost: "mcp.example.com",
			IngressPath: "team/demo/mcp",
		},
	}
}

func reconcileIngressForTest(t *testing.T, server *mcpv1alpha1.MCPServer, existing ...client.Object) (*MCPServerReconciler, client.Client) {
	t.Helper()
	scheme := traefikScheme(t)
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(append([]client.Object{server.DeepCopy()}, existing...)...).Build()
	r := &MCPServerReconciler{Client: c, Scheme: scheme}
	if err := r.reconcileIngress(context.Background(), server); err != nil {
		t.Fatalf("reconcileIngress: %v", err)
	}
	return r, c
}

func getIngress(t *testing.T, c client.Client) *networkingv1.Ingress {
	t.Helper()
	ingress := &networkingv1.Ingress{}
	if err := c.Get(context.Background(), types.NamespacedName{Name: "demo", Namespace: "team"}, ingress); err != nil {
		t.Fatalf("get Ingress: %v", err)
	}
	return ingress
}

func TestReconcileIngressCreatesRouteToServiceBackend(t *testing.T) {
	server := newIngressTestServer()
	server.Spec.IngressAnnotations = map[string]string{"example.org/owner": "team-a"}
	_, c := reconcileIngressForTest(t, server)

	ingress := getIngress(t, c)
	if ingress.Spec.IngressClassName == nil || *ingress.Spec.IngressClassName != "traefik" {
		t.Errorf("ingressClassName = %v; want traefik", ingress.Spec.IngressClassName)
	}
	if len(ingress.Spec.Rules) != 1 {
		t.Fatalf("rules = %d; want 1", len(ingress.Spec.Rules))
	}
	rule := ingress.Spec.Rules[0]
	if rule.Host != "mcp.example.com" {
		t.Errorf("host = %q; want mcp.example.com", rule.Host)
	}
	if len(rule.HTTP.Paths) != 1 {
		t.Fatalf("paths = %d; want 1", len(rule.HTTP.Paths))
	}
	p := rule.HTTP.Paths[0]
	if p.Path != "/team/demo/mcp" {
		t.Errorf("path = %q; want normalized /team/demo/mcp", p.Path)
	}
	if p.PathType == nil || *p.PathType != networkingv1.PathTypePrefix {
		t.Errorf("pathType = %v; want Prefix", p.PathType)
	}
	if p.Backend.Service == nil || p.Backend.Service.Name != "demo" || p.Backend.Service.Port.Number != 8088 {
		t.Errorf("backend = %+v; want service demo port 8088", p.Backend.Service)
	}
	if ingress.Annotations["example.org/owner"] != "team-a" || ingress.Annotations["traefik.ingress.kubernetes.io/router.entrypoints"] != "web" {
		t.Errorf("annotations = %v; want user annotation plus traefik entrypoints", ingress.Annotations)
	}
	if len(ingress.OwnerReferences) != 1 || ingress.OwnerReferences[0].Name != "demo" || ingress.OwnerReferences[0].Kind != "MCPServer" {
		t.Errorf("ownerReferences = %+v; want controller reference to MCPServer demo", ingress.OwnerReferences)
	}
}

func TestReconcileIngressUpdatesExistingIngressToDesiredState(t *testing.T) {
	server := newIngressTestServer()
	r, c := reconcileIngressForTest(t, server)

	changed := server.DeepCopy()
	changed.Spec.IngressHost = "other.example.com"
	changed.Spec.IngressPath = "/moved"
	changed.Spec.IngressClass = "nginx"
	if err := r.reconcileIngress(context.Background(), changed); err != nil {
		t.Fatalf("reconcileIngress: %v", err)
	}

	ingress := getIngress(t, c)
	if got := ingress.Spec.Rules[0].Host; got != "other.example.com" {
		t.Errorf("host = %q; want other.example.com", got)
	}
	if got := ingress.Spec.Rules[0].HTTP.Paths[0].Path; got != "/moved" {
		t.Errorf("path = %q; want /moved", got)
	}
	if ingress.Spec.IngressClassName == nil || *ingress.Spec.IngressClassName != "nginx" {
		t.Errorf("ingressClassName = %v; want nginx", ingress.Spec.IngressClassName)
	}
	if _, stale := ingress.Annotations["traefik.ingress.kubernetes.io/router.entrypoints"]; stale {
		t.Errorf("stale traefik annotation survived a class change: %v", ingress.Annotations)
	}
	if ingress.Annotations["nginx.ingress.kubernetes.io/ssl-redirect"] != "false" {
		t.Errorf("annotations = %v; want nginx ssl-redirect=false", ingress.Annotations)
	}
}

func TestReconcileIngressRoutesOAuthMetadataToSameBackend(t *testing.T) {
	server := newIngressTestServer()
	server.Spec.Auth = &mcpv1alpha1.AuthConfig{}
	_, c := reconcileIngressForTest(t, server)

	paths := getIngress(t, c).Spec.Rules[0].HTTP.Paths
	if len(paths) != 2 {
		t.Fatalf("paths = %d; want server path plus metadata path", len(paths))
	}
	if paths[0].Path != "/team/demo/mcp" || paths[1].Path != "/.well-known/oauth-protected-resource/team/demo/mcp" {
		t.Errorf("paths = %q, %q; want server path then its own metadata path", paths[0].Path, paths[1].Path)
	}
	for _, p := range paths {
		if p.Backend.Service == nil || p.Backend.Service.Name != "demo" || p.Backend.Service.Port.Number != 8088 {
			t.Errorf("path %q backend = %+v; want service demo port 8088", p.Path, p.Backend.Service)
		}
	}
}

func TestReconcileIngressWithoutHostMatchesAnyHost(t *testing.T) {
	server := newIngressTestServer()
	server.Spec.IngressHost = "  "
	_, c := reconcileIngressForTest(t, server)
	if got := getIngress(t, c).Spec.Rules[0].Host; got != "" {
		t.Fatalf("host = %q; want empty so the ingress matches any host", got)
	}
}
