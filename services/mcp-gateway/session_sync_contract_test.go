package main

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"mcp-runtime/pkg/policy"
	"mcp-runtime/pkg/sessionstate"
)

// Consumer side of the gateway session sync contract: the real
// gatewaySessionSync client is fed the exact bytes platform-api's provider test
// asserts it emits (pkg/sessionstate/testdata).

func contractGolden(t *testing.T, name string) []byte {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "pkg", "sessionstate", "testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func contractLookup(t *testing.T, cache *gatewaySessionSync, id string) error {
	t.Helper()
	now := time.Now()
	binding, err := cache.Lookup(context.Background(), SessionRef{Namespace: "tenant", ID: policy.SessionID(id)}, now)
	if err != nil {
		return err
	}
	return validateSessionBinding(binding, identityContext{HumanID: binding.HumanID, AgentID: binding.AgentID, TeamID: binding.TeamID}, now)
}

func TestSessionSyncConsumesGoldenContract(t *testing.T) {
	var phase atomic.Int32 // 0 snapshot, 1 changes, 2 gone, 3 snapshot again
	var snapshots atomic.Int32
	cache := newTestSessionSync(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case sessionstate.GatewayPath:
			snapshots.Add(1)
			_, _ = w.Write(contractGolden(t, "snapshot.json"))
		case sessionstate.GatewayPath + "/changes":
			switch phase.Load() {
			case 1:
				_, _ = w.Write(contractGolden(t, "changes.json"))
			default:
				w.WriteHeader(http.StatusGone)
				_, _ = w.Write(contractGolden(t, "gone.json"))
			}
		default:
			// scoped one-off lookups for sessions absent from the cache
			w.WriteHeader(http.StatusNotFound)
		}
	})

	if err := json.Unmarshal(contractGolden(t, "server.json"), &cache.server); err != nil {
		t.Fatal(err)
	}
	if err := cache.sync(context.Background()); err != nil {
		t.Fatalf("golden snapshot rejected: %v", err)
	}
	if err := contractLookup(t, cache, "active"); err != nil {
		t.Fatalf("active session must be allowed, got %v", err)
	}
	if err := contractLookup(t, cache, "revoked"); err != errSessionRevoked {
		t.Fatalf("revoked snapshot row must yield session_revoked, got %v", err)
	}
	if err := contractLookup(t, cache, "deactivated"); err != nil {
		t.Fatalf("pre-tombstone session must be present, got %v", err)
	}
	if err := contractLookup(t, cache, "nobody"); err != errSessionNotFound {
		t.Fatalf("unknown session must yield session_not_found, got %v", err)
	}

	phase.Store(1)
	if err := cache.sync(context.Background()); err != nil {
		t.Fatalf("golden changes rejected: %v", err)
	}
	if err := contractLookup(t, cache, "active"); err != errSessionRevoked {
		t.Fatalf("revoked upsert must flip active to session_revoked, got %v", err)
	}
	if err := contractLookup(t, cache, "fresh"); err != nil {
		t.Fatalf("upserted session must be allowed, got %v", err)
	}
	if err := contractLookup(t, cache, "deactivated"); err != errSessionNotFound {
		t.Fatalf("delete tombstone must yield session_not_found, got %v", err)
	}
	cache.mu.RLock()
	seq, epoch := cache.sequence, cache.epoch
	cache.mu.RUnlock()
	if seq != 8 || epoch != "epoch-1" {
		t.Fatalf("cursor not advanced from golden: epoch=%q seq=%d", epoch, seq)
	}

	// 410 from the provider forces a full relist.
	phase.Store(2)
	if err := cache.sync(context.Background()); err != sessionstate.ErrReset {
		t.Fatalf("410 must surface ErrReset, got %v", err)
	}
	cache.mu.RLock()
	cleared := cache.epoch == "" && cache.sessions == nil
	cache.mu.RUnlock()
	if !cleared {
		t.Fatal("410 must drop the cached view")
	}
	if cache.Fresh(time.Now()) {
		t.Fatal("cache must not be fresh after reset")
	}
	if err := contractLookup(t, cache, "active"); err != errSessionUnavailable {
		t.Fatalf("after reset lookups fail closed, got %v", err)
	}
	before := snapshots.Load()
	phase.Store(3)
	if err := cache.sync(context.Background()); err != nil {
		t.Fatal(err)
	}
	if snapshots.Load() != before+1 {
		t.Fatal("resync after 410 must relist the snapshot")
	}
	if err := contractLookup(t, cache, "active"); err != nil {
		t.Fatalf("relisted active session must be allowed, got %v", err)
	}
}
