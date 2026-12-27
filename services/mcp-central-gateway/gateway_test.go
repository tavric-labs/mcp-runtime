package main

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"go.opentelemetry.io/otel"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"

	"mcp-runtime/pkg/telemetry"
)

func TestUnknownRouteIsAGatewayNotFound(t *testing.T) {
	var status atomic.Int64
	status.Store(200)
	target := statusTarget(t, &status)
	h := newHarness(t)
	h.setRoutes(routeTo("invoices", "finance", "/invoices", target.URL))

	for _, path := range []string{"/", "/inv", "/invoicesx", "/mcp-team-finance/invoices", "/payroll/mcp"} {
		expectGatewayError(t, h.get(path), http.StatusNotFound, "route_not_found")
	}
	if target.calls.Load() != 0 {
		t.Fatalf("target received %d requests for unrouted paths", target.calls.Load())
	}
	if got := h.metricValue("mcp_central_gateway_requests_total", map[string]string{"outcome": "route_not_found", "status_class": "4xx"}); got != 5 {
		t.Fatalf("route_not_found counter = %v, want 5", got)
	}
}

func TestForwardsRequestUnchangedAndMarksOnlyItsOwnErrors(t *testing.T) {
	var seen *http.Request
	var seenBody string
	target := newTarget(t, func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		seen, seenBody = r.Clone(context.Background()), string(body)
		w.Header().Set("Mcp-Session-Id", "session-from-sidecar")
		w.Header().Set(gatewayMarkerHeader, "1") // a target must not be able to pose as the edge
		w.Header().Set("WWW-Authenticate", `Bearer resource_metadata="https://mcp.example.com/.well-known/oauth-protected-resource/invoices"`)
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"error":"policy_denied"}`))
	})
	h := newHarness(t)
	h.setRoutes(routeTo("invoices", "finance", "/invoices", target.URL))

	res := h.do(http.MethodPost, "/invoices/mcp?cursor=a%2Fb", http.Header{
		"Host":                 {"mcp.example.com"},
		"Authorization":        {"Bearer caller-token"},
		"Mcp-Session-Id":       {"session-1"},
		"Mcp-Protocol-Version": {"2025-06-18"},
		"Last-Event-Id":        {"41"},
	}, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`)

	expectFromSidecar(t, res, http.StatusForbidden)
	if res.json["error"] != "policy_denied" || res.header.Get("Mcp-Session-Id") != "session-from-sidecar" || res.header.Get("WWW-Authenticate") == "" {
		t.Fatalf("sidecar response was altered: %d %v %s", res.status, res.header, res.body)
	}
	if seen.URL.Path != "/invoices/mcp" || seen.URL.RawQuery != "cursor=a%2Fb" {
		t.Fatalf("target saw %q?%q, want the request path unchanged", seen.URL.Path, seen.URL.RawQuery)
	}
	if seen.Host != "mcp.example.com" {
		t.Fatalf("target Host = %q, want the original Host", seen.Host)
	}
	for header, want := range map[string]string{
		"Authorization": "Bearer caller-token", "Mcp-Session-Id": "session-1", "Mcp-Protocol-Version": "2025-06-18",
		"Last-Event-Id": "41", "X-Forwarded-Host": "mcp.example.com", "X-Forwarded-Proto": "http", "X-Forwarded-For": "127.0.0.1",
	} {
		if got := seen.Header.Get(header); got != want {
			t.Errorf("target %s = %q, want %q", header, got, want)
		}
	}
	if seenBody != `{"jsonrpc":"2.0","id":1,"method":"tools/list"}` {
		t.Fatalf("target body = %q", seenBody)
	}
	if got := h.metricValue("mcp_central_gateway_requests_total", map[string]string{
		"tenant": "finance", "route": "mcp-team-finance/invoices", "outcome": "forwarded", "status_class": "4xx",
	}); got != 1 {
		t.Fatalf("forwarded counter = %v, want 1", got)
	}
}

