package session

import (
	"context"
	"testing"
	"time"
)

func TestMemorySessionExpiresExactlyAtExpiresAt(t *testing.T) {
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	clock := now
	store := NewStore(func() time.Time { return clock })
	sess, err := store.Create(context.Background(), Session{ExpiresAt: now.Add(time.Minute)})
	if err != nil {
		t.Fatal(err)
	}

	clock = sess.ExpiresAt.Add(-time.Nanosecond)
	if _, ok := store.Get(sess.ID); !ok {
		t.Fatal("session rejected one nanosecond before ExpiresAt")
	}
	clock = sess.ExpiresAt
	if _, ok := store.Get(sess.ID); ok {
		t.Fatal("session still valid when now == ExpiresAt")
	}
	clock = sess.ExpiresAt.Add(-time.Nanosecond)
	if _, ok := store.Get(sess.ID); ok {
		t.Fatal("expired session was not purged")
	}
}

func TestCreateRejectsSessionExpiringNow(t *testing.T) {
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	store := NewStore(func() time.Time { return now })
	if _, err := store.Create(context.Background(), Session{ExpiresAt: now}); err == nil {
		t.Fatal("session with ExpiresAt == now accepted")
	}
	if _, err := store.Create(context.Background(), Session{ExpiresAt: now.Add(time.Nanosecond)}); err != nil {
		t.Fatalf("session expiring after now rejected: %v", err)
	}
}

func TestCreateCapsExpiryAtSessionDuration(t *testing.T) {
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	store := NewStore(func() time.Time { return now })
	for name, requested := range map[string]time.Time{
		"zero":         {},
		"beyond limit": now.Add(Duration + time.Hour),
	} {
		sess, err := store.Create(context.Background(), Session{ExpiresAt: requested})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if !sess.ExpiresAt.Equal(now.Add(Duration)) {
			t.Fatalf("%s: ExpiresAt = %s, want %s", name, sess.ExpiresAt, now.Add(Duration))
		}
	}
}
