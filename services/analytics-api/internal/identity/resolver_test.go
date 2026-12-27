package identity

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// recordedRequest is what the fake identity service observed on the wire.
type recordedRequest struct {
	method, path, auth, contentType string
	body                            map[string]any
}

// identityServer is an httptest identity service that records requests and
// replies with a canned status and body.
type identityServer struct {
	*httptest.Server
	mu       sync.Mutex
	requests []recordedRequest
}

func newIdentityServer(t *testing.T, status int, reply string) *identityServer {
	t.Helper()
	s := &identityServer{}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		rec := recordedRequest{
			method:      r.Method,
			path:        r.URL.Path,
			auth:        r.Header.Get("Authorization"),
			contentType: r.Header.Get("Content-Type"),
		}
		_ = json.Unmarshal(raw, &rec.body)
		s.mu.Lock()
		s.requests = append(s.requests, rec)
		s.mu.Unlock()
		w.WriteHeader(status)
		_, _ = io.WriteString(w, reply)
	}))
	t.Cleanup(s.Close)
	return s
}

func (s *identityServer) seen() []recordedRequest {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]recordedRequest(nil), s.requests...)
}

type call struct {
	name string
	run  func(*HTTPResolver, []string) (map[string]string, error)
}

var calls = []call{
	{"users", func(r *HTTPResolver, ids []string) (map[string]string, error) {
		return r.ResolveUserIDs(context.Background(), ids)
	}},
	{"teams", func(r *HTTPResolver, ids []string) (map[string]string, error) {
		return r.ResolveTeamIDs(context.Background(), ids)
	}},
}

func TestResolveEmptyIDsReturnsEmptyMapsWithoutRequest(t *testing.T) {
	for _, c := range calls {
		for _, ids := range [][]string{nil, {}} {
			t.Run(c.name, func(t *testing.T) {
				srv := newIdentityServer(t, http.StatusOK, `{}`)
				got, err := c.run(&HTTPResolver{BaseURL: srv.URL, Token: "t"}, ids)
				if err != nil {
					t.Fatalf("err = %v, want nil", err)
				}
				if got == nil || len(got) != 0 {
					t.Fatalf("got = %#v, want empty non-nil map", got)
				}
				if n := len(srv.seen()); n != 0 {
					t.Fatalf("identity service received %d requests, want 0", n)
				}
			})
		}
	}
}

func TestResolveSendsAuthenticatedJSONRequest(t *testing.T) {
	tests := []struct {
		name     string
		baseSufx string
		token    string
		call     call
		wantAuth string
		wantUser any
		wantTeam any
	}{
		{"users trims slash and token", "/", "  secret-token\n", calls[0], "Bearer secret-token", []any{"u1", "u2"}, nil},
		{"teams multiple trailing slashes", "///", "secret-token", calls[1], "Bearer secret-token", nil, []any{"u1", "u2"}},
		{"users no trailing slash", "", "secret-token", calls[0], "Bearer secret-token", []any{"u1", "u2"}, nil},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			srv := newIdentityServer(t, http.StatusOK, `{}`)
			r := &HTTPResolver{BaseURL: srv.URL + tc.baseSufx, Token: tc.token}
			if _, err := tc.call.run(r, []string{"u1", "u2"}); err != nil {
				t.Fatalf("err = %v", err)
			}
			reqs := srv.seen()
			if len(reqs) != 1 {
				t.Fatalf("requests = %d, want 1", len(reqs))
			}
			got := reqs[0]
			if got.method != http.MethodPost {
				t.Errorf("method = %q, want POST", got.method)
			}
			if got.path != "/internal/identity/resolve-ids" {
				t.Errorf("path = %q, want /internal/identity/resolve-ids", got.path)
			}
			if got.auth != tc.wantAuth {
				t.Errorf("Authorization = %q, want %q", got.auth, tc.wantAuth)
			}
			if got.contentType != "application/json" {
				t.Errorf("Content-Type = %q, want application/json", got.contentType)
			}
			assertJSONList(t, got.body, "user_ids", tc.wantUser)
			assertJSONList(t, got.body, "team_ids", tc.wantTeam)
		})
	}
}

func assertJSONList(t *testing.T, body map[string]any, key string, want any) {
	t.Helper()
	got, present := body[key]
	if !present {
		t.Errorf("body missing key %q: %#v", key, body)
		return
	}
	if want == nil {
		if got != nil {
			t.Errorf("body[%q] = %#v, want null", key, got)
		}
		return
	}
	gs, ok := got.([]any)
	ws := want.([]any)
	if !ok || len(gs) != len(ws) {
		t.Errorf("body[%q] = %#v, want %#v", key, got, want)
		return
	}
	for i := range ws {
		if gs[i] != ws[i] {
			t.Errorf("body[%q][%d] = %#v, want %#v", key, i, gs[i], ws[i])
		}
	}
}

