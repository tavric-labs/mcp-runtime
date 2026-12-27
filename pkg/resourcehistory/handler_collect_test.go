package resourcehistory

import (
	"context"
	"errors"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/prometheus/client_golang/prometheus"
	authv1 "k8s.io/api/authentication/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
	"k8s.io/client-go/rest"
	ktesting "k8s.io/client-go/testing"
)

func rhAllowedReview(client *fake.Clientset) {
	client.PrependReactor("create", "tokenreviews", func(ktesting.Action) (bool, runtime.Object, error) {
		return true, &authv1.TokenReview{Status: authv1.TokenReviewStatus{Authenticated: true, Audiences: []string{ScrapeAudience}, User: authv1.UserInfo{Username: "system:serviceaccount:mcp-observability:prometheus"}}}, nil
	})
}

func TestResourceScrapeHTTPGates(t *testing.T) {
	scrape := func(h *Handler, method, auth string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "/metrics", nil)
		if auth != "" {
			r.Header.Set("Authorization", auth)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	newClient := func() *fake.Clientset { c := fake.NewSimpleClientset(); rhAllowedReview(c); return c }
	collect := func(context.Context) *prometheus.Registry { return prometheus.NewRegistry() }
	tests := []struct {
		name   string
		h      func() *Handler
		method string
		auth   string
		want   int
	}{
		{"post is not allowed", func() *Handler { return &Handler{Client: newClient(), IsolatedTelemetry: true, collect: collect} }, "POST", "Bearer x", 405},
		{"missing authorization", func() *Handler { return &Handler{Client: newClient(), IsolatedTelemetry: true, collect: collect} }, "GET", "", 401},
		{"basic scheme", func() *Handler { return &Handler{Client: newClient(), IsolatedTelemetry: true, collect: collect} }, "GET", "Basic x", 401},
		{"empty bearer", func() *Handler { return &Handler{Client: newClient(), IsolatedTelemetry: true, collect: collect} }, "GET", "Bearer ", 401},
		{"oversized credential", func() *Handler { return &Handler{Client: newClient(), IsolatedTelemetry: true, collect: collect} }, "GET", "Bearer " + strings.Repeat("a", 16<<10+1), 401},
		{"nil client", func() *Handler { return &Handler{IsolatedTelemetry: true, collect: collect} }, "GET", "Bearer x", 401},
		{"review status error", func() *Handler {
			c := fake.NewSimpleClientset()
			c.PrependReactor("create", "tokenreviews", func(ktesting.Action) (bool, runtime.Object, error) {
				return true, &authv1.TokenReview{Status: authv1.TokenReviewStatus{Authenticated: true, Error: "partial", Audiences: []string{ScrapeAudience}, User: authv1.UserInfo{Username: "system:serviceaccount:mcp-observability:prometheus"}}}, nil
			})
			return &Handler{Client: c, PrometheusNamespace: "mcp-observability", IsolatedTelemetry: true, collect: collect}
		}, "GET", "Bearer x", 401},
		{"concurrent scrape rejected", func() *Handler {
			h := &Handler{Client: newClient(), PrometheusNamespace: "mcp-observability", IsolatedTelemetry: true, collect: collect}
			h.mu.Lock()
			return h
		}, "GET", "Bearer x", 503},
		{"authenticated", func() *Handler {
			return &Handler{Client: newClient(), PrometheusNamespace: "mcp-observability", IsolatedTelemetry: true, collect: collect}
		}, "GET", "Bearer x", 200},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			w := scrape(tc.h(), tc.method, tc.auth)
			if w.Code != tc.want {
				t.Fatalf("status=%d want %d", w.Code, tc.want)
			}
			if got := w.Header().Get("Cache-Control"); got != "no-store" {
				t.Fatalf("Cache-Control=%q", got)
			}
		})
	}

	t.Run("telemetry isolation not ready never collects", func(t *testing.T) {
		collected := false
		h := &Handler{Client: newClient(), PrometheusNamespace: "mcp-observability", collect: func(context.Context) *prometheus.Registry { collected = true; return prometheus.NewRegistry() }}
		w := scrape(h, "GET", "Bearer x")
		body := w.Body.String()
		if w.Code != 200 || collected || !strings.Contains(body, "mcp_resource_collection_success 0") || !strings.Contains(body, "mcp_resource_telemetry_isolation_ready 0") {
			t.Fatalf("status=%d collected=%v body=%s", w.Code, collected, body)
		}
	})
}

func rhCollectNode(name, uid, ip string) *corev1.Node { return rhEgressNode(name, uid, ip) }

