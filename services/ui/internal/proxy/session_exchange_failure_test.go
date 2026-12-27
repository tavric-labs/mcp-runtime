package proxy

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"testing"
	"time"
)

// b8ExchangeProxy wires a proxy whose token-exchange endpoint (platform base)
// answers with exchangeStatus, or is unreachable when exchangeStatus is 0, and
// whose runtime and analytics upstreams record whether they were ever reached.
func b8ExchangeProxy(t *testing.T, exchangeStatus int) (*SessionProxy, *atomic.Bool) {
	t.Helper()
	var reached atomic.Bool
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reached.Store(true)
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(upstream.Close)
	upstreamBase, err := ParseUpstream(upstream.URL)
	if err != nil {
		t.Fatal(err)
	}

	var platformBase *url.URL
	if exchangeStatus == 0 {
		platformBase, err = ParseUpstream("http://127.0.0.1:1")
		if err != nil {
			t.Fatal(err)
		}
	} else {
		platform := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(exchangeStatus)
		}))
		t.Cleanup(platform.Close)
		platformBase, err = ParseUpstream(platform.URL)
		if err != nil {
			t.Fatal(err)
		}
	}
	return newSessionProxyWithUpstreams(platformBase, upstreamBase, upstreamBase, newUISessionStore(time.Now)), &reached
}

func b8ErrorCode(t *testing.T, body []byte) string {
	t.Helper()
	var payload map[string]string
	if err := json.Unmarshal(body, &payload); err != nil {
		t.Fatalf("response is not a JSON error object: %q", body)
	}
	return payload["error"]
}

func TestB8SessionProxyTokenExchangeFailures(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name           string
		exchangeStatus int
		path           string
		wantStatus     int
	}{
		{name: "runtime route, exchange rejects with 401", exchangeStatus: http.StatusUnauthorized, path: "/api/ui/v1/runtime/servers", wantStatus: http.StatusUnauthorized},
		{name: "runtime route, exchange rejects with 403", exchangeStatus: http.StatusForbidden, path: "/api/ui/v1/runtime/servers", wantStatus: http.StatusUnauthorized},
		{name: "runtime route, exchange fails with 500", exchangeStatus: http.StatusInternalServerError, path: "/api/ui/v1/runtime/servers", wantStatus: http.StatusBadGateway},
		{name: "runtime route, exchange unreachable", exchangeStatus: 0, path: "/api/ui/v1/runtime/servers", wantStatus: http.StatusBadGateway},
		{name: "analytics route, exchange rejects with 401", exchangeStatus: http.StatusUnauthorized, path: "/api/ui/v1/analytics/usage", wantStatus: http.StatusUnauthorized},
		{name: "analytics route, exchange fails with 500", exchangeStatus: http.StatusInternalServerError, path: "/api/ui/v1/analytics/usage", wantStatus: http.StatusBadGateway},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			proxy, reached := b8ExchangeProxy(t, tc.exchangeStatus)
			sess := createTestSession(t, proxy.store, uiSession{UpstreamAuthHeader: "Bearer session-token"})
			req := httptest.NewRequest(http.MethodGet, tc.path, nil)
			req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: sess.ID})
			rec := httptest.NewRecorder()
			proxy.ServeHTTP(rec, req)

			if rec.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d; body=%s", rec.Code, tc.wantStatus, rec.Body.String())
			}
			if got := b8ErrorCode(t, rec.Body.Bytes()); got != "token_exchange_failed" {
				t.Fatalf("error = %q, want token_exchange_failed", got)
			}
			if reached.Load() {
				t.Fatal("upstream was reached despite a failed token exchange")
			}
		})
	}
}

func TestB8SessionProxyRejectsSessionWithoutUpstreamCredential(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		session uiSession
	}{
		{name: "empty credentials", session: uiSession{}},
		{name: "whitespace-only credentials", session: uiSession{UpstreamAuthHeader: "  ", UpstreamAPIKey: " \t"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			proxy, reached := b8ExchangeProxy(t, http.StatusOK)
			sess := createTestSession(t, proxy.store, tc.session)

			get := httptest.NewRequest(http.MethodGet, "/api/ui/v1/runtime/servers", nil)
			get.AddCookie(&http.Cookie{Name: sessionCookieName, Value: sess.ID})

			post := httptest.NewRequest(http.MethodPost, "/api/ui/v1/runtime/teams", bytes.NewBufferString(`{}`))
			post.Host = "ui.example.com"
			post.Header.Set("origin", "http://ui.example.com")
			post.Header.Set(CSRFHeaderName, sess.CSRFToken)
			post.AddCookie(&http.Cookie{Name: sessionCookieName, Value: sess.ID})

			for method, req := range map[string]*http.Request{"GET": get, "POST": post} {
				rec := httptest.NewRecorder()
				proxy.ServeHTTP(rec, req)
				if rec.Code != http.StatusUnauthorized {
					t.Fatalf("%s status = %d, want 401; body=%s", method, rec.Code, rec.Body.String())
				}
				if got := b8ErrorCode(t, rec.Body.Bytes()); got != "unauthorized" {
					t.Fatalf("%s error = %q, want unauthorized", method, got)
				}
			}
			if reached.Load() {
				t.Fatal("upstream was reached without a credential")
			}
		})
	}
}