func TestResolveReturnsRequestedMap(t *testing.T) {
	reply := `{"users":{"u1":"Ada"},"teams":{"t1":"Acme"}}`
	tests := []struct {
		name string
		call call
		want map[string]string
	}{
		{"users returns users map", calls[0], map[string]string{"u1": "Ada"}},
		{"teams returns teams map", calls[1], map[string]string{"t1": "Acme"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			srv := newIdentityServer(t, http.StatusOK, reply)
			got, err := tc.call.run(&HTTPResolver{BaseURL: srv.URL, Token: "t"}, []string{"id"})
			if err != nil {
				t.Fatalf("err = %v", err)
			}
			if len(got) != len(tc.want) {
				t.Fatalf("got = %#v, want %#v", got, tc.want)
			}
			for k, v := range tc.want {
				if got[k] != v {
					t.Fatalf("got[%q] = %q, want %q", k, got[k], v)
				}
			}
		})
	}
}

func TestResolveNullOrMissingMapsBecomeEmptyNonNil(t *testing.T) {
	for _, reply := range []string{`{}`, `{"users":null,"teams":null}`} {
		for _, c := range calls {
			t.Run(c.name+" "+reply, func(t *testing.T) {
				srv := newIdentityServer(t, http.StatusOK, reply)
				got, err := c.run(&HTTPResolver{BaseURL: srv.URL, Token: "t"}, []string{"id"})
				if err != nil {
					t.Fatalf("err = %v", err)
				}
				if got == nil || len(got) != 0 {
					t.Fatalf("got = %#v, want empty non-nil map", got)
				}
			})
		}
	}
}

func TestResolveFailureStatusesReturnErrorNamingStatus(t *testing.T) {
	tests := []struct {
		name   string
		status int
		reply  string
		want   string
	}{
		{"unauthorized", http.StatusUnauthorized, `{"users":{"u1":"Ada"}}`, "status 401"},
		{"server error", http.StatusInternalServerError, ``, "status 500"},
		{"accepted is not ok", http.StatusAccepted, `{"users":{"u1":"Ada"}}`, "status 202"},
	}
	for _, tc := range tests {
		for _, c := range calls {
			t.Run(tc.name+" "+c.name, func(t *testing.T) {
				srv := newIdentityServer(t, tc.status, tc.reply)
				got, err := c.run(&HTTPResolver{BaseURL: srv.URL, Token: "t"}, []string{"id"})
				if err == nil || !strings.Contains(err.Error(), tc.want) {
					t.Fatalf("err = %v, want it to contain %q", err, tc.want)
				}
				if got != nil {
					t.Fatalf("got = %#v, want nil on error", got)
				}
			})
		}
	}
}

func TestResolveMalformedJSONReturnsError(t *testing.T) {
	for _, reply := range []string{`not json`, `{"users":`, `{"users":["a"]}`} {
		t.Run(reply, func(t *testing.T) {
			srv := newIdentityServer(t, http.StatusOK, reply)
			got, err := calls[0].run(&HTTPResolver{BaseURL: srv.URL, Token: "t"}, []string{"id"})
			if err == nil {
				t.Fatalf("err = nil, got = %#v, want decode error", got)
			}
		})
	}
}

func TestResolveTransportErrorIsReturned(t *testing.T) {
	srv := newIdentityServer(t, http.StatusOK, `{}`)
	base := srv.URL
	srv.Close()
	for _, c := range calls {
		t.Run(c.name, func(t *testing.T) {
			got, err := c.run(&HTTPResolver{BaseURL: base, Token: "t"}, []string{"id"})
			if err == nil || got != nil {
				t.Fatalf("got = %#v err = %v, want nil map and transport error", got, err)
			}
		})
	}
}

func TestResolveNilClientFallsBackToDefaultClient(t *testing.T) {
	srv := newIdentityServer(t, http.StatusOK, `{"users":{"u1":"Ada"}}`)
	got, err := (&HTTPResolver{BaseURL: srv.URL, Token: "t"}).ResolveUserIDs(context.Background(), []string{"u1"})
	if err != nil || got["u1"] != "Ada" {
		t.Fatalf("got = %#v err = %v, want Ada via default client", got, err)
	}
}

func TestResolveCanceledContextReturnsError(t *testing.T) {
	srv := newIdentityServer(t, http.StatusOK, `{}`)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := (&HTTPResolver{BaseURL: srv.URL, Token: "t"}).ResolveUserIDs(ctx, []string{"u1"})
	if err == nil {
		t.Fatal("err = nil, want context error")
	}
	if n := len(srv.seen()); n != 0 {
		t.Fatalf("identity service received %d requests after cancel, want 0", n)
	}
}

func TestResolveInvalidBaseURLReturnsError(t *testing.T) {
	_, err := (&HTTPResolver{BaseURL: "http://bad host\x7f", Token: "t"}).ResolveUserIDs(context.Background(), []string{"u1"})
	if err == nil {
		t.Fatal("err = nil, want request construction error")
	}
}
