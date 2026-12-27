package auth

import (
	"fmt"
	"testing"
	"time"
)

func TestLoginAttemptTrackerPrunesIdleEntriesPeriodically(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	tracker := NewLoginAttemptTracker(func() time.Time { return now })

	tracker.RecordFailure("client-old")
	now = now.Add(APILoginAttemptIdleTTL + time.Second)
	tracker.RecordFailure("client-new")

	if _, ok := tracker.entries["client-old"]; ok {
		t.Fatal("idle login attempt entry was not pruned")
	}
	if _, ok := tracker.entries["client-new"]; !ok {
		t.Fatal("new login attempt entry missing")
	}
}

func TestLoginAttemptTrackerDoesNotPruneOnEveryRequest(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	tracker := NewLoginAttemptTracker(func() time.Time { return now })
	tracker.RecordFailure("client")
	firstPrune := tracker.lastPrune

	now = now.Add(apiLoginAttemptPruneInterval / 2)
	tracker.RecordFailure("client")

	if !tracker.lastPrune.Equal(firstPrune) {
		t.Fatalf("last prune = %s, want %s", tracker.lastPrune, firstPrune)
	}
}

func TestLoginAttemptTrackerCapsEntriesAndPreservesLockedEntries(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	tracker := NewLoginAttemptTracker(func() time.Time { return now })

	for i := 0; i < 3; i++ {
		tracker.RecordFailure("locked")
	}
	for i := 0; i < APILoginAttemptMaxEntries; i++ {
		now = now.Add(time.Millisecond)
		tracker.RecordFailure(fmt.Sprintf("client-%d", i))
	}

	if got := len(tracker.entries); got > APILoginAttemptMaxEntries {
		t.Fatalf("login attempt entries = %d, want <= %d", got, APILoginAttemptMaxEntries)
	}
	if _, ok := tracker.entries["locked"]; !ok {
		t.Fatal("active lockout was evicted before unlocked entries")
	}
	if _, ok := tracker.entries["client-0"]; ok {
		t.Fatal("oldest unlocked entry was not evicted")
	}
}

func TestLoginAttemptTrackerNormalizesEmailSprayToIPBucket(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	tracker := NewLoginAttemptTracker(func() time.Time { return now })

	for i := 0; i < 2; i++ {
		tracker.RecordFailure("203.0.113.10|target@example.com")
	}
	for i := 0; i < APILoginAttemptMaxEntries; i++ {
		now = now.Add(time.Millisecond)
		tracker.RecordFailure(fmt.Sprintf("203.0.113.10|dummy-%d@example.com", i))
	}

	state, ok := tracker.entries["203.0.113.10"]
	if !ok {
		t.Fatal("ip bucket entry was evicted")
	}
	if len(tracker.entries) != 1 {
		t.Fatalf("login attempt entries = %d, want 1 ip bucket", len(tracker.entries))
	}
	if state.Failures != APILoginAttemptMaxEntries+2 {
		t.Fatalf("ip bucket failures = %d, want %d", state.Failures, APILoginAttemptMaxEntries+2)
	}
}

func TestLoginAttemptTrackerAllowDoesNotCreateEntry(t *testing.T) {
	tracker := NewLoginAttemptTracker(time.Now)
	if !tracker.Allow("new-client") {
		t.Fatal("new client should be allowed")
	}
	if got := len(tracker.entries); got != 0 {
		t.Fatalf("login attempt entries = %d, want 0", got)
	}
}

func TestLoginAttemptTrackerNormalizesEmptyIPToUnknownBucket(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	tracker := NewLoginAttemptTracker(func() time.Time { return now })

	tracker.RecordFailure("|target@example.com")
	tracker.RecordFailure("|other@example.com")

	if got := len(tracker.entries); got != 1 {
		t.Fatalf("login attempt entries = %d, want 1 unknown ip bucket", got)
	}
	state, ok := tracker.entries[loginAttemptUnknownIP]
	if !ok {
		t.Fatalf("missing unknown ip bucket, keys=%v", tracker.entries)
	}
	if state.Failures != 2 {
		t.Fatalf("unknown ip bucket failures = %d, want 2", state.Failures)
	}
}

func TestLoginAttemptTrackerAllowAtLockoutBoundary(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	tracker := NewLoginAttemptTracker(func() time.Time { return now })
	tracker.entries["203.0.113.44"] = LoginAttempt{
		Failures:    3,
		LockedUntil: now,
		LastSeen:    now,
	}

	if !tracker.Allow("203.0.113.44|user@example.com") {
		t.Fatal("client should be allowed when lockout expires exactly at now")
	}
}

func TestLoginAttemptTrackerEvictionTargetSize(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	tracker := NewLoginAttemptTracker(func() time.Time { return now })

	for i := 0; i < APILoginAttemptMaxEntries+1; i++ {
		now = now.Add(time.Millisecond)
		tracker.RecordFailure(fmt.Sprintf("client-%d", i))
	}

	want := APILoginAttemptMaxEntries - apiLoginAttemptEvictionBatch
	if got := len(tracker.entries); got != want {
		t.Fatalf("login attempt entries = %d, want %d after eviction", got, want)
	}
}

