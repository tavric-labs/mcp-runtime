package auth_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v4"

	"mcp-platform-api/auth"
	"mcp-platform-api/internal/platformstore"
)

var errUnauthorized = errors.New("unauthorized")

// recordingBackend is a state-holding PasswordLoginBackend. It records audit
// events so tests can assert what was written, not how often.
type recordingBackend struct {
	audits   []platformstore.AuditEvent
	tokenErr error
}

func (b *recordingBackend) AuthenticatePassword(context.Context, string, string) (platformstore.User, bool, error) {
	return platformstore.User{}, false, nil
}

func (b *recordingBackend) CreateAccessToken(u platformstore.User, _ time.Duration) (string, error) {
	if b.tokenErr != nil {
		return "", b.tokenErr
	}
	return "platform-token-for-" + u.ID, nil
}

func (b *recordingBackend) WriteAudit(_ context.Context, ev platformstore.AuditEvent) {
	b.audits = append(b.audits, ev)
}

func unsignedIDToken(t *testing.T, email string) string {
	t.Helper()
	claims := jwt.MapClaims{"sub": "oidc-sub"}
	if email != "" {
		claims["email"] = email
	}
	s, err := jwt.NewWithClaims(jwt.SigningMethodNone, claims).SignedString(jwt.UnsafeAllowNoneSignatureType)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

type oidcCall struct {
	backend      auth.PasswordLoginBackend
	method       string
	body         string
	issuer       string
	audience     string
	authenticate func(*http.Request) (platformstore.Principal, bool, error)
	hook         func(context.Context, string) (platformstore.User, error)
}

func (c oidcCall) do() *httptest.ResponseRecorder {
	method := c.method
	if method == "" {
		method = http.MethodPost
	}
	issuer, audience := c.issuer, c.audience
	if issuer == "" && audience == "" {
		issuer, audience = "https://idp.example.test", "platform"
	}
	rec := httptest.NewRecorder()
	r := httptest.NewRequest(method, "/api/v1/auth/oidc", strings.NewReader(c.body))
	r.RemoteAddr = "203.0.113.7:1234"
	auth.HandleOIDCLogin(rec, r, c.backend, c.authenticate, c.hook, errUnauthorized,
		func(*http.Request) string { return "203.0.113.7" },
		func(*http.Request) string { return "test" },
		func(w http.ResponseWriter, status int, v any) {
			w.Header().Set("content-type", "application/json")
			w.WriteHeader(status)
			_ = json.NewEncoder(w).Encode(v)
		},
		func(w http.ResponseWriter, _ error) {
			http.Error(w, `{"error":"invalid_request_body"}`, http.StatusBadRequest)
		},
		time.Hour, 4096, issuer, audience)
	return rec
}

func oidcPrincipal(subject, email string) platformstore.Principal {
	return platformstore.Principal{AuthType: "oidc_jwt", Subject: subject, Email: email, Role: "user", Namespace: "team-a"}
}

func bodyFor(token string) string {
	b, _ := json.Marshal(map[string]string{"id_token": token})
	return string(b)
}

func TestHandleOIDCLoginRejections(t *testing.T) {
	token := unsignedIDToken(t, "Alice@Example.com")
	okAuth := func(*http.Request) (platformstore.Principal, bool, error) {
		return oidcPrincipal("u-1", "alice@example.com"), true, nil
	}
	denyAuth := func(*http.Request) (platformstore.Principal, bool, error) {
		return platformstore.Principal{}, false, nil
	}

	tests := []struct {
		name       string
		call       oidcCall
		wantStatus int
		wantCode   string
		wantAudit  string // expected audit status; "" means no audit
		wantRes    string
	}{
		{"backend missing", oidcCall{body: bodyFor(token), authenticate: okAuth}, 503, "service_unavailable", "", ""},
		{"GET not allowed", oidcCall{backend: &recordingBackend{}, method: http.MethodGet, authenticate: okAuth}, 405, "method_not_allowed", "", ""},
		{"issuer blank", oidcCall{backend: &recordingBackend{}, issuer: " ", audience: "platform", body: bodyFor(token), authenticate: okAuth}, 503, "service_unavailable", "", ""},
		{"audience blank", oidcCall{backend: &recordingBackend{}, issuer: "https://idp.example.test", audience: " ", body: bodyFor(token), authenticate: okAuth}, 503, "service_unavailable", "", ""},
		{"malformed body", oidcCall{backend: &recordingBackend{}, body: "{", authenticate: okAuth}, 400, "invalid_request_body", "", ""},
		{"blank id token", oidcCall{backend: &recordingBackend{}, body: bodyFor("   "), authenticate: okAuth}, 400, "invalid_request_body", "", ""},
		{"token not authenticated is 401 and audited as denied", oidcCall{backend: &recordingBackend{}, body: bodyFor(token), authenticate: denyAuth}, 401, "unauthorized", "denied", "alice@example.com"},
		{"verifier error is 500 and audited as error", oidcCall{backend: &recordingBackend{}, body: bodyFor(token), authenticate: func(*http.Request) (platformstore.Principal, bool, error) {
			return platformstore.Principal{}, false, errors.New("jwks fetch failed")
		}}, 500, "auth_failed", "error", "alice@example.com"},
		{"non-oidc principal is 401", oidcCall{backend: &recordingBackend{}, body: bodyFor(token), authenticate: func(*http.Request) (platformstore.Principal, bool, error) {
			return platformstore.Principal{AuthType: "api_key", Subject: "u-1", Email: "alice@example.com"}, true, nil
		}}, 401, "unauthorized", "denied", "alice@example.com"},
		{"unknown user without subject is 401", oidcCall{backend: &recordingBackend{}, body: bodyFor(token), authenticate: func(*http.Request) (platformstore.Principal, bool, error) {
			return oidcPrincipal("", "alice@example.com"), true, nil
		}}, 401, "unauthorized", "denied", "alice@example.com"},
		{"unknown user without email is 401", oidcCall{backend: &recordingBackend{}, body: bodyFor(token), authenticate: func(*http.Request) (platformstore.Principal, bool, error) {
			return oidcPrincipal("u-1", ""), true, nil
		}}, 401, "unauthorized", "denied", "alice@example.com"},
		{"hook failure is 500", oidcCall{backend: &recordingBackend{}, body: bodyFor(unsignedIDToken(t, "")), hook: func(context.Context, string) (platformstore.User, error) {
			return platformstore.User{}, errors.New("db down")
		}}, 500, "auth_failed", "error", "unknown"},
		{"hook unauthorized uses hook user email as audit resource", oidcCall{backend: &recordingBackend{}, body: bodyFor("not-a-jwt"), hook: func(context.Context, string) (platformstore.User, error) {
			return platformstore.User{Email: " Bob@Example.com "}, errUnauthorized
		}}, 401, "unauthorized", "denied", "bob@example.com"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			rec := tc.call.do()
			if rec.Code != tc.wantStatus {
				t.Fatalf("status=%d body=%s, want %d", rec.Code, rec.Body, tc.wantStatus)
			}
			var body map[string]any
			if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || body["error"] != tc.wantCode {
				t.Fatalf("body=%s, want error code %q", rec.Body, tc.wantCode)
			}
			if tc.wantStatus == 503 {
				want := "platform identity database not configured"
				if tc.call.backend != nil {
					want = "oidc not configured"
				}
				if !strings.Contains(rec.Body.String(), want) {
					t.Errorf("body=%s, want message %q", rec.Body, want)
				}
			}
			if tc.call.method == http.MethodGet && rec.Header().Get("allow") != "POST" {
				t.Errorf("allow=%q, want POST", rec.Header().Get("allow"))
			}
			if strings.Contains(rec.Body.String(), "access_token") {
				t.Errorf("rejection leaked a platform token: %s", rec.Body)
			}
			b, _ := tc.call.backend.(*recordingBackend)
			if b == nil {
				return
			}
			if tc.wantAudit == "" {
				if len(b.audits) != 0 {
					t.Fatalf("unexpected audit events: %+v", b.audits)
				}
				return
			}
			if len(b.audits) != 1 {
				t.Fatalf("audit events=%+v, want exactly one", b.audits)
			}
			ev := b.audits[0]
			if ev.Action != "oidc_login" || ev.Status != tc.wantAudit || ev.Resource != tc.wantRes || ev.Source != "test:oidc" || ev.ActorIP != "203.0.113.7" {
				t.Errorf("audit=%+v, want status=%q resource=%q", ev, tc.wantAudit, tc.wantRes)
			}
			if strings.Contains(ev.Resource+ev.Message, token) {
				t.Errorf("audit leaked the id token: %+v", ev)
			}
		})
	}
}

