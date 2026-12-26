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
