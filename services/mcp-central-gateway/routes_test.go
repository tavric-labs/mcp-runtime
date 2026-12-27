package main

import (
	"encoding/json"
	"strings"
	"testing"
)

func testRoute(name, tenant, host, prefix string) route {
	return route{
		Namespace: "mcp-team-" + tenant, Name: name, UID: "uid-" + name, Tenant: tenant,
		Host: host, PathPrefix: prefix, Target: "http://" + name + ".svc.cluster.local:80",
	}
}

func mustRoutesJSON(t *testing.T, routes ...route) []byte {
	t.Helper()
	data, err := json.Marshal(routesFile{Version: routesSchemaVersion, Routes: routes})
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestRouteTableMatch(t *testing.T) {
	routes, err := parseRoutes(mustRoutesJSON(t,
		testRoute("invoices", "finance", "mcp.example.com", "/invoices"),
		testRoute("invoices-archive", "finance", "mcp.example.com", "/invoices/archive"),
		testRoute("anyhost-invoices", "ops", "", "/invoices"),
		testRoute("tools", "ops", "", "/tools"),
		testRoute("other-host", "ops", "other.example.com", "/only-other"),
	))
	if err != nil {
		t.Fatal(err)
	}
	table := newRouteTable(routes, 1)
	cases := []struct {
		name, host, path, want string
	}{
		{"exact host and prefix", "mcp.example.com", "/invoices", "invoices"},
		{"prefix continues with slash", "mcp.example.com", "/invoices/mcp", "invoices"},
		{"longest prefix wins", "mcp.example.com", "/invoices/archive/mcp", "invoices-archive"},
		{"host is case-insensitive and port is stripped", "MCP.Example.COM:8443", "/invoices/mcp", "invoices"},
		{"exact host beats any-host route", "mcp.example.com", "/invoices/x", "invoices"},
		{"unknown host falls back to any-host route", "unknown.example.com", "/invoices/x", "anyhost-invoices"},
		{"known host falls back to any-host route for another prefix", "mcp.example.com", "/tools/mcp", "tools"},
		{"prefix boundary: /inv is not /invoices", "mcp.example.com", "/inv", ""},
		{"prefix boundary: /invoicesx is not /invoices", "mcp.example.com", "/invoicesx", ""},
		{"host-bound route never matches another host", "mcp.example.com", "/only-other", ""},
		{"protected resource metadata", "mcp.example.com", "/.well-known/oauth-protected-resource/invoices", "invoices"},
		{"protected resource metadata longest prefix", "mcp.example.com", "/.well-known/oauth-protected-resource/invoices/archive", "invoices-archive"},
		{"protected resource metadata without a server", "mcp.example.com", "/.well-known/oauth-protected-resource", ""},
		{"protected resource metadata boundary", "mcp.example.com", "/.well-known/oauth-protected-resourcex/invoices", ""},
		{"no name fallback by path segment", "mcp.example.com", "/anyhost-invoices", ""},
		{"no name fallback by host label", "invoices.mcp.example.com", "/mcp", ""},
		{"no name fallback by qualified name", "mcp.example.com", "/mcp-team-finance/invoices", ""},
		{"root is never routed", "mcp.example.com", "/", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := ""
			if rt := table.match(tc.host, tc.path); rt != nil {
				got = rt.Name
			}
			if got != tc.want {
				t.Fatalf("match(%q, %q) = %q, want %q", tc.host, tc.path, got, tc.want)
			}
		})
	}
}