func TestHandleOIDCLoginSuccess(t *testing.T) {
	token := unsignedIDToken(t, "alice@example.com")
	b := &recordingBackend{}
	var sawBearer string
	rec := oidcCall{backend: b, body: bodyFor(token), authenticate: func(r *http.Request) (platformstore.Principal, bool, error) {
		sawBearer = r.Header.Get("authorization")
		return oidcPrincipal("u-1", "alice@example.com"), true, nil
	}}.do()
	var body struct {
		AccessToken string `json:"access_token"`
		TokenType   string `json:"token_type"`
		ExpiresIn   int    `json:"expires_in"`
		User        struct{ ID, Email, Namespace string }
	}
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &body) != nil {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body)
	}
	if body.AccessToken != "platform-token-for-u-1" || body.TokenType != "bearer" || body.ExpiresIn != 3600 || body.User.Email != "alice@example.com" {
		t.Errorf("body=%s", rec.Body)
	}
	if sawBearer != "Bearer "+token {
		t.Errorf("verifier got authorization %q, want the presented id token as a bearer", sawBearer)
	}
	if len(b.audits) != 1 || b.audits[0].Status != "success" || b.audits[0].UserID != "u-1" || b.audits[0].AuthIdentity != "oidc:alice@example.com" {
		t.Errorf("audit=%+v", b.audits)
	}
	if strings.Contains(rec.Body.String(), token) {
		t.Error("response echoed the id token")
	}

	t.Run("token issuance failure is 500 without success audit", func(t *testing.T) {
		b := &recordingBackend{tokenErr: errors.New("signer down")}
		rec := oidcCall{backend: b, body: bodyFor(token), authenticate: func(*http.Request) (platformstore.Principal, bool, error) {
			return oidcPrincipal("u-1", "alice@example.com"), true, nil
		}}.do()
		if rec.Code != 500 || !strings.Contains(rec.Body.String(), "failed to issue token") || len(b.audits) != 0 {
			t.Fatalf("status=%d body=%s audits=%+v", rec.Code, rec.Body, b.audits)
		}
	})
}

