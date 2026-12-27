package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v4"
	policypkg "mcp-runtime/pkg/policy"
)

// Every deny reason the gateway reports is driven through the full filter
// chain (inspect, policy, auth, authz, upstream, audit). Each row asserts the
// HTTP status, that the upstream was never called, and that exactly one audit
// event carries the same reason with decision=deny.
//
// ADDITIVE lower-layer coverage: it does not replace the live E2E deny-reason
// loop, which also proves Kafka/processor/ClickHouse delivery of the events.
//
// Protocol-version (-32022) and "requires Mcp-Session-Id" rows are produced by
// the upstream example server, not the gateway, so they are not covered here.
func TestGatewayDenyReasonsReachTheAuditEvent(t *testing.T) {
	t.Parallel()
	issuer := newTestJWTIssuer(t)
	future := time.Now().Add(time.Hour).Format(time.RFC3339)
	past := time.Now().Add(-time.Hour).Format(time.RFC3339)
	const echoCall = `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"echo"}}`

	claims := func(sid string) jwt.MapClaims {
		c := jwt.MapClaims{"iss": issuer.url, "aud": "http://proxy.example.com/mcp", "sub": "human-1", "azp": "client-1", "exp": time.Now().Add(time.Hour).Unix()}
		if sid != "" {
			c["sid"] = sid
		}
		return c
	}
	binding := func(mut func(*policypkg.Binding)) []policypkg.Binding {
		b := policypkg.Binding{Name: "session-1", HumanID: "human-1", AgentID: "client-1", ConsentedTrust: "high", ExpiresAt: future}
		if mut != nil {
			mut(&b)
		}
		return []policypkg.Binding{b}
	}

	for _, tc := range []struct {
		name        string
		body        string
		contentType string
		token       func() string
		policy      func(*policypkg.Document)
		wantStatus  int
		wantReason  string
	}{
		{name: "missing_bearer_token", body: echoCall, token: func() string { return "" }, wantStatus: http.StatusUnauthorized, wantReason: "missing_bearer_token"},
		{name: "missing_identity", body: echoCall, token: func() string { return "" }, policy: func(p *policypkg.Document) {
			// No OAuth issuer: identity can only come from a verified client certificate.
			p.Auth.IssuerURL, p.Auth.Audience = "", ""
		}, wantStatus: http.StatusUnauthorized, wantReason: "missing_identity"},
		{name: "missing_session", body: echoCall, token: func() string { return issuer.sign(t, claims("")) }, wantStatus: http.StatusUnauthorized, wantReason: "missing_session"},
		{name: "session_not_found", body: echoCall, token: func() string { return issuer.sign(t, claims("ghost")) }, wantStatus: http.StatusUnauthorized, wantReason: "session_not_found"},
		{name: "session_revoked", body: echoCall, token: func() string { return issuer.sign(t, claims("session-1")) }, policy: func(p *policypkg.Document) {
			p.Sessions = binding(func(b *policypkg.Binding) { b.Revoked = true })
		}, wantStatus: http.StatusUnauthorized, wantReason: "session_revoked"},
		{name: "session_expired", body: echoCall, token: func() string { return issuer.sign(t, claims("session-1")) }, policy: func(p *policypkg.Document) {
			p.Sessions = binding(func(b *policypkg.Binding) { b.ExpiresAt = past })
		}, wantStatus: http.StatusUnauthorized, wantReason: "session_expired"},
		{name: "rpc_inspection_failed", body: `{"jsonrpc":"2.0","id":1`, token: func() string { return issuer.sign(t, claims("session-1")) }, policy: func(p *policypkg.Document) {
			p.Sessions = binding(nil)
		}, wantStatus: http.StatusForbidden, wantReason: "rpc_inspection_failed"},
		{name: "trust_too_low", body: echoCall, token: func() string { return issuer.sign(t, claims("session-1")) }, policy: func(p *policypkg.Document) {
			p.Sessions = binding(func(b *policypkg.Binding) { b.ConsentedTrust = "low" })
			p.Tools = []policypkg.Tool{{Name: "echo", RequiredTrust: "high", SideEffect: "read"}}
		}, wantStatus: http.StatusForbidden, wantReason: "trust_too_low"},
		{name: "tool_not_granted", body: strings.Replace(echoCall, `"echo"`, `"other"`, 1), token: func() string { return issuer.sign(t, claims("session-1")) }, policy: func(p *policypkg.Document) {
			p.Sessions = binding(nil)
			p.Tools = append(p.Tools, policypkg.Tool{Name: "other", RequiredTrust: "low", SideEffect: "read"})
		}, wantStatus: http.StatusForbidden, wantReason: "tool_not_granted"},
		{name: "tool_denied", body: echoCall, token: func() string { return issuer.sign(t, claims("session-1")) }, policy: func(p *policypkg.Document) {
			p.Sessions = binding(nil)
			p.Grants[0].ToolRules = []policypkg.ToolAccess{{Name: "echo", Decision: "deny"}}
		}, wantStatus: http.StatusForbidden, wantReason: "tool_denied"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			policy := oauthPolicy(issuer.url)
			policy.Sessions = nil
			if tc.policy != nil {
				tc.policy(policy)
			}
			var calls atomic.Int32
			server := newTestGatewayServer(t, policy, func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				_, _ = io.Copy(io.Discard, r.Body)
			})
			drain := attachAuditSink(t, server)

			req := httptest.NewRequest(http.MethodPost, "http://proxy.example.com/mcp", strings.NewReader(tc.body))
			req.Header.Set("Content-Type", "application/json")
			if token := tc.token(); token != "" {
				req.Header.Set("Authorization", "Bearer "+token)
			}
			rec := httptest.NewRecorder()
			server.handleGateway(rec, req)
			audits := drain()

			if rec.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d body=%s", rec.Code, tc.wantStatus, rec.Body.String())
			}
			if calls.Load() != 0 {
				t.Fatalf("denied request reached upstream %d time(s)", calls.Load())
			}
			if len(audits) != 1 {
				t.Fatalf("audit events = %d, want exactly 1: %+v", len(audits), audits)
			}
			if a := audits[0]; a.Decision != "deny" || a.Reason != tc.wantReason || a.Status != tc.wantStatus {
				t.Fatalf("audit decision=%q reason=%q status=%d; want deny %q %d", a.Decision, a.Reason, a.Status, tc.wantReason, tc.wantStatus)
			}
		})
	}
}
