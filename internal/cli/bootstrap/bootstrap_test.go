package bootstrap

import (
	"errors"
	"os"
	"strings"
	"testing"

	"mcp-runtime/internal/cli/core"
)

func TestDetectProviderReportsKubectlOutputOnFailure(t *testing.T) {
	mock := &core.MockExecutor{
		DefaultOutput: []byte(`The connection to the server 127.0.0.1:59146 was refused - did you specify the right host or port?`),
		DefaultErr:    errors.New("exit status 1"),
	}
	kubectl := core.NewTestKubectlClient(mock)

	_, err := detectProvider(kubectl)
	if err == nil {
		t.Fatal("expected error")
	}
	msg := err.Error()
	for _, want := range []string{
		"kubectl get nodes failed",
		"127.0.0.1:59146",
		"refused the connection",
	} {
		if !strings.Contains(msg, want) {
			t.Fatalf("error %q does not contain %q", msg, want)
		}
	}
}

func TestFormatKubectlFailureFallsBackToErrorString(t *testing.T) {
	msg := formatKubectlFailure("kubectl cannot reach cluster", nil, errors.New("exit status 1"))
	if !strings.Contains(msg, "kubectl cannot reach cluster") {
		t.Fatalf("message = %q", msg)
	}
	if !strings.Contains(msg, "exit status 1") {
		t.Fatalf("message = %q", msg)
	}
}

func TestFormatKubectlFailureDropsKlogNoise(t *testing.T) {
	out := []byte("E0101 10:00:00.000000    1 memcache.go:265] \"Unhandled Error\" err=\"couldn't get current server API group list\"\n" +
		"The connection to the server 127.0.0.1:59146 was refused - did you specify the right host or port?\n")
	msg := formatKubectlFailure("kubectl cannot reach cluster", out, errors.New("exit status 1"))
	if strings.Contains(msg, "memcache.go") {
		t.Fatalf("klog noise kept: %q", msg)
	}
	if !strings.Contains(msg, "127.0.0.1:59146") {
		t.Fatalf("cause lost: %q", msg)
	}
}

func TestFormatKubectlFailureKeepsKlogWhenItIsAllThereIs(t *testing.T) {
	out := []byte("E0101 10:00:00.000000    1 memcache.go:265] \"Unhandled Error\"\n")
	msg := formatKubectlFailure("kubectl cannot reach cluster", out, errors.New("exit status 1"))
	if !strings.Contains(msg, "memcache.go") {
		t.Fatalf("only detail was dropped: %q", msg)
	}
}

// scriptedKubectl returns a kubectl client whose executor answers by the joined
// argument string. Unlisted commands succeed with empty output.
type scriptedReply struct {
	out []byte
	err error
}

func scriptedKubectl(replies map[string]scriptedReply) (*core.KubectlClient, *core.MockExecutor) {
	mock := &core.MockExecutor{}
	mock.CommandFunc = func(spec core.ExecSpec) *core.MockCommand {
		reply := replies[strings.Join(spec.Args, " ")]
		return &core.MockCommand{Args: spec.Args, OutputData: reply.out, OutputErr: reply.err, RunErr: reply.err}
	}
	return core.NewTestKubectlClient(mock), mock
}

const getNodesVersionArgs = `get nodes -o jsonpath={range .items[*]}{.status.nodeInfo.kubeletVersion}{"\n"}{end}`

func TestDetectProvider(t *testing.T) {
	cases := []struct {
		name string
		out  string
		want string
	}{
		{"k3s kubelet", "v1.29.3+k3s1\n", "k3s"},
		{"rke2 kubelet", "v1.28.5+rke2r1\n", "rke2"},
		{"plain kubelet is generic", "v1.30.0\n", "generic"},
		{"empty output is generic", "", "generic"},
		{"match is case insensitive", "v1.29.3+K3S1\n", "k3s"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			kubectl, _ := scriptedKubectl(map[string]scriptedReply{getNodesVersionArgs: {out: []byte(tc.out)}})
			got, err := detectProvider(kubectl)
			if err != nil {
				t.Fatalf("detectProvider: %v", err)
			}
			if got != tc.want {
				t.Fatalf("provider = %q, want %q", got, tc.want)
			}
		})
	}

	t.Run("kubectl failure is cluster not accessible", func(t *testing.T) {
		kubectl, _ := scriptedKubectl(map[string]scriptedReply{getNodesVersionArgs: {out: []byte("boom"), err: errors.New("exit status 1")}})
		got, err := detectProvider(kubectl)
		if !errors.Is(err, core.ErrClusterNotAccessible) {
			t.Fatalf("err = %v, want ErrClusterNotAccessible", err)
		}
		if got != "" {
			t.Fatalf("provider = %q, want empty on error", got)
		}
	})
}

