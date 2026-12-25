package main

import (
	"errors"
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

func TestErrorHintSuggestsNearestFlag(t *testing.T) {
	root := &cobra.Command{Use: "mcp-runtime"}
	explain := &cobra.Command{Use: "explain", Run: func(*cobra.Command, []string) {}}
	explain.Flags().String("agent", "", "Agent ID")
	explain.Flags().String("tool", "", "Tool")
	status := &cobra.Command{Use: "status", Run: func(*cobra.Command, []string) {}}
	status.Flags().String("namespace", "", "Namespace")
	plain := &cobra.Command{Use: "plain", Run: func(*cobra.Command, []string) {}}
	plain.Flags().String("tool", "", "Tool")
	root.AddCommand(explain, status, plain)

	for _, tc := range []struct {
		name string
		cmd  *cobra.Command
		err  string
		want []string
	}{
		{"longer spelling of a real flag", explain, "unknown flag: --agent-id", []string{"Did you mean --agent?", "Usage: mcp-runtime explain"}},
		{"shorter spelling of a real flag", explain, "unknown flag: --tools", []string{"Did you mean --tool?"}},
		{"team on a namespace-only command", status, "unknown flag: --team", []string{"--namespace mcp-team-<slug>"}},
		{"nothing close", plain, "unknown flag: --zzz", []string{"Usage: mcp-runtime plain"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := errorHint(tc.cmd, errors.New(tc.err))
			for _, want := range tc.want {
				if !strings.Contains(got, want) {
					t.Fatalf("hint = %q, want it to contain %q", got, want)
				}
			}
			if tc.name == "nothing close" && strings.Contains(got, "Did you mean") {
				t.Fatalf("hint = %q, must not guess when nothing is close", got)
			}
		})
	}
}
