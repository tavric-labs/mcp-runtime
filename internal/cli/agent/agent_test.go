package agent

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"mcp-runtime/internal/cli/authfile"
)

func TestEmptyAgentListHint(t *testing.T) {
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("content-type", "application/json")
		_, _ = w.Write([]byte(`{"agents":[]}`))
	}))
	defer api.Close()
	t.Setenv(authfile.EnvAPIToken, "token-1")
	t.Setenv(authfile.EnvAPIURL, api.URL)
	t.Setenv("MCP_RUNTIME_CONFIG_DIR", t.TempDir())

	var hints bytes.Buffer
	orig := hintWriter
	hintWriter = &hints
	defer func() { hintWriter = orig }()

	for _, tt := range []struct {
		args []string
		want string
	}{
		{[]string{"acme"}, "No agents yet. Create one: mcp-runtime agent create acme --name <name>"},
		{[]string{"acme", "--status", "active"}, "No agents match these filters."},
	} {
		hints.Reset()
		cmd := newListCmd()
		cmd.SetArgs(tt.args)
		if err := cmd.Execute(); err != nil {
			t.Fatalf("list: %v", err)
		}
		if !strings.Contains(hints.String(), tt.want) {
			t.Fatalf("hint = %q, want %q", hints.String(), tt.want)
		}
	}
}
