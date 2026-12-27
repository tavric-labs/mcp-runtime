package main

import (
	"math"
	"sync"
	"time"
)

const (
	limitInFlight = "in_flight"
	limitRate     = "rate"
)

// tenantLimiter admits requests per tenant. One tenant's routes share one
// in-flight counter and one token bucket; tenants never share either. State is
// local to this replica, so the configured limits are per-replica shares.
type tenantLimiter struct {
	mu          sync.Mutex
	tenants     map[string]*tenantState
	maxInFlight int     // 0 disables
	rate, burst float64 // rate 0 disables
	now         func() time.Time
	observe     func(tenant string, inFlight int)
	forget      func(tenant string)
}

type tenantState struct {
	inFlight int
	tokens   float64
	refilled time.Time
	dropped  bool
}

// admit reserves one in-flight slot and one token. On success the caller must
// call release when the request, including any stream, has ended. On refusal
// it reports the exceeded limit and a Retry-After in whole seconds.
func (l *tenantLimiter) admit(tenant string) (release func(), limit string, retryAfter int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	state := l.tenants[tenant]
	if state == nil {
		state = &tenantState{tokens: l.burst, refilled: l.now()}
		l.tenants[tenant] = state
	}
	if l.maxInFlight > 0 && state.inFlight >= l.maxInFlight {
		return nil, limitInFlight, 1
	}
	if l.rate > 0 {
		now := l.now()
		if elapsed := now.Sub(state.refilled).Seconds(); elapsed > 0 {
			state.tokens = math.Min(l.burst, state.tokens+elapsed*l.rate)
			state.refilled = now
		}
		if state.tokens < 1 {
			return nil, limitRate, max(1, int(math.Ceil((1-state.tokens)/l.rate)))
		}
		state.tokens--
	}
	state.inFlight++
	l.observe(tenant, state.inFlight)
	var once sync.Once
	return func() {
		once.Do(func() {
			l.mu.Lock()
			defer l.mu.Unlock()
			state.inFlight--
			if !state.dropped {
				l.observe(tenant, state.inFlight)
			}
		})
	}, "", 0
}

// retain drops the state of every tenant that is no longer in the route table.
// Requests still running for a dropped tenant release into the detached state.
func (l *tenantLimiter) retain(tenants map[string]bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for tenant, state := range l.tenants {
		if !tenants[tenant] {
			state.dropped = true
			delete(l.tenants, tenant)
			l.forget(tenant)
		}
	}
}
