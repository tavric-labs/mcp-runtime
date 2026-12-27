package credential

import (
	"context"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const tMetadata = "https://mcp.example.test/.well-known/oauth-protected-resource/demo/mcp"

// grantServer stands in for mcp-auth's token endpoint when a test needs to
// hand the gateway a tampered credential-access assertion. It reuses FakeAS for
// the JWKS and for minting access tokens, and signs assertions with its key.
type grantServer struct {
	*httptest.Server
	// mutate edits the assertion claims before they are signed.
	mutate func(claims map[string]any)
	// signingKey and typ override how the assertion is signed (nil / "" = valid).
	signingKey *rsa.PrivateKey
	typ        string
	seq        atomic.Int64
}

func newGrantServer(t *testing.T, as *FakeAS) *grantServer {
	g := &grantServer{}
	g.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		parts := strings.Split(r.PostForm.Get("subject_token"), ".")
		if len(parts) != 3 {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		raw, _ := base64.RawURLEncoding.DecodeString(parts[1])
		var subject map[string]any
		_ = json.Unmarshal(raw, &subject)
		clientID := r.PostForm.Get("client_id")
		now := time.Now()
		claims := map[string]any{
			"iss": as.Issuer(), "sub": subject["sub"], "aud": clientID, "azp": clientID,
			"resource": r.PostForm.Get("audience"), "sid": subject["sid"], "scope": subject["scope"], "token_use": "credential_access",
			"jti": fmt.Sprintf("grant-%d", g.seq.Add(1)), "iat": now.Unix(), "exp": now.Add(time.Minute).Unix(),
		}
		if g.mutate != nil {
			g.mutate(claims)
		}
		key, typ := g.signingKey, g.typ
		if key == nil {
			key = as.Key
		}
		if typ == "" {
			typ = "credential-access+jwt"
		}
		assertion := signJWT(as.t, key, "as-key", typ, claims)
		_ = json.NewEncoder(w).Encode(map[string]any{"access_token": assertion, "token_type": "N_A", "expires_in": 60,
			"issued_token_type": AssertionType})
	}))
	t.Cleanup(g.Server.Close)
	return g
}

// newAuthorizer builds an Authorizer against as. tokenEndpoint "" uses the
// FakeAS token endpoint.
func newAuthorizer(t *testing.T, as *FakeAS, tokenEndpoint string) *Authorizer {
	t.Helper()
	return newAuthorizerWith(t, as, func(f *cfgFixture) {
		if tokenEndpoint != "" {
			f.as()["token_endpoint"] = tokenEndpoint
		}
	})
}

func newAuthorizerWith(t *testing.T, as *FakeAS, mutate func(f *cfgFixture)) *Authorizer {
	t.Helper()
	f := newCfgFixture(t)
	f.raw["allow_insecure_http"] = true
	f.as()["issuer"] = as.Issuer()
	mutate(f)
	cfg, err := ParseConfig(f.json())
	if err != nil {
		t.Fatalf("config: %v", err)
	}
	return NewAuthorizer(cfg, func(Service) string { return tMetadata })
}

func authorize(a *Authorizer, header string) (Result, *Failure) {
	return a.Authorize(context.Background(), "demo", header)
}

// wantFailure asserts status, OAuth error code, message and the challenge.
func wantFailure(t *testing.T, got *Failure, status int, code, message, challengeHas string) {
	t.Helper()
	if got == nil {
		t.Fatalf("request authorised, want %d %s", status, code)
	}
	if got.Status != status || got.Code != code || got.Message != message {
		t.Fatalf("failure = %d %q %q, want %d %q %q", got.Status, got.Code, got.Message, status, code, message)
	}
	challenge := got.Headers["WWW-Authenticate"]
	if challengeHas == "" {
		if len(got.Headers) != 0 {
			t.Fatalf("unexpected headers %v", got.Headers)
		}
		return
	}
	if !strings.HasPrefix(challenge, "Bearer ") || !strings.Contains(challenge, challengeHas) {
		t.Fatalf("WWW-Authenticate = %q, want a Bearer challenge containing %q", challenge, challengeHas)
	}
}

func TestAuthorizeAcceptsAValidTokenAndReportsTheSession(t *testing.T) {
	as := NewFakeAS(t)
	a := newAuthorizer(t, as, "")
	before := time.Now()
	res, fail := authorize(a, "Bearer "+as.Token(TokenOpts{Subject: "alice", ExpiresIn: 10 * time.Minute}))
	if fail != nil {
		t.Fatalf("valid token refused: %+v", fail)
	}
	if res.Identity != (Identity{Issuer: as.Issuer(), Subject: "alice"}) {
		t.Errorf("identity = %+v", res.Identity)
	}
	if d := res.SessionExpiry.Sub(before); d < 9*time.Minute || d > 11*time.Minute {
		t.Errorf("session expiry is %v from now, want about the access token's 10m", d)
	}
}