func TestParseRoutesValidation(t *testing.T) {
	valid := testRoute("invoices", "finance", "mcp.example.com", "/invoices")
	mutate := func(f func(*route)) []route { r := valid; f(&r); return []route{r} }
	second := func(f func(*route)) []route {
		r := testRoute("second", "finance", "mcp.example.com", "/second")
		f(&r)
		return []route{valid, r}
	}
	cases := []struct {
		name    string
		routes  []route
		wantErr string
	}{
		{"valid", []route{valid}, ""},
		{"valid https with server name", mutate(func(r *route) { r.Target = "https://invoices.svc:443"; r.TLSServerName = "invoices.svc" }), ""},
		{"same prefix on different hosts", second(func(r *route) { r.Host = "b.example.com"; r.PathPrefix = "/invoices" }), ""},
		{"empty namespace", mutate(func(r *route) { r.Namespace = "" }), "namespace"},
		{"empty name", mutate(func(r *route) { r.Name = " " }), "name"},
		{"empty uid", mutate(func(r *route) { r.UID = "" }), "uid"},
		{"empty tenant", mutate(func(r *route) { r.Tenant = "" }), "tenant"},
		{"empty prefix", mutate(func(r *route) { r.PathPrefix = "" }), "pathPrefix"},
		{"relative prefix", mutate(func(r *route) { r.PathPrefix = "invoices" }), "pathPrefix"},
		{"trailing slash", mutate(func(r *route) { r.PathPrefix = "/invoices/" }), "pathPrefix"},
		{"root prefix", mutate(func(r *route) { r.PathPrefix = "/" }), "pathPrefix"},
		{"unclean prefix", mutate(func(r *route) { r.PathPrefix = "/a/../b" }), "pathPrefix"},
		{"reserved health prefix", mutate(func(r *route) { r.PathPrefix = "/health" }), "reserved"},
		{"reserved well-known prefix", mutate(func(r *route) { r.PathPrefix = "/.well-known/x" }), "reserved"},
		{"host with port", mutate(func(r *route) { r.Host = "mcp.example.com:443" }), "host"},
		{"host with scheme", mutate(func(r *route) { r.Host = "https://mcp.example.com" }), "host"},
		{"relative target", mutate(func(r *route) { r.Target = "invoices.svc:80" }), "target"},
		{"unsupported scheme", mutate(func(r *route) { r.Target = "ftp://invoices.svc" }), "target"},
		{"target without host", mutate(func(r *route) { r.Target = "http://" }), "target"},
		{"target with path", mutate(func(r *route) { r.Target = "http://invoices.svc/mcp" }), "target"},
		{"target with root path", mutate(func(r *route) { r.Target = "http://invoices.svc/" }), "target"},
		{"target with query", mutate(func(r *route) { r.Target = "http://invoices.svc?x=1" }), "target"},
		{"target with userinfo", mutate(func(r *route) { r.Target = "http://user:pw@invoices.svc" }), "target"},
		{"duplicate host and prefix", second(func(r *route) { r.PathPrefix = "/invoices" }), "duplicate route"},
		{"duplicate host and prefix differing only by case", second(func(r *route) { r.Host = "MCP.example.com"; r.PathPrefix = "/invoices" }), "duplicate route"},
		{"duplicate uid", second(func(r *route) { r.UID = valid.UID }), "duplicate uid"},
		{"duplicate namespace and name", second(func(r *route) { r.Name = valid.Name }), "duplicate server"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := parseRoutes(mustRoutesJSON(t, tc.routes...))
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("error = %v, want one mentioning %q", err, tc.wantErr)
			}
		})
	}
	for name, raw := range map[string]string{
		"not json":        `{`,
		"missing version": `{"routes":[]}`,
		"future version":  `{"version":2,"routes":[]}`,
		"unknown field":   `{"version":1,"routes":[],"extra":true}`,
		"trailing data":   `{"version":1,"routes":[]} {}`,
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := parseRoutes([]byte(raw)); err == nil {
				t.Fatal("expected an error")
			}
		})
	}
	if routes, err := parseRoutes([]byte(`{"version":1,"routes":[]}`)); err != nil || len(routes) != 0 {
		t.Fatalf("empty table must be valid, got %v, %v", routes, err)
	}
}

