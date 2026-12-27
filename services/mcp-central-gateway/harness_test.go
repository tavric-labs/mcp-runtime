package main

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
)

type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

type harness struct {
	t          *testing.T
	gw         *gateway
	url        string
	routesPath string
	logs       *syncBuffer
	reg        *prometheus.Registry
	clock      *fakeClock
}

func testConfig(t *testing.T, routesPath string, clock *fakeClock) config {
	t.Helper()
	cfg, err := loadConfig(func(key string) string {
		return map[string]string{
			"ROUTES_FILE": routesPath, "TARGET_FAILURE_THRESHOLD": "3", "TARGET_RESPONSE_HEADER_TIMEOUT": "2s",
			"TENANT_MAX_IN_FLIGHT": "0", "TENANT_RATE_PER_SECOND": "0",
		}[key]
	})
	if err != nil {
		t.Fatal(err)
	}
	cfg.now = clock.Now
	return cfg
}

// newHarness starts a plain-mode gateway with an empty route table.
func newHarness(t *testing.T, opts ...func(*config)) *harness {
	t.Helper()
	h := &harness{
		t: t, routesPath: filepath.Join(t.TempDir(), "routes.json"), logs: &syncBuffer{},
		reg: prometheus.NewRegistry(), clock: &fakeClock{now: time.Unix(1_800_000_000, 0)},
	}
	writeRoutesFile(t, h.routesPath)
	cfg := testConfig(t, h.routesPath, h.clock)
	for _, opt := range opts {
		opt(&cfg)
	}
	gw, err := newGateway(cfg, h.reg, slog.New(slog.NewJSONHandler(h.logs, nil)))
	if err != nil {
		t.Fatal(err)
	}
	if err := gw.reloadRoutes(); err != nil {
		t.Fatal(err)
	}
	h.gw = gw
	server := httptest.NewServer(gw.handler())
	t.Cleanup(server.Close)
	h.url = server.URL
	return h
}

func writeRoutesFile(t *testing.T, path string, routes ...route) {
	t.Helper()
	data, err := json.Marshal(routesFile{Version: routesSchemaVersion, Routes: routes})
	if err != nil {
		t.Fatal(err)
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(tmp, path); err != nil {
		t.Fatal(err)
	}
}

func (h *harness) setRoutes(routes ...route) {
	h.t.Helper()
	writeRoutesFile(h.t, h.routesPath, routes...)
	if err := h.gw.reloadRoutes(); err != nil {
		h.t.Fatalf("reload routes: %v", err)
	}
}

// countingTarget is a stand-in sidecar that counts the requests it receives.
type countingTarget struct {
	*httptest.Server
	calls atomic.Int64
}

func newTarget(t *testing.T, handler http.HandlerFunc) *countingTarget {
	t.Helper()
	target := &countingTarget{}
	target.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		target.calls.Add(1)
		handler(w, r)
	}))
	t.Cleanup(target.Close)
	return target
}

func statusTarget(t *testing.T, status *atomic.Int64) *countingTarget {
	return newTarget(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("content-type", "application/json")
		w.WriteHeader(int(status.Load()))
		_, _ = w.Write([]byte(`{"from":"sidecar"}`))
	})
}

func routeTo(name, tenant, prefix, targetURL string) route {
	return route{
		Namespace: "mcp-team-" + tenant, Name: name, UID: "uid-" + name, Tenant: tenant,
		PathPrefix: prefix, Target: targetURL,
	}
}

type result struct {
	status int
	header http.Header
	body   string
	json   map[string]any
}

func (h *harness) do(method, path string, header http.Header, body string) result {
	h.t.Helper()
	return doRequest(h.t, boundedClient, method, h.url+path, header, body)
}

// boundedClient turns a request that would hang into a test failure.
var boundedClient = &http.Client{Timeout: 5 * time.Second}

func (h *harness) get(path string) result { return h.do(http.MethodGet, path, nil, "") }

func doRequest(t *testing.T, client *http.Client, method, url string, header http.Header, body string) result {
	t.Helper()
	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	req, err := http.NewRequest(method, url, reader)
	if err != nil {
		t.Fatal(err)
	}
	for key, values := range header {
		req.Header[key] = values
	}
	if host := header.Get("Host"); host != "" {
		req.Host = host
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, url, err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	res := result{status: resp.StatusCode, header: resp.Header, body: string(data)}
	_ = json.Unmarshal(data, &res.json)
	return res
}

// expectGatewayError asserts an error produced by the central gateway itself.
func expectGatewayError(t *testing.T, res result, status int, code string) {
	t.Helper()
	if res.status != status || res.json["error"] != code {
		t.Fatalf("got %d %s, want %d with error %q", res.status, res.body, status, code)
	}
	if got := res.header.Get(gatewayMarkerHeader); got != "1" {
		t.Fatalf("%s = %q on a gateway error, want 1", gatewayMarkerHeader, got)
	}
	if got := res.header.Get("Content-Type"); got != "application/json" {
		t.Fatalf("content-type = %q", got)
	}
}

// expectFromSidecar asserts a response that the target produced.
func expectFromSidecar(t *testing.T, res result, status int) {
	t.Helper()
	if res.status != status {
		t.Fatalf("got %d %s, want %d from the sidecar", res.status, res.body, status)
	}
	if got := res.header.Values(gatewayMarkerHeader); len(got) != 0 {
		t.Fatalf("forwarded response carries %s = %v", gatewayMarkerHeader, got)
	}
}

func retryAfterSeconds(t *testing.T, res result) int {
	t.Helper()
	var seconds int
	raw := res.header.Get("Retry-After")
	if err := json.Unmarshal([]byte(raw), &seconds); err != nil || seconds < 1 {
		t.Fatalf("Retry-After = %q, want whole seconds >= 1", raw)
	}
	return seconds
}

// metricValue returns the value of one series, or -1 when it does not exist.
func (h *harness) metricValue(name string, labels map[string]string) float64 {
	h.t.Helper()
	families, err := h.reg.Gather()
	if err != nil {
		h.t.Fatal(err)
	}
	for _, family := range families {
		if family.GetName() != name {
			continue
		}
	series:
		for _, metric := range family.GetMetric() {
			got := map[string]string{}
			for _, pair := range metric.GetLabel() {
				got[pair.GetName()] = pair.GetValue()
			}
			for key, want := range labels {
				if got[key] != want {
					continue series
				}
			}
			if metric.Gauge != nil {
				return metric.GetGauge().GetValue()
			}
			return metric.GetCounter().GetValue()
		}
	}
	return -1
}

func eventually(t *testing.T, what string, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if condition() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}
