package main

import (
	"bufio"
	"context"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// sseTarget sends one event and then holds the stream until the client leaves.
func sseTarget(t *testing.T) *countingTarget {
	return newTarget(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("content-type", "text/event-stream")
		_, _ = w.Write([]byte("data: open\n\n"))
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	})
}

// openStream starts a long-lived GET and returns once its first event arrived.
func (h *harness) openStream(path string) func() {
	h.t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, h.url+path, nil)
	req.Header.Set("Accept", "text/event-stream")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		cancel()
		h.t.Fatalf("open stream %s: %v", path, err)
	}
	if resp.StatusCode != http.StatusOK {
		cancel()
		h.t.Fatalf("open stream %s: status %d", path, resp.StatusCode)
	}
	line, err := bufio.NewReader(resp.Body).ReadString('\n')
	if err != nil || strings.TrimSpace(line) != "data: open" {
		cancel()
		h.t.Fatalf("open stream %s: first event %q, %v", path, line, err)
	}
	closeStream := func() { cancel(); _ = resp.Body.Close() }
	h.t.Cleanup(closeStream) // a failed test must not leave a stream that blocks server shutdown
	return closeStream
}

func replicaShareConfig(t *testing.T, values map[string]string) func(*config) {
	return func(cfg *config) {
		values["ROUTES_FILE"] = cfg.routesFile
		parsed, err := loadConfig(func(key string) string { return values[key] })
		if err != nil {
			t.Fatal(err)
		}
		cfg.tenantMaxInFlight, cfg.tenantRate, cfg.tenantBurst = parsed.tenantMaxInFlight, parsed.tenantRate, parsed.tenantBurst
	}
}

func TestTenantInFlightCapIsSharedAcrossRoutesAndReleasedOnce(t *testing.T) {
	financeA, financeB, ops := sseTarget(t), sseTarget(t), sseTarget(t)
	// Limit 4 across 2 replicas: this replica admits 2 concurrent requests per tenant.
	h := newHarness(t, replicaShareConfig(t, map[string]string{
		"TENANT_MAX_IN_FLIGHT": "4", "REPLICA_COUNT": "2", "TENANT_RATE_PER_SECOND": "0",
	}))
	h.setRoutes(
		routeTo("invoices", "finance", "/invoices", financeA.URL),
		routeTo("payroll", "finance", "/payroll", financeB.URL),
		routeTo("tools", "ops", "/tools", ops.URL),
	)
	inFlight := func(tenant string) float64 {
		return h.metricValue("mcp_central_gateway_in_flight_requests", map[string]string{"tenant": tenant})
	}

	closeInvoices := h.openStream("/invoices/mcp")
	closePayroll := h.openStream("/payroll/mcp")
	defer closePayroll()
	if got := inFlight("finance"); got != 2 {
		t.Fatalf("finance in-flight = %v with two open streams, want 2", got)
	}

	for _, path := range []string{"/invoices/mcp", "/payroll/mcp"} {
		res := h.get(path)
		expectGatewayError(t, res, http.StatusTooManyRequests, "tenant_limit_exceeded")
		if res.json["limit"] != "in_flight" {
			t.Fatalf("limit = %v, want in_flight", res.json["limit"])
		}
		retryAfterSeconds(t, res)
	}
	if financeA.calls.Load() != 1 || financeB.calls.Load() != 1 {
		t.Fatalf("rejected requests reached a target: %d/%d calls", financeA.calls.Load(), financeB.calls.Load())
	}

	closeOps := h.openStream("/tools/mcp") // another tenant is unaffected
	defer closeOps()

	// Closing one stream frees exactly one slot.
	closeInvoices()
	eventually(t, "the closed stream to be released", func() bool { return inFlight("finance") == 1 })
	closeAgain := h.openStream("/invoices/mcp")
	defer closeAgain()
	if got := inFlight("finance"); got != 2 {
		t.Fatalf("finance in-flight = %v after reopening, want 2", got)
	}
	expectGatewayError(t, h.get("/payroll/mcp"), http.StatusTooManyRequests, "tenant_limit_exceeded")
	if got := h.metricValue("mcp_central_gateway_requests_total", map[string]string{"tenant": "finance", "outcome": "tenant_limit_exceeded", "route": "mcp-team-finance/payroll"}); got != 2 {
		t.Fatalf("tenant_limit_exceeded counter for payroll = %v, want 2", got)
	}
}

func TestTenantRateLimitIsSharedAcrossRoutes(t *testing.T) {
	var status atomic.Int64
	status.Store(200)
	financeA, financeB, ops := statusTarget(t, &status), statusTarget(t, &status), statusTarget(t, &status)
	// Rate 2/s and burst 4 across 2 replicas: 1/s and burst 2 here.
	h := newHarness(t, replicaShareConfig(t, map[string]string{
		"TENANT_MAX_IN_FLIGHT": "0", "REPLICA_COUNT": "2", "TENANT_RATE_PER_SECOND": "2", "TENANT_RATE_BURST": "4",
	}))
	h.setRoutes(
		routeTo("invoices", "finance", "/invoices", financeA.URL),
		routeTo("payroll", "finance", "/payroll", financeB.URL),
		routeTo("tools", "ops", "/tools", ops.URL),
	)

	expectFromSidecar(t, h.get("/invoices/mcp"), http.StatusOK)
	expectFromSidecar(t, h.get("/payroll/mcp"), http.StatusOK)
	for _, path := range []string{"/invoices/mcp", "/payroll/mcp"} {
		res := h.get(path)
		expectGatewayError(t, res, http.StatusTooManyRequests, "tenant_limit_exceeded")
		if res.json["limit"] != "rate" {
			t.Fatalf("limit = %v, want rate", res.json["limit"])
		}
		if got := retryAfterSeconds(t, res); got != 1 {
			t.Fatalf("Retry-After = %d, want 1 at one token per second", got)
		}
	}
	if financeA.calls.Load() != 1 || financeB.calls.Load() != 1 {
		t.Fatalf("rate-limited requests reached a target: %d/%d calls", financeA.calls.Load(), financeB.calls.Load())
	}
	expectFromSidecar(t, h.get("/tools/mcp"), http.StatusOK) // another tenant has its own bucket

	h.clock.Advance(time.Second)
	expectFromSidecar(t, h.get("/payroll/mcp"), http.StatusOK)
	expectGatewayError(t, h.get("/invoices/mcp"), http.StatusTooManyRequests, "tenant_limit_exceeded")
}

func TestTenantBucketIsDroppedWhenTheTenantLeavesTheRouteTable(t *testing.T) {
	var status atomic.Int64
	status.Store(200)
	target := statusTarget(t, &status)
	h := newHarness(t, func(cfg *config) { cfg.tenantRate, cfg.tenantBurst = 1, 1 })
	finance, ops := routeTo("invoices", "finance", "/invoices", target.URL), routeTo("tools", "ops", "/tools", target.URL)
	h.setRoutes(finance, ops)

	expectFromSidecar(t, h.get("/invoices/mcp"), http.StatusOK)
	expectGatewayError(t, h.get("/invoices/mcp"), http.StatusTooManyRequests, "tenant_limit_exceeded")

	h.setRoutes(ops)
	if got := h.metricValue("mcp_central_gateway_in_flight_requests", map[string]string{"tenant": "finance"}); got != -1 {
		t.Fatalf("in-flight series for a removed tenant still exists with value %v", got)
	}
	h.setRoutes(finance, ops)
	// No time passed: only a fresh bucket can admit this request.
	expectFromSidecar(t, h.get("/invoices/mcp"), http.StatusOK)
}
