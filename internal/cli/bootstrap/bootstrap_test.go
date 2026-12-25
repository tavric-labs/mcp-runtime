package bootstrap

import (
	"errors"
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