func TestAuthorizeRejectsBadBearerCredentials(t *testing.T) {
	as := NewFakeAS(t)
	otherKey := newKey(t)
	a := newAuthorizer(t, as, "")
	const required = `scope="tools:read"`
	tests := []struct {
		name          string
		header        string
		status        int
		code, message string
		challengeHas  string
	}{
		{"no header", "", 401, "unauthorized", "authentication required", `resource_metadata="` + tMetadata + `"`},
		{"basic scheme", "Basic abc", 401, "unauthorized", "authentication required", required},
		{"scheme only", "Bearer", 401, "unauthorized", "authentication required", required},
		{"two token fields", "Bearer a b", 401, "unauthorized", "authentication required", required},
		{"not a jwt", "Bearer not-a-jwt", 401, "invalid_token", "token is invalid", `error="invalid_token"`},
		{"signed by another key", "Bearer " + as.Token(TokenOpts{Key: otherKey}), 401, "invalid_token", "token is invalid", `error="invalid_token"`},
		{"expired", "Bearer " + as.Token(TokenOpts{ExpiresIn: -time.Minute}), 401, "invalid_token", "token is invalid", `error="invalid_token"`},
		{"audience is another resource", "Bearer " + as.Token(TokenOpts{Resource: "https://mcp.example.test/other/mcp"}), 401, "invalid_token", "token is invalid", `error="invalid_token"`},
		{"issued by another issuer", "Bearer " + as.Token(TokenOpts{Issuer: "https://evil.example.test"}), 401, "invalid_token", "token is invalid", `error="invalid_token"`},
		{"required scope missing", "Bearer " + as.Token(TokenOpts{Scope: "tools:write"}), 403, "insufficient_scope", "required scope is missing", `error="insufficient_scope"`},
		{"no session claim", "Bearer " + as.Token(TokenOpts{NoSession: true}), 401, "invalid_token", "token has no session", `error="invalid_token"`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, fail := authorize(a, tc.header)
			wantFailure(t, fail, tc.status, tc.code, tc.message, tc.challengeHas)
		})
	}
	if n := as.Exchanges.Load(); n != 0 {
		t.Errorf("the token endpoint was reached %d times for requests refused before exchange", n)
	}
}

func TestAuthorizeMapsTokenEndpointOutcomes(t *testing.T) {
	tests := []struct {
		name          string
		status        int
		httpStatus    int
		code, message string
		challengeHas  string
	}{
		{"subject token rejected or session ended", 400, 401, "invalid_token", "session is not active", `error="invalid_token"`},
		{"access denied", 403, 403, "insufficient_scope", "access denied", `error="insufficient_scope"`},
		// 401 is mcp-auth rejecting this gateway's own client credentials: an operator
		// problem, reported to the caller as unavailable, never as the user's failure.
		{"gateway client rejected", 401, 503, "authorization_unavailable", "authorization service error", ""},
		{"server error", 500, 503, "authorization_unavailable", "authorization service error", ""},
		{"other client error", 418, 503, "authorization_unavailable", "authorization service error", ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			as := NewFakeAS(t)
			a := newAuthorizer(t, as, "")
			as.FailExchange(tc.status)
			_, fail := authorize(a, "Bearer "+as.Token(TokenOpts{}))
			wantFailure(t, fail, tc.httpStatus, tc.code, tc.message, tc.challengeHas)
		})
	}
}

func TestAuthorizeRefusesARevokedSessionOnTheNextRequest(t *testing.T) {
	as := NewFakeAS(t)
	a := newAuthorizer(t, as, "")
	token := as.Token(TokenOpts{SessionID: "session-9"})
	if _, fail := authorize(a, "Bearer "+token); fail != nil {
		t.Fatalf("active session refused: %+v", fail)
	}
	as.Revoke("session-9")
	_, fail := authorize(a, "Bearer "+token)
	wantFailure(t, fail, 401, "invalid_token", "session is not active", `error="invalid_token"`)
}

func TestAuthorizeReportsAnUnreachableTokenEndpointAsUnavailable(t *testing.T) {
	as := NewFakeAS(t)
	dead := httptest.NewServer(http.NotFoundHandler())
	url := dead.URL + "/token"
	dead.Close()
	a := newAuthorizer(t, as, url)
	_, fail := authorize(a, "Bearer "+as.Token(TokenOpts{}))
	wantFailure(t, fail, 503, "authorization_unavailable", "authorization service error", "")
}

