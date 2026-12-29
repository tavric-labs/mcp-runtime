package runtimeapi

import (
	"context"
	"fmt"
	"net"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"mcp-runtime/pkg/controlplane"
)

type scriptedLiveInventoryProber struct {
	mu  sync.Mutex
	err error
}

func (p *scriptedLiveInventoryProber) set(err error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.err = err
}

func (p *scriptedLiveInventoryProber) probe(context.Context, controlplane.ServerInfo) (*liveInventory, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.err != nil {
		return nil, p.err
	}
	return &liveInventory{FetchedAt: time.Now()}, nil
}

func probeFailureCount(t *testing.T, registry *prometheus.Registry, reason string) float64 {
	t.Helper()
	families, err := registry.Gather()
	if err != nil {
		t.Fatal(err)
	}
	for _, family := range families {
		if family.GetName() != "mcp_runtime_api_live_inventory_probe_failures_total" {
			continue
		}
		for _, metric := range family.GetMetric() {
			for _, label := range metric.GetLabel() {
				if label.GetName() == "reason" && label.GetValue() == reason {
					return metric.GetCounter().GetValue()
				}
			}
		}
	}
	return 0
}

// A failed probe is logged and counted once per cache cycle, however many
// requests read the cached failure, and never with a URL or response body.
func TestLiveInventoryProbeFailureIsLoggedAndCountedOncePerCacheCycle(t *testing.T) {
	registry := prometheus.NewRegistry()
	var mu sync.Mutex
	var lines []string
	prober := &scriptedLiveInventoryProber{}
	cache := newLiveInventoryCache(time.Minute, prober)
	cache.metrics = newLiveInventoryMetrics(registry)
	cache.logf = func(format string, args ...any) {
		mu.Lock()
		defer mu.Unlock()
		lines = append(lines, fmt.Sprintf(format, args...))
	}
	now := time.Date(2026, 12, 28, 6, 0, 0, 0, time.UTC)
	var clock sync.Mutex
	cache.now = func() time.Time {
		clock.Lock()
		defer clock.Unlock()
		return now
	}
	info := controlplane.ServerInfo{Name: "demo", Namespace: "mcp-team-a", UID: "uid-1", Generation: 1}
	settle := func() liveInventoryResult {
		t.Helper()
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			if result := cache.lookup(context.Background(), info); result.reason != liveInventoryReasonPending {
				return result
			}
			time.Sleep(2 * time.Millisecond)
		}
		t.Fatal("probe did not settle")
		return liveInventoryResult{}
	}
	logged := func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), lines...)
	}

	prober.set(fmt.Errorf("initialize: %w", &url.Error{Op: "Post", URL: "https://user:hunter2@mcp.example.test/demo/mcp?token=hunter2", Err: &net.OpError{Op: "dial", Net: "tcp", Err: fmt.Errorf("connect: connection refused")}}))
	if result := settle(); result.reason != liveInventoryReasonUnreachable {
		t.Fatalf("reason = %q", result.reason)
	}
	for range 20 {
		cache.lookup(context.Background(), info)
	}
	got := logged()
	if len(got) != 1 {
		t.Fatalf("log lines = %q, want exactly one for the cache cycle", got)
	}
	for _, want := range []string{`namespace="mcp-team-a"`, `server="demo"`, "reason=unreachable", "connection refused"} {
		if !strings.Contains(got[0], want) {
			t.Errorf("log line %q is missing %s", got[0], want)
		}
	}
	for _, secret := range []string{"hunter2", "token=", "/demo/mcp"} {
		if strings.Contains(got[0], secret) {
			t.Errorf("log line %q leaks %q", got[0], secret)
		}
	}
	if count := probeFailureCount(t, registry, liveInventoryReasonUnreachable); count != 1 {
		t.Fatalf("unreachable counter = %v, want 1", count)
	}

	// The next cache cycle probes again; a response body never reaches the log.
	prober.set(fmt.Errorf("initialize: %w", &liveInventoryHTTPStatusError{status: 401, message: "bearer hunter2 rejected"}))
	clock.Lock()
	now = now.Add(2 * time.Minute)
	clock.Unlock()
	if result := settle(); result.reason != liveInventoryReasonUnauthorized {
		t.Fatalf("reason = %q", result.reason)
	}
	got = logged()
	if len(got) != 2 || !strings.Contains(got[1], "reason=unauthorized") || !strings.Contains(got[1], "HTTP 401") || strings.Contains(got[1], "hunter2") {
		t.Fatalf("log lines = %q", got)
	}
	if count := probeFailureCount(t, registry, liveInventoryReasonUnauthorized); count != 1 {
		t.Fatalf("unauthorized counter = %v, want 1", count)
	}

	// A successful probe is neither logged nor counted.
	prober.set(nil)
	clock.Lock()
	now = now.Add(2 * time.Minute)
	clock.Unlock()
	if result := settle(); result.inventory == nil {
		t.Fatalf("result = %#v, want an inventory", result)
	}
	if got = logged(); len(got) != 2 {
		t.Fatalf("a successful probe was logged: %q", got)
	}
}
