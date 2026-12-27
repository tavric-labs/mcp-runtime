package main

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"mcp-runtime/pkg/policy"
	"mcp-runtime/pkg/sessionstate"
)

type lookupResult struct {
	binding *policy.Binding
	err     error
}

// A cache-miss lookup fetches one session while the change feed keeps running.
// The fetched row carries no cursor, so it cannot be ordered against a delta
// applied while the GET was in flight: such a lookup must never authorize from
// the fetched copy alone.
func TestSessionLookupMissIsFencedAgainstChangesAppliedDuringFetch(t *testing.T) {
	t.Parallel()
	active := testSyncSession("fresh")
	revoked := testSyncSession("fresh")
	revoked.Binding.Revoked = true
	other := testSyncSession("other")

	cases := []struct {
		name    string
		fetched sessionstate.Session
		// delta is the change feed response applied while the GET is blocked;
		// nil means the feed does not run.
		delta       *sessionstate.Changes
		wantErr     error
		wantRevoked bool
	}{
		{
			name:        "revocation upsert applied during fetch",
			fetched:     active,
			delta:       &sessionstate.Changes{Epoch: "e", Sequence: 2, Changes: []sessionstate.Change{{Kind: "session", Sequence: 2, Operation: "upsert", ID: revoked.ID, Session: &revoked}}},
			wantRevoked: true,
		},
		{
			name:    "delete tombstone applied during fetch",
			fetched: active,
			delta:   &sessionstate.Changes{Epoch: "e", Sequence: 2, Changes: []sessionstate.Change{{Kind: "session", Sequence: 2, Operation: "delete", ID: active.ID}}},
			wantErr: errSessionUnavailable,
		},
		{
			name:    "upsert then delete applied during fetch",
			fetched: active,
			delta: &sessionstate.Changes{Epoch: "e", Sequence: 3, Changes: []sessionstate.Change{
				{Kind: "session", Sequence: 2, Operation: "upsert", ID: active.ID, Session: &active},
				{Kind: "session", Sequence: 3, Operation: "delete", ID: active.ID},
			}},
			wantErr: errSessionUnavailable,
		},
		{
			name:    "cursor moved for another session during fetch",
			fetched: active,
			delta:   &sessionstate.Changes{Epoch: "e", Sequence: 2, Changes: []sessionstate.Change{{Kind: "session", Sequence: 2, Operation: "upsert", ID: other.ID, Session: &other}}},
			wantErr: errSessionUnavailable,
		},
		{
			name:        "feed delivered an older active row but the fetch saw the revocation",
			fetched:     revoked,
			delta:       &sessionstate.Changes{Epoch: "e", Sequence: 2, Changes: []sessionstate.Change{{Kind: "session", Sequence: 2, Operation: "upsert", ID: active.ID, Session: &active}}},
			wantRevoked: true,
		},
		{
			name:    "feed delivered the same active row during fetch",
			fetched: active,
			delta:   &sessionstate.Changes{Epoch: "e", Sequence: 2, Changes: []sessionstate.Change{{Kind: "session", Sequence: 2, Operation: "upsert", ID: active.ID, Session: &active}}},
		},
		{
			name:    "control: idle poll during fetch does not move the cursor",
			fetched: active,
			delta:   &sessionstate.Changes{Epoch: "e", Sequence: 1},
		},
		{
			name:    "control: no change feed activity during fetch",
			fetched: active,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			started, release := make(chan struct{}), make(chan struct{})
			var once sync.Once
			unblock := func() { once.Do(func() { close(release) }) }
			defer unblock()
			cache := newTestSessionSync(t, func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.URL.Path == sessionstate.GatewayPath:
					_ = json.NewEncoder(w).Encode(sessionstate.Snapshot{Epoch: "e", Sequence: 1})
				case strings.HasSuffix(r.URL.Path, "/changes"):
					_ = json.NewEncoder(w).Encode(tc.delta)
				default:
					// The platform read the row before the feed's change committed.
					close(started)
					<-release
					_ = json.NewEncoder(w).Encode(tc.fetched)
				}
			})
			warmSessionSync(t, cache)

			done := make(chan lookupResult, 1)
			go func() {
				binding, err := cache.Lookup(context.Background(), SessionRef{Namespace: "team", ID: "fresh"}, time.Now())
				done <- lookupResult{binding, err}
			}()
			<-started
			if tc.delta != nil {
				if err := cache.sync(context.Background()); err != nil {
					t.Fatalf("change feed sync: %v", err)
				}
			}
			unblock()
			got := <-done

			if tc.wantErr != nil {
				if got.binding != nil || got.err != tc.wantErr {
					t.Fatalf("binding=%+v err=%v, want nil/%v", got.binding, got.err, tc.wantErr)
				}
				return
			}
			if got.err != nil || got.binding == nil {
				t.Fatalf("binding=%+v err=%v, want a binding", got.binding, got.err)
			}
			if got.binding.Name != "fresh" || got.binding.Revoked != tc.wantRevoked {
				t.Fatalf("binding name=%q revoked=%v, want fresh/%v", got.binding.Name, got.binding.Revoked, tc.wantRevoked)
			}
		})
	}
}
