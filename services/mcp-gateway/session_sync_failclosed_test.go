package main

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"mcp-runtime/pkg/policy"
	"mcp-runtime/pkg/sessionstate"
)

func warmSessionSync(t *testing.T, cache *gatewaySessionSync) {
	t.Helper()
	if err := cache.sync(context.Background()); err != nil {
		t.Fatal(err)
	}
}

// A session absent from a fresh cache is looked up once; every failure mode of
// that lookup must deny rather than guess.
func TestSessionLookupOfUnknownSessionFailsClosed(t *testing.T) {
	t.Parallel()
	foreign := testSyncSession("other")
	foreign.ServerUID = "someone-elses-server"
	expired := testSyncSession("bad-deadline")
	expired.Binding.ExpiresAt = "not-a-timestamp"
	cases := []struct {
		name    string
		oneOff  func(w http.ResponseWriter)
		session string
		want    error
	}{
		{name: "platform says not found", oneOff: func(w http.ResponseWriter) { w.WriteHeader(404) }, session: "gone", want: errSessionNotFound},
		{name: "platform error", oneOff: func(w http.ResponseWriter) { w.WriteHeader(500) }, session: "gone", want: errSessionUnavailable},
		{name: "malformed body", oneOff: func(w http.ResponseWriter) { _, _ = w.Write([]byte("{")) }, session: "gone", want: errSessionUnavailable},
		{name: "row from another server", oneOff: func(w http.ResponseWriter) { _ = json.NewEncoder(w).Encode(foreign) }, session: "other", want: errSessionNotFound},
		{name: "unparseable expiry", oneOff: func(w http.ResponseWriter) { _ = json.NewEncoder(w).Encode(expired) }, session: "bad-deadline", want: errSessionUnavailable},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			cache := newTestSessionSync(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == sessionstate.GatewayPath {
					_ = json.NewEncoder(w).Encode(sessionstate.Snapshot{Epoch: "e", Sequence: 1})
					return
				}
				tc.oneOff(w)
			})
			warmSessionSync(t, cache)
			binding, err := cache.Lookup(context.Background(), SessionRef{Namespace: "team", ID: policy.SessionID(tc.session)}, time.Now())
			if binding != nil || err != tc.want {
				t.Fatalf("binding=%+v err=%v, want nil/%v", binding, err, tc.want)
			}
		})
	}
}

// Without a projected credential the gateway must not talk to the platform and
// must not treat the (never-validated) cache as authority.
func TestSessionSyncWithoutCredentialMakesNoRequestAndStaysUnavailable(t *testing.T) {
	t.Parallel()
	var calls atomic.Int32
	cache := newTestSessionSync(t, func(http.ResponseWriter, *http.Request) { calls.Add(1) })
	if err := os.WriteFile(cache.token.path, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := cache.sync(context.Background()); err == nil {
		t.Fatal("sync succeeded without a credential")
	}
	if calls.Load() != 0 || cache.Fresh(time.Now()) {
		t.Fatalf("calls=%d fresh=%v", calls.Load(), cache.Fresh(time.Now()))
	}
	if _, err := cache.Lookup(context.Background(), SessionRef{Namespace: "team", ID: "s"}, time.Now()); err != errSessionUnavailable {
		t.Fatalf("err=%v", err)
	}
}

// A malformed change batch is rejected whole: nothing from it is applied and
// the previously synced sessions (and their freshness) are untouched.
func TestSessionSyncRejectsMalformedChangeBatchesWithoutApplyingAny(t *testing.T) {
	t.Parallel()
	valid := testSyncSession("added")
	foreign := testSyncSession("foreign")
	foreign.ServerUID = "other"
	mismatched := testSyncSession("mismatch")
	cases := map[string][]sessionstate.Change{
		"unknown operation":       {{Kind: "session", Sequence: 2, Operation: "purge", ID: "team/kept"}},
		"non session kind":        {{Kind: "grant", Sequence: 2, Operation: "delete", ID: "team/kept"}},
		"sequence not advancing":  {{Kind: "session", Sequence: 1, Operation: "delete", ID: "team/kept"}},
		"sequence beyond cursor":  {{Kind: "session", Sequence: 9, Operation: "delete", ID: "team/kept"}},
		"upsert without session":  {{Kind: "session", Sequence: 2, Operation: "upsert", ID: "team/added"}},
		"upsert foreign server":   {{Kind: "session", Sequence: 2, Operation: "upsert", ID: "team/foreign", Session: &foreign}},
		"upsert id mismatch":      {{Kind: "session", Sequence: 2, Operation: "upsert", ID: "team/other", Session: &mismatched}},
		"valid then invalid last": {{Kind: "session", Sequence: 2, Operation: "upsert", ID: "team/added", Session: &valid}, {Kind: "session", Sequence: 2, Operation: "delete", ID: "team/kept"}},
	}
	for name, changes := range cases {
		changes := changes
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			cache := newTestSessionSync(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == sessionstate.GatewayPath {
					_ = json.NewEncoder(w).Encode(sessionstate.Snapshot{Epoch: "e", Sequence: 1, Sessions: []sessionstate.Session{testSyncSession("kept")}})
					return
				}
				_ = json.NewEncoder(w).Encode(sessionstate.Changes{Epoch: "e", Sequence: 2, Changes: changes})
			})
			warmSessionSync(t, cache)
			if err := cache.sync(context.Background()); err == nil {
				t.Fatal("malformed batch accepted")
			}
			cache.mu.RLock()
			_, keptOK := cache.sessions["team/kept"]
			_, addedOK := cache.sessions["team/added"]
			seq := cache.sequence
			cache.mu.RUnlock()
			if !keptOK || addedOK || seq != 1 {
				t.Fatalf("batch partially applied: kept=%v added=%v seq=%d", keptOK, addedOK, seq)
			}
		})
	}
}

