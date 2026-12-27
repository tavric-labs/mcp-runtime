package main

import (
	"net/http"
	"testing"

	policypkg "mcp-runtime/pkg/policy"
)

func TestOAuthAuthenticateHeaderInsufficientScopeChallenge(t *testing.T) {
	t.Parallel()
	policy := oauthPolicy("https://issuer.example.com")
	const base = `Bearer realm="mcp-runtime", resource_metadata="http://proxy.example.com/.well-known/oauth-protected-resource/mcp"`
	cases := []struct {
		name     string
		reason   string
		toolName string
		decision policypkg.Decision
		want     string
	}{
		{
			name:     "tool denied names the tool scope",
			reason:   "tool_denied",
			toolName: "echo",
			decision: policypkg.Decision{Status: http.StatusForbidden, Reason: "tool_denied"},
			want:     base + `, error="insufficient_scope", scope="mcp:tool:echo", error_description="Tool permission required for this operation"`,
		},
		{
			name:     "tool not granted sanitises unsafe scope characters",
			reason:   "tool_not_granted",
			toolName: `we ird"tool,x`,
			decision: policypkg.Decision{Status: http.StatusForbidden, Reason: "tool_not_granted"},
			want:     base + `, error="insufficient_scope", scope="mcp:tool:we_ird_tool_x", error_description="Tool permission required for this operation"`,
		},
		{
			name:     "tool denied without tool name omits scope",
			reason:   "tool_denied",
			decision: policypkg.Decision{Status: http.StatusForbidden, Reason: "tool_denied"},
			want:     base + `, error="insufficient_scope", error_description="Tool permission required for this operation"`,
		},
		{
			name:     "trust too low names required trust",
			reason:   "trust_too_low",
			decision: policypkg.Decision{Status: http.StatusForbidden, Reason: "trust_too_low", RequiredTrust: "high"},
			want:     base + `, error="insufficient_scope", scope="mcp:trust:high", error_description="Higher trust permission required for this operation"`,
		},
		{
			name:     "trust too low without required trust omits scope",
			reason:   "trust_too_low",
			decision: policypkg.Decision{Status: http.StatusForbidden, Reason: "trust_too_low"},
			want:     base + `, error="insufficient_scope", error_description="Higher trust permission required for this operation"`,
		},
		{
			name:     "side effect not allowed names required side effect",
			reason:   "side_effect_not_allowed",
			decision: policypkg.Decision{Status: http.StatusForbidden, Reason: "side_effect_not_allowed", RequiredSideEffect: "write"},
			want:     base + `, error="insufficient_scope", scope="mcp:side-effect:write", error_description="Side-effect permission required for this operation"`,
		},
		{
			name:     "no matching grant asks for generic access",
			reason:   "no_matching_grant",
			decision: policypkg.Decision{Status: http.StatusForbidden, Reason: "no_matching_grant"},
			want:     base + `, error="insufficient_scope", scope="mcp:access", error_description="Permission required for this operation"`,
		},
		{
			name:     "grant without trust asks for generic access",
			reason:   "grant_without_trust",
			decision: policypkg.Decision{Status: http.StatusForbidden, Reason: "grant_without_trust"},
			want:     base + `, error="insufficient_scope", scope="mcp:access", error_description="Permission required for this operation"`,
		},
		{
			name:     "unknown reason has generic description and no scope",
			reason:   "something_else",
			decision: policypkg.Decision{Status: http.StatusForbidden, Reason: "something_else"},
			want:     base + `, error="insufficient_scope", error_description="Permission required for this operation"`,
		},
		{
			name:     "invalid token challenge carries no scope",
			reason:   "invalid_token",
			decision: policypkg.Decision{Status: http.StatusUnauthorized, Reason: "invalid_token"},
			want:     base + `, error="invalid_token"`,
		},
		{
			name:     "missing bearer challenge is bare",
			reason:   "missing_bearer_token",
			decision: policypkg.Decision{Status: http.StatusUnauthorized, Reason: "missing_bearer_token"},
			want:     base,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := oauthAuthenticateHeader(policy, tc.reason, tc.toolName, tc.decision); got != tc.want {
				t.Fatalf("WWW-Authenticate\n got: %s\nwant: %s", got, tc.want)
			}
		})
	}
}

