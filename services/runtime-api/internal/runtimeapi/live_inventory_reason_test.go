package runtimeapi

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"mcp-runtime/pkg/controlplane"
)

// probeWith runs the real prober against handler and returns its error.
func probeWith(t *testing.T, ctx context.Context, handler http.HandlerFunc) error {
	t.Helper()
	upstream := httptest.NewServer(handler)
	t.Cleanup(upstream.Close)
	prober := &mcpLiveInventoryProber{
		client:           upstream.Client(),
		baseURLForServer: func(controlplane.ServerInfo) string { return upstream.URL + "/demo/mcp" },
	}
	_, err := prober.probe(ctx, controlplane.ServerInfo{Name: "demo", Namespace: "mcp-team-a"})
	return err
}

func TestLiveInventoryProbeFailureHasStableReason(t *testing.T) {
	status := func(code int) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("WWW-Authenticate", `Bearer resource_metadata="https://mcp.example.test/.well-known/oauth-protected-resource"`)
			http.Error(w, "denied", code)
		}
	}
	for name, tc := range map[string]struct {
		handler http.HandlerFunc
		want    string
	}{
		"oauth challenge":   {status(http.StatusUnauthorized), liveInventoryReasonUnauthorized},
		"forbidden":         {status(http.StatusForbidden), liveInventoryReasonUnauthorized},
		"upstream failure":  {status(http.StatusBadGateway), liveInventoryReasonProtocolError},
		"not an MCP server": {func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("<html>")) }, liveInventoryReasonProtocolError},
		"JSON-RPC error": {func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"error":{"code":-32601,"message":"nope"}}`))
		}, liveInventoryReasonProtocolError},
	} {
		t.Run(name, func(t *testing.T) {
			err := probeWith(t, context.Background(), tc.handler)
			if err == nil {
				t.Fatal("probe succeeded")
			}
			if got := liveInventoryFailureReason(err); got != tc.want {
				t.Fatalf("reason for %q = %q, want %q", err, got, tc.want)
			}
		})
	}

	t.Run("connection refused", func(t *testing.T) {
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		address := listener.Addr().String()
		_ = listener.Close()
		prober := &mcpLiveInventoryProber{baseURLForServer: func(controlplane.ServerInfo) string { return "http://" + address + "/demo/mcp" }}
		_, err = prober.probe(context.Background(), controlplane.ServerInfo{Name: "demo", Namespace: "mcp-team-a"})
		if got := liveInventoryFailureReason(err); got != liveInventoryReasonUnreachable {
			t.Fatalf("reason for %v = %q, want %q", err, got, liveInventoryReasonUnreachable)
		}
	})

	t.Run("deadline", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
		defer cancel()
		// The handler holds the response until the client gives up.
		err := probeWith(t, ctx, func(_ http.ResponseWriter, r *http.Request) {
			_, _ = io.Copy(io.Discard, r.Body)
			select {
			case <-r.Context().Done():
			case <-time.After(2 * time.Second):
			}
		})
		if got := liveInventoryFailureReason(err); got != liveInventoryReasonTimeout {
			t.Fatalf("reason for %v = %q, want %q", err, got, liveInventoryReasonTimeout)
		}
	})
}

type failingLiveInventoryProber struct{ err error }

func (p failingLiveInventoryProber) probe(context.Context, controlplane.ServerInfo) (*liveInventory, error) {
	return nil, p.err
}

// The server API reports the reason beside the unchanged human string, for
// every state in which the live inventory is missing.
func TestServerInfoReportsLiveInventoryReason(t *testing.T) {
	probeErr := probeWith(t, context.Background(), func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "missing bearer token", http.StatusUnauthorized)
	})
	api := &RuntimeServer{liveInventoryProbe: failingLiveInventoryProber{err: probeErr}}
	info := controlplane.ServerInfo{Name: "demo", Namespace: "mcp-team-a", UID: "uid-1", Generation: 1}
	request := httptest.NewRequest(http.MethodGet, "/api/runtime/servers/mcp-team-a/demo", nil)

	first := api.serverInfoWithRuntimeData(context.Background(), info, request)
	if first.LiveInventoryError != "live inventory pending" || first.LiveInventoryReason != liveInventoryReasonPending {
		t.Fatalf("first read = (%q, %q), want pending", first.LiveInventoryError, first.LiveInventoryReason)
	}
	var got serverInfo
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		got = api.serverInfoWithRuntimeData(context.Background(), info, request)
		if got.LiveInventoryReason != liveInventoryReasonPending {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if got.LiveInventoryReason != liveInventoryReasonUnauthorized {
		t.Fatalf("reason = %q (%q), want %q", got.LiveInventoryReason, got.LiveInventoryError, liveInventoryReasonUnauthorized)
	}
	if got.LiveInventoryError != "initialize: HTTP 401: missing bearer token" {
		t.Fatalf("live_inventory_error changed: %q", got.LiveInventoryError)
	}
	encoded, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(encoded), `"live_inventory_reason":"unauthorized"`) {
		t.Fatalf("wire field missing: %s", encoded)
	}

	invalid := api.serverInfoWithRuntimeData(context.Background(), controlplane.ServerInfo{Name: "bad", Namespace: "mcp-team-a", Status: controlplane.ServerStatusInvalid}, request)
	if invalid.LiveInventoryError != liveInventoryInvalidServerReason || invalid.LiveInventoryReason != liveInventoryReasonInvalidServer {
		t.Fatalf("invalid server = (%q, %q)", invalid.LiveInventoryError, invalid.LiveInventoryReason)
	}

	healthy := &RuntimeServer{liveInventoryProbe: staticLiveInventoryProber{inventory: &liveInventory{FetchedAt: time.Now()}}}
	waitForCachedInventory(t, healthy.Inventory().liveInventory(), info)
	ok := healthy.serverInfoWithRuntimeData(context.Background(), info, request)
	if ok.LiveInventory == nil || ok.LiveInventoryError != "" || ok.LiveInventoryReason != "" {
		t.Fatalf("successful probe = (%v, %q, %q), want no error or reason", ok.LiveInventory, ok.LiveInventoryError, ok.LiveInventoryReason)
	}
	if encoded, _ := json.Marshal(ok); strings.Contains(string(encoded), "live_inventory_reason") {
		t.Fatalf("reason must be omitted on success: %s", encoded)
	}
}
