package platformapi_test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"go.uber.org/zap"

	cliroot "mcp-runtime/internal/cli/root"

	"github.com/spf13/cobra"
)

// sweepCall is one HTTP request a CLI command sent to the platform API.
type sweepCall struct {
	Method string
	Path   string
	Query  string
	Auth   string
	Body   string
}

type sweepAPI struct {
	mu    sync.Mutex
	calls []sweepCall
}

func (a *sweepAPI) take() []sweepCall {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := a.calls
	a.calls = nil
	return out
}

func (a *sweepAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	a.mu.Lock()
	a.calls = append(a.calls, sweepCall{
		Method: r.Method,
		Path:   r.URL.Path,
		Query:  r.URL.RawQuery,
		Auth:   r.Header.Get("x-api-key"),
		Body:   string(body),
	})
	a.mu.Unlock()

	w.Header().Set("Content-Type", "application/json")
	team := `{"slug":"sweep","name":"Sweep","namespace":"mcp-team-sweep"}`
	member := `{"team_slug":"sweep","team_namespace":"mcp-team-sweep","user_id":"user-1","email":"sweep@example.com","role":"member"}`
	switch {
	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/runtime/teams":
		_, _ = io.WriteString(w, `{"teams":[`+team+`]}`)
	case r.Method == http.MethodPost && r.URL.Path == "/api/v1/runtime/teams":
		_, _ = io.WriteString(w, `{"team":`+team+`}`)
	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/runtime/teams/sweep/members":
		_, _ = io.WriteString(w, `{"members":[`+member+`]}`)
	case r.Method == http.MethodPost && r.URL.Path == "/api/v1/runtime/teams/sweep/users":
		w.WriteHeader(http.StatusCreated)
		_, _ = io.WriteString(w, `{"user":{"id":"user-1","email":"sweep@example.com","role":"user"},"membership":`+member+`}`)
	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/runtime/servers":
		_, _ = io.WriteString(w, `{"servers":[{"name":"demo","namespace":"mcp-servers-org"}]}`)
	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/runtime/servers/mcp-servers-org/demo":
		_, _ = io.WriteString(w, `{"server":{"name":"demo","namespace":"mcp-servers-org"}}`)
	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/runtime/grants":
		_, _ = io.WriteString(w, `{"grants":[{"name":"demo-grant","namespace":"mcp-servers-org"}]}`)
	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/runtime/grants/mcp-servers-org/demo-grant":
		_, _ = io.WriteString(w, `{"grant":{"name":"demo-grant","namespace":"mcp-servers-org"}}`)
	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/runtime/sessions":
		_, _ = io.WriteString(w, `{"sessions":[{"name":"demo-session","namespace":"mcp-servers-org"}]}`)
	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/runtime/sessions/mcp-servers-org/demo-session":
		_, _ = io.WriteString(w, `{"session":{"name":"demo-session","namespace":"mcp-servers-org"}}`)
	default:
		w.WriteHeader(http.StatusNotFound)
		_, _ = io.WriteString(w, `{"error":"unexpected sweep route"}`)
	}
}

func runSweepCLI(t *testing.T, stdin string, args ...string) error {
	t.Helper()
	root := &cobra.Command{Use: "mcp-runtime", Short: "sweep", SilenceErrors: true, SilenceUsage: true}
	cliroot.AddCommands(root, zap.NewNop())
	root.SetIn(strings.NewReader(stdin))
	root.SetOut(io.Discard)
	root.SetErr(io.Discard)
	root.SetArgs(args)
	return root.Execute()
}

