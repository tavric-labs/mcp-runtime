package sessionstate_test

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"mcp-runtime/pkg/sessionstate"
)

// The files under testdata are the shared wire contract. The platform-api
// provider test and the mcp-gateway consumer test read the same bytes.

func roundTrip[T any](t *testing.T, file string) T {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", file))
	if err != nil {
		t.Fatal(err)
	}
	var value T
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&value); err != nil {
		t.Fatalf("%s no longer decodes into the sessionstate types: %v", file, err)
	}
	out, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	assertJSONEqual(t, file, raw, out)
	return value
}

func assertJSONEqual(t *testing.T, name string, want, got []byte) {
	t.Helper()
	var w, g any
	if err := json.Unmarshal(want, &w); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(got, &g); err != nil {
		t.Fatal(err)
	}
	wb, _ := json.Marshal(w)
	gb, _ := json.Marshal(g)
	if !bytes.Equal(wb, gb) {
		t.Fatalf("%s wire shape drifted\nwant %s\n got %s", name, wb, gb)
	}
}

func TestGoldenSnapshotRoundTrips(t *testing.T) {
	snap := roundTrip[sessionstate.Snapshot](t, "snapshot.json")
	if snap.Epoch != "epoch-1" || snap.Sequence != 5 || len(snap.Sessions) != 3 {
		t.Fatalf("snapshot=%+v", snap)
	}
	revoked := snap.Sessions[1]
	if !revoked.Binding.Revoked || revoked.RevokedAt == nil || revoked.RevocationCause != "operator" {
		t.Fatalf("revoked binding lost in decode: %+v", revoked)
	}
}

func TestGoldenChangesRoundTrips(t *testing.T) {
	changes := roundTrip[sessionstate.Changes](t, "changes.json")
	if len(changes.Changes) != 3 {
		t.Fatalf("changes=%+v", changes)
	}
	if c := changes.Changes[0]; c.Operation != "upsert" || c.Session == nil || !c.Session.Binding.Revoked {
		t.Fatalf("revoked upsert lost: %+v", c)
	}
	if c := changes.Changes[2]; c.Operation != "delete" || c.Session != nil || c.ID != "tenant/deactivated" {
		t.Fatalf("delete tombstone lost: %+v", c)
	}
}

func TestGoldenServerRoundTrips(t *testing.T) {
	s := roundTrip[sessionstate.Server](t, "server.json")
	if s.UID != "server-uid" {
		t.Fatalf("server=%+v", s)
	}
}

func TestGoldenGoneEnvelope(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("testdata", "gone.json"))
	if err != nil {
		t.Fatal(err)
	}
	var env map[string]string
	if err := json.Unmarshal(raw, &env); err != nil || env["error"] != "sync_cursor_expired" {
		t.Fatalf("gone envelope=%v err=%v", env, err)
	}
}
