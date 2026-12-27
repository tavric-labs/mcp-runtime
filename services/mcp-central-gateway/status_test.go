package main

import (
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"sync/atomic"
	"testing"
)

func fileRevision(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(data)
	return "sha256:" + hex.EncodeToString(sum[:])
}

func TestRoutesStatusReportsTheRevisionOfTheServedTable(t *testing.T) {
	var status atomic.Int64
	status.Store(200)
	target := statusTarget(t, &status)
	h := newHarness(t)
	ops := httptest.NewServer(h.gw.opsHandler())
	t.Cleanup(ops.Close)
	routesStatus := func() result {
		return doRequest(t, boundedClient, http.MethodGet, ops.URL+"/routes/status", nil, "")
	}

	// Raw bytes, not a re-serialisation: whitespace and key order are part of the revision.
	raw := []byte("{\n  \"routes\": [ {\"pathPrefix\":\"/invoices\", \"uid\":\"u1\", \"name\":\"invoices\",\n" +
		"    \"namespace\":\"mcp-team-finance\", \"tenant\":\"finance\", \"target\":\"" + target.URL + "\"} ],\n  \"version\": 1\n}\n\n")
	if err := os.WriteFile(h.routesPath, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := h.gw.reloadRoutes(); err != nil {
		t.Fatal(err)
	}
	accepted := fileRevision(t, h.routesPath)
	res := routesStatus()
	if res.status != http.StatusOK || res.json["revision"] != accepted || res.json["routes"] != float64(1) {
		t.Fatalf("status = %d %s, want revision %s with 1 route", res.status, res.body, accepted)
	}
	if got := h.metricValue("mcp_central_gateway_route_table_revision_info", map[string]string{"revision": accepted}); got != 1 {
		t.Fatalf("revision info gauge = %v, want 1", got)
	}

	if err := os.WriteFile(h.routesPath, []byte(`{"version":1,"routes":[{"name":"broken"}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := h.gw.reloadRoutes(); err == nil {
		t.Fatal("invalid routes file was accepted")
	}
	if res := routesStatus(); res.status != http.StatusOK || res.json["revision"] != accepted || res.json["routes"] != float64(1) {
		t.Fatalf("status after a rejected reload = %d %s, want the previous revision %s", res.status, res.body, accepted)
	}

	h.setRoutes(routeTo("invoices", "finance", "/invoices", target.URL), routeTo("payroll", "finance", "/payroll", target.URL))
	next := fileRevision(t, h.routesPath)
	if res := routesStatus(); next == accepted || res.json["revision"] != next || res.json["routes"] != float64(2) {
		t.Fatalf("status after an accepted reload = %s, want revision %s with 2 routes", res.body, next)
	}
	if got := h.metricValue("mcp_central_gateway_route_table_revision_info", map[string]string{"revision": accepted}); got != -1 {
		t.Fatalf("revision info series of the replaced table still exists (%v)", got)
	}

	// The data port never serves it: there it is an ordinary unrouted path.
	expectGatewayError(t, h.get("/routes/status"), http.StatusNotFound, "route_not_found")
}

func TestRoutesStatusIsUnavailableBeforeTheFirstLoad(t *testing.T) {
	h := newHarness(t)
	h.gw.table.Store(nil) // as before the first successful load
	ops := httptest.NewServer(h.gw.opsHandler())
	t.Cleanup(ops.Close)
	if res := doRequest(t, boundedClient, http.MethodGet, ops.URL+"/routes/status", nil, ""); res.status != http.StatusServiceUnavailable {
		t.Fatalf("status = %d %s before a table loaded, want 503", res.status, res.body)
	}
}

func TestForwardedHeadersKeepTheInboundChain(t *testing.T) {
	var seen http.Header
	target := newTarget(t, func(_ http.ResponseWriter, r *http.Request) { seen = r.Header.Clone() })
	h := newHarness(t)
	h.setRoutes(routeTo("invoices", "finance", "/invoices", target.URL))

	t.Run("inbound values survive and the peer is appended", func(t *testing.T) {
		expectFromSidecar(t, h.do(http.MethodGet, "/invoices/mcp", http.Header{
			"Host": {"internal.example"}, "X-Forwarded-For": {"203.0.113.7"},
			"X-Forwarded-Proto": {"https"}, "X-Forwarded-Host": {"mcp.example.com"},
		}, ""), http.StatusOK)
		for header, want := range map[string]string{
			"X-Forwarded-For": "203.0.113.7, 127.0.0.1", "X-Forwarded-Proto": "https", "X-Forwarded-Host": "mcp.example.com",
		} {
			if got := seen.Get(header); got != want || len(seen.Values(header)) != 1 {
				t.Errorf("target %s = %q, want %q", header, seen.Values(header), want)
			}
		}
	})
	t.Run("absent values are set from the request", func(t *testing.T) {
		expectFromSidecar(t, h.do(http.MethodGet, "/invoices/mcp", http.Header{"Host": {"mcp.example.com"}}, ""), http.StatusOK)
		for header, want := range map[string]string{
			"X-Forwarded-For": "127.0.0.1", "X-Forwarded-Proto": "http", "X-Forwarded-Host": "mcp.example.com",
		} {
			if got := seen.Get(header); got != want {
				t.Errorf("target %s = %q, want %q", header, got, want)
			}
		}
	})
}
