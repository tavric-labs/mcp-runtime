package auth

import (
	"fmt"
	"testing"
	"time"
)

func TestLoginAttemptTrackerForgetsIdleClients(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	tracker := NewLoginAttemptTracker(func() time.Time { return now })

	tracker.RecordFailure("client-idle")
	tracker.RecordFailure("client-idle")
	tracker.RecordFailure("client-active")
	tracker.RecordFailure("client-active")

	now = now.Add(APILoginAttemptIdleTTL - time.Second)
	if got := tracker.RecordFailure("client-active"); got != 3 {
		t.Fatalf("active client failure count = %d, want 3", got)
	}

	now = now.Add(apiLoginAttemptPruneInterval + time.Second) // client-idle is now past the TTL and a prune is due
	tracker.RecordFailure("client-other")

	if got := tracker.RecordFailure("client-idle"); got != 1 {
		t.Fatalf("idle client failure count = %d, want 1 (history forgotten after idle TTL)", got)
	}
	if got := tracker.RecordFailure("client-active"); got != 4 {
		t.Fatalf("recently active client failure count = %d, want 4 (history kept)", got)
	}
}

func TestLoginAttemptTrackerFloodEvictsOldestUnlockedFirst(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	tracker := NewLoginAttemptTracker(func() time.Time { return now })

	for i := 0; i < 3; i++ {
		tracker.RecordFailure("locked")
	}
	for i := 0; i < APILoginAttemptMaxEntries; i++ {
		now = now.Add(time.Millisecond)
		tracker.RecordFailure(fmt.Sprintf("client-%d", i))
	}

	if tracker.Allow("locked") {
		t.Fatal("active lockout was dropped by the flood, want still locked")
	}
	if got := tracker.RecordFailure("client-0"); got != 1 {
		t.Fatalf("oldest unlocked client failure count = %d, want 1 (evicted)", got)
	}
	newest := fmt.Sprintf("client-%d", APILoginAttemptMaxEntries-1)
	if got := tracker.RecordFailure(newest); got != 2 {
		t.Fatalf("newest client failure count = %d, want 2 (retained)", got)
	}
}

func TestLoginAttemptTrackerEmailSprayCannotEvictIPBucket(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	tracker := NewLoginAttemptTracker(func() time.Time { return now })

	for i := 0; i < 2; i++ {
		tracker.RecordFailure("203.0.113.10|target@example.com")
	}
	for i := 0; i < APILoginAttemptMaxEntries; i++ {
		now = now.Add(time.Millisecond)
		tracker.RecordFailure(fmt.Sprintf("203.0.113.10|dummy-%d@example.com", i))
	}

	if tracker.Allow("203.0.113.10|target@example.com") {
		t.Fatal("sprayed ip should be locked for every email")
	}
	want := APILoginAttemptMaxEntries + 3
	if got := tracker.RecordFailure("203.0.113.10|another@example.com"); got != want {
		t.Fatalf("ip bucket failures = %d, want %d (one bucket, never evicted)", got, want)
	}
}

func TestLoginAttemptTrackerAllowDoesNotCreateEntry(t *testing.T) {
	// Internal state is the only way to see this: Allow on unseen keys must not
	// grow the map, otherwise unauthenticated probing could exhaust memory.
	now := time.Unix(1_700_000_000, 0)
	tracker := NewLoginAttemptTracker(func() time.Time { return now })
	if !tracker.Allow("new-client") {
		t.Fatal("new client should be allowed")
	}
	if got := len(tracker.entries); got != 0 {
		t.Fatalf("login attempt entries = %d, want 0", got)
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