func TestProtectedResourceMetadataPassesThroughToTheSameServer(t *testing.T) {
	var seenPath string
	target := newTarget(t, func(w http.ResponseWriter, r *http.Request) {
		seenPath = r.URL.Path
		_, _ = w.Write([]byte(`{"resource":"https://mcp.example.com/invoices"}`))
	})
	h := newHarness(t)
	h.setRoutes(routeTo("invoices", "finance", "/invoices", target.URL))

	res := h.get("/.well-known/oauth-protected-resource/invoices")
	expectFromSidecar(t, res, http.StatusOK)
	if seenPath != "/.well-known/oauth-protected-resource/invoices" || res.body != `{"resource":"https://mcp.example.com/invoices"}` {
		t.Fatalf("metadata request was rewritten: path %q body %q", seenPath, res.body)
	}
}

func TestTrailersPassInBothDirections(t *testing.T) {
	var requestTrailer string
	target := newTarget(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		requestTrailer = r.Trailer.Get("X-Request-Checksum")
		w.Header().Set("Trailer", "X-Response-Checksum")
		_, _ = w.Write([]byte("payload"))
		w.Header().Set("X-Response-Checksum", "resp-sum")
	})
	h := newHarness(t)
	h.setRoutes(routeTo("invoices", "finance", "/invoices", target.URL))

	req, err := http.NewRequest(http.MethodPost, h.url+"/invoices/mcp", io.NopCloser(strings.NewReader("body")))
	if err != nil {
		t.Fatal(err)
	}
	req.ContentLength = -1
	req.Trailer = http.Header{"X-Request-Checksum": nil}
	req.Body = &trailerBody{Reader: strings.NewReader("body"), onEOF: func() { req.Trailer.Set("X-Request-Checksum", "req-sum") }}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if _, err := io.ReadAll(resp.Body); err != nil {
		t.Fatal(err)
	}
	if requestTrailer != "req-sum" {
		t.Errorf("target request trailer = %q, want req-sum", requestTrailer)
	}
	if got := resp.Trailer.Get("X-Response-Checksum"); got != "resp-sum" {
		t.Errorf("client response trailer = %q, want resp-sum", got)
	}
}

type trailerBody struct {
	io.Reader
	onEOF func()
	once  sync.Once
}

func (b *trailerBody) Read(p []byte) (int, error) {
	n, err := b.Reader.Read(p)
	if err == io.EOF {
		b.once.Do(b.onEOF)
	}
	return n, err
}
func (b *trailerBody) Close() error { return nil }

