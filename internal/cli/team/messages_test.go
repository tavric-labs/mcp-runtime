package team

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"go.uber.org/zap"
)

func TestTeamUserCreateWithoutEmailDoesNotPromptForPassword(t *testing.T) {
	old := teamUserPasswordPrompt
	t.Cleanup(func() { teamUserPasswordPrompt = old })
	prompted := false
	teamUserPasswordPrompt = func(io.Writer, string) (string, error) {
		prompted = true
		return "password123", nil
	}
	cmd := NewWithManager(NewManager(zap.NewNop()))
	cmd.SetArgs([]string{"user", "create", "acme"})
	cmd.SetOut(&bytes.Buffer{})
	cmd.SetErr(&bytes.Buffer{})
	err := cmd.Execute()
	if err == nil || err.Error() != "email is required (use --email or --username)" || prompted {
		t.Fatalf("err = %v, prompted = %t", err, prompted)
	}
}

func TestDuplicateEmailFromAPINamesExistingUserCommands(t *testing.T) {
	err := explainTeamUserCreateError("acme", errors.New("API 409: a user with this email already exists; add them as a member instead"))
	for _, want := range []string{"platform user already exists", "mcp-runtime team user list", "mcp-runtime team user add acme <user-id>"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("error = %q, missing %q", err, want)
		}
	}
}

func TestEmptyListsHintOnStderrOnly(t *testing.T) {
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"teams":[],"members":[]}`))
	}))
	t.Cleanup(api.Close)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("MCP_PLATFORM_API_TOKEN", "test-key")
	t.Setenv("MCP_PLATFORM_API_URL", api.URL)
	mgr := NewManager(zap.NewNop())

	for _, tc := range []struct {
		run    func() error
		stdout string
		hint   string
	}{
		{mgr.ListTeams, "SLUG  NAME  NAMESPACE\n", "No teams yet. Create one: mcp-runtime team create <team-slug>"},
		{func() error { return mgr.ListTeamUsers("acme") }, "EMAIL  USER ID  ROLE  TEAM  NAMESPACE\n", "No members yet. Add one: mcp-runtime team user create acme --email <email>"},
	} {
		stdout, stderr := capture(t, tc.run)
		if stdout != tc.stdout || !strings.Contains(stderr, tc.hint) {
			t.Fatalf("stdout = %q, stderr = %q", stdout, stderr)
		}
	}
}

func capture(t *testing.T, run func() error) (string, string) {
	t.Helper()
	outFile, err := os.CreateTemp(t.TempDir(), "out")
	if err != nil {
		t.Fatal(err)
	}
	errFile, err := os.CreateTemp(t.TempDir(), "err")
	if err != nil {
		t.Fatal(err)
	}
	oldOut, oldErr := os.Stdout, os.Stderr
	os.Stdout, os.Stderr = outFile, errFile
	defer func() { os.Stdout, os.Stderr = oldOut, oldErr }()
	if err := run(); err != nil {
		t.Fatal(err)
	}
	out, err := os.ReadFile(outFile.Name())
	if err != nil {
		t.Fatal(err)
	}
	stderr, err := os.ReadFile(errFile.Name())
	if err != nil {
		t.Fatal(err)
	}
	return string(out), string(stderr)
}