// TestPlatformCLIRequestFlowSweep runs the platform CLI commands that the
// QA E2E request-flow sweep runs and asserts the exact HTTP request each one
// sends (method, path, query, credential).
func TestPlatformCLIRequestFlowSweep(t *testing.T) {
	api := &sweepAPI{}
	srv := httptest.NewServer(api)
	defer srv.Close()

	t.Setenv("KUBECONFIG", t.TempDir()+"/kubeconfig")
	t.Setenv("MCP_RUNTIME_CONFIG_DIR", t.TempDir())
	t.Setenv("MCP_PLATFORM_API_URL", srv.URL)
	t.Setenv("MCP_PLATFORM_API_TOKEN", "sweep-token")

	cases := []struct {
		name  string
		args  []string
		stdin string
		want  []sweepCall
	}{
		{
			name: "auth status is local only",
			args: []string{"auth", "status"},
			want: nil,
		},
		{
			name: "team list",
			args: []string{"team", "list"},
			want: []sweepCall{{Method: "GET", Path: "/api/v1/runtime/teams"}},
		},
		{
			name: "team create",
			args: []string{"team", "create", "sweep", "--name", "Sweep"},
			want: []sweepCall{{Method: "POST", Path: "/api/v1/runtime/teams", Body: `{"slug":"sweep","name":"Sweep"}`}},
		},
		{
			name:  "team user create",
			args:  []string{"team", "user", "create", "sweep", "--email", "sweep@example.com", "--password-stdin", "--role", "member"},
			stdin: "test-password-123\n",
			want:  []sweepCall{{Method: "POST", Path: "/api/v1/runtime/teams/sweep/users"}},
		},
		{
			name: "team user list",
			args: []string{"team", "user", "list", "sweep"},
			want: []sweepCall{{Method: "GET", Path: "/api/v1/runtime/teams/sweep/members"}},
		},
		{
			name: "server list",
			args: []string{"server", "list", "--namespace", "mcp-servers-org"},
			want: []sweepCall{{Method: "GET", Path: "/api/v1/runtime/servers", Query: "namespace=mcp-servers-org"}},
		},
		{
			name: "server get",
			args: []string{"server", "get", "demo", "--namespace", "mcp-servers-org"},
			want: []sweepCall{{Method: "GET", Path: "/api/v1/runtime/servers/mcp-servers-org/demo"}},
		},
		{
			name: "access grant list",
			args: []string{"access", "grant", "list", "--namespace", "mcp-servers-org"},
			want: []sweepCall{{Method: "GET", Path: "/api/v1/runtime/grants", Query: "namespace=mcp-servers-org"}},
		},
		{
			name: "access grant get",
			args: []string{"access", "grant", "get", "demo-grant", "--namespace", "mcp-servers-org"},
			want: []sweepCall{{Method: "GET", Path: "/api/v1/runtime/grants/mcp-servers-org/demo-grant"}},
		},
		{
			name: "access session list",
			args: []string{"access", "session", "list", "--namespace", "mcp-servers-org"},
			want: []sweepCall{{Method: "GET", Path: "/api/v1/runtime/sessions", Query: "namespace=mcp-servers-org"}},
		},
		{
			name: "access session get",
			args: []string{"access", "session", "get", "demo-session", "--namespace", "mcp-servers-org"},
			want: []sweepCall{{Method: "GET", Path: "/api/v1/runtime/sessions/mcp-servers-org/demo-session"}},
		},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			api.take()
			if err := runSweepCLI(t, tc.stdin, tc.args...); err != nil {
				t.Fatalf("%v failed: %v", tc.args, err)
			}
			got := api.take()
			if len(got) != len(tc.want) {
				t.Fatalf("%v sent %d requests %+v, want %d %+v", tc.args, len(got), got, len(tc.want), tc.want)
			}
			for i, want := range tc.want {
				g := got[i]
				if g.Method != want.Method || g.Path != want.Path || g.Query != want.Query {
					t.Errorf("request %d = %s %s?%s, want %s %s?%s", i, g.Method, g.Path, g.Query, want.Method, want.Path, want.Query)
				}
				if g.Auth != "sweep-token" {
					t.Errorf("request %d credential header = %q, want the configured token", i, g.Auth)
				}
				if want.Body != "" && !jsonEqual(g.Body, want.Body) {
					t.Errorf("request %d body = %s, want %s", i, g.Body, want.Body)
				}
			}
		})
	}
}

func jsonEqual(a, b string) bool {
	var x, y any
	if json.Unmarshal([]byte(a), &x) != nil || json.Unmarshal([]byte(b), &y) != nil {
		return false
	}
	ax, _ := json.Marshal(x)
	by, _ := json.Marshal(y)
	return string(ax) == string(by)
}
