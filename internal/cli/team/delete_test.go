package team

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"go.uber.org/zap"
)

// teamDeleteAPI serves DELETE /api/v1/runtime/teams/<slug> with a fixed reply
// and counts the requests it receives.
func teamDeleteAPI(t *testing.T, status int, body string) *atomic.Int32 {
	t.Helper()
	var calls atomic.Int32
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Method != http.MethodDelete || r.URL.Path != "/api/v1/runtime/teams/acme" {
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(api.Close)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("MCP_PLATFORM_API_TOKEN", "test-key")
	t.Setenv("MCP_PLATFORM_API_URL", api.URL)
	return &calls
}

func runTeam(args ...string) error {
	cmd := NewWithManager(NewManager(zap.NewNop()))
	cmd.SilenceUsage = true
	cmd.SilenceErrors = true
	cmd.SetArgs(args)
	return cmd.Execute()
}

func TestTeamDeleteRefusesWithoutYesAndSaysWhatIsRemoved(t *testing.T) {
	calls := teamDeleteAPI(t, http.StatusNoContent, "")
	err := runTeam("delete", "acme")
	if err == nil || calls.Load() != 0 {
		t.Fatalf("err = %v, API calls = %d; delete without --yes must not reach the API", err, calls.Load())
	}
	for _, want := range []string{"acme", "memberships", "Kubernetes namespace", "not removed", "--yes"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("refusal = %q, missing %q", err, want)
		}
	}
}

func TestTeamDeleteRequiresOneSlug(t *testing.T) {
	calls := teamDeleteAPI(t, http.StatusNoContent, "")
	for _, args := range [][]string{{"delete", "--yes"}, {"delete", " ", "--yes"}} {
		if err := runTeam(args...); err == nil || calls.Load() != 0 {
			t.Fatalf("args = %v, err = %v, API calls = %d", args, err, calls.Load())
		}
	}
}

func TestTeamDeleteSuccessTextAndJSON(t *testing.T) {
	calls := teamDeleteAPI(t, http.StatusNoContent, "")

	stdout, stderr := capture(t, func() error { return runTeam("delete", "acme", "--yes") })
	// The success line itself goes through core.Success (pterm), which this
	// capture does not see; stdout must stay free of the note.
	if stdout != "" {
		t.Fatalf("stdout = %q, want the note on stderr only", stdout)
	}
	if !strings.Contains(stderr, "Kubernetes namespace") || !strings.Contains(stderr, "not removed") {
		t.Fatalf("stderr = %q, want the note about what stays", stderr)
	}

	stdout, stderr = capture(t, func() error { return runTeam("delete", "acme", "--yes", "--json") })
	var result map[string]any
	if err := json.Unmarshal([]byte(stdout), &result); err != nil || result["team"] != "acme" || result["deleted"] != true {
		t.Fatalf("delete JSON = %q, err = %v", stdout, err)
	}
	if stderr != "" {
		t.Fatalf("--json wrote to stderr: %q", stderr)
	}
	if calls.Load() != 2 {
		t.Fatalf("API calls = %d, want 2", calls.Load())
	}
}

func TestTeamDeleteExplainsAPIRefusals(t *testing.T) {
	for _, tc := range []struct {
		status int
		body   string
		want   []string
	}{
		{http.StatusNotFound, `{"error":"team not found"}`, []string{`team "acme" not found`, "mcp-runtime team list"}},
		{http.StatusForbidden, `{"error":"forbidden"}`, []string{"platform administrators", "API 403"}},
		{http.StatusInternalServerError, `{"error":"failed to delete team"}`, []string{"API 500: failed to delete team"}},
	} {
		teamDeleteAPI(t, tc.status, tc.body)
		err := runTeam("delete", "acme", "--yes", "--json")
		if err == nil {
			t.Fatalf("status %d returned no error", tc.status)
		}
		for _, want := range tc.want {
			if !strings.Contains(err.Error(), want) {
				t.Fatalf("status %d error = %q, missing %q", tc.status, err, want)
			}
		}
	}
}
