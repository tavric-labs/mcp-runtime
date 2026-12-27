package proxy

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// The console's Grafana proxy is the browser-facing edge of the scoped Grafana
// boundary. Tenant route filtering itself lives in runtime-api; this table
// pins what this edge owns: every datasource, plugin, tsdb, live, dashboard and
// raw PromQL route is denied before any upstream call unless a platform session
// and strict Origin are present, malformed paths never reach the upstream, and
// forged Grafana identity headers are never forwarded.
var grafanaSensitiveRoutes = []string{
	"/monitoring/api/datasources/proxy/1/api/v1/query",
	"/monitoring/api/datasources/proxy/uid/prometheus/api/v1/query?query=up",
	"/monitoring/api/datasources/uid/prometheus/resources/api/v1/query",
	"/monitoring/api/plugins/prometheus/resources/api/v1/query",
	"/monitoring/api/plugins/loki/resources/label",
	"/monitoring/api/tsdb/query",
	"/monitoring/api/ds/query",
	"/monitoring/api/live/ws",
	"/monitoring/api/live/push/foreign",
	"/monitoring/api/dashboards/uid/private",
	"/monitoring/api/snapshots",
	"/monitoring/api/v1/query?query=sum(up)",
}

func forgedGrafanaHeaders(r *http.Request) {
	r.Header.Set("X-WEBAUTH-USER", "admin")
	r.Header.Set("X-WEBAUTH-ROLE", "Admin")
	r.Header.Set("X-WEBAUTH-EMAIL", "admin@example.com")
	r.Header.Set("X-Grafana-Org-Id", "2")
	r.Header.Set("X-Forwarded-User", "admin")
}

func TestGrafanaProxyDeniesBeforeUpstream(t *testing.T) {
	t.Setenv("UI_PUBLIC_ORIGIN", "https://platform.example.com")
	var upstreamCalls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamCalls.Add(1)
		t.Errorf("denied request reached upstream: %s %s", r.Method, r.URL)
	}))
	defer upstream.Close()
	base := mustParseURL(t, upstream.URL)
	store := newUISessionStore(time.Now)
	sess := createTestSession(t, store, uiSession{UpstreamAuthHeader: "Bearer platform-session"})
	proxy := grafanaSessionProxy(testExchangeBase(t), base, store, "/monitoring")

	for _, route := range grafanaSensitiveRoutes {
		for _, tc := range []struct {
			name, method, origin string
			cookie               bool
			want                 int
		}{
			{"signed-out-get", "GET", "", false, http.StatusUnauthorized},
			{"signed-out-post", "POST", "https://platform.example.com", false, http.StatusUnauthorized},
			{"forged-cookie", "GET", "", false, http.StatusUnauthorized},
			{"missing-origin-post", "POST", "", true, http.StatusForbidden},
			{"foreign-origin-put", "PUT", "https://evil.example.com", true, http.StatusForbidden},
			{"null-origin-delete", "DELETE", "null", true, http.StatusForbidden},
		} {
			t.Run(tc.name+route, func(t *testing.T) {
				r := httptest.NewRequest(tc.method, "https://platform.example.com"+route, strings.NewReader(`{}`))
				if tc.origin != "" {
					r.Header.Set("Origin", tc.origin)
				}
				forgedGrafanaHeaders(r)
				if tc.cookie {
					r.AddCookie(&http.Cookie{Name: sessionCookieName, Value: sess.ID})
				} else if tc.name == "forged-cookie" {
					r.AddCookie(&http.Cookie{Name: sessionCookieName, Value: "forged-session-id"})
					r.AddCookie(&http.Cookie{Name: "grafana_session", Value: "admin"})
				}
				w := httptest.NewRecorder()
				proxy.ServeHTTP(w, r)
				if w.Code != tc.want {
					t.Fatalf("status=%d want=%d body=%s", w.Code, tc.want, w.Body.String())
				}
			})
		}
	}
	if n := upstreamCalls.Load(); n != 0 {
		t.Fatalf("upstream called %d times for denied requests", n)
	}
}

