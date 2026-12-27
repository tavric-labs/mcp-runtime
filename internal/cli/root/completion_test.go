package root

import (
	"bytes"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"go.uber.org/zap"
)

func executeCompletion(t *testing.T, args ...string) (string, error) {
	t.Helper()
	root := &cobra.Command{Use: "mcp-runtime"}
	AddCommands(root, zap.NewNop())
	var out, errOut bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&errOut)
	root.SilenceUsage = true
	root.SilenceErrors = true
	root.SetArgs(append([]string{"completion"}, args...))
	err := root.Execute()
	return out.String(), err
}

// TestCompletionGeneratesScriptPerShell replaces the qa-e2e.sh live checks that
// ran `mcp-runtime completion <shell> >/dev/null`: each supported shell must
// exit successfully and emit a script with a shell-specific marker.
func TestCompletionGeneratesScriptPerShell(t *testing.T) {
	for _, tc := range []struct{ shell, marker string }{
		{"bash", "__start_mcp-runtime"},
		{"zsh", "#compdef mcp-runtime"},
		{"fish", "complete -c mcp-runtime"},
		{"powershell", "Register-ArgumentCompleter"},
	} {
		t.Run(tc.shell, func(t *testing.T) {
			out, err := executeCompletion(t, tc.shell)
			if err != nil {
				t.Fatalf("completion %s error = %v", tc.shell, err)
			}
			if strings.TrimSpace(out) == "" {
				t.Fatalf("completion %s produced no output", tc.shell)
			}
			if !strings.Contains(out, tc.marker) {
				t.Fatalf("completion %s output missing marker %q", tc.shell, tc.marker)
			}
		})
	}
}

// Cobra's completion parent command accepts an unknown shell argument and
// prints its help (exit 0) rather than failing; pin that no script is emitted.
func TestCompletionUnknownShellEmitsNoScript(t *testing.T) {
	out, _ := executeCompletion(t, "tcsh")
	for _, marker := range []string{"__start_mcp-runtime", "#compdef", "complete -c", "Register-ArgumentCompleter"} {
		if strings.Contains(out, marker) {
			t.Fatalf("unknown shell emitted a completion script containing %q", marker)
		}
	}
}