func TestLoadConfig(t *testing.T) {
	env := func(values map[string]string) func(string) string {
		return func(key string) string { return values[key] }
	}
	t.Run("defaults", func(t *testing.T) {
		cfg, err := loadConfig(env(map[string]string{"ROUTES_FILE": "/etc/routes.json"}))
		if err != nil {
			t.Fatal(err)
		}
		if cfg.port != "8092" || cfg.metricsPort != "9104" || cfg.tenantMaxInFlight != 256 || cfg.tenantRate != 200 ||
			cfg.tenantBurst != 400 || cfg.failureThreshold != 5 || cfg.cooldown.Seconds() != 5 ||
			cfg.responseHeaderTimeout.Seconds() != 30 || cfg.shutdownGrace.Seconds() != 25 ||
			cfg.reloadInterval.Seconds() != 2 || cfg.verifiedHeader != "X-MCP-Verified-SPIFFE-ID" || cfg.mtls() {
			t.Fatalf("unexpected defaults: %+v", cfg)
		}
	})
	t.Run("routes file is required", func(t *testing.T) {
		if _, err := loadConfig(env(nil)); err == nil {
			t.Fatal("expected an error")
		}
	})
	t.Run("replica division rounds up and keeps at least one", func(t *testing.T) {
		cfg, err := loadConfig(env(map[string]string{
			"ROUTES_FILE": "r", "REPLICA_COUNT": "3", "TENANT_MAX_IN_FLIGHT": "4",
			"TENANT_RATE_PER_SECOND": "2", "TENANT_RATE_BURST": "10",
		}))
		if err != nil {
			t.Fatal(err)
		}
		if cfg.tenantMaxInFlight != 2 || cfg.tenantRate != 1 || cfg.tenantBurst != 4 {
			t.Fatalf("per-replica limits = %d/%d/%d, want 2/1/4", cfg.tenantMaxInFlight, cfg.tenantRate, cfg.tenantBurst)
		}
	})
	t.Run("zero disables a limit and replicas below one count as one", func(t *testing.T) {
		cfg, err := loadConfig(env(map[string]string{
			"ROUTES_FILE": "r", "REPLICA_COUNT": "0", "TENANT_MAX_IN_FLIGHT": "0", "TENANT_RATE_PER_SECOND": "0",
		}))
		if err != nil {
			t.Fatal(err)
		}
		if cfg.tenantMaxInFlight != 0 || cfg.tenantRate != 0 {
			t.Fatalf("limits = %d/%d, want disabled", cfg.tenantMaxInFlight, cfg.tenantRate)
		}
	})
	t.Run("invalid numbers are startup errors", func(t *testing.T) {
		for _, key := range []string{"TENANT_MAX_IN_FLIGHT", "TENANT_RATE_PER_SECOND", "TARGET_COOLDOWN", "TARGET_FAILURE_THRESHOLD"} {
			if _, err := loadConfig(env(map[string]string{"ROUTES_FILE": "r", key: "-1"})); err == nil {
				t.Fatalf("%s=-1 must be rejected", key)
			}
		}
	})
	t.Run("mTLS settings are all or none", func(t *testing.T) {
		all := map[string]string{
			"ROUTES_FILE": "r", "TLS_CERT_FILE": "c", "TLS_KEY_FILE": "k", "TLS_CLIENT_CA_FILE": "ca",
			"TRUSTED_PROXY_SPIFFE_ID": "spiffe://cluster.local/ns/traefik/sa/traefik",
		}
		cfg, err := loadConfig(env(all))
		if err != nil || !cfg.mtls() {
			t.Fatalf("complete mTLS config rejected: %v", err)
		}
		for _, drop := range []string{"TLS_CERT_FILE", "TLS_KEY_FILE", "TLS_CLIENT_CA_FILE", "TRUSTED_PROXY_SPIFFE_ID"} {
			partial := map[string]string{}
			for k, v := range all {
				if k != drop {
					partial[k] = v
				}
			}
			if _, err := loadConfig(env(partial)); err == nil {
				t.Fatalf("config without %s must be rejected", drop)
			}
		}
		all["TRUSTED_PROXY_SPIFFE_ID"] = "not-a-spiffe-id"
		if _, err := loadConfig(env(all)); err == nil {
			t.Fatal("invalid SPIFFE ID must be rejected")
		}
	})
}
