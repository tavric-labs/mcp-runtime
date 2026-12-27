package main

import (
	"net"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func breakerState(h *harness, name string) float64 {
	return h.metricValue("mcp_central_gateway_breaker_state", map[string]string{"route": "mcp-team-finance/" + name})
}

func TestBreakerIsolatesOneRouteFromAnotherOfTheSameTenant(t *testing.T) {
	var statusA, statusB atomic.Int64
	statusA.Store(503)
	statusB.Store(200)
	targetA, targetB := statusTarget(t, &statusA), statusTarget(t, &statusB)
	h := newHarness(t) // failure threshold 3, cooldown 5s
	h.setRoutes(routeTo("invoices", "finance", "/invoices", targetA.URL), routeTo("payroll", "finance", "/payroll", targetB.URL))

	for i := 0; i < 3; i++ {
		expectFromSidecar(t, h.get("/invoices/mcp"), http.StatusServiceUnavailable)
	}
	for i := 0; i < 4; i++ {
		res := h.get("/invoices/mcp")
		expectGatewayError(t, res, http.StatusServiceUnavailable, "target_unavailable")
		if got := retryAfterSeconds(t, res); got != 5 {
			t.Fatalf("Retry-After = %d, want the 5s cooldown", got)
		}
	}
	if got := targetA.calls.Load(); got != 3 {
		t.Fatalf("target A received %d requests, want 3: an open breaker must not contact the target", got)
	}
	if breakerState(h, "invoices") != 1 || breakerState(h, "payroll") != 0 {
		t.Fatalf("breaker states = %v/%v, want invoices open (1) and payroll closed (0)", breakerState(h, "invoices"), breakerState(h, "payroll"))
	}

	expectFromSidecar(t, h.get("/payroll/mcp"), http.StatusOK)
	if targetB.calls.Load() != 1 {
		t.Fatalf("target B calls = %d, want 1", targetB.calls.Load())
	}

	// Still open just before the cooldown ends.
	h.clock.Advance(5*time.Second - time.Millisecond)
	expectGatewayError(t, h.get("/invoices/mcp"), http.StatusServiceUnavailable, "target_unavailable")

	// After the cooldown one probe goes through; its success closes the breaker.
	h.clock.Advance(time.Millisecond)
	statusA.Store(200)
	expectFromSidecar(t, h.get("/invoices/mcp"), http.StatusOK)
	expectFromSidecar(t, h.get("/invoices/mcp"), http.StatusOK)
	if got := targetA.calls.Load(); got != 5 {
		t.Fatalf("target A received %d requests, want 5", got)
	}
	if breakerState(h, "invoices") != 0 {
		t.Fatalf("breaker state = %v after a successful probe, want closed", breakerState(h, "invoices"))
	}
}

func TestBreakerHalfOpenAdmitsASingleProbe(t *testing.T) {
	var failing atomic.Bool
	failing.Store(true)
	entered, release := make(chan struct{}), make(chan struct{})
	var releaseOnce sync.Once
	releaseProbe := func() { releaseOnce.Do(func() { close(release) }) }
	var probed atomic.Bool
	target := newTarget(t, func(w http.ResponseWriter, _ *http.Request) {
		if failing.Load() {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		if probed.CompareAndSwap(false, true) { // only the probe is held open
			close(entered)
			<-release
		}
	})
	t.Cleanup(releaseProbe)
	h := newHarness(t)
	h.setRoutes(routeTo("invoices", "finance", "/invoices", target.URL))
	for i := 0; i < 3; i++ {
		expectFromSidecar(t, h.get("/invoices/mcp"), http.StatusBadGateway)
	}
	h.clock.Advance(5 * time.Second)
	failing.Store(false)

	probe := make(chan result, 1)
	go func() { probe <- h.get("/invoices/mcp") }()
	<-entered
	if breakerState(h, "invoices") != 2 {
		t.Fatalf("breaker state = %v during the probe, want half-open (2)", breakerState(h, "invoices"))
	}
	for i := 0; i < 3; i++ {
		expectGatewayError(t, h.get("/invoices/mcp"), http.StatusServiceUnavailable, "target_unavailable")
	}
	if got := target.calls.Load(); got != 4 {
		t.Fatalf("target received %d requests, want 4: only one probe may pass while half-open", got)
	}
	releaseProbe()
	expectFromSidecar(t, <-probe, http.StatusOK)
	expectFromSidecar(t, h.get("/invoices/mcp"), http.StatusOK)
}

func TestBreakerReopensWhenTheProbeFails(t *testing.T) {
	var status atomic.Int64
	status.Store(504)
	target := statusTarget(t, &status)
	h := newHarness(t)
	h.setRoutes(routeTo("invoices", "finance", "/invoices", target.URL))
	for i := 0; i < 3; i++ {
		expectFromSidecar(t, h.get("/invoices/mcp"), http.StatusGatewayTimeout)
	}
	h.clock.Advance(5 * time.Second)
	expectFromSidecar(t, h.get("/invoices/mcp"), http.StatusGatewayTimeout) // the failed probe
	expectGatewayError(t, h.get("/invoices/mcp"), http.StatusServiceUnavailable, "target_unavailable")
	if got := target.calls.Load(); got != 4 {
		t.Fatalf("target received %d requests, want 4", got)
	}
}

func TestBreakerCountsTransportFailures(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	closedPort := "http://" + listener.Addr().String()
	_ = listener.Close()

	slow := newTarget(t, func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() })
	h := newHarness(t, func(cfg *config) { cfg.responseHeaderTimeout = 30 * time.Millisecond })
	h.setRoutes(routeTo("refused", "finance", "/refused", closedPort), routeTo("slow", "finance", "/slow", slow.URL))

	for _, prefix := range []string{"/refused", "/slow"} {
		for i := 0; i < 3; i++ {
			expectGatewayError(t, h.get(prefix+"/mcp"), http.StatusBadGateway, "target_unreachable")
		}
		expectGatewayError(t, h.get(prefix+"/mcp"), http.StatusServiceUnavailable, "target_unavailable")
	}
	if got := slow.calls.Load(); got != 3 {
		t.Fatalf("slow target received %d requests, want 3", got)
	}
	if got := h.metricValue("mcp_central_gateway_requests_total", map[string]string{"route": "mcp-team-finance/slow", "outcome": "target_unreachable", "status_class": "5xx"}); got != 3 {
		t.Fatalf("target_unreachable counter = %v, want 3", got)
	}
}

func TestBreakerIgnoresSidecarDenialsAndOtherResponses(t *testing.T) {
	for _, code := range []int{http.StatusBadRequest, http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound, http.StatusTooManyRequests, http.StatusInternalServerError} {
		t.Run(http.StatusText(code), func(t *testing.T) {
			var status atomic.Int64
			status.Store(int64(code))
			target := statusTarget(t, &status)
			h := newHarness(t)
			h.setRoutes(routeTo("invoices", "finance", "/invoices", target.URL))
			for i := 0; i < 10; i++ {
				expectFromSidecar(t, h.get("/invoices/mcp"), code)
			}
			if got := target.calls.Load(); got != 10 {
				t.Fatalf("target received %d of 10 requests: a %d response must never open the breaker", got, code)
			}
			if breakerState(h, "invoices") != 0 {
				t.Fatalf("breaker state = %v, want closed", breakerState(h, "invoices"))
			}
		})
	}
}

func TestBreakerNeedsConsecutiveFailures(t *testing.T) {
	var status atomic.Int64
	target := statusTarget(t, &status)
	h := newHarness(t)
	h.setRoutes(routeTo("invoices", "finance", "/invoices", target.URL))
	for _, code := range []int64{503, 503, 403, 503, 503, 200, 503, 503} {
		status.Store(code)
		expectFromSidecar(t, h.get("/invoices/mcp"), int(code))
	}
	if got := target.calls.Load(); got != 8 {
		t.Fatalf("target received %d of 8 requests: non-consecutive failures opened the breaker", got)
	}
}

func TestReplacedUIDStartsWithFreshBreakerState(t *testing.T) {
	var status atomic.Int64
	status.Store(503)
	target := statusTarget(t, &status)
	h := newHarness(t)
	invoices := routeTo("invoices", "finance", "/invoices", target.URL)
	h.setRoutes(invoices)
	for i := 0; i < 3; i++ {
		expectFromSidecar(t, h.get("/invoices/mcp"), http.StatusServiceUnavailable)
	}
	expectGatewayError(t, h.get("/invoices/mcp"), http.StatusServiceUnavailable, "target_unavailable")

	// A reload that keeps the UID keeps the open breaker.
	h.setRoutes(invoices, routeTo("payroll", "finance", "/payroll", target.URL))
	expectGatewayError(t, h.get("/invoices/mcp"), http.StatusServiceUnavailable, "target_unavailable")
	if got := target.calls.Load(); got != 3 {
		t.Fatalf("target calls = %d, want 3", got)
	}

	// The server was deleted and recreated under the same name: new UID, new state.
	recreated := invoices
	recreated.UID = "uid-invoices-recreated"
	h.setRoutes(recreated)
	if breakerState(h, "invoices") != 0 {
		t.Fatalf("breaker state = %v for a recreated server, want closed", breakerState(h, "invoices"))
	}
	if breakerState(h, "payroll") != -1 {
		t.Fatal("breaker series of a removed route still exists")
	}
	status.Store(200)
	expectFromSidecar(t, h.get("/invoices/mcp"), http.StatusOK)
	if got := target.calls.Load(); got != 4 {
		t.Fatalf("target calls = %d, want 4: the recreated server must be contacted at once", got)
	}
}
