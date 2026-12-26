package main

import (
	"errors"
	"fmt"
	"net/url"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"mcp-runtime/internal/cli/authfile"
)

func TestErrorHint(t *testing.T) {
	root := &cobra.Command{Use: "mcp-runtime"}
	get := &cobra.Command{Use: "get [name]", Run: func(*cobra.Command, []string) {}}
	status := &cobra.Command{Use: "status", Run: func(*cobra.Command, []string) {}}
	authCmd := &cobra.Command{Use: "auth"}
	login := &cobra.Command{Use: "login", Run: func(*cobra.Command, []string) {}}
	authCmd.AddCommand(login)
	root.AddCommand(get, status, authCmd)

	dial := &url.Error{Op: "Get", URL: "http://127.0.0.1:1/api/v1/runtime/teams", Err: errors.New("connection refused")}
	mcpDial := &url.Error{Op: "Post", URL: "http://localhost:8088/mcp", Err: errors.New("connection refused")}
	const loginCmd = "mcp-runtime auth login --api-url <platform-url>"

	for _, tc := range []struct {
		name string
		cmd  *cobra.Command
		err  error
		want []string // nil means no hint
	}{
		{"not logged in", get, fmt.Errorf("list teams: %w", authfile.ErrNotFound), []string{"Run: " + loginCmd}},
		{"already says how to log in", get, fmt.Errorf("run `mcp-runtime auth login`: %w", authfile.ErrNotFound), nil},
		{"rejected", get, errors.New("API 401: unauthorized"), []string{"rejected or expired", loginCmd}},
		{"rejected empty body", get, errors.New("API returned HTTP 401"), []string{"rejected or expired"}},
		{"login itself rejected", login, errors.New("server rejected the token (HTTP 401)"), nil},
		{"MCP server 401", get, errors.New("initialize returned HTTP 401"), nil},
		{"forbidden", get, errors.New("API 403: forbidden"), []string{"do not have permission", "mcp-runtime auth status"}},
		{"not found", get, errors.New("API 404: server not found"), []string{"--namespace", "mcp-team-<slug>"}},
		{"server error", get, errors.New("API 503: postgres unavailable"), []string{"could not complete", "mcp-runtime status"}},
		{"server error empty body", get, errors.New("API returned HTTP 502"), []string{"could not complete"}},
		{"server error in status", status, errors.New("platform API check failed: API 503: down"), nil},
		{"unreachable", get, fmt.Errorf("list: %w", dial), []string{"Cannot reach the platform API", "mcp-runtime auth status"}},
		{"unreachable in status", status, fmt.Errorf("check: %w", dial), nil},
		{"other URL unreachable", get, mcpDial, nil},
		{"arg count", get, errors.New("accepts 1 arg(s), received 0"), []string{"Usage: mcp-runtime get [name]", "See: mcp-runtime get --help"}},
		{"minimum args", get, errors.New("requires at least 1 arg(s), only received 0"), []string{"See: mcp-runtime get --help"}},
		{"required flag", get, errors.New(`required flag(s) "image" not set`), []string{"See: mcp-runtime get --help"}},
		{"unknown command", root, errors.New(`unknown command "nope" for "mcp-runtime"`), []string{"See: mcp-runtime --help"}},
		{"unrelated", get, errors.New("boom"), nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := errorHint(tc.cmd, tc.err)
			if tc.want == nil {
				if got != "" {
					t.Fatalf("hint = %q, want none", got)
				}
				return
			}
			for _, want := range tc.want {
				if !strings.Contains(got, want) {
					t.Fatalf("hint = %q, want it to contain %q", got, want)
				}
			}
		})
	}
}
