package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v4"
	"mcp-runtime/pkg/events"
)

// auditSink collects the audit envelopes the gateway posts to analytics.
type auditSink struct {
	mu     sync.Mutex
	events []events.MCPRequest
}

func (a *auditSink) all() []events.MCPRequest {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]events.MCPRequest(nil), a.events...)
}

// attachAuditSink points the gateway at a recording analytics endpoint and
// returns a drain function that flushes the dispatcher and returns the events.
func attachAuditSink(t *testing.T, s *gatewayServer) func() []events.MCPRequest {
	t.Helper()
	sink := &auditSink{}
	ingest := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var env events.Envelope
		var payload events.MCPRequest
		if err := json.Unmarshal(raw, &env); err != nil || json.Unmarshal(env.Payload, &payload) != nil {
			t.Errorf("undecodable audit event: %v %s", err, raw)
		}
		sink.mu.Lock()
		sink.events = append(sink.events, payload)
		sink.mu.Unlock()
		w.WriteHeader(http.StatusAccepted)
	}))
	t.Cleanup(ingest.Close)
	s.analyticsURL = ingest.URL
	s.httpClient = ingest.Client()
	s.startAnalyticsDispatcher()
	return func() []events.MCPRequest {
		s.stopAnalyticsDispatcher()
		return sink.all()
	}
}

// ADDITIVE lower-layer coverage only: these tests call handleGateway directly
// and do not replace the live E2E raw-edge or deny-reason checks, which also
// prove the listener, mTLS/Traefik path and Kafka/processor/ClickHouse
// delivery of audit events.
//
// Raw request-body edges run the real handler chain (inspect, policy, auth,
// authz, upstream, audit) with a valid OAuth token so the body is the only
// variable. Denied rows must never reach the upstream.
func TestGatewayRawRequestBodyEdges(t *testing.T) {
	t.Parallel()
	issuer := newTestJWTIssuer(t)
	const validBody = `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"echo"}}`

	for _, tc := range []struct {
		name        string
		contentType string
		body        string
		chunked     bool
		wantStatus  int
		wantReason  string
		wantUpCalls int32
		wantAudits  int
	}{
		// A non-JSON content type is a probe, not an MCP attempt: denied, unaudited.
		{name: "text/plain", contentType: "text/plain", body: "hello", wantStatus: http.StatusForbidden, wantReason: "rpc_inspection_failed"},
		{name: "empty POST", contentType: "application/json", body: "", wantStatus: http.StatusForbidden, wantReason: "rpc_inspection_failed", wantAudits: 1},
		{name: "truncated JSON", contentType: "application/json", body: `{"jsonrpc":"2.0","id":1,"method":"tools/ca`, wantStatus: http.StatusForbidden, wantReason: "rpc_inspection_failed", wantAudits: 1},
		{name: "JSON without method", contentType: "application/json", body: `{"jsonrpc":"2.0","id":1}`, wantStatus: http.StatusForbidden, wantReason: "rpc_inspection_failed", wantAudits: 1},
		{name: "chunked valid body", contentType: "application/json", body: validBody, chunked: true, wantStatus: http.StatusOK, wantReason: "allowed", wantUpCalls: 1, wantAudits: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			policy := oauthPolicy(issuer.url)
			policy.Session.Required = false
			policy.Sessions = nil
			var calls atomic.Int32
			server := newTestGatewayServer(t, policy, func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				got, _ := io.ReadAll(r.Body)
				if string(got) != tc.body {
					t.Errorf("upstream body = %q, want %q", got, tc.body)
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, `{"jsonrpc":"2.0","id":1,"result":{"content":[]}}`)
			})
			drain := attachAuditSink(t, server)

			req := httptest.NewRequest(http.MethodPost, "http://proxy.example.com/mcp", strings.NewReader(tc.body))
			req.Header.Set("Content-Type", tc.contentType)
			req.Header.Set("Authorization", "Bearer "+issuer.sign(t, jwt.MapClaims{
				"iss": issuer.url, "aud": "http://proxy.example.com/mcp",
				"sub": "human-1", "azp": "client-1", "exp": time.Now().Add(time.Hour).Unix(),
			}))
			if tc.chunked {
				req.ContentLength = -1
				req.TransferEncoding = []string{"chunked"}
			}
			rec := httptest.NewRecorder()
			server.handleGateway(rec, req)
			audits := drain()

			if rec.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d body=%s", rec.Code, tc.wantStatus, rec.Body.String())
			}
			if calls.Load() != tc.wantUpCalls {
				t.Fatalf("upstream calls = %d, want %d", calls.Load(), tc.wantUpCalls)
			}
			if len(audits) != tc.wantAudits {
				t.Fatalf("audit events = %d, want %d: %+v", len(audits), tc.wantAudits, audits)
			}
			if tc.wantStatus != http.StatusOK && !strings.Contains(rec.Body.String(), tc.wantReason) {
				t.Fatalf("response does not carry reason %q: %s", tc.wantReason, rec.Body.String())
			}
			if len(audits) == 1 {
				a := audits[0]
				wantDecision := "deny"
				if tc.wantStatus == http.StatusOK {
					wantDecision = "allow"
				}
				if a.Decision != wantDecision || a.Reason != tc.wantReason || a.Status != tc.wantStatus || a.Path != "/mcp" {
					t.Fatalf("audit = decision %q reason %q status %d path %q; want %q %q %d /mcp",
						a.Decision, a.Reason, a.Status, a.Path, wantDecision, tc.wantReason, tc.wantStatus)
				}
			}
		})
	}
}

