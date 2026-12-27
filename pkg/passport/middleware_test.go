package passport

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

type b4PrincipalResolver struct {
	principal Principal
	err       error
}

func (r b4PrincipalResolver) PrincipalForUserID(context.Context, string) (Principal, error) {
	return r.principal, r.err
}

type b4KeyResolver struct {
	principal Principal
	ok        bool
	err       error
}

func (r b4KeyResolver) ResolveAPIKey(context.Context, string) (Principal, bool, error) {
	return r.principal, r.ok, r.err
}

func b4Serve(t *testing.T, h http.Handler, headers map[string]string) (*httptest.ResponseRecorder, *Principal) {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec, nil
}

func b4Envelope(t *testing.T, rec *httptest.ResponseRecorder) (string, string) {
	t.Helper()
	var body map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode body %q: %v", rec.Body.String(), err)
	}
	return body["error"], body["message"]
}

func TestAuthenticatorMiddleware(t *testing.T) {
	signer, verifier := testKeys(t)
	bearer := func(p Principal, aud string) string {
		token, err := Sign(signer, p, time.Minute, []string{aud})
		if err != nil {
			t.Fatal(err)
		}
		return "Bearer " + token
	}
	jwtPrincipal := Principal{Role: RoleUser, Subject: "user-1", Email: "jwt@example.com", AuthType: "platform_jwt", APIKeyID: "key-jwt"}
	base := Authenticator{
		Verifier:       verifier,
		Audience:       AudiencePlatform,
		ServiceAPIKeys: map[string]struct{}{"svc-key": {}, "adm-key": {}},
		AdminAPIKeys:   map[string]struct{}{"adm-key": {}},
	}
	with := func(mod func(*Authenticator)) Authenticator {
		a := base
		mod(&a)
		return a
	}
	cases := []struct {
		name        string
		auth        Authenticator
		headers     map[string]string
		wantStatus  int
		wantCode    string
		wantMessage string
		wantRole    string
		wantUserID  string
		wantEmail   string
		wantAPIKey  string
	}{
		{name: "no credentials", auth: base, wantStatus: 401, wantCode: "unauthorized", wantMessage: "authentication required"},
		{name: "service key is user", auth: base, headers: map[string]string{"x-api-key": "svc-key"}, wantStatus: 200, wantRole: RoleUser},
		{name: "admin key is admin", auth: base, headers: map[string]string{"x-api-key": "adm-key"}, wantStatus: 200, wantRole: RoleAdmin},
		{name: "invalid api key without bearer", auth: base, headers: map[string]string{"x-api-key": "nope"}, wantStatus: 401, wantCode: "unauthorized", wantMessage: "authentication required"},
		{name: "wrong audience jwt", auth: base, headers: map[string]string{"authorization": bearer(jwtPrincipal, AudienceRuntime)}, wantStatus: 401, wantCode: "unauthorized", wantMessage: "authentication required"},
		{name: "valid jwt without resolver", auth: base, headers: map[string]string{"authorization": bearer(jwtPrincipal, AudiencePlatform)}, wantStatus: 200, wantRole: RoleUser, wantUserID: "user-1", wantEmail: "jwt@example.com", wantAPIKey: "key-jwt"},
		{
			name:       "user key resolver error",
			auth:       with(func(a *Authenticator) { a.UserKeyResolver = b4KeyResolver{err: errors.New("db down")} }),
			headers:    map[string]string{"x-api-key": "other"},
			wantStatus: 500, wantCode: "auth_failed", wantMessage: "authentication failed",
		},
		{
			name: "user key resolver accepts",
			auth: with(func(a *Authenticator) {
				a.UserKeyResolver = b4KeyResolver{ok: true, principal: Principal{Role: RoleUser, Subject: "u9"}}
			}),
			headers:    map[string]string{"x-api-key": "other"},
			wantStatus: 200, wantRole: RoleUser, wantUserID: "u9",
		},
		{
			name:       "resolver unexpected error",
			auth:       with(func(a *Authenticator) { a.Principals = b4PrincipalResolver{err: errors.New("boom")} }),
			headers:    map[string]string{"authorization": bearer(jwtPrincipal, AudiencePlatform)},
			wantStatus: 500, wantCode: "auth_failed", wantMessage: "authentication failed",
		},
		{
			name:       "deactivated account",
			auth:       with(func(a *Authenticator) { a.Principals = b4PrincipalResolver{err: sql.ErrNoRows} }),
			headers:    map[string]string{"authorization": bearer(jwtPrincipal, AudiencePlatform)},
			wantStatus: 401, wantCode: "unauthorized", wantMessage: "authentication required",
		},
		{
			name: "resolver subject mismatch",
			auth: with(func(a *Authenticator) {
				a.Principals = b4PrincipalResolver{principal: Principal{Subject: "someone-else", Role: RoleAdmin}}
			}),
			headers:    map[string]string{"authorization": bearer(jwtPrincipal, AudiencePlatform)},
			wantStatus: 500, wantCode: "auth_failed", wantMessage: "authentication failed",
		},
		{
			name: "jwt without subject fails closed when resolver set",
			auth: with(func(a *Authenticator) {
				a.Principals = b4PrincipalResolver{principal: Principal{Subject: "", Role: RoleAdmin}}
			}),
			headers:    map[string]string{"authorization": bearer(Principal{Subject: " "}, AudiencePlatform)},
			wantStatus: 401, wantCode: "unauthorized", wantMessage: "authentication required",
		},
		{
			name: "current role wins and auth type kept",
			auth: with(func(a *Authenticator) {
				a.Principals = b4PrincipalResolver{principal: Principal{Subject: "user-1", Role: RoleAdmin, Email: "now@example.com", AuthType: "ignored", APIKeyID: "ignored"}}
			}),
			headers:    map[string]string{"authorization": bearer(jwtPrincipal, AudiencePlatform)},
			wantStatus: 200, wantRole: RoleAdmin, wantUserID: "user-1", wantEmail: "now@example.com", wantAPIKey: "key-jwt",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var got Principal
			reached := false
			h := tc.auth.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				reached = true
				got, _ = FromContext(r.Context())
				w.WriteHeader(http.StatusOK)
			}))
			rec, _ := b4Serve(t, h, tc.headers)
			if rec.Code != tc.wantStatus {
				t.Fatalf("status=%d want %d body=%s", rec.Code, tc.wantStatus, rec.Body.String())
			}
			if reached != (tc.wantStatus == 200) {
				t.Fatalf("next reached=%v for status %d", reached, rec.Code)
			}
			if tc.wantStatus != 200 {
				code, msg := b4Envelope(t, rec)
				if code != tc.wantCode || msg != tc.wantMessage {
					t.Fatalf("envelope=(%q,%q) want (%q,%q)", code, msg, tc.wantCode, tc.wantMessage)
				}
				return
			}
			if got.Role != tc.wantRole || got.UserID() != tc.wantUserID || got.Email != tc.wantEmail || got.APIKeyID != tc.wantAPIKey {
				t.Fatalf("principal=%+v", got)
			}
		})
	}
}