func TestGrafanaProxyRejectsMalformedPathsBeforeUpstream(t *testing.T) {
	var upstreamCalls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { upstreamCalls.Add(1) }))
	defer upstream.Close()
	store := newUISessionStore(time.Now)
	sess := createTestSession(t, store, uiSession{UpstreamAuthHeader: "Bearer platform-session"})
	proxy := grafanaSessionProxy(testExchangeBase(t), mustParseURL(t, upstream.URL), store, "/monitoring")
	for _, p := range []string{
		"/monitoring/api/datasources/../ds/query",
		"/monitoring/api/live/./ws",
		"/monitoring//api/tsdb/query",
		"/monitoring/api/datasources/proxy/1%2f..%2fadmin",
		`/monitoring/api\datasources`,
		"/monitoringx/api/ds/query",
		"/other/api/ds/query",
	} {
		t.Run(p, func(t *testing.T) {
			r := httptest.NewRequest("GET", "http://platform.example.com/", nil)
			r.URL.Path = p
			r.URL.RawPath = ""
			if strings.Contains(p, "%2f") {
				r.URL.Path = strings.ReplaceAll(p, "%2f", "%")
			}
			r.AddCookie(&http.Cookie{Name: sessionCookieName, Value: sess.ID})
			w := httptest.NewRecorder()
			proxy.ServeHTTP(w, r)
			if w.Code != http.StatusNotFound {
				t.Fatalf("status=%d want 404 body=%s", w.Code, w.Body.String())
			}
		})
	}
	if n := upstreamCalls.Load(); n != 0 {
		t.Fatalf("upstream called %d times for malformed paths", n)
	}
}

func TestGrafanaProxyNeverForwardsForgedIdentityOnSensitiveRoutes(t *testing.T) {
	t.Setenv("UI_PUBLIC_ORIGIN", "https://platform.example.com")
	var seen atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen.Add(1)
		for h := range r.Header {
			l := strings.ToLower(h)
			if strings.HasPrefix(l, "x-webauth-") || strings.HasPrefix(l, "x-grafana-") || l == "cookie" || l == "x-forwarded-user" || l == "x-api-key" {
				t.Errorf("forged header %s forwarded on %s", h, r.URL.Path)
			}
		}
		if r.Header.Get("Authorization") != "Bearer platform-session" {
			t.Errorf("caller authorization replaced upstream credential incorrectly: %q", r.Header.Get("Authorization"))
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{}`))
	}))
	defer upstream.Close()
	store := newUISessionStore(time.Now)
	sess := createTestSession(t, store, uiSession{UpstreamAuthHeader: "Bearer platform-session"})
	proxy := grafanaSessionProxy(testExchangeBase(t), mustParseURL(t, upstream.URL), store, "/monitoring")
	for _, route := range grafanaSensitiveRoutes {
		r := httptest.NewRequest("POST", "https://platform.example.com"+route, strings.NewReader(`{}`))
		r.Header.Set("Origin", "https://platform.example.com")
		r.Header.Set("Authorization", "Bearer attacker")
		r.Header.Set("X-API-Key", "attacker")
		forgedGrafanaHeaders(r)
		r.AddCookie(&http.Cookie{Name: sessionCookieName, Value: sess.ID})
		r.AddCookie(&http.Cookie{Name: "grafana_session", Value: "admin"})
		w := httptest.NewRecorder()
		proxy.ServeHTTP(w, r)
		if w.Code != http.StatusOK {
			t.Fatalf("%s status=%d body=%s", route, w.Code, w.Body.String())
		}
	}
	if int(seen.Load()) != len(grafanaSensitiveRoutes) {
		t.Fatalf("upstream saw %d requests, want %d", seen.Load(), len(grafanaSensitiveRoutes))
	}
}

func mustParseURL(t *testing.T, raw string) *url.URL {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	return u
}
