package main

import (
	"math"
	"sync"
	"time"
)

// Breaker states as exported by the breaker_state gauge.
const (
	breakerClosed   = 0
	breakerOpen     = 1
	breakerHalfOpen = 2
)

// Outcomes reported to targetBreaker.complete.
const (
	attemptFailed    = -1
	attemptCancelled = 0
	attemptSucceeded = 1
)

type breakerLease struct {
	generation uint64
	probe      bool
}

// targetBreaker isolates one route's target. It follows the sidecar's upstream
// breaker (services/mcp-gateway/upstream_resilience.go): consecutive failures
// open it, and after the cooldown a single probe decides whether it closes.
type targetBreaker struct {
	mu         sync.Mutex
	failures   int
	threshold  int
	cooldown   time.Duration
	openUntil  time.Time
	probing    bool
	generation uint64
	now        func() time.Time
}

// acquire reports whether a request may contact the target. When it may not,
// retryAfter is the remaining cooldown in whole seconds (at least 1).
func (b *targetBreaker) acquire() (lease breakerLease, ok bool, retryAfter int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.openUntil.IsZero() {
		now := b.now()
		if now.Before(b.openUntil) || b.probing {
			return breakerLease{}, false, max(1, int(math.Ceil(b.openUntil.Sub(now).Seconds())))
		}
		b.probing = true
		return breakerLease{b.generation, true}, true, 0
	}
	return breakerLease{generation: b.generation}, true, 0
}

// complete records the outcome of an admitted request. Completions from
// requests admitted before a breaker transition cannot close a newer one.
func (b *targetBreaker) complete(lease breakerLease, outcome int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if lease.generation != b.generation {
		return
	}
	if lease.probe {
		b.probing = false
		b.generation++
		if outcome == attemptSucceeded {
			b.openUntil = time.Time{}
			b.failures = 0
		} else {
			b.openUntil = b.now().Add(b.cooldown)
		}
		return
	}
	if !b.openUntil.IsZero() {
		return
	}
	switch outcome {
	case attemptSucceeded:
		b.failures = 0
	case attemptFailed:
		b.failures++
		if b.failures >= b.threshold {
			b.openUntil = b.now().Add(b.cooldown)
			b.generation++
		}
	}
}

func (b *targetBreaker) state() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	switch {
	case b.openUntil.IsZero():
		return breakerClosed
	case b.probing || !b.now().Before(b.openUntil):
		return breakerHalfOpen
	default:
		return breakerOpen
	}
}
