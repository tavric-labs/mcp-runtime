package main

import (
	"encoding/json"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"

	"mcp-runtime/pkg/policy"
)

// A broker that cannot deliver must fail the tool call closed with a generic
// 503: the upstream is never contacted and the broker's error text never
// reaches the caller.
func TestBrokerFailureFailsClosedWith503CredentialUnavailable(t *testing.T) {
	broker := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "backend secret-store exploded", http.StatusInternalServerError)
	}))
	defer broker.Close()
	dir := t.TempDir()
	tokenFile, caFile := filepath.Join(dir, "token"), filepath.Join(dir, "ca.pem")
	if err := os.WriteFile(tokenFile, []byte("fixture-pod-token"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(caFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: broker.Certificate().Raw}), 0600); err != nil {
		t.Fatal(err)
	}
	client, err := newCredentialBroker(broker.URL, tokenFile, caFile)
	if err != nil {
		t.Fatal(err)
	}
	upstreamCalls := 0
	upstream := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { upstreamCalls++ }))
	defer upstream.Close()
	target, _ := url.Parse(upstream.URL)
	s := minimalServer()
	s.credentialBroker = client
	s.upstreamURL = target
	s.proxy = newUpstreamReverseProxy(target)

	ex := newTestExchange(http.MethodPost, "/mcp", `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"search"}}`, nil)
	ex.Policy = &policy.Document{CredentialBindings: []string{"upstream"}}
	ex.Inspection = inspectedRPC("tools/call", "search", RPCRequest)
	ex.Caller = verifiedTestCaller(identityContext{SessionID: "session", Session: &policy.Binding{Name: "session", Namespace: "team", HumanID: "human", AgentID: "agent"}})
	ex.Decision = policy.Allow("fixture", "v1")
	if ex.upstream(s) == nil {
		t.Fatal("upstream did not complete")
	}
	rec := ex.W.ResponseWriter.(*httptest.ResponseRecorder)
	if rec.Code != http.StatusServiceUnavailable || ex.Decision.Allowed || ex.Decision.Reason != "credential_unavailable" || ex.Decision.Status != http.StatusServiceUnavailable {
		t.Fatalf("code=%d decision=%+v", rec.Code, ex.Decision)
	}
	if upstreamCalls != 0 {
		t.Fatal("upstream contacted despite broker failure")
	}
	if body := rec.Body.String(); body != "credential unavailable\n" {
		t.Fatalf("body = %q, want generic message", body)
	}
}

func TestReadyRequiresFreshSessionSyncForPlatformStore(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	doc := &policy.Document{Session: &policy.Session{Store: "platform"}}
	cases := []struct {
		name     string
		lastSync time.Time
		want     int
		reason   string
	}{
		{name: "never synced", want: http.StatusServiceUnavailable, reason: "session_sync_unavailable"},
		{name: "stale beyond window", lastSync: now.Add(-2 * time.Minute), want: http.StatusServiceUnavailable, reason: "session_sync_unavailable"},
		{name: "at the end of the window", lastSync: now.Add(-time.Minute), want: http.StatusOK},
		{name: "recent", lastSync: now.Add(-time.Second), want: http.StatusOK},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s := newCacheTestServer("")
			s.now = func() time.Time { return now }
			s.sessionSync = &gatewaySessionSync{lastSync: tc.lastSync, staleWindow: time.Minute}
			s.snapshotPolicy(readySnapshot(doc, now))
			rec := httptest.NewRecorder()
			s.handleReady(rec, httptest.NewRequest(http.MethodGet, "/ready", nil))
			if rec.Code != tc.want {
				t.Fatalf("code = %d, want %d", rec.Code, tc.want)
			}
			if tc.reason != "" {
				var body map[string]string
				if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || body["reason"] != tc.reason || body["status"] != "not_ready" {
					t.Fatalf("body = %s", rec.Body.String())
				}
			}
		})
	}
}

func TestReadyReportsReloadErrorWhenPolicyNeverLoaded(t *testing.T) {
	t.Parallel()
	s := newCacheTestServer(filepath.Join(t.TempDir(), "missing.json"))
	s.snapshotPolicy(seedSnapshot(s.defaultPolicyDocument()))
	if err := s.reloadPolicy(); err == nil {
		t.Fatal("reload of missing file succeeded")
	}
	rec := httptest.NewRecorder()
	s.handleReady(rec, httptest.NewRequest(http.MethodGet, "/ready", nil))
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if rec.Code != http.StatusServiceUnavailable || body["reason"] != "policy_not_loaded" || body["last_reload_error"] == "" || body["last_reload_error"] == nil {
		t.Fatalf("code=%d body=%s", rec.Code, rec.Body.String())
	}
}
