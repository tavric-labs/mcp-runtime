package access

import (
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"go.uber.org/zap"

	"mcp-runtime/internal/cli/core"
)

func findSub(t *testing.T, root *cobra.Command, path ...string) *cobra.Command {
	t.Helper()
	cmd, _, err := root.Find(path)
	if err != nil || cmd == nil || cmd == root {
		t.Fatalf("command %v not found: %v", path, err)
	}
	return cmd
}

func TestIdentityFlagsAcceptBothSpellings(t *testing.T) {
	mgr := NewAccessManager(core.NewTestKubectlClient(&core.MockExecutor{}), zap.NewNop())
	root := NewWithManager(mgr)
	for _, path := range [][]string{{"grant", "init"}, {"session", "init"}, {"explain"}} {
		for _, short := range []bool{false, true} {
			cmd := findSub(t, root, path...)
			args := []string{"--human-id", "h", "--agent-id", "a", "--team-id", "t"}
			if short {
				args = []string{"--human", "h", "--agent", "a", "--team", "t"}
			}
			if err := cmd.ParseFlags(args); err != nil {
				t.Fatalf("%v %v: %v", path, args, err)
			}
			for flag, want := range map[string]string{"human-id": "h", "agent-id": "a", "team-id": "t"} {
				got, err := cmd.Flags().GetString(flag)
				if err != nil || got != want {
					t.Fatalf("%v %v: --%s = %q, %v; want %q", path, args, flag, got, err, want)
				}
			}
			if cmd.Flags().Lookup("agent") != nil && cmd.Flags().Lookup("agent").Name == "agent" {
				t.Fatalf("%v: -id must be the canonical flag name", path)
			}
			if u := cmd.Flags().FlagUsages(); strings.Contains(u, "--agent ") || strings.Contains(u, "--human ") || strings.Contains(u, "--team ") {
				t.Fatalf("%v help should name only the -id form:\n%s", path, u)
			}
		}
	}
}