func TestHealthAndReadiness(t *testing.T) {
	routesPath := filepath.Join(t.TempDir(), "routes.json")
	clock := &fakeClock{now: time.Unix(1_800_000_000, 0)}
	gw, err := newGateway(testConfig(t, routesPath, clock), prometheus.NewRegistry(), slog.New(slog.NewJSONHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	server := newLocalServer(t, gw.handler())

	if res := doRequest(t, http.DefaultClient, http.MethodGet, server+"/health", nil, ""); res.status != http.StatusOK {
		t.Fatalf("/health = %d before a route table loaded", res.status)
	}
	if res := doRequest(t, http.DefaultClient, http.MethodGet, server+"/ready", nil, ""); res.status != http.StatusServiceUnavailable {
		t.Fatalf("/ready = %d before a route table loaded, want 503", res.status)
	}
	if err := gw.reloadRoutes(); err == nil {
		t.Fatal("the first load of a missing routes file must fail so startup can abort")
	}
	writeRoutesFile(t, routesPath)
	if err := gw.reloadRoutes(); err != nil {
		t.Fatal(err)
	}
	if res := doRequest(t, http.DefaultClient, http.MethodGet, server+"/ready", nil, ""); res.status != http.StatusOK {
		t.Fatalf("/ready = %d after a route table loaded", res.status)
	}
}

func newLocalServer(t *testing.T, handler http.Handler) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	server := &http.Server{Handler: handler, ReadHeaderTimeout: 5 * time.Second}
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(func() { _ = server.Close() })
	return "http://" + listener.Addr().String()
}

func TestInvalidReloadKeepsTheLastGoodTable(t *testing.T) {
	var status atomic.Int64
	status.Store(200)
	target := statusTarget(t, &status)
	h := newHarness(t)
	h.setRoutes(routeTo("invoices", "finance", "/invoices", target.URL))
	generation := h.metricValue("mcp_central_gateway_route_table_generation", nil)

	bad := routeTo("payroll", "finance", "/payroll", target.URL)
	bad.UID = ""
	writeRoutesFile(t, h.routesPath, routeTo("tools", "finance", "/tools", target.URL), bad)
	if err := h.gw.reloadRoutes(); err == nil {
		t.Fatal("a routes file with one invalid entry must be rejected")
	}

	expectFromSidecar(t, h.get("/invoices/mcp"), http.StatusOK)
	expectGatewayError(t, h.get("/tools/mcp"), http.StatusNotFound, "route_not_found") // no partial activation
	if got := h.metricValue("mcp_central_gateway_route_table_generation", nil); got != generation {
		t.Fatalf("generation moved from %v to %v on a rejected reload", generation, got)
	}
	if got := h.metricValue("mcp_central_gateway_route_table_last_reload_success", nil); got != 0 {
		t.Fatalf("last_reload_success = %v, want 0", got)
	}
	if got := h.metricValue("mcp_central_gateway_route_table_reload_errors_total", nil); got != 1 {
		t.Fatalf("reload_errors_total = %v, want 1", got)
	}
	if res := h.get("/ready"); res.status != http.StatusOK {
		t.Fatalf("/ready = %d while serving the last good table", res.status)
	}

	h.setRoutes(routeTo("tools", "finance", "/tools", target.URL))
	expectFromSidecar(t, h.get("/tools/mcp"), http.StatusOK)
	expectGatewayError(t, h.get("/invoices/mcp"), http.StatusNotFound, "route_not_found")
	if got := h.metricValue("mcp_central_gateway_route_table_last_reload_success", nil); got != 1 {
		t.Fatalf("last_reload_success = %v after recovery, want 1", got)
	}
}

// Kubernetes updates a ConfigMap mount by swapping the ..data symlink.
func TestHotReloadFollowsASymlinkSwap(t *testing.T) {
	var status atomic.Int64
	status.Store(200)
	target := statusTarget(t, &status)
	dir := t.TempDir()
	writeVersion := func(name string, routes ...route) {
		if err := os.Mkdir(filepath.Join(dir, name), 0o700); err != nil {
			t.Fatal(err)
		}
		writeRoutesFile(t, filepath.Join(dir, name, "routes.json"), routes...)
	}
	writeVersion("v1", routeTo("invoices", "finance", "/invoices", target.URL))
	writeVersion("v2", routeTo("payroll", "finance", "/payroll", target.URL))
	if err := os.Symlink("v1", filepath.Join(dir, "..data")); err != nil {
		t.Fatal(err)
	}
	mounted := filepath.Join(dir, "routes.json")
	if err := os.Symlink(filepath.Join("..data", "routes.json"), mounted); err != nil {
		t.Fatal(err)
	}

	h := newHarness(t, func(cfg *config) { cfg.routesFile = mounted })
	h.routesPath = "" // this test drives the mounted path only
	if err := h.gw.reloadRoutes(); err != nil {
		t.Fatal(err)
	}
	expectFromSidecar(t, h.get("/invoices/mcp"), http.StatusOK)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go h.gw.watchRoutes(ctx, 5*time.Millisecond)

	if err := os.Symlink("v2", filepath.Join(dir, "..data_tmp")); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(dir, "..data_tmp"), filepath.Join(dir, "..data")); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the swapped route table to become active", func() bool {
		return h.get("/payroll/mcp").status == http.StatusOK
	})
	expectGatewayError(t, h.get("/invoices/mcp"), http.StatusNotFound, "route_not_found")
}

// A raw target that answers /warm and then drops the connection for any other
// request after reading it. The warm-up leaves a reused keep-alive connection,
// which is the case where net/http would transparently replay a request.
func newDroppingTarget(t *testing.T) (string, *atomic.Int64) {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	var failed atomic.Int64
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go func() {
				defer conn.Close()
				reader := bufio.NewReader(conn)
				for {
					req, err := http.ReadRequest(reader)
					if err != nil {
						return
					}
					_, _ = io.Copy(io.Discard, req.Body)
					if strings.HasSuffix(req.URL.Path, "/warm") {
						_, _ = conn.Write([]byte("HTTP/1.1 200 OK\r\nContent-Length: 2\r\n\r\nok"))
						continue
					}
					failed.Add(1)
					return
				}
			}()
		}
	}()
	return "http://" + listener.Addr().String(), &failed
}