func TestLoginAttemptTrackerBackoffSchedule(t *testing.T) {
	tests := []struct {
		name      string
		failures  int
		lockedFor time.Duration // 0 means never blocked
	}{
		{name: "first failure is free", failures: 1, lockedFor: 0},
		{name: "second failure is free", failures: 2, lockedFor: 0},
		{name: "third failure locks 15s", failures: 3, lockedFor: 15 * time.Second},
		{name: "fourth failure locks 30s", failures: 4, lockedFor: 30 * time.Second},
		{name: "fifth failure locks 1m", failures: 5, lockedFor: time.Minute},
		{name: "sixth failure locks 2m", failures: 6, lockedFor: 2 * time.Minute},
		{name: "seventh failure locks 4m", failures: 7, lockedFor: 4 * time.Minute},
		{name: "eighth failure is capped at 5m", failures: 8, lockedFor: 5 * time.Minute},
		{name: "ninth failure stays capped at 5m", failures: 9, lockedFor: 5 * time.Minute},
		{name: "many failures stay capped at 5m", failures: 60, lockedFor: 5 * time.Minute},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			now := time.Unix(1_700_000_000, 0)
			tracker := NewLoginAttemptTracker(func() time.Time { return now })
			for i := 1; i <= tc.failures; i++ {
				if got := tracker.RecordFailure("203.0.113.7"); got != i {
					t.Fatalf("RecordFailure #%d returned %d", i, got)
				}
			}
			if tc.lockedFor == 0 {
				if !tracker.Allow("203.0.113.7") {
					t.Fatalf("blocked after %d failures, want allowed", tc.failures)
				}
				return
			}
			if tracker.Allow("203.0.113.7") {
				t.Fatalf("allowed immediately after %d failures, want locked", tc.failures)
			}
			now = now.Add(tc.lockedFor - time.Nanosecond)
			if tracker.Allow("203.0.113.7") {
				t.Fatalf("allowed 1ns before %s elapsed, want locked", tc.lockedFor)
			}
			now = now.Add(time.Nanosecond)
			if !tracker.Allow("203.0.113.7") {
				t.Fatalf("still locked once %s elapsed, want allowed", tc.lockedFor)
			}
		})
	}
}

func TestLoginAttemptTrackerRecordSuccess(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	tracker := NewLoginAttemptTracker(func() time.Time { return now })

	if got := tracker.RecordSuccess("198.51.100.1"); got != 0 {
		t.Fatalf("RecordSuccess for unseen client = %d, want 0", got)
	}

	for i := 0; i < 3; i++ {
		tracker.RecordFailure("203.0.113.7|user@example.com")
	}
	if tracker.Allow("203.0.113.7") {
		t.Fatal("client should be locked after 3 failures")
	}
	if got := tracker.RecordSuccess("203.0.113.7|other@example.com"); got != 3 {
		t.Fatalf("RecordSuccess returned %d, want prior failure count 3", got)
	}
	if !tracker.Allow("203.0.113.7") {
		t.Fatal("client still locked after a successful login")
	}
	if got := tracker.RecordFailure("203.0.113.7"); got != 1 {
		t.Fatalf("failure count after success = %d, want restart at 1", got)
	}
}

func TestLoginAttemptTrackerKeyVariantsShareOneBucket(t *testing.T) {
	tests := []struct {
		name     string
		variants []string
	}{
		{name: "email casing", variants: []string{"203.0.113.10|User@Example.com", "203.0.113.10|user@example.com", "203.0.113.10|USER@EXAMPLE.COM"}},
		{name: "different emails", variants: []string{"203.0.113.10|a@example.com", "203.0.113.10|b@example.com", "203.0.113.10|c@example.com"}},
		{name: "surrounding whitespace", variants: []string{"203.0.113.10", " 203.0.113.10 ", "  203.0.113.10 |x@example.com"}},
		{name: "missing or blank ip", variants: []string{"", "   ", "|a@example.com", " | b@example.com"}},
		{name: "ipv6 with email", variants: []string{"2001:db8::1|a@example.com", "2001:db8::1|B@example.com", "2001:db8::1"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			now := time.Unix(1_700_000_000, 0)
			tracker := NewLoginAttemptTracker(func() time.Time { return now })
			for _, key := range tc.variants {
				tracker.RecordFailure(key)
			}
			for _, key := range tc.variants {
				if tracker.Allow(key) {
					t.Errorf("Allow(%q) = true, want locked: variant escaped the shared bucket", key)
				}
			}
			if !tracker.Allow("198.51.100.99|a@example.com") {
				t.Error("unrelated client was locked by another bucket's failures")
			}
		})
	}
}
