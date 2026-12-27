package passport

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestRequestSource(t *testing.T) {
	cases := []struct {
		name, header, want string
	}{
		{"ui", "ui", "ui"},
		{"cli", "cli", "cli"},
		{"api", "api", "api"},
		{"mixed case and spaces", "  CLI ", "cli"},
		{"unknown falls back to api", "browser", "api"},
		{"missing falls back to api", "", "api"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodGet, "/", nil)
			if tc.header != "" {
				r.Header.Set("x-mcp-source", tc.header)
			}
			if got := RequestSource(r); got != tc.want {
				t.Fatalf("RequestSource=%q want %q", got, tc.want)
			}
		})
	}
	if got := RequestSource(nil); got != "api" {
		t.Fatalf("RequestSource(nil)=%q want api", got)
	}
}

func TestAuditSourceAndIdentityLabel(t *testing.T) {
	ui := httptest.NewRequest(http.MethodGet, "/", nil)
	ui.Header.Set("x-mcp-source", "ui")
	if got := AuditSource(ui, Principal{}); got != "ui" {
		t.Fatalf("AuditSource without auth type=%q", got)
	}
	if got := AuditSource(ui, Principal{AuthType: "platform_jwt"}); got != "ui:platform_jwt" {
		t.Fatalf("AuditSource with auth type=%q", got)
	}
	labels := []struct {
		name string
		p    Principal
		want string
	}{
		{"api key id wins", Principal{APIKeyID: "k1", Email: "a@example.com", Subject: "s", AuthType: "t"}, "api_key:k1"},
		{"email with auth type", Principal{Email: "a@example.com", Subject: "s", AuthType: "t"}, "t:a@example.com"},
		{"subject with auth type", Principal{Subject: "s", AuthType: "t"}, "t:s"},
		{"auth type only", Principal{AuthType: "t"}, "t"},
		{"email without auth type is empty", Principal{Email: "a@example.com", Subject: "s"}, ""},
		{"empty", Principal{}, ""},
	}
	for _, tc := range labels {
		t.Run(tc.name, func(t *testing.T) {
			if got := AuditIdentityLabel(tc.p); got != tc.want {
				t.Fatalf("label=%q want %q", got, tc.want)
			}
		})
	}
}

func TestPrincipalContextRoundTrip(t *testing.T) {
	if _, ok := FromContext(context.Background()); ok {
		t.Fatal("empty context must report no principal")
	}
	ctx := WithPrincipal(context.Background(), Principal{Subject: "u1", Role: RoleAdmin})
	got, ok := FromContext(ctx)
	if !ok || got.Subject != "u1" || got.Role != RoleAdmin {
		t.Fatalf("got %+v ok=%v", got, ok)
	}
}

func TestTeamForNamespace(t *testing.T) {
	p := Principal{Teams: []PrincipalTeam{{Slug: "a", Namespace: "team-a"}, {Slug: "b", Namespace: " team-b "}}}
	cases := []struct {
		name, ns, wantSlug string
		want               bool
	}{
		{"match", "team-a", "a", true},
		{"stored value trimmed", "team-b", "b", true},
		{"query trimmed", " team-a ", "a", true},
		{"unknown", "team-c", "", false},
		{"empty", "", "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			team, ok := p.TeamForNamespace(tc.ns)
			if ok != tc.want || team.Slug != tc.wantSlug {
				t.Fatalf("got (%q,%v) want (%q,%v)", team.Slug, ok, tc.wantSlug, tc.want)
			}
		})
	}
}

func TestRequestIPReadsTrustedProxyEnv(t *testing.T) {
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.RemoteAddr = "10.0.0.2:1234"
	r.Header.Set("X-Forwarded-For", "203.0.113.9")
	t.Setenv("MCP_TRUSTED_PROXY_CIDRS", "")
	if got := RequestIP(r); got != "10.0.0.2" {
		t.Fatalf("untrusted RequestIP=%q", got)
	}
	t.Setenv("MCP_TRUSTED_PROXY_CIDRS", "10.0.0.2/32")
	if got := RequestIP(r); got != "203.0.113.9" {
		t.Fatalf("trusted RequestIP=%q", got)
	}
}
