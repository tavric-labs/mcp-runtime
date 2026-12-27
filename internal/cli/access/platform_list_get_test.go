package access

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"go.uber.org/zap"

	"mcp-runtime/internal/cli/authfile"
	"mcp-runtime/internal/cli/core"
)

type recordedRequest struct {
	method string
	path   string
	query  string
}

// platformAccessFixture serves the platform runtime access endpoints and
// records every request so tests assert the method and path the CLI used.
func platformAccessFixture(t *testing.T) (*httptest.Server, func() []recordedRequest) {
	t.Helper()
	var mu sync.Mutex
	var reqs []recordedRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		reqs = append(reqs, recordedRequest{method: r.Method, path: r.URL.Path, query: r.URL.RawQuery})
		mu.Unlock()
		w.Header().Set("content-type", "application/json")
		switch r.URL.Path {
		case "/api/v1/runtime/grants":
			_, _ = w.Write([]byte(`{"grants":[{"name":"demo-grant","namespace":"mcp-servers-org","server_ref":{"name":"demo"},"max_trust":"high"}]}`))
		case "/api/v1/runtime/grants/mcp-servers-org/demo-grant":
			_, _ = w.Write([]byte(`{"grant":{"name":"demo-grant","namespace":"mcp-servers-org","server_ref":{"name":"demo"},"max_trust":"high"}}`))
		case "/api/v1/runtime/sessions":
			_, _ = w.Write([]byte(`{"sessions":[{"name":"sess-1","namespace":"mcp-servers-org","server_ref":{"name":"demo"},"consented_trust":"low","revoked":false}]}`))
		case "/api/v1/runtime/sessions/mcp-servers-org/sess-1":
			_, _ = w.Write([]byte(`{"session":{"name":"sess-1","namespace":"mcp-servers-org","server_ref":{"name":"demo"},"consented_trust":"low","revoked":false}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	t.Setenv(authfile.EnvAPIToken, "token-1")
	t.Setenv(authfile.EnvAPIURL, srv.URL)
	t.Setenv("MCP_RUNTIME_CONFIG_DIR", t.TempDir())
	return srv, func() []recordedRequest {
		mu.Lock()
		defer mu.Unlock()
		return append([]recordedRequest(nil), reqs...)
	}
}

func TestPlatformGovernanceListGetThroughCLI(t *testing.T) {
	tests := []struct {
		name       string
		args       []string
		wantPath   string
		wantQuery  string
		wantOutput []string
	}{
		{
			name:       "grant list",
			args:       []string{"grant", "list", "--namespace", "mcp-servers-org"},
			wantPath:   "/api/v1/runtime/grants",
			wantQuery:  "namespace=mcp-servers-org",
			wantOutput: []string{"NAME", "demo-grant", "mcp-servers-org"},
		},
		{
			name:       "grant get",
			args:       []string{"grant", "get", "demo-grant", "--namespace", "mcp-servers-org"},
			wantPath:   "/api/v1/runtime/grants/mcp-servers-org/demo-grant",
			wantOutput: []string{`"name": "demo-grant"`, `"max_trust": "high"`},
		},
		{
			name:       "session list",
			args:       []string{"session", "list", "--namespace", "mcp-servers-org"},
			wantPath:   "/api/v1/runtime/sessions",
			wantQuery:  "namespace=mcp-servers-org",
			wantOutput: []string{"NAME", "sess-1", "REVOKED"},
		},
		{
			name:       "session get",
			args:       []string{"session", "get", "sess-1", "--namespace", "mcp-servers-org"},
			wantPath:   "/api/v1/runtime/sessions/mcp-servers-org/sess-1",
			wantOutput: []string{`"name": "sess-1"`, `"consented_trust": "low"`},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, requests := platformAccessFixture(t)
			mock := &core.MockExecutor{}
			mgr := NewAccessManager(core.NewTestKubectlClient(mock), zap.NewNop())
			cmd := NewWithManager(mgr)
			cmd.SetArgs(tt.args)
			cmd.SilenceUsage = true
			cmd.SilenceErrors = true

			out := captureStdout(t, cmd.Execute)

			for _, want := range tt.wantOutput {
				if !strings.Contains(out, want) {
					t.Errorf("output missing %q:\n%s", want, out)
				}
			}
			got := requests()
			var matched bool
			for _, r := range got {
				if r.method == http.MethodGet && r.path == tt.wantPath && r.query == tt.wantQuery {
					matched = true
				}
			}
			if !matched {
				t.Errorf("no GET %s?%s among requests %+v", tt.wantPath, tt.wantQuery, got)
			}
			if len(mock.Commands) != 0 {
				t.Errorf("platform mode must not run kubectl, got %v", mock.Commands)
			}
		})
	}
}