func TestResolveOIDCLoginUser(t *testing.T) {
	tests := []struct {
		name      string
		p         platformstore.Principal
		ok        bool
		err       error
		wantUser  platformstore.User
		wantUnaut bool
		wantErr   bool
	}{
		{"valid oidc principal", oidcPrincipal("u-1", "a@example.com"), true, nil, platformstore.User{ID: "u-1", Email: "a@example.com", Role: "user", Namespace: "team-a"}, false, false},
		{"not authenticated", platformstore.Principal{}, false, nil, platformstore.User{}, true, true},
		{"wrong auth type", platformstore.Principal{AuthType: "api_key", Subject: "u", Email: "a@example.com"}, true, nil, platformstore.User{}, true, true},
		{"missing subject", oidcPrincipal("", "a@example.com"), true, nil, platformstore.User{}, true, true},
		{"missing email", oidcPrincipal("u-1", ""), true, nil, platformstore.User{}, true, true},
		{"verifier error is not unauthorized", platformstore.Principal{}, false, errors.New("boom"), platformstore.User{}, false, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := auth.ResolveOIDCLoginUser(context.Background(), "tok", func(*http.Request) (platformstore.Principal, bool, error) {
				return tc.p, tc.ok, tc.err
			}, errUnauthorized)
			if (err != nil) != tc.wantErr || errors.Is(err, errUnauthorized) != tc.wantUnaut {
				t.Fatalf("err=%v, wantErr=%v wantUnauthorized=%v", err, tc.wantErr, tc.wantUnaut)
			}
			if got != tc.wantUser {
				t.Errorf("user=%+v, want %+v", got, tc.wantUser)
			}
		})
	}
}

func TestOIDCAuditResource(t *testing.T) {
	valid := unsignedIDToken(t, "  Alice@Example.COM ")
	noEmail := unsignedIDToken(t, "")
	tests := []struct {
		name  string
		token string
		want  string
	}{
		{"empty token", "", "unknown"},
		{"whitespace token", "   ", "unknown"},
		{"malformed token", "secret-looking-not-a-jwt", "unknown"},
		{"two segments only", "aaa.bbb", "unknown"},
		{"valid token without email", noEmail, "unknown"},
		{"valid token normalizes email", valid, "alice@example.com"},
		{"surrounding whitespace on token", "  " + valid + "  ", "alice@example.com"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := auth.OIDCAuditResource(tc.token)
			if got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
			if tc.token != "" && strings.TrimSpace(tc.token) != "" && strings.Contains(got, strings.TrimSpace(tc.token)) {
				t.Errorf("output contains token material: %q", got)
			}
		})
	}
}