func TestAuthorizeRejectsAnAssertionThatDoesNotMatchTheRequest(t *testing.T) {
	otherKey := newKey(t)
	tests := []struct {
		name   string
		mutate func(claims map[string]any)
		key    *rsa.PrivateKey
		typ    string
	}{
		{name: "subject differs", mutate: func(c map[string]any) { c["sub"] = "mallory" }},
		{name: "session differs", mutate: func(c map[string]any) { c["sid"] = "another-session" }},
		{name: "resource differs", mutate: func(c map[string]any) { c["resource"] = "https://mcp.example.test/other/mcp" }},
		{name: "token use is not credential access", mutate: func(c map[string]any) { c["token_use"] = "access" }},
		{name: "token use missing", mutate: func(c map[string]any) { delete(c, "token_use") }},
		{name: "jti missing", mutate: func(c map[string]any) { delete(c, "jti") }},
		{name: "jti empty", mutate: func(c map[string]any) { c["jti"] = "" }},
		{name: "exp missing", mutate: func(c map[string]any) { delete(c, "exp") }},
		{name: "assertion expired", mutate: func(c map[string]any) { c["exp"] = time.Now().Add(-time.Minute).Unix() }},
		{name: "audience is another client", mutate: func(c map[string]any) { c["aud"] = "gateway-other" }},
		{name: "signed by another key", key: otherKey},
		{name: "wrong JOSE type", typ: "at+jwt"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			as := NewFakeAS(t)
			g := newGrantServer(t, as)
			g.mutate, g.signingKey, g.typ = tc.mutate, tc.key, tc.typ
			a := newAuthorizer(t, as, g.URL+"/token")
			_, fail := authorize(a, "Bearer "+as.Token(TokenOpts{Subject: "alice", SessionID: "session-1"}))
			wantFailure(t, fail, 502, "authorization_invalid", "authorization response rejected", "")
		})
	}
	t.Run("untampered assertion is accepted", func(t *testing.T) {
		as := NewFakeAS(t)
		g := newGrantServer(t, as)
		a := newAuthorizer(t, as, g.URL+"/token")
		if _, fail := authorize(a, "Bearer "+as.Token(TokenOpts{})); fail != nil {
			t.Fatalf("control case refused: %+v", fail)
		}
	})
}

func TestAuthorizeRefusesAReplayedAssertion(t *testing.T) {
	as := NewFakeAS(t)
	g := newGrantServer(t, as)
	g.mutate = func(c map[string]any) { c["jti"] = "replayed-jti" }
	a := newAuthorizer(t, as, g.URL+"/token")
	token := "Bearer " + as.Token(TokenOpts{})
	if _, fail := authorize(a, token); fail != nil {
		t.Fatalf("first presentation refused: %+v", fail)
	}
	_, fail := authorize(a, token)
	wantFailure(t, fail, 502, "authorization_invalid", "authorization response rejected", "")

	// Assertions with distinct ids keep working: only a repeated id is refused.
	g.mutate = nil
	for i := 0; i < 2; i++ {
		if _, fail := authorize(a, token); fail != nil {
			t.Fatalf("fresh assertion %d refused: %+v", i, fail)
		}
	}
}

func TestAuthorizerDoesNotFollowRedirects(t *testing.T) {
	// Each case points one authorization-server endpoint at a redirector whose
	// target would answer correctly, so following the redirect would let the
	// request succeed (JWKS) or reach the target (token endpoint).
	tests := []struct {
		name          string
		endpoint      string // authorization_server key to redirect
		wantStatus    int
		wantCode      string
		wantMessage   string
		wantChallenge string
	}{
		{"jwks", "jwks_uri", 401, "invalid_token", "token is invalid", `error="invalid_token"`},
		{"token endpoint", "token_endpoint", 503, "authorization_unavailable", "authorization service error", ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			as := NewFakeAS(t)
			var hits atomic.Int64
			target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				hits.Add(1)
				as.handle(w, r) // would serve a valid JWKS or token response
			}))
			t.Cleanup(target.Close)
			redirector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				http.Redirect(w, r, target.URL+r.URL.Path, http.StatusFound)
			}))
			t.Cleanup(redirector.Close)
			path := map[string]string{"jwks_uri": "/.well-known/jwks.json", "token_endpoint": "/token"}[tc.endpoint]
			a := newAuthorizerWith(t, as, func(f *cfgFixture) { f.as()[tc.endpoint] = redirector.URL + path })
			_, fail := authorize(a, "Bearer "+as.Token(TokenOpts{}))
			wantFailure(t, fail, tc.wantStatus, tc.wantCode, tc.wantMessage, tc.wantChallenge)
			if hits.Load() != 0 {
				t.Fatalf("the redirect target received %d requests, want 0", hits.Load())
			}
		})
	}
}
