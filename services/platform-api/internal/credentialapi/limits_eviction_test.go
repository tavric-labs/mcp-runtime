package credentialapi

import (
	"strconv"
	"testing"
	"time"

	"mcp-runtime/pkg/sessionstate"
)

func b4Clock(start time.Time) (func() time.Time, func(time.Duration)) {
	now := start
	return func() time.Time { return now }, func(d time.Duration) { now = now.Add(d) }
}

func TestTokenBucketsEvictIdleBucketsBeforeActiveOnes(t *testing.T) {
	t0 := time.Unix(1000, 0)
	tb := &tokenBuckets{rate: 1, burst: 2, maxKeys: 3, items: map[string]*bucket{}}
	for _, k := range []string{"a", "b", "c"} {
		if !tb.allow(k, t0) {
			t.Fatalf("%s must be allowed", k)
		}
	}
	// After 5s a and b have fully refilled (idle); c is touched again so it is not.
	later := t0.Add(5 * time.Second)
	tb.allow("c", later)
	if !tb.allow("d", later) {
		t.Fatal("new key must be allowed after eviction")
	}
	got := map[string]bool{}
	for k := range tb.items {
		got[k] = true
	}
	if len(got) != 2 || !got["c"] || !got["d"] {
		t.Fatalf("keys after eviction = %v, want exactly c and d", got)
	}
}

func TestTokenBucketsStayBoundedWhenNoBucketIsIdle(t *testing.T) {
	t0 := time.Unix(1000, 0)
	tb := &tokenBuckets{rate: 0, burst: 2, maxKeys: 3, items: map[string]*bucket{}}
	for i := 0; i < 50; i++ {
		if !tb.allow("k"+strconv.Itoa(i), t0) {
			t.Fatalf("key %d must be allowed", i)
		}
		if len(tb.items) > tb.maxKeys {
			t.Fatalf("after key %d: %d buckets, max %d", i, len(tb.items), tb.maxKeys)
		}
	}
	if _, ok := tb.items["k49"]; !ok {
		t.Fatal("newest key must be tracked")
	}
}

func TestRecordAuthEvictionOrder(t *testing.T) {
	valid := sessionstate.Server{Namespace: "ns", Name: "srv", UID: "uid-1"}
	fill := func(l *Limits, step func(time.Duration), bad, ok int) {
		for i := 0; i < ok; i++ {
			l.RecordAuth("ok-"+strconv.Itoa(i), valid, true)
		}
		for i := 0; i < bad; i++ {
			l.RecordAuth("bad-"+strconv.Itoa(i), sessionstate.Server{}, false)
		}
	}
	t.Run("rejected tokens are evicted before valid callers", func(t *testing.T) {
		now, step := b4Clock(time.Unix(1000, 0))
		l := NewLimits()
		l.Now = now
		fill(l, step, authCacheMax-1, 1)
		l.RecordAuth("new-valid", valid, true)
		if _, st := l.CachedAuth("ok-0"); st != authValid {
			t.Fatalf("valid caller evicted, state=%v", st)
		}
		if _, st := l.CachedAuth("new-valid"); st != authValid {
			t.Fatalf("new valid verdict missing, state=%v", st)
		}
		if n := len(l.authOK) + len(l.authBad); n > authCacheMax {
			t.Fatalf("cache size %d exceeds %d", n, authCacheMax)
		}
	})
	t.Run("expired entries go first", func(t *testing.T) {
		now, step := b4Clock(time.Unix(1000, 0))
		l := NewLimits()
		l.Now = now
		fill(l, step, 0, authCacheMax)
		step(authRenewWindow + time.Second) // every verdict is past its renewal window
		l.RecordAuth("fresh", valid, true)
		if len(l.authOK) != 1 || len(l.authBad) != 0 {
			t.Fatalf("authOK=%d authBad=%d, want only the fresh entry", len(l.authOK), len(l.authBad))
		}
	})
	t.Run("flood of invalid tokens never evicts a valid caller", func(t *testing.T) {
		now, _ := b4Clock(time.Unix(1000, 0))
		l := NewLimits()
		l.Now = now
		l.RecordAuth("caller", valid, true)
		for i := 0; i < 3*authCacheMax; i++ {
			l.RecordAuth("junk-"+strconv.Itoa(i), sessionstate.Server{}, false)
			if n := len(l.authOK) + len(l.authBad); n > authCacheMax {
				t.Fatalf("cache size %d exceeds %d at %d", n, authCacheMax, i)
			}
		}
		if _, st := l.CachedAuth("caller"); st != authValid {
			t.Fatalf("valid caller evicted by flood, state=%v", st)
		}
	})
}

func TestHandlerWithoutLimitsSharesOneDefault(t *testing.T) {
	a, b := (Handler{}).limits(), (Handler{}).limits()
	if a == nil || a != b {
		t.Fatalf("default limits must be a shared non-nil instance, got %p and %p", a, b)
	}
	own := NewLimits()
	if got := (Handler{Limits: own}).limits(); got != own {
		t.Fatal("configured limits must win over the default")
	}
}