func TestResourceCollectResources(t *testing.T) {
	summaryFor := func(node string) summary {
		var s summary
		s.Node.NodeName = node
		return s
	}
	trust := func(t *testing.T, targets ...Target) *corev1.ConfigMap {
		cm := rhEgressTrust(t, targets...)
		cm.Namespace = "mcp-platform"
		return cm
	}
	a := Target{Name: "a", UID: "ua", Address: "10.0.0.1"}
	b := Target{Name: "b", UID: "ub", Address: "10.0.0.2"}
	tests := []struct {
		name    string
		objs    func(*testing.T) []runtime.Object
		read    func(context.Context, Target) (summary, error)
		want    []string
		notWant []string
	}{
		{
			name:    "trust configmap missing",
			objs:    func(*testing.T) []runtime.Object { return nil },
			want:    []string{"mcp_resource_collection_success 0"},
			notWant: []string{"node_collection_success"},
		},
		{
			name: "invalid targets json",
			objs: func(*testing.T) []runtime.Object {
				return []runtime.Object{&corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: TrustConfigMap, Namespace: "mcp-platform"}, Data: map[string]string{"targets.json": "{"}}}
			},
			want:    []string{"mcp_resource_collection_success 0"},
			notWant: []string{"node_collection_success"},
		},
		{
			name: "zero nodes",
			objs: func(t *testing.T) []runtime.Object { return []runtime.Object{trust(t, a)} },
			want: []string{"mcp_resource_collection_success 0"},
		},
		{
			name: "all nodes healthy",
			objs: func(t *testing.T) []runtime.Object {
				return []runtime.Object{trust(t, a, b), rhCollectNode("a", "ua", "10.0.0.1"), rhCollectNode("b", "ub", "10.0.0.2")}
			},
			read: func(_ context.Context, target Target) (summary, error) { return summaryFor(target.Name), nil },
			want: []string{`mcp_resource_node_collection_success{node="a",node_uid="ua"} 1`, `mcp_resource_node_collection_success{node="b",node_uid="ub"} 1`, "mcp_resource_collection_success 1"},
		},
		{
			name: "one failing node fails collection but others still export",
			objs: func(t *testing.T) []runtime.Object {
				return []runtime.Object{trust(t, a, b), rhCollectNode("a", "ua", "10.0.0.1"), rhCollectNode("b", "ub", "10.0.0.2")}
			},
			read: func(_ context.Context, target Target) (summary, error) {
				if target.Name == "b" {
					return summary{}, errors.New("kubelet down")
				}
				return summaryFor("a"), nil
			},
			want: []string{`node_collection_success{node="a",node_uid="ua"} 1`, `node_collection_success{node="b",node_uid="ub"} 0`, "mcp_resource_collection_success 0"},
		},
		{
			name: "summary identity differs",
			objs: func(t *testing.T) []runtime.Object {
				return []runtime.Object{trust(t, a), rhCollectNode("a", "ua", "10.0.0.1")}
			},
			read: func(context.Context, Target) (summary, error) { return summaryFor("impostor"), nil },
			want: []string{`node_collection_success{node="a",node_uid="ua"} 0`, "mcp_resource_collection_success 0"},
		},
		{
			name: "uid drift never reads kubelet",
			objs: func(t *testing.T) []runtime.Object {
				return []runtime.Object{trust(t, a), rhCollectNode("a", "replaced", "10.0.0.1")}
			},
			read: func(context.Context, Target) (summary, error) { return summaryFor("a"), nil },
			want: []string{`node_collection_success{node="a",node_uid="replaced"} 0`, "mcp_resource_collection_success 0"},
		},
		{
			name: "address drift never reads kubelet",
			objs: func(t *testing.T) []runtime.Object {
				return []runtime.Object{trust(t, a), rhCollectNode("a", "ua", "10.9.9.9")}
			},
			read: func(context.Context, Target) (summary, error) { return summaryFor("a"), nil },
			want: []string{`node_collection_success{node="a",node_uid="ua"} 0`, "mcp_resource_collection_success 0"},
		},
		{
			name: "node not in trust",
			objs: func(t *testing.T) []runtime.Object {
				return []runtime.Object{trust(t, a), rhCollectNode("rogue", "ur", "10.0.0.7")}
			},
			read: func(context.Context, Target) (summary, error) { return summaryFor("rogue"), nil },
			want: []string{`node_collection_success{node="rogue",node_uid="ur"} 0`, "mcp_resource_collection_success 0"},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			h := &Handler{Client: fake.NewSimpleClientset(tc.objs(t)...), Namespace: "mcp-platform", readSummary: tc.read}
			text := registryText(t, h.collectResources(context.Background()))
			for _, want := range tc.want {
				if !strings.Contains(text, want) {
					t.Errorf("missing %q in\n%s", want, text)
				}
			}
			for _, not := range tc.notWant {
				if strings.Contains(text, not) {
					t.Errorf("unexpected %q in\n%s", not, text)
				}
			}
		})
	}

	t.Run("metadata failure fails collection while node metrics still export", func(t *testing.T) {
		client := fake.NewSimpleClientset(trust(t, a), rhCollectNode("a", "ua", "10.0.0.1"))
		client.PrependReactor("list", "pods", func(ktesting.Action) (bool, runtime.Object, error) { return true, nil, errors.New("boom") })
		h := &Handler{Client: client, Namespace: "mcp-platform", readSummary: func(context.Context, Target) (summary, error) { return summaryFor("a"), nil }}
		text := registryText(t, h.collectResources(context.Background()))
		if !strings.Contains(text, `node_collection_success{node="a",node_uid="ua"} 1`) || !strings.Contains(text, "mcp_resource_collection_success 0") {
			t.Fatal(text)
		}
	})

	t.Run("node list over 64 or continue fails closed", func(t *testing.T) {
		client := fake.NewSimpleClientset(trust(t, a))
		client.PrependReactor("list", "nodes", func(ktesting.Action) (bool, runtime.Object, error) {
			return true, &corev1.NodeList{ListMeta: metav1.ListMeta{Continue: "more"}, Items: []corev1.Node{*rhCollectNode("a", "ua", "10.0.0.1")}}, nil
		})
		h := &Handler{Client: client, Namespace: "mcp-platform", readSummary: func(context.Context, Target) (summary, error) { return summaryFor("a"), nil }}
		text := registryText(t, h.collectResources(context.Background()))
		if !strings.Contains(text, "mcp_resource_collection_success 0") || strings.Contains(text, "node_collection_success") {
			t.Fatal(text)
		}
	})
}

