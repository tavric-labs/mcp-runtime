package credentialapi

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	cb "mcp-runtime/pkg/credentialbroker"
	"mcp-runtime/pkg/passport"
)

func TestManagementRequestTable(t *testing.T) {
	const p = cb.ManagementPath
	validSource := `{"namespace":"ns","name":"src","provider":"kubernetes","resource":"r","key":"k","user_id":"` + hID + `"}`
	cases := []struct {
		name        string
		method      string
		path        string
		body        string
		noPrincipal bool
		noStore     bool
		wantStatus  int
		wantBody    string
		wantPut     bool
		wantDelete  bool
	}{
		{name: "no principal", method: "GET", path: p + "/ns/sources", noPrincipal: true, wantStatus: 403, wantBody: "credential access denied"},
		{name: "invalid namespace path", method: "GET", path: p + "/Bad_NS/sources", wantStatus: 404},
		{name: "unknown kind", method: "GET", path: p + "/ns/secrets", wantStatus: 404},
		{name: "too many segments", method: "GET", path: p + "/ns/sources/a/b", wantStatus: 404},
		{name: "invalid item name", method: "GET", path: p + "/ns/sources/Bad_Name", wantStatus: 404},
		{name: "nil store", method: "GET", path: p + "/ns/sources", noStore: true, wantStatus: 503, wantBody: "credential operation unavailable"},
		{name: "list", method: "GET", path: p + "/ns/bindings", wantStatus: 200, wantBody: `[{"name":"b1"}]`},
		{name: "named present", method: "GET", path: p + "/ns/bindings/b1", wantStatus: 200, wantBody: `{"name":"b1"}`},
		{name: "named absent", method: "GET", path: p + "/ns/bindings/zzz", wantStatus: 404, wantBody: "credential metadata not found"},
		{name: "put without item name", method: "PUT", path: p + "/ns/sources", body: validSource, wantStatus: 400, wantBody: "item name required"},
		{name: "put malformed json", method: "PUT", path: p + "/ns/sources/src", body: `{`, wantStatus: 400, wantBody: "invalid credential metadata"},
		{name: "put source namespace mismatch", method: "PUT", path: p + "/other/sources/src", body: validSource, wantStatus: 400, wantBody: "invalid source metadata"},
		{name: "put source name mismatch", method: "PUT", path: p + "/ns/sources/other", body: validSource, wantStatus: 400, wantBody: "invalid source metadata"},
		{name: "put source known unsupported provider", method: "PUT", path: p + "/ns/sources/src", body: strings.Replace(validSource, "kubernetes", "vault", 1), wantStatus: 422},
		{name: "put source unknown provider", method: "PUT", path: p + "/ns/sources/src", body: strings.Replace(validSource, "kubernetes", "nosuchprovider", 1), wantStatus: 400, wantBody: "invalid source metadata"},
		{name: "put binding name mismatch", method: "PUT", path: p + "/ns/bindings/other", body: `{"namespace":"ns","name":"b1","source":"src","server":"srv","server_uid":"uid-1","tools":["echo"],"human_id":"` + hID + `"}`, wantStatus: 400, wantBody: "invalid binding metadata"},
		{name: "put binding namespace mismatch", method: "PUT", path: p + "/ns/bindings/b1", body: `{"namespace":"zz","name":"b1"}`, wantStatus: 400, wantBody: "invalid binding metadata"},
		{name: "put valid source", method: "PUT", path: p + "/ns/sources/src", body: validSource, wantStatus: 200, wantBody: `{"ok":true}`, wantPut: true},
		{name: "delete without revision", method: "DELETE", path: p + "/ns/sources/src", wantStatus: 400, wantBody: "exact revision required"},
		{name: "delete revision zero", method: "DELETE", path: p + "/ns/sources/src?revision=0", wantStatus: 400, wantBody: "exact revision required"},
		{name: "delete revision negative", method: "DELETE", path: p + "/ns/sources/src?revision=-2", wantStatus: 400, wantBody: "exact revision required"},
		{name: "delete revision not a number", method: "DELETE", path: p + "/ns/sources/src?revision=abc", wantStatus: 400, wantBody: "exact revision required"},
		{name: "delete without name", method: "DELETE", path: p + "/ns/sources?revision=3", wantStatus: 400, wantBody: "exact revision required"},
		{name: "delete valid", method: "DELETE", path: p + "/ns/sources/src?revision=3", wantStatus: 204, wantDelete: true},
		{name: "unsupported method", method: "PATCH", path: p + "/ns/sources/src", wantStatus: 405},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t, nil)
			h := f.handler
			if tc.noStore {
				h.Store = nil
			}
			r := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
			if !tc.noPrincipal {
				r = r.WithContext(passport.WithPrincipal(r.Context(), passport.Principal{Subject: hID}))
			}
			w := httptest.NewRecorder()
			h.Management(w, r)
			if w.Code != tc.wantStatus {
				t.Fatalf("status=%d want %d body=%q", w.Code, tc.wantStatus, w.Body.String())
			}
			if tc.wantBody != "" && !strings.Contains(w.Body.String(), tc.wantBody) {
				t.Fatalf("body=%q want it to contain %q", w.Body.String(), tc.wantBody)
			}
			if f.store.put != tc.wantPut || f.store.deleted != tc.wantDelete {
				t.Fatalf("store put=%v deleted=%v want put=%v deleted=%v", f.store.put, f.store.deleted, tc.wantPut, tc.wantDelete)
			}
			if got := w.Header().Get("Cache-Control"); got != "no-store" {
				t.Fatalf("Cache-Control=%q want no-store", got)
			}
			if tc.wantStatus == http.StatusMethodNotAllowed && w.Header().Get("Allow") != "GET, PUT, DELETE" {
				t.Fatalf("Allow=%q", w.Header().Get("Allow"))
			}
		})
	}
}
