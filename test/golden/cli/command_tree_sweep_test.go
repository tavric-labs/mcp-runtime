package cli

import (
	"bytes"
	"sort"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"go.uber.org/zap"

	cliroot "mcp-runtime/internal/cli/root"
)

// newSweepRoot builds the production command tree in-process, the same way
// cmd/mcp-runtime does, so the sweep follows whatever commands exist.
func newSweepRoot() *cobra.Command {
	root := &cobra.Command{
		Use:           "mcp-runtime",
		Short:         "sweep root",
		SilenceErrors: true,
		SilenceUsage:  true,
	}
	cliroot.AddCommands(root, zap.NewNop())
	return root
}

// sweepPaths returns the argv path (without the root name) of every command
// in the tree, including the root (empty path).
func sweepPaths(root *cobra.Command) [][]string {
	var paths [][]string
	var walk func(c *cobra.Command, prefix []string)
	walk = func(c *cobra.Command, prefix []string) {
		paths = append(paths, append([]string(nil), prefix...))
		for _, child := range c.Commands() {
			walk(child, append(append([]string(nil), prefix...), child.Name()))
		}
	}
	walk(root, nil)
	sort.Slice(paths, func(i, j int) bool {
		return strings.Join(paths[i], " ") < strings.Join(paths[j], " ")
	})
	return paths
}

func isolateCLIEnv(t *testing.T) {
	t.Helper()
	kubeconfig := t.TempDir() + "/kubeconfig"
	t.Setenv("KUBECONFIG", kubeconfig)
	t.Setenv("MCP_RUNTIME_CONFIG_DIR", t.TempDir())
	t.Setenv("MCP_PLATFORM_API_URL", "")
	t.Setenv("MCP_PLATFORM_API_TOKEN", "")
}

// runSweep executes args on a fresh tree and returns combined output.
func runSweep(t *testing.T, args ...string) (string, error) {
	t.Helper()
	root := newSweepRoot()
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&out)
	root.SetArgs(args)
	err := root.Execute()
	return out.String(), err
}

func TestCommandTreeHelpAndCompletionSweep(t *testing.T) {
	isolateCLIEnv(t)

	tree := newSweepRoot()
	paths := sweepPaths(tree)
	if len(paths) < 50 {
		t.Fatalf("command tree sweep found only %d commands; the tree was not built", len(paths))
	}

	byPath := map[string]*cobra.Command{}
	var index func(c *cobra.Command, prefix []string)
	index = func(c *cobra.Command, prefix []string) {
		byPath[strings.Join(prefix, " ")] = c
		for _, child := range c.Commands() {
			index(child, append(append([]string(nil), prefix...), child.Name()))
		}
	}
	index(tree, nil)

	for _, path := range paths {
		name := strings.Join(path, " ")
		cmd := byPath[name]
		label := name
		if label == "" {
			label = "(root)"
		}
		t.Run(strings.ReplaceAll(label, " ", "/"), func(t *testing.T) {
			if len(path) > 0 {
				if strings.TrimSpace(cmd.Use) == "" {
					t.Errorf("command %q has an empty Use", label)
				}
				if strings.TrimSpace(cmd.Short) == "" {
					t.Errorf("command %q has an empty Short description", label)
				}
			}

			helpArgs := append(append([]string(nil), path...), "--help")
			out, err := runSweep(t, helpArgs...)
			if err != nil {
				t.Fatalf("%v failed: %v\n%s", helpArgs, err, out)
			}
			if strings.TrimSpace(out) == "" {
				t.Fatalf("%v printed no help", helpArgs)
			}

			completeArgs := append(append([]string{cobra.ShellCompRequestCmd}, path...), "")
			out, err = runSweep(t, completeArgs...)
			if err != nil {
				t.Fatalf("%v failed: %v\n%s", completeArgs, err, out)
			}
			if strings.TrimSpace(out) == "" {
				t.Fatalf("%v produced no completion output", completeArgs)
			}
		})
	}
}

func TestShellCompletionScriptsGenerate(t *testing.T) {
	isolateCLIEnv(t)
	for _, shell := range []string{"bash", "zsh", "fish", "powershell"} {
		shell := shell
		t.Run(shell, func(t *testing.T) {
			out, err := runSweep(t, "completion", shell)
			if err != nil {
				t.Fatalf("completion %s failed: %v\n%s", shell, err, out)
			}
			if strings.TrimSpace(out) == "" {
				t.Fatalf("completion %s produced no script", shell)
			}
		})
	}
}
