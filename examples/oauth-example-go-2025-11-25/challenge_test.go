package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	mcpauth "github.com/Agent-Hellboy/mcp-auth/auth-client/go/mcpauth"
)

// A missing or invalid bearer on the protected MCP route must be answered with
// 401 and a WWW-Authenticate challenge carrying resource_metadata, so MCP
// clients can discover the authorization server. The handler chain is built the
// same way runServer builds it; the downstream handler must never run.
func TestMCPRouteChallengesMissingOrInvalidBearer(t *testing.T) {
	resource := "https://mcp.example.com/example/mcp"
	metadataURL := protectedResourceMetadataURL(resource)
	wantMetadata := "https://mcp.example.com/.well-known/oauth-protected-resource/example/mcp"
	if metadataURL != wantMetadata {
		t.Fatalf("metadata URL = %q want %q", metadataURL, wantMetadata)
	}
	// An unreachable JWKS makes every presented token fail verification.
	verifier := &mcpauth.JWTVerifier{
		JWKSURL:        "http://127.0.0.1:1/jwks.json",
		Issuer:         "https://auth.example.com/mcp-auth",
		Audience:       resource,
		RequiredScopes: map[string]bool{"tools:read": true},
	}
	reached := false
	downstream := http.HandlerFunc(func(http.ResponseWriter, *http.Request) { reached = true })
	handler := mcpauth.RequireToken(verifier, mcpauth.ResourceMetadata{URL: metadataURL}, bindVerifiedIdentity(downstream))

	for name, authz := range map[string]string{
		"missing":       "",
		"wrong-scheme":  "Basic dXNlcjpwYXNz",
		"empty-bearer":  "Bearer ",
		"malformed-jwt": "Bearer not-a-jwt",
		"unsigned-jwt":  "Bearer eyJhbGciOiJub25lIn0.eyJzdWIiOiJ4In0.",
	} {
		t.Run(name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/example/mcp", strings.NewReader(`{}`))
			if authz != "" {
				req.Header.Set("Authorization", authz)
			}
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, req)
			if w.Code != http.StatusUnauthorized {
				t.Fatalf("status=%d want 401", w.Code)
			}
			challenge := w.Header().Get("WWW-Authenticate")
			if !strings.HasPrefix(challenge, "Bearer") || !strings.Contains(challenge, `resource_metadata="`+wantMetadata+`"`) {
				t.Fatalf("WWW-Authenticate = %q, want Bearer challenge with resource_metadata", challenge)
			}
			if reached {
				t.Fatal("unauthenticated request reached the MCP handler")
			}
		})
	}
}