func TestNeverRetriesAFailedRequest(t *testing.T) {
	cases := []struct {
		name, method, body string
		header             http.Header
	}{
		{"GET", http.MethodGet, "", nil},
		{"GET SSE resume", http.MethodGet, "", http.Header{"Accept": {"text/event-stream"}, "Last-Event-Id": {"7"}}},
		{"POST", http.MethodPost, `{"jsonrpc":"2.0","id":1,"method":"tools/call"}`, nil},
		{"POST with idempotency key", http.MethodPost, `{"jsonrpc":"2.0","id":1,"method":"tools/call"}`, http.Header{"Idempotency-Key": {"k-1"}}},
		{"bodyless POST with idempotency key", http.MethodPost, "", http.Header{"Idempotency-Key": {"k-2"}}},
		{"DELETE session", http.MethodDelete, "", http.Header{"Mcp-Session-Id": {"s-1"}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			targetURL, failed := newDroppingTarget(t)
			h := newHarness(t, func(cfg *config) { cfg.failureThreshold = 100 })
			h.setRoutes(routeTo("invoices", "finance", "/invoices", targetURL))

			if res := h.do(tc.method, "/invoices/warm", tc.header, tc.body); res.status != http.StatusOK {
				t.Fatalf("warm-up = %d %s", res.status, res.body)
			}
			res := h.do(tc.method, "/invoices/mcp", tc.header, tc.body)
			expectGatewayError(t, res, http.StatusBadGateway, "target_unreachable")
			time.Sleep(50 * time.Millisecond) // a replay, if any, would arrive on a new connection
			if got := failed.Load(); got != 1 {
				t.Fatalf("target received the failed request %d times, want exactly 1", got)
			}
		})
	}
}

func TestPlainModeStripsAForgedVerifiedIdentityHeader(t *testing.T) {
	var seen http.Header
	target := newTarget(t, func(_ http.ResponseWriter, r *http.Request) { seen = r.Header.Clone() })
	h := newHarness(t)
	h.setRoutes(routeTo("invoices", "finance", "/invoices", target.URL))

	res := h.do(http.MethodPost, "/invoices/mcp", http.Header{
		"X-Mcp-Verified-Spiffe-Id": {"spiffe://cluster.local/ns/mcp-team-finance/session/forged"},
		"Authorization":            {"Bearer caller-token"},
		"X-Custom":                 {"kept"},
	}, "{}")
	expectFromSidecar(t, res, http.StatusOK)
	if got := seen.Values(defaultVerifiedSPIFFEHeader); len(got) != 0 {
		t.Fatalf("forged %s reached the target: %v", defaultVerifiedSPIFFEHeader, got)
	}
	if seen.Get("Authorization") != "Bearer caller-token" || seen.Get("X-Custom") != "kept" {
		t.Fatalf("other headers were altered: %v", seen)
	}
}

func TestTraceContextReachesTheTargetAndTheClient(t *testing.T) {
	previous := otel.GetTracerProvider()
	provider := sdktrace.NewTracerProvider()
	otel.SetTracerProvider(provider)
	telemetry.ConfigureTracePropagation()
	t.Cleanup(func() { otel.SetTracerProvider(previous); _ = provider.Shutdown(context.Background()) })

	var traceparent string
	target := newTarget(t, func(_ http.ResponseWriter, r *http.Request) { traceparent = r.Header.Get("traceparent") })
	h := newHarness(t)
	h.setRoutes(routeTo("invoices", "finance", "/invoices", target.URL))

	res := h.get("/invoices/mcp")
	expectFromSidecar(t, res, http.StatusOK)
	traceID := res.header.Get(telemetry.TraceResponseHeader)
	parts := strings.Split(traceparent, "-")
	if len(traceID) != 32 || len(parts) != 4 || parts[1] != traceID {
		t.Fatalf("target traceparent %q does not carry the client's %s %q", traceparent, telemetry.TraceResponseHeader, traceID)
	}

	denied := h.get("/unknown")
	expectGatewayError(t, denied, http.StatusNotFound, "route_not_found")
	deniedTrace := denied.header.Get(telemetry.TraceResponseHeader)
	if len(deniedTrace) != 32 || !strings.Contains(h.logs.String(), `"trace_id":"`+deniedTrace+`"`) {
		t.Fatalf("edge denial trace id %q is missing from the response or the log: %s", deniedTrace, h.logs.String())
	}
}