func TestAuthenticatorMiddlewareAuthTypeFromToken(t *testing.T) {
	signer, verifier := testKeys(t)
	token, err := Sign(signer, Principal{Role: RoleUser, Subject: "user-1", AuthType: "platform_jwt"}, time.Minute, []string{AudiencePlatform})
	if err != nil {
		t.Fatal(err)
	}
	a := Authenticator{Verifier: verifier, Audience: AudiencePlatform, Principals: b4PrincipalResolver{principal: Principal{Subject: "user-1", Role: RoleUser, AuthType: "stale"}}}
	var got Principal
	h := a.Middleware(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { got, _ = FromContext(r.Context()) }))
	b4Serve(t, h, map[string]string{"authorization": "Bearer " + token})
	if got.AuthType != "platform_jwt" {
		t.Fatalf("AuthType=%q want platform_jwt", got.AuthType)
	}
}

func TestRequireRole(t *testing.T) {
	cases := []struct {
		name      string
		principal *Principal
		want      int
	}{
		{"admin allowed", &Principal{Role: RoleAdmin}, 200},
		{"service admin allowed", &Principal{Role: RoleAdmin, IsService: true}, 200},
		{"user denied", &Principal{Role: RoleUser}, 403},
		{"no principal denied", nil, 403},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			reached := false
			h := Authenticator{}.RequireRole(RoleAdmin, http.HandlerFunc(func(http.ResponseWriter, *http.Request) { reached = true }))
			req := httptest.NewRequest(http.MethodGet, "/", nil)
			if tc.principal != nil {
				req = req.WithContext(WithPrincipal(req.Context(), *tc.principal))
			}
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != tc.want {
				t.Fatalf("status=%d want %d", rec.Code, tc.want)
			}
			if reached != (tc.want == 200) {
				t.Fatalf("next reached=%v", reached)
			}
			if tc.want == 403 {
				if code, msg := b4Envelope(t, rec); code != "forbidden" || msg != "insufficient permissions" {
					t.Fatalf("envelope=(%q,%q)", code, msg)
				}
			}
		})
	}
}
