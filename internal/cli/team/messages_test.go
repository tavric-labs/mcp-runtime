package team

import (
	"bytes"
	"encoding/json"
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
		{func() error { return mgr.ListTeams("") }, "SLUG  NAME  NAMESPACE\n", "No teams yet. Create one: mcp-runtime team create <team-slug>"},
		{func() error { return mgr.ListTeamUsers("acme", "") }, "EMAIL  USER ID  ROLE  TEAM  NAMESPACE\n", "No members yet. Add one: mcp-runtime team user create acme --email <email>"},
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

func TestListOutputJSON(t *testing.T) {
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/members") {
			_, _ = w.Write([]byte(`{"members":[{"team_slug":"acme","team_namespace":"mcp-team-acme","user_id":"u1","email":"a@b.c","role":"owner"}]}`))
			return
		}
		_, _ = w.Write([]byte(`{"teams":[{"id":"t1","slug":"acme","name":"Acme","namespace":"mcp-team-acme"}]}`))
	}))
	t.Cleanup(api.Close)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("MCP_PLATFORM_API_TOKEN", "test-key")
	t.Setenv("MCP_PLATFORM_API_URL", api.URL)
	mgr := NewManager(zap.NewNop())

	stdout, stderr := capture(t, func() error { return mgr.ListTeams("json") })
	var teams []map[string]string
	if err := json.Unmarshal([]byte(stdout), &teams); err != nil || len(teams) != 1 ||
		teams[0]["slug"] != "acme" || teams[0]["name"] != "Acme" || teams[0]["namespace"] != "mcp-team-acme" {
		t.Fatalf("teams JSON = %q, err = %v", stdout, err)
	}
	stdout, stderr2 := capture(t, func() error { return mgr.ListTeamUsers("acme", "json") })
	var members []map[string]string
	if err := json.Unmarshal([]byte(stdout), &members); err != nil || len(members) != 1 ||
		members[0]["email"] != "a@b.c" || members[0]["user_id"] != "u1" || members[0]["role"] != "owner" ||
		members[0]["team"] != "acme" || members[0]["namespace"] != "mcp-team-acme" {
		t.Fatalf("members JSON = %q, err = %v", stdout, err)
	}
	if stderr != "" || stderr2 != "" {
		t.Fatalf("unexpected stderr: %q %q", stderr, stderr2)
	}
	if err := mgr.ListTeams("yaml"); err == nil {
		t.Fatal("yaml must be rejected")
	}
}

func TestCreateAndRemoveJSONResults(t *testing.T) {
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/runtime/teams":
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"team":{"id":"t1","slug":"acme","name":"Acme","namespace":"mcp-team-acme"}}`))
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/members"):
			_, _ = w.Write([]byte(`{"members":[{"user_id":"u1","role":"owner"},{"user_id":"u2","role":"member"}]}`))
		case r.Method == http.MethodDelete:
			w.WriteHeader(http.StatusNoContent)
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
		}
	}))
	t.Cleanup(api.Close)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("MCP_PLATFORM_API_TOKEN", "test-key")
	t.Setenv("MCP_PLATFORM_API_URL", api.URL)

	run := func(args ...string) string {
		stdout, _ := capture(t, func() error {
			cmd := NewWithManager(NewManager(zap.NewNop()))
			cmd.SetArgs(args)
			return cmd.Execute()
		})
		return stdout
	}
	var created map[string]string
	if out := run("create", "acme", "--name", "Acme", "--json"); json.Unmarshal([]byte(out), &created) != nil ||
		created["id"] != "t1" || created["slug"] != "acme" || created["name"] != "Acme" || created["namespace"] != "mcp-team-acme" {
		t.Fatalf("create JSON = %q", out)
	}
	var removed map[string]any
	if out := run("user", "remove", "acme", "u2", "--json"); json.Unmarshal([]byte(out), &removed) != nil ||
		removed["team"] != "acme" || removed["user_id"] != "u2" || removed["removed"] != true {
		t.Fatalf("remove JSON = %q", out)
	}
}