const getStorageClassArgs = `get storageclass -o jsonpath={range .items[*]}{.metadata.name}{" "}{.metadata.annotations.storageclass\.kubernetes\.io/is-default-class}{"\n"}{end}`

func TestCheckHasDefaultStorageClass(t *testing.T) {
	cases := []struct {
		name    string
		reply   scriptedReply
		wantErr string
	}{
		{"default class present", scriptedReply{out: []byte("local-path true\n")}, ""},
		{"default among several", scriptedReply{out: []byte("standard \nlocal-path true\n")}, ""},
		{"class without annotation", scriptedReply{out: []byte("standard \n")}, "is-default-class=true"},
		{"annotation false", scriptedReply{out: []byte("local-path false\n")}, "is-default-class=true"},
		{"no classes", scriptedReply{out: nil}, "is-default-class=true"},
		{"kubectl error propagated", scriptedReply{err: errors.New("exit status 1")}, "exit status 1"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			kubectl, _ := scriptedKubectl(map[string]scriptedReply{getStorageClassArgs: tc.reply})
			err := checkHasDefaultStorageClass(kubectl)
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("err = %v, want nil", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("err = %v, want containing %q", err, tc.wantErr)
			}
		})
	}
}

func TestRunBootstrapPreflight(t *testing.T) {
	boom := errors.New("exit status 1")

	t.Run("kubectl client missing fails closed", func(t *testing.T) {
		kubectl, _ := scriptedKubectl(map[string]scriptedReply{"version --client=true": {err: boom}})
		err := runBootstrapPreflight(kubectl)
		if !errors.Is(err, core.ErrClusterNotAccessible) {
			t.Fatalf("err = %v, want ErrClusterNotAccessible", err)
		}
		if !strings.Contains(err.Error(), "kubectl not available") {
			t.Fatalf("err = %q, want kubectl not available", err)
		}
	})

	t.Run("unreachable cluster fails closed with cause", func(t *testing.T) {
		kubectl, _ := scriptedKubectl(map[string]scriptedReply{
			"get nodes": {out: []byte("The connection to the server 127.0.0.1:1 was refused"), err: boom},
		})
		err := runBootstrapPreflight(kubectl)
		if !errors.Is(err, core.ErrClusterNotAccessible) {
			t.Fatalf("err = %v, want ErrClusterNotAccessible", err)
		}
		for _, want := range []string{"kubectl cannot reach cluster", "127.0.0.1:1"} {
			if !strings.Contains(err.Error(), want) {
				t.Fatalf("err = %q, want containing %q", err, want)
			}
		}
	})

	t.Run("missing addons are warnings only", func(t *testing.T) {
		kubectl, _ := scriptedKubectl(map[string]scriptedReply{
			"get deployment coredns -n kube-system": {err: boom},
			getStorageClassArgs:                     {err: boom},
			"get ingressclass traefik":              {err: boom},
			"get ns metallb-system":                 {err: boom},
		})
		if err := runBootstrapPreflight(kubectl); err != nil {
			t.Fatalf("preflight err = %v, want nil (addon checks are advisory)", err)
		}
	})
}

func TestBootstrapApplyK3sFailsClosedWhenManifestsMissing(t *testing.T) {
	paths := []string{
		"/var/lib/rancher/k3s/server/manifests/coredns.yaml",
		"/var/lib/rancher/k3s/server/manifests/local-storage.yaml",
	}
	for _, p := range paths {
		if _, err := os.Stat(p); err == nil {
			t.Skipf("%s exists: this is a k3s host and AGENTS.md forbids running tests there", p)
		}
	}
	kubectl, mock := scriptedKubectl(nil)

	err := bootstrapApplyK3s(kubectl)
	if !errors.Is(err, core.ErrClusterConfigFailed) {
		t.Fatalf("err = %v, want ErrClusterConfigFailed", err)
	}
	for _, p := range paths {
		if !strings.Contains(err.Error(), p) {
			t.Fatalf("err = %q, want it to name %s", err, p)
		}
	}
	if len(mock.Commands) != 0 {
		t.Fatalf("kubectl commands ran despite missing manifests: %v", mock.Commands)
	}
}

func TestDropKlogNoise(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{"klog line removed, cause kept", "E0101 10:00:00 memcache.go:1] x\nreal cause", "real cause"},
		{"no klog is trimmed only", "  plain failure \n", "plain failure"},
		{"only klog is kept as is", "E0101 10:00:00 memcache.go:1] x", "E0101 10:00:00 memcache.go:1] x"},
		{"E-prefixed text without klog shape is kept", "Error: denied", "Error: denied"},
		{"multiple klog lines removed", "E0101 a\nE0202 b\nkept", "kept"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := dropKlogNoise(tc.in); got != tc.want {
				t.Fatalf("dropKlogNoise(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}