func TestResourceExportMetadata(t *testing.T) {
	pod := func(name string, phase corev1.PodPhase) *corev1.Pod {
		return &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "team", UID: "uid-" + "x"}, Spec: corev1.PodSpec{NodeName: "n"}, Status: corev1.PodStatus{Phase: phase, ContainerStatuses: []corev1.ContainerStatus{{Name: "app", RestartCount: 3}}}}
	}
	storage := func(q string) corev1.ResourceList {
		return corev1.ResourceList{corev1.ResourceStorage: resource.MustParse(q)}
	}
	t.Run("completed pods are skipped", func(t *testing.T) {
		h := Handler{Client: fake.NewSimpleClientset(pod("running", corev1.PodRunning), pod("done", corev1.PodSucceeded), pod("broken", corev1.PodFailed))}
		registry := prometheus.NewRegistry()
		if !h.exportMetadata(context.Background(), registry) {
			t.Fatal("export failed")
		}
		text := registryText(t, registry)
		if !strings.Contains(text, `pod="running"`) || strings.Contains(text, `pod="done"`) || strings.Contains(text, `pod="broken"`) {
			t.Fatal(text)
		}
		if !strings.Contains(text, `mcp_resource_container_restarts_total{container="app",namespace="team",pod="running",pod_uid="uid-x"} 3`) {
			t.Fatal(text)
		}
	})
	t.Run("pvc with only a request exports only the reservation", func(t *testing.T) {
		claim := &corev1.PersistentVolumeClaim{ObjectMeta: metav1.ObjectMeta{Name: "data", Namespace: "team"}, Spec: corev1.PersistentVolumeClaimSpec{Resources: corev1.VolumeResourceRequirements{Requests: storage("1Gi")}}}
		h := Handler{Client: fake.NewSimpleClientset(claim)}
		registry := prometheus.NewRegistry()
		if !h.exportMetadata(context.Background(), registry) {
			t.Fatal("export failed")
		}
		text := registryText(t, registry)
		if !strings.Contains(text, "mcp_resource_pvc_requested_bytes") || strings.Contains(text, "mcp_resource_pvc_capacity_bytes") {
			t.Fatal(text)
		}
	})
	for _, resourceName := range []string{"pods", "persistentvolumeclaims"} {
		t.Run(resourceName+" list error fails the export", func(t *testing.T) {
			client := fake.NewSimpleClientset()
			client.PrependReactor("list", resourceName, func(ktesting.Action) (bool, runtime.Object, error) { return true, nil, errors.New("boom") })
			h := Handler{Client: client}
			if h.exportMetadata(context.Background(), prometheus.NewRegistry()) {
				t.Fatal("list failure reported as success")
			}
		})
		t.Run(resourceName+" continue token fails the export", func(t *testing.T) {
			client := fake.NewSimpleClientset()
			client.PrependReactor("list", resourceName, func(ktesting.Action) (bool, runtime.Object, error) {
				if resourceName == "pods" {
					return true, &corev1.PodList{ListMeta: metav1.ListMeta{Continue: "more"}}, nil
				}
				return true, &corev1.PersistentVolumeClaimList{ListMeta: metav1.ListMeta{Continue: "more"}}, nil
			})
			h := Handler{Client: client}
			if h.exportMetadata(context.Background(), prometheus.NewRegistry()) {
				t.Fatal("truncated list reported as success")
			}
		})
	}
}

func TestResourceFetchSummaryCredentialGates(t *testing.T) {
	dir := t.TempDir()
	empty := filepath.Join(dir, "empty")
	if err := os.WriteFile(empty, []byte(" \n"), 0o600); err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name string
		cfg  *rest.Config
	}{
		{"no config", nil},
		{"token file unreadable", &rest.Config{BearerTokenFile: filepath.Join(dir, "missing")}},
		{"token file blank", &rest.Config{BearerTokenFile: empty}},
		{"no token at all", &rest.Config{}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			// Address 192.0.2.1 is TEST-NET; the credential gate must fail before any dial.
			_, err := (&Handler{Config: tc.cfg}).fetchSummary(context.Background(), Target{Address: "192.0.2.1"})
			if err == nil || err.Error() != "kubernetes credential unavailable" {
				t.Fatalf("err=%v", err)
			}
		})
	}
}
