package agent

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/spf13/cobra"

	"mcp-runtime/internal/cli/authfile"
)

// platformAPI starts an httptest platform API and points the CLI at it.
// The returned counter holds the number of requests the CLI made.
func platformAPI(t *testing.T, body string) *atomic.Int32 {
	t.Helper()
	var requests atomic.Int32
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		w.Header().Set("content-type", "application/json")
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(api.Close)
	t.Setenv(authfile.EnvAPIToken, "token-1")
	t.Setenv(authfile.EnvAPIURL, api.URL)
	t.Setenv("MCP_RUNTIME_CONFIG_DIR", t.TempDir())
	return &requests
}

const twoAgents = `{"agents":[
 {"id":"agt_1","name":"Bot","team_slug":"acme","status":"active"},
 {"id":"agt_2","name":"Helper","team_slug":"acme","status":"inactive"}],
 "next_cursor":"cur-2"}`

func TestAgentListOutputFormats(t *testing.T) {
	t.Run("json lists rows and cursor", func(t *testing.T) {
		platformAPI(t, twoAgents)
		cmd := newListCmd()
		var out bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetArgs([]string{"acme", "-o", "json"})
		if err := cmd.Execute(); err != nil {
			t.Fatalf("list: %v", err)
		}
		var got struct {
			Agents []struct{ ID, Name, Status, Team string } `json:"agents"`
			Next   string                                    `json:"next_cursor"`
		}
		if err := json.Unmarshal(out.Bytes(), &got); err != nil {
			t.Fatalf("stdout is not JSON: %v\n%s", err, out.String())
		}
		if len(got.Agents) != 2 || got.Agents[1].ID != "agt_2" || got.Agents[1].Status != "inactive" || got.Agents[0].Team != "acme" || got.Next != "cur-2" {
			t.Fatalf("decoded = %+v", got)
		}
	})
	t.Run("text prints header and rows", func(t *testing.T) {
		platformAPI(t, twoAgents)
		cmd := newListCmd()
		var out bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetArgs([]string{"acme"})
		if err := cmd.Execute(); err != nil {
			t.Fatalf("list: %v", err)
		}
		lines := strings.Split(strings.TrimSpace(out.String()), "\n")
		if len(lines) != 3 {
			t.Fatalf("lines = %q", lines)
		}
		if strings.Join(strings.Fields(lines[0]), " ") != "ID NAME STATUS TEAM" {
			t.Fatalf("header = %q", lines[0])
		}
		if strings.Join(strings.Fields(lines[1]), " ") != "agt_1 Bot active acme" {
			t.Fatalf("row = %q", lines[1])
		}
	})
	t.Run("unknown output format is rejected before any request", func(t *testing.T) {
		requests := platformAPI(t, twoAgents)
		cmd := newListCmd()
		cmd.SetOut(&bytes.Buffer{})
		cmd.SetErr(&bytes.Buffer{})
		cmd.SetArgs([]string{"acme", "-o", "yaml"})
		if err := cmd.Execute(); err == nil {
			t.Fatal("expected error for -o yaml")
		}
		if requests.Load() != 0 {
			t.Fatalf("made %d requests with an invalid output format", requests.Load())
		}
	})
}

func TestAgentCommandsValidateBeforeCallingPlatform(t *testing.T) {
	tests := []struct {
		name    string
		build   func() *cobra.Command
		args    []string
		wantErr string
	}{
		{name: "create requires name", build: newCreateCmd, args: []string{"acme"}, wantErr: "--name is required"},
		{name: "create rejects blank name", build: newCreateCmd, args: []string{"acme", "--name", "  "}, wantErr: "--name is required"},
		{name: "rename requires name", build: newRenameCmd, args: []string{"agt_1"}, wantErr: "--name is required"},
		{name: "deactivate requires --yes", build: func() *cobra.Command { return newStatusCmd("deactivate", false) }, args: []string{"agt_1"}, wantErr: "pass --yes to confirm"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			requests := platformAPI(t, `{"agent":{"id":"agt_1","name":"Bot","team_slug":"acme","status":"inactive"}}`)
			cmd := tc.build()
			cmd.SilenceUsage = true
			cmd.SetOut(&bytes.Buffer{})
			cmd.SetErr(&bytes.Buffer{})
			cmd.SetArgs(tc.args)
			err := cmd.Execute()
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("error = %v, want containing %q", err, tc.wantErr)
			}
			if requests.Load() != 0 {
				t.Fatalf("platform received %d requests; validation must fail closed first", requests.Load())
			}
		})
	}
}