// A body of unknown length is sent by net/http as real HTTP/1.1 chunked
// transfer encoding on the wire; the gateway must decode it and forward the
// initialize body intact exactly once.
func TestGatewayRawRequestChunkedOnTheWire(t *testing.T) {
	t.Parallel()
	issuer := newTestJWTIssuer(t)
	const initBody = `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"t","version":"1"}}}`
	policy := oauthPolicy(issuer.url)
	policy.Session.Required = false
	policy.Sessions = nil
	var calls atomic.Int32
	server := newTestGatewayServer(t, policy, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		got, _ := io.ReadAll(r.Body)
		if string(got) != initBody {
			t.Errorf("upstream body = %q, want %q", got, initBody)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"jsonrpc":"2.0","id":1,"result":{}}`)
	})
	drain := attachAuditSink(t, server)

	var sawChunked atomic.Bool
	front := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if len(r.TransferEncoding) == 1 && r.TransferEncoding[0] == "chunked" {
			sawChunked.Store(true)
		}
		server.handleGateway(w, r)
	}))
	t.Cleanup(front.Close)

	// io.MultiReader hides the length, forcing chunked encoding on the wire.
	body := io.MultiReader(strings.NewReader(initBody[:20]), strings.NewReader(initBody[20:]))
	req, err := http.NewRequest(http.MethodPost, front.URL+"/mcp", body)
	if err != nil {
		t.Fatal(err)
	}
	req.Host = "proxy.example.com"
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+issuer.sign(t, jwt.MapClaims{
		"iss": issuer.url, "aud": "http://proxy.example.com/mcp",
		"sub": "human-1", "azp": "client-1", "exp": time.Now().Add(time.Hour).Unix(),
	}))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	audits := drain()

	if !sawChunked.Load() {
		t.Fatal("request was not chunked on the wire")
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d body=%s", resp.StatusCode, raw)
	}
	if calls.Load() != 1 {
		t.Fatalf("upstream calls = %d, want 1", calls.Load())
	}
	if len(audits) != 1 || audits[0].Decision != "allow" || audits[0].Reason != "allowed" {
		t.Fatalf("audits = %+v, want one allow/allowed", audits)
	}
}

// The live smoke-auth rows send these bodies with no credential at all to a
// server whose policy does not use OAuth. The body is still the only variable:
// denied rows never reach the upstream, and only JSON-RPC attempts are audited.
func TestGatewayRawRequestBodyEdgesAnonymous(t *testing.T) {
	t.Parallel()
	const initBody = `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`

	for _, tc := range []struct {
		name        string
		contentType string
		body        string
		chunked     bool
		wantStatus  int
		wantReason  string
		wantUpCalls int32
		wantAudits  int
	}{
		{name: "text/plain", contentType: "text/plain", body: initBody, wantStatus: http.StatusForbidden, wantReason: "rpc_inspection_failed"},
		{name: "empty POST", contentType: "application/json", body: "", wantStatus: http.StatusForbidden, wantReason: "rpc_inspection_failed", wantAudits: 1},
		{name: "truncated JSON", contentType: "application/json", body: `{"jsonrpc":"2.0","id":1,"method":"initi`, wantStatus: http.StatusForbidden, wantReason: "rpc_inspection_failed", wantAudits: 1},
		{name: "JSON without method", contentType: "application/json", body: `{"jsonrpc":"2.0","id":1}`, wantStatus: http.StatusForbidden, wantReason: "rpc_inspection_failed", wantAudits: 1},
		{name: "initialize", contentType: "application/json", body: initBody, wantStatus: http.StatusOK, wantReason: "allowed", wantUpCalls: 1, wantAudits: 1},
		{name: "chunked initialize", contentType: "application/json", body: initBody, chunked: true, wantStatus: http.StatusOK, wantReason: "allowed", wantUpCalls: 1, wantAudits: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			policy := testPolicy()
			policy.Session.Required = false
			var calls atomic.Int32
			server := newTestGatewayServer(t, policy, func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				got, _ := io.ReadAll(r.Body)
				if string(got) != tc.body {
					t.Errorf("upstream body = %q, want %q", got, tc.body)
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, `{"jsonrpc":"2.0","id":1,"result":{}}`)
			})
			drain := attachAuditSink(t, server)

			req := httptest.NewRequest(http.MethodPost, "http://proxy.example.com/mcp", strings.NewReader(tc.body))
			req.Header.Set("Content-Type", tc.contentType)
			if tc.chunked {
				req.ContentLength = -1
				req.TransferEncoding = []string{"chunked"}
			}
			rec := httptest.NewRecorder()
			server.handleGateway(rec, req)
			audits := drain()

			if rec.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d body=%s", rec.Code, tc.wantStatus, rec.Body.String())
			}
			if calls.Load() != tc.wantUpCalls {
				t.Fatalf("upstream calls = %d, want %d", calls.Load(), tc.wantUpCalls)
			}
			if tc.wantStatus != http.StatusOK && !strings.Contains(rec.Body.String(), tc.wantReason) {
				t.Fatalf("response does not carry reason %q: %s", tc.wantReason, rec.Body.String())
			}
			if len(audits) != tc.wantAudits {
				t.Fatalf("audit events = %d, want %d: %+v", len(audits), tc.wantAudits, audits)
			}
			if len(audits) == 1 {
				a := audits[0]
				wantDecision := "deny"
				if tc.wantStatus == http.StatusOK {
					wantDecision = "allow"
				}
				if a.Decision != wantDecision || a.Reason != tc.wantReason || a.Status != tc.wantStatus {
					t.Fatalf("audit = decision %q reason %q status %d; want %q %q %d",
						a.Decision, a.Reason, a.Status, wantDecision, tc.wantReason, tc.wantStatus)
				}
			}
		})
	}
}

