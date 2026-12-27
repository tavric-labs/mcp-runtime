package operator

import (
	"testing"

	"github.com/google/go-cmp/cmp"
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
