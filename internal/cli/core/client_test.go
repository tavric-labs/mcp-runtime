package core

import (
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// The default kubectl client must refuse arguments that could smuggle control
// characters or reach files outside the working directory, and a refused
// command must never be handed to the executor.
func TestKubectlClientRejectsUnsafeArgsBeforeExecuting(t *testing.T) {
	outside := filepath.Join(t.TempDir(), "manifest.yaml")
	for _, tc := range []struct {
		name string
		args []string
	}{
		{name: "newline in argument", args: []string{"get", "pods\n-A"}},
		{name: "carriage return in argument", args: []string{"get", "pods\r"}},
		{name: "tab in argument", args: []string{"get", "po\tds"}},
		{name: "absolute path outside the working directory", args: []string{"apply", "-f", outside}},
		{name: "relative path escaping the working directory", args: []string{"apply", "-f", "../../outside.yaml"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mock := &MockExecutor{DefaultOutput: []byte("ran")}
			client, err := NewKubectlClient(mock)
			if err != nil {
				t.Fatalf("NewKubectlClient: %v", err)
			}
			if out, err := client.Output(tc.args); err == nil {
				t.Fatalf("Output(%q) = %q, want a validation error", tc.args, out)
			}
			if err := client.Run(tc.args); err == nil {
				t.Fatalf("Run(%q) succeeded, want a validation error", tc.args)
			}
			if err := client.RunWithOutput(tc.args, nil, nil); err == nil {
				t.Fatalf("RunWithOutput(%q) succeeded, want a validation error", tc.args)
			}
			if _, err := client.CombinedOutput(tc.args); err == nil {
				t.Fatalf("CombinedOutput(%q) succeeded, want a validation error", tc.args)
			}
			if len(mock.Commands) != 0 {
				t.Fatalf("rejected arguments reached the executor: %v", mock.Commands)
			}
		})
	}
}

func TestKubectlClientAcceptsSafeArgs(t *testing.T) {
	mock := &MockExecutor{DefaultOutput: []byte("pod-a\n")}
	client, err := NewKubectlClient(mock)
	if err != nil {
		t.Fatalf("NewKubectlClient: %v", err)
	}
	out, err := client.Output([]string{"get", "pods", "-n", "team-a-servers", "-f", "config/crd/bases/x.yaml", "-f", "-"})
	if err != nil {
		t.Fatalf("Output: %v", err)
	}
	if string(out) != "pod-a\n" {
		t.Fatalf("Output = %q, want the executor output", out)
	}
	if got := mock.LastCommand().Name; got != "kubectl" {
		t.Fatalf("executed binary = %q, want kubectl", got)
	}
}

// WithKubeTarget pins both the kubeconfig file and the context in front of
// every command until restored, so a command cannot fall back to the ambient
// context.
func TestKubectlClientWithKubeTargetPinsFileAndContext(t *testing.T) {
	mock := &MockExecutor{}
	client := NewTestKubectlClient(mock)
	args := []string{"get", "nodes"}

	restore := client.WithKubeTarget("/tmp/kind.yaml", "kind-test")
	if _, err := client.Output(args); err != nil {
		t.Fatalf("pinned Output: %v", err)
	}
	pinned := mock.LastCommand().Args
	wantPinned := []string{"--kubeconfig=/tmp/kind.yaml", "--context=kind-test", "get", "nodes"}
	if !reflect.DeepEqual(pinned, wantPinned) {
		t.Fatalf("pinned args = %v, want %v", pinned, wantPinned)
	}
	if !reflect.DeepEqual(args, []string{"get", "nodes"}) {
		t.Fatalf("caller's argument slice was modified: %v", args)
	}

	restore()
	if _, err := client.Output(args); err != nil {
		t.Fatalf("restored Output: %v", err)
	}
	if got := mock.LastCommand().Args; !reflect.DeepEqual(got, []string{"get", "nodes"}) {
		t.Fatalf("args after restore = %v, want no pinned target", got)
	}
}

func TestKubectlClientWithKubeTargetNestsAndRestoresPrevious(t *testing.T) {
	mock := &MockExecutor{}
	client := NewTestKubectlClient(mock)

	restoreOuter := client.WithKubeTarget("/a", "ctx-a")
	restoreInner := client.WithKubeTarget("/b", "ctx-b")
	restoreInner()
	_, _ = client.Output([]string{"version"})
	if got := mock.LastCommand().Args; got[0] != "--kubeconfig=/a" || got[1] != "--context=ctx-a" {
		t.Fatalf("after inner restore args = %v, want the outer target", got)
	}
	restoreOuter()
}

func TestKubectlClientRunWithOutputWiresWriters(t *testing.T) {
	var gotOut, gotErr strings.Builder
	cmd := &MockCommand{}
	mock := &MockExecutor{CommandFunc: func(ExecSpec) *MockCommand { return cmd }}
	client := NewTestKubectlClient(mock)

	if err := client.RunWithOutput([]string{"get", "pods"}, &gotOut, &gotErr); err != nil {
		t.Fatalf("RunWithOutput: %v", err)
	}
	if cmd.StdoutW != &gotOut || cmd.StderrW != &gotErr {
		t.Fatal("RunWithOutput did not attach the caller's writers")
	}
}