// A token sent without the Bearer scheme is not a credential: the gateway must
// answer with the same OAuth challenge as a request that sent nothing, and the
// upstream must not see it.
func TestGatewayRawJWTWithoutBearerSchemeIsChallenged(t *testing.T) {
	t.Parallel()
	issuer := newTestJWTIssuer(t)
	var calls atomic.Int32
	server := newTestGatewayServer(t, oauthPolicy(issuer.url), func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
	})
	drain := attachAuditSink(t, server)

	req := httptest.NewRequest(http.MethodPost, "http://proxy.example.com/mcp",
		strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", issuer.sign(t, jwt.MapClaims{
		"iss": issuer.url, "aud": "http://proxy.example.com/mcp",
		"sub": "human-1", "azp": "client-1", "exp": time.Now().Add(time.Hour).Unix(),
	}))
	rec := httptest.NewRecorder()
	server.handleGateway(rec, req)
	audits := drain()

	if rec.Code != http.StatusUnauthorized || !strings.Contains(rec.Body.String(), "missing_bearer_token") {
		t.Fatalf("status = %d body=%s, want 401 missing_bearer_token", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("Www-Authenticate"); !strings.Contains(got, "resource_metadata=") {
		t.Fatalf("WWW-Authenticate = %q, want a resource_metadata challenge", got)
	}
	if calls.Load() != 0 {
		t.Fatalf("upstream calls = %d, want 0", calls.Load())
	}
	if len(audits) != 1 || audits[0].Decision != "deny" || audits[0].Reason != "missing_bearer_token" {
		t.Fatalf("audits = %+v, want one deny/missing_bearer_token", audits)
	}
}

// Every JSON-RPC call is audited exactly once, allowed or denied, so event
// counts downstream of the gateway equal the number of calls made.
func TestGatewayAuditsEveryRPCCallOnce(t *testing.T) {
	t.Parallel()
	policy := testPolicy()
	policy.Session.Required = false
	var calls atomic.Int32
	server := newTestGatewayServer(t, policy, func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"jsonrpc":"2.0","id":1,"result":{}}`)
	})
	drain := attachAuditSink(t, server)

	const allowed, denied = 7, 4
	for i := 0; i < allowed+denied; i++ {
		body := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`
		if i >= allowed {
			body = `{"jsonrpc":"2.0","id":1}`
		}
		req := httptest.NewRequest(http.MethodPost, "http://proxy.example.com/mcp", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		server.handleGateway(httptest.NewRecorder(), req)
	}
	audits := drain()

	var allow, deny int
	for _, a := range audits {
		switch a.Decision {
		case "allow":
			allow++
		case "deny":
			deny++
		}
	}
	if len(audits) != allowed+denied || allow != allowed || deny != denied {
		t.Fatalf("audits = %d (allow %d, deny %d), want %d (allow %d, deny %d)", len(audits), allow, deny, allowed+denied, allowed, denied)
	}
	if calls.Load() != allowed {
		t.Fatalf("upstream calls = %d, want %d", calls.Load(), allowed)
	}
}