// A changes response from a different epoch or an older cursor means the
// platform lost history: drop all cached authority instead of trusting it.
func TestSessionSyncEpochOrCursorRegressionDropsAuthority(t *testing.T) {
	t.Parallel()
	for name, resp := range map[string]sessionstate.Changes{
		"epoch changed":    {Epoch: "other", Sequence: 5},
		"cursor went back": {Epoch: "e", Sequence: 0},
	} {
		resp := resp
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			cache := newTestSessionSync(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == sessionstate.GatewayPath {
					_ = json.NewEncoder(w).Encode(sessionstate.Snapshot{Epoch: "e", Sequence: 1, Sessions: []sessionstate.Session{testSyncSession("kept")}})
					return
				}
				_ = json.NewEncoder(w).Encode(resp)
			})
			warmSessionSync(t, cache)
			if err := cache.sync(context.Background()); err == nil {
				t.Fatal("regressed cursor accepted")
			}
			if cache.Fresh(time.Now()) {
				t.Fatal("cache stayed fresh after history loss")
			}
			if b, err := cache.Lookup(context.Background(), SessionRef{Namespace: "team", ID: "kept"}, time.Now()); b != nil || err != errSessionUnavailable {
				t.Fatalf("binding=%+v err=%v", b, err)
			}
		})
	}
}

// A partially drained change log must not renew freshness: queued revocations
// may still be waiting.
func TestSessionSyncPartialDrainDoesNotRenewFreshness(t *testing.T) {
	t.Parallel()
	cache := newTestSessionSync(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == sessionstate.GatewayPath {
			_ = json.NewEncoder(w).Encode(sessionstate.Snapshot{Epoch: "e", Sequence: 1})
			return
		}
		_ = json.NewEncoder(w).Encode(sessionstate.Changes{Epoch: "e", Sequence: 2, More: true})
	})
	warmSessionSync(t, cache)
	cache.mu.Lock()
	old := time.Now().Add(-30 * time.Second)
	cache.lastSync = old
	cache.mu.Unlock()
	if err := cache.sync(context.Background()); err != errSessionSyncCatchingUp {
		t.Fatalf("err=%v", err)
	}
	cache.mu.RLock()
	defer cache.mu.RUnlock()
	if !cache.lastSync.Equal(old) || cache.sequence != 2 {
		t.Fatalf("lastSync=%v sequence=%d", cache.lastSync, cache.sequence)
	}
}

// run() polls until its context ends; a cancelled context stops it even while
// the platform is failing.
func TestSessionSyncRunStopsOnContextCancel(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var calls atomic.Int32
	cache := newTestSessionSync(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		cancel()
		w.WriteHeader(500)
	})
	done := make(chan struct{})
	go func() { cache.run(ctx); close(done) }()
	<-done
	if calls.Load() != 1 || cache.Fresh(time.Now()) {
		t.Fatalf("calls=%d fresh=%v", calls.Load(), cache.Fresh(time.Now()))
	}
}
