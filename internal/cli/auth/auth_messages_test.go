package auth

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"go.uber.org/zap"

	"mcp-runtime/internal/cli/authfile"
	"mcp-runtime/internal/cli/core"
)

func runAuth(t *testing.T, args ...string) (string, string, error) {
	t.Helper()
	cmd := New(core.NewRuntime(zap.NewNop()))
	var out, errb bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&errb)
	cmd.SetArgs(args)
	err := cmd.Execute()
	return out.String(), errb.String(), err
}

func TestAuthMessagesGuideNextSteps(t *testing.T) {
	t.Setenv("MCP_RUNTIME_CONFIG_DIR", t.TempDir())
	t.Setenv(authfile.EnvAPIToken, "")
	t.Setenv(authfile.EnvAPIURL, "")
	previous := apiTestHook
	apiTestHook = func(context.Context, string, string) error { return nil }
	defer func() { apiTestHook = previous }()

	out, _, err := runAuth(t, "status")
	if err != nil || !strings.Contains(out, "mcp-runtime auth login --api-url <platform-url>") {
		t.Fatalf("logged-out status: %q %v", out, err)
	}
	out, errOut, err := runAuth(t, "login", "--api-url", "https://platform.example.com", "--token", "k")
	if err != nil || !strings.Contains(out, "Signed in to https://platform.example.com\n") {
		t.Fatalf("login stdout: %q %v", out, err)
	}
	if !strings.Contains(errOut, "Next: mcp-runtime status") {
		t.Fatalf("login stderr: %q", errOut)
	}
	out, _, err = runAuth(t, "login", "--api-url", "https://platform.example.com", "--token", "k", "--skip-verify")
	if err != nil || !strings.Contains(out, "without verifying") || strings.Contains(out, "Signed in") {
		t.Fatalf("skip-verify stdout: %q %v", out, err)
	}
	t.Setenv(authfile.EnvAPIToken, "env-key")
	out, _, err = runAuth(t, "logout")
	if err != nil || !strings.Contains(out, authfile.EnvAPIToken+" is still set") {
		t.Fatalf("logout stdout: %q %v", out, err)
	}
}

func TestAuthLoginURLErrorsShowExamples(t *testing.T) {
	t.Setenv("MCP_RUNTIME_CONFIG_DIR", t.TempDir())
	t.Setenv(authfile.EnvAPIURL, "")

	_, _, err := runAuth(t, "login")
	if err == nil || !strings.Contains(err.Error(), "Example: mcp-runtime auth login --api-url https://") {
		t.Fatalf("missing URL error: %v", err)
	}
	_, _, err = runAuth(t, "login", "--api-url", "platform.example.com", "--token", "k")
	if err == nil || !strings.Contains(err.Error(), "Include the scheme") {
		t.Fatalf("missing scheme error: %v", err)
	}
}
