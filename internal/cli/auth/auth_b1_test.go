package auth

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"mcp-runtime/internal/cli/core"
)

func TestVerifyPlatformAPITokenStatusMapping(t *testing.T) {
	const secret = "tok-secret-value"
	for _, tc := range []struct {
		name    string
		status  int
		wantErr error
		wantMsg string
	}{
		{"200 accepted", 200, nil, ""},
		{"204 accepted", 204, nil, ""},
		{"401 rejected", 401, core.ErrAuthServerRejectedToken, "server rejected the token (HTTP 401)"},
		{"403 rejected", 403, core.ErrAuthServerRejectedToken, "server rejected the token (HTTP 403)"},
		{"404 wrong url", 404, core.ErrAuthAPIURLMayBeWrong, "API URL may be wrong"},
		{"500 failed", 500, core.ErrAuthVerifyRequestFailed, "verify request failed: HTTP 500"},
		{"302 not followed as success", 302, core.ErrAuthVerifyRequestFailed, "HTTP 302"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/api/v1/auth/me" && tc.status == 302 {
					w.Header().Set("Location", "/elsewhere")
				}
				w.WriteHeader(tc.status)
			}))
			defer srv.Close()
			err := verifyPlatformAPIToken(context.Background(), srv.URL, secret)
			if tc.wantErr == nil {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			if err == nil || !errors.Is(err, tc.wantErr) || !strings.Contains(err.Error(), tc.wantMsg) {
				t.Fatalf("err = %v, want %v containing %q", err, tc.wantErr, tc.wantMsg)
			}
			if strings.Contains(err.Error(), secret) {
				t.Fatalf("error leaks token: %v", err)
			}
		})
	}
}

func TestLoginPlatformPasswordResponses(t *testing.T) {
	const password = "hunter2-password"
	for _, tc := range []struct {
		name      string
		status    int
		body      string
		wantToken string
		wantRole  string
		wantErr   error
		wantMsg   string
	}{
		{name: "success trims values", status: 200, body: `{"access_token":" tok ","user":{"role":" admin "}}`, wantToken: "tok", wantRole: "admin"},
		{name: "401", status: 401, wantErr: core.ErrAuthLoginHTTPStatus, wantMsg: "email or password was not accepted (HTTP 401)"},
		{name: "429", status: 429, wantErr: core.ErrAuthLoginHTTPStatus, wantMsg: "too many login attempts (HTTP 429)"},
		{name: "403 generic", status: 403, wantErr: core.ErrAuthLoginHTTPStatus, wantMsg: "HTTP 403"},
		{name: "503", status: 503, wantErr: core.ErrAuthLoginHTTPStatus, wantMsg: "the platform is unavailable (HTTP 503)"},
		{name: "malformed body", status: 200, body: `{not json`, wantMsg: "invalid character"},
		{name: "missing access token", status: 200, body: `{"user":{"role":"admin"}}`, wantErr: core.ErrAuthLoginResponseMissingAccessToken, wantMsg: "did not include access_token"},
		{name: "blank access token", status: 200, body: `{"access_token":"   "}`, wantErr: core.ErrAuthLoginResponseMissingAccessToken, wantMsg: "did not include access_token"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var gotBody string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				buf := new(strings.Builder)
				_, _ = fmt.Fprint(buf, r.Method, " ", r.URL.Path)
				gotBody = buf.String()
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer srv.Close()
			token, role, err := loginPlatformPassword(context.Background(), srv.URL, " a@b.c ", password)
			if gotBody != "POST /api/v1/auth/login" {
				t.Fatalf("request = %q", gotBody)
			}
			if tc.wantMsg == "" {
				if err != nil || token != tc.wantToken || role != tc.wantRole {
					t.Fatalf("token=%q role=%q err=%v", token, role, err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.wantMsg) || (tc.wantErr != nil && !errors.Is(err, tc.wantErr)) {
				t.Fatalf("err = %v", err)
			}
			if token != "" || role != "" || strings.Contains(err.Error(), password) {
				t.Fatalf("failure returned token/role or leaked the password: %q %q %v", token, role, err)
			}
		})
	}
}

func TestProviderCheckValidation(t *testing.T) {
	var metadata string
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/.well-known/openid-configuration" {
			t.Errorf("path = %s", r.URL.Path)
		}
		code := http.StatusOK
		if strings.HasPrefix(metadata, "STATUS:") {
			fmt.Sscanf(metadata, "STATUS:%d", &code)
			metadata = ""
		}
		w.WriteHeader(code)
		_, _ = w.Write([]byte(metadata))
	}))
	defer srv.Close()
	issuer := srv.URL
	doc := func(iss, authz, token, jwks string) string {
		return fmt.Sprintf(`{"issuer":%q,"authorization_endpoint":%q,"token_endpoint":%q,"jwks_uri":%q}`, iss, authz, token, jwks)
	}
	good := doc(issuer, "https://i/a", "https://i/t", "https://i/j")

	for _, tc := range []struct {
		name    string
		issuer  string
		meta    string
		wantErr string
	}{
		{name: "valid metadata", issuer: issuer, meta: good},
		{name: "trailing slash on issuer tolerated", issuer: issuer + "/", meta: good},
		{name: "http issuer rejected before any request", issuer: "http://example.com", wantErr: "must be an absolute HTTPS URL"},
		{name: "relative issuer rejected", issuer: "example.com", wantErr: "must be an absolute HTTPS URL"},
		{name: "non-200 discovery", issuer: issuer, meta: "STATUS:503", wantErr: "returned HTTP 503"},
		{name: "malformed json", issuer: issuer, meta: "{nope", wantErr: "decode OIDC discovery"},
		{name: "missing jwks_uri", issuer: issuer, meta: doc(issuer, "https://i/a", "https://i/t", ""), wantErr: "missing issuer, authorization_endpoint, token_endpoint, or jwks_uri"},
		{name: "missing issuer", issuer: issuer, meta: doc("", "https://i/a", "https://i/t", "https://i/j"), wantErr: "missing issuer"},
		{name: "issuer mismatch", issuer: issuer, meta: doc("https://evil.example", "https://i/a", "https://i/t", "https://i/j"), wantErr: "does not match"},
		{name: "http token endpoint rejected", issuer: issuer, meta: doc(issuer, "https://i/a", "http://i/t", "https://i/j"), wantErr: "token_endpoint must be an absolute HTTPS URL"},
		{name: "relative jwks rejected", issuer: issuer, meta: doc(issuer, "https://i/a", "https://i/t", "/jwks"), wantErr: "jwks_uri must be an absolute HTTPS URL"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			metadata = tc.meta
			got, err := providerCheck(context.Background(), tc.issuer, srv.Client())
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("err = %v, want contains %q", err, tc.wantErr)
				}
				return
			}
			if err != nil || got.Issuer != issuer || got.TokenEndpoint != "https://i/t" {
				t.Fatalf("got=%+v err=%v", got, err)
			}
		})
	}

	t.Run("untrusted certificate fails closed", func(t *testing.T) {
		metadata = good
		if _, err := providerCheck(context.Background(), issuer, &http.Client{}); err == nil || !strings.Contains(err.Error(), "OIDC discovery request failed") {
			t.Fatalf("err = %v", err)
		}
	})
}
