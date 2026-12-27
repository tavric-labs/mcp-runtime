package kube

import (
	"errors"
	"io"
	"strings"
	"testing"
)

func TestApplyManifestContentArgsAndStdin(t *testing.T) {
	for _, tc := range []struct {
		name      string
		namespace string
		wantArgs  string
	}{
		{"no namespace", "", "apply -f -"},
		{"blank namespace is ignored", "  ", "apply -f -"},
		{"namespace scopes the apply", "team-a", "apply -f - -n team-a"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			runner := &applyRunner{}
			if err := ApplyManifestContentWithNamespace(runner.CommandArgs, "kind: ConfigMap\n", tc.namespace); err != nil {
				t.Fatal(err)
			}
			if got := strings.Join(runner.args, " "); got != tc.wantArgs {
				t.Fatalf("args = %q, want %q", got, tc.wantArgs)
			}
			stdin, _ := io.ReadAll(runner.cmd.stdin)
			if string(stdin) != "kind: ConfigMap\n" {
				t.Fatalf("stdin = %q", stdin)
			}
		})
	}
}

func TestApplyManifestContentPropagatesErrors(t *testing.T) {
	boom := errors.New("apply failed")
	if err := ApplyManifestContent((&applyRunner{err: boom}).CommandArgs, "x"); !errors.Is(err, boom) {
		t.Fatalf("command construction error = %v", err)
	}
	failing := func(args []string) (Command, error) { return &applyCommand{runErr: boom}, nil }
	if err := ApplyManifestContent(failing, "x"); !errors.Is(err, boom) {
		t.Fatalf("run error = %v", err)
	}
	if err := EnsureNamespace(failing, "ns"); !errors.Is(err, boom) {
		t.Fatalf("ensure namespace run error = %v", err)
	}
	if err := EnsureNamespace((&applyRunner{err: boom}).CommandArgs, "ns"); !errors.Is(err, boom) {
		t.Fatalf("ensure namespace construction error = %v", err)
	}
}

func TestEnsureNamespaceManifest(t *testing.T) {
	for _, tc := range []struct {
		name   string
		labels map[string]string
		want   string
	}{
		{"no labels", nil, "apiVersion: v1\nkind: Namespace\nmetadata:\n  name: team-a\n"},
		{"labels are sorted and quoted", map[string]string{"b": "2", "a": "1"}, "apiVersion: v1\nkind: Namespace\nmetadata:\n  name: team-a\n  labels:\n    \"a\": \"1\"\n    \"b\": \"2\"\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			runner := &applyRunner{}
			if err := EnsureNamespaceWithLabels(runner.CommandArgs, "team-a", tc.labels); err != nil {
				t.Fatal(err)
			}
			if got := strings.Join(runner.args, " "); got != "apply --validate=false -f -" {
				t.Fatalf("args = %q", got)
			}
			stdin, _ := io.ReadAll(runner.cmd.stdin)
			if string(stdin) != tc.want {
				t.Fatalf("stdin = %q, want %q", stdin, tc.want)
			}
		})
	}
}

func TestApplyManifestFromFileRejectsBadPaths(t *testing.T) {
	runner := &applyRunner{}
	if err := ApplyManifestFromFile(runner.CommandArgs, t.TempDir(), io.Discard, io.Discard); err == nil || !strings.Contains(err.Error(), "is a directory") {
		t.Fatalf("directory error = %v", err)
	}
	if err := ApplyManifestFromFile(runner.CommandArgs, t.TempDir()+"/missing.yaml", io.Discard, io.Discard); err == nil || !strings.Contains(err.Error(), "cannot access file") {
		t.Fatalf("missing error = %v", err)
	}
	if runner.args != nil {
		t.Fatalf("kubectl invoked for a rejected path: %v", runner.args)
	}
}