func TestEdgeDenialLogsOneStructuredLineWithoutSecrets(t *testing.T) {
	var status atomic.Int64
	status.Store(200)
	target := statusTarget(t, &status)
	h := newHarness(t, func(cfg *config) { cfg.tenantRate, cfg.tenantBurst = 1, 1 })
	h.setRoutes(routeTo("invoices", "finance", "/invoices", target.URL))
	secrets := http.Header{"Authorization": {"Bearer super-secret-token"}, "Cookie": {"session=cookie-secret"}}

	expectFromSidecar(t, h.do(http.MethodPost, "/invoices/mcp", secrets, `{"arg":"body-secret"}`), http.StatusOK)
	if logs := h.logs.String(); strings.Contains(logs, "outcome") {
		t.Fatalf("a forwarded request must not log a denial: %s", logs)
	}
	expectGatewayError(t, h.do(http.MethodPost, "/invoices/mcp?token=query-secret", secrets, `{"arg":"body-secret"}`), http.StatusTooManyRequests, "tenant_limit_exceeded")

	var lines []string
	for _, line := range strings.Split(strings.TrimSpace(h.logs.String()), "\n") {
		if strings.Contains(line, "outcome") {
			lines = append(lines, line)
		}
	}
	if len(lines) != 1 {
		t.Fatalf("want exactly one log line per denial, got %d: %v", len(lines), lines)
	}
	var entry map[string]any
	if err := json.Unmarshal([]byte(lines[0]), &entry); err != nil {
		t.Fatalf("log line is not JSON: %s", lines[0])
	}
	for key, want := range map[string]any{
		"outcome": "tenant_limit_exceeded", "tenant": "finance", "namespace": "mcp-team-finance", "name": "invoices", "uid": "uid-invoices",
	} {
		if entry[key] != want {
			t.Errorf("log %s = %v, want %v", key, entry[key], want)
		}
	}
	if _, ok := entry["trace_id"]; !ok {
		t.Error("log line has no trace_id field")
	}
	for _, secret := range []string{"super-secret-token", "cookie-secret", "body-secret", "query-secret"} {
		if strings.Contains(lines[0], secret) {
			t.Errorf("log line leaks %q: %s", secret, lines[0])
		}
	}
}

func TestGracefulShutdownLetsInFlightRequestsFinish(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	target := newTarget(t, func(w http.ResponseWriter, _ *http.Request) {
		close(entered)
		<-release
		_, _ = w.Write([]byte("finished"))
	})
	h := newHarness(t)
	h.setRoutes(routeTo("invoices", "finance", "/invoices", target.URL))

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, shutdown := context.WithCancel(context.Background())
	served := make(chan error, 1)
	go func() { served <- serve(ctx, newHTTPServer(h.gw.handler(), nil), listener, 5*time.Second) }()

	base := "http://" + listener.Addr().String()
	response := make(chan result, 1)
	go func() { response <- doRequest(t, &http.Client{}, http.MethodGet, base+"/invoices/mcp", nil, "") }()
	<-entered
	shutdown()
	eventually(t, "the listener to stop accepting", func() bool {
		conn, err := net.DialTimeout("tcp", listener.Addr().String(), time.Second)
		if err == nil {
			_ = conn.Close()
		}
		return err != nil
	})
	select {
	case err := <-served:
		t.Fatalf("serve returned %v while a request was still in flight", err)
	default:
	}
	close(release)
	if res := <-response; res.status != http.StatusOK || res.body != "finished" {
		t.Fatalf("in-flight request = %d %q, want it to finish", res.status, res.body)
	}
	if err := <-served; err != nil {
		t.Fatalf("serve = %v, want a clean shutdown", err)
	}
}
