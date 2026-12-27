//go:build darwin || linux

package adapterservice

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

const (
	protectListen = "127.0.0.1:8765"
	protectToken  = "local-token-fake"
)

func protectWorker(sessionExpires time.Time, certExpires time.Time) *worker {
	w := &worker{p: Profile{Name: "p", Listen: protectListen, LocalToken: protectToken, SessionExpires: sessionExpires}}
	if !certExpires.IsZero() {
		w.expiry.Store(certExpires.Unix())
	}
	return w
}

func TestAdapterdProtectLocalAuthAndSessionExpiry(t *testing.T) {
	future, past := time.Now().Add(time.Hour), time.Now().Add(-time.Hour)
	tests := []struct {
		name        string
		certExpires time.Time
		session     time.Time
		host        string
		headers     map[string][]string
		want        int
		wantBody    string
		wantNext    bool
	}{
		{name: "allowed", certExpires: future, session: future, host: protectListen, headers: map[string][]string{LocalCredentialHeader: {protectToken}}, want: http.StatusNoContent, wantNext: true},
		{name: "dns rebinding host", certExpires: future, session: future, host: "evil.example:8765", headers: map[string][]string{LocalCredentialHeader: {protectToken}}, want: 401, wantBody: "local client authentication required"},
		{name: "browser origin", certExpires: future, session: future, host: protectListen, headers: map[string][]string{LocalCredentialHeader: {protectToken}, "Origin": {"https://evil.example"}}, want: 401, wantBody: "local client authentication required"},
		{name: "missing credential", certExpires: future, session: future, host: protectListen, want: 401, wantBody: "local client authentication required"},
		{name: "duplicate credential headers", certExpires: future, session: future, host: protectListen, headers: map[string][]string{LocalCredentialHeader: {protectToken, protectToken}}, want: 401, wantBody: "local client authentication required"},
		{name: "wrong token", certExpires: future, session: future, host: protectListen, headers: map[string][]string{LocalCredentialHeader: {"nope"}}, want: 401, wantBody: "local client authentication required"},
		{name: "empty token", certExpires: future, session: future, host: protectListen, headers: map[string][]string{LocalCredentialHeader: {""}}, want: 401, wantBody: "local client authentication required"},
		{name: "certificate never issued", session: future, host: protectListen, headers: map[string][]string{LocalCredentialHeader: {protectToken}}, want: 503, wantBody: "certificate or session unavailable"},
		{name: "certificate expired", certExpires: past, session: future, host: protectListen, headers: map[string][]string{LocalCredentialHeader: {protectToken}}, want: 503, wantBody: "certificate or session unavailable"},
		{name: "session expired", certExpires: future, session: past, host: protectListen, headers: map[string][]string{LocalCredentialHeader: {protectToken}}, want: 503, wantBody: "certificate or session unavailable"},
		{name: "bad token beats expired session", certExpires: past, session: past, host: protectListen, headers: map[string][]string{LocalCredentialHeader: {"nope"}}, want: 401, wantBody: "local client authentication required"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var seen http.Header
			next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				seen = r.Header.Clone()
				w.WriteHeader(http.StatusNoContent)
			})
			r := httptest.NewRequest("POST", "http://"+tc.host+"/mcp", nil)
			r.Host = tc.host
			for k, vs := range tc.headers {
				for _, v := range vs {
					r.Header.Add(k, v)
				}
			}
			r.Header.Set("Authorization", "Bearer upstream-fake")
			out := httptest.NewRecorder()
			protectWorker(tc.session, tc.certExpires).protect(next).ServeHTTP(out, r)
			if out.Code != tc.want || !strings.Contains(out.Body.String(), tc.wantBody) {
				t.Fatalf("status=%d body=%q", out.Code, out.Body.String())
			}
			if (seen != nil) != tc.wantNext {
				t.Fatalf("next called=%v want %v", seen != nil, tc.wantNext)
			}
			if tc.wantNext {
				if seen.Get(LocalCredentialHeader) != "" {
					t.Fatal("local credential leaked upstream")
				}
				if seen.Get("Authorization") != "Bearer upstream-fake" {
					t.Fatal("upstream authorization header not preserved")
				}
			}
		})
	}
}

func TestAdapterdObservedTransportRecordsUpstreamOutcome(t *testing.T) {
	future := time.Now().Add(time.Hour)
	statusServer := func(code int) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(code) }))
	}
	for _, tc := range []struct {
		code     int
		wantAuth string
	}{{401, "sign_in_required"}, {403, "denied"}, {200, "request_accepted"}} {
		t.Run(http.StatusText(tc.code), func(t *testing.T) {
			srv := statusServer(tc.code)
			defer srv.Close()
			w := protectWorker(future, future)
			w.transport.Store(&http.Transport{})
			resp, err := (&observedTransport{w: w, daemon: &Daemon{}}).RoundTrip(httptest.NewRequest("GET", srv.URL, nil))
			if err != nil {
				t.Fatal(err)
			}
			resp.Body.Close()
			if w.status.Authentication != tc.wantAuth || w.status.Upstream != "reachable" {
				t.Fatalf("status=%+v", w.status)
			}
		})
	}
	t.Run("transport error", func(t *testing.T) {
		srv := statusServer(200)
		url := srv.URL
		srv.Close()
		w := protectWorker(future, future)
		w.transport.Store(&http.Transport{})
		if _, err := (&observedTransport{w: w, daemon: &Daemon{}}).RoundTrip(httptest.NewRequest("GET", url, nil)); err == nil {
			t.Fatal("expected error")
		}
		if w.status.Upstream != "unreachable" {
			t.Fatalf("status=%+v", w.status)
		}
	})
	for name, w := range map[string]*worker{
		"no transport": protectWorker(future, future),
		"session expired": func() *worker {
			w := protectWorker(time.Now().Add(-time.Hour), future)
			w.transport.Store(&http.Transport{})
			return w
		}(),
		"cert expired": func() *worker {
			w := protectWorker(future, time.Now().Add(-time.Hour))
			w.transport.Store(&http.Transport{})
			return w
		}(),
	} {
		t.Run(name+" refuses to send", func(t *testing.T) {
			_, err := (&observedTransport{w: w, daemon: &Daemon{}}).RoundTrip(httptest.NewRequest("GET", "http://127.0.0.1:1/", nil))
			if err == nil || err.Error() != "adapter session unavailable" {
				t.Fatalf("err=%v", err)
			}
		})
	}
}
