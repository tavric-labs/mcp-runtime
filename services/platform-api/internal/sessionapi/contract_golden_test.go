package sessionapi

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"mcp-runtime/pkg/sessionstate"
)

// Provider side of the gateway session sync contract. The golden files live in
// pkg/sessionstate/testdata and are shared with the mcp-gateway consumer test.

const goldenDir = "../../../../pkg/sessionstate/testdata"

func goldenBytes(t *testing.T, name string) []byte {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(goldenDir, name))
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func goldenDecode(t *testing.T, name string, out any) []byte {
	t.Helper()
	raw := goldenBytes(t, name)
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(out); err != nil {
		t.Fatalf("%s does not decode into sessionstate types: %v", name, err)
	}
	return raw
}

func requireJSONEqual(t *testing.T, what string, want, got []byte) {
	t.Helper()
	var w, g any
	if err := json.Unmarshal(want, &w); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(got, &g); err != nil {
		t.Fatalf("%s response is not JSON: %v (%s)", what, err, got)
	}
	wb, _ := json.Marshal(w)
	gb, _ := json.Marshal(g)
	if !bytes.Equal(wb, gb) {
		t.Fatalf("%s differs from golden\nwant %s\n got %s", what, wb, gb)
	}
}

type goldenStore struct {
	Store
	snapshot sessionstate.Snapshot
	changes  sessionstate.Changes
	resetErr error
}

func (s *goldenStore) SessionSnapshot(context.Context, sessionstate.Server) (sessionstate.Snapshot, error) {
	return s.snapshot, nil
}

func (s *goldenStore) SessionChanges(context.Context, sessionstate.Server, string, int64) (sessionstate.Changes, error) {
	return s.changes, s.resetErr
}

func (s *goldenStore) GetSession(_ context.Context, namespace, name string) (sessionstate.Session, bool, error) {
	for _, item := range s.snapshot.Sessions {
		if item.Namespace == namespace && string(item.Binding.Name) == name {
			return item, true, nil
		}
	}
	return sessionstate.Session{}, false, nil
}

func goldenGateway(t *testing.T, resetErr error) (http.Handler, *goldenStore) {
	t.Helper()
	store := &goldenStore{resetErr: resetErr}
	goldenDecode(t, "snapshot.json", &store.snapshot)
	goldenDecode(t, "changes.json", &store.changes)
	var server sessionstate.Server
	goldenDecode(t, "server.json", &server)
	h := Handler{Store: store, Authenticate: func(context.Context, string) (sessionstate.Server, error) { return server, nil }}.Gateway()
	return h, store
}

func goldenGet(h http.Handler, path string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, path, nil)
	req.Header.Set("Authorization", "Bearer gateway-token")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestGatewayServesGoldenSnapshot(t *testing.T) {
	h, _ := goldenGateway(t, nil)
	rec := goldenGet(h, sessionstate.GatewayPath)
	if rec.Code != 200 {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body)
	}
	requireJSONEqual(t, "snapshot", goldenBytes(t, "snapshot.json"), rec.Body.Bytes())
}

func TestGatewayServesGoldenChangesWithRevocationAndTombstone(t *testing.T) {
	h, _ := goldenGateway(t, nil)
	rec := goldenGet(h, sessionstate.GatewayPath+"/changes?after=5&epoch=epoch-1")
	if rec.Code != 200 {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body)
	}
	requireJSONEqual(t, "changes", goldenBytes(t, "changes.json"), rec.Body.Bytes())
}

func TestGatewayServesGoldenSingleSession(t *testing.T) {
	h, store := goldenGateway(t, nil)
	rec := goldenGet(h, sessionstate.GatewayPath+"/tenant/revoked")
	if rec.Code != 200 {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body)
	}
	want, err := json.Marshal(store.snapshot.Sessions[1])
	if err != nil {
		t.Fatal(err)
	}
	requireJSONEqual(t, "session", want, rec.Body.Bytes())
	var got sessionstate.Session
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || !got.Binding.Revoked {
		t.Fatalf("revoked flag not on the wire: %s", rec.Body)
	}
}

func TestGatewayCompactedCursorMatchesGoldenGone(t *testing.T) {
	h, _ := goldenGateway(t, sessionstate.ErrReset)
	rec := goldenGet(h, sessionstate.GatewayPath+"/changes?after=1&epoch=old-epoch")
	if rec.Code != http.StatusGone {
		t.Fatalf("status=%d", rec.Code)
	}
	requireJSONEqual(t, "410 envelope", goldenBytes(t, "gone.json"), rec.Body.Bytes())
}
