package catalog

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"mcp-runtime/internal/cli/authfile"
	"mcp-runtime/internal/cli/platformapi"
)

func capture(t *testing.T, stream **os.File, fn func()) string {
	t.Helper()
	orig := *stream
	f, err := os.CreateTemp(t.TempDir(), "stream")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	*stream = f
	defer func() { *stream = orig }()
	fn()
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		t.Fatal(err)
	}
	data, err := io.ReadAll(f)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestPrintToolRowsEmptyHint(t *testing.T) {
	for _, tc := range []struct {
		output   string
		filtered bool
		want     string
	}{
		{"table", false, "No tools found. Check published servers with: mcp-runtime server list"},
		{"table", true, "No tools match these filters. Remove the filters to see all."},
		{"json", false, ""},
	} {
		var stdout string
		stderr := capture(t, &os.Stderr, func() {
			stdout = capture(t, &os.Stdout, func() {
				if err := printToolRows([]platformapi.RuntimeToolRow{}, tc.output, tc.filtered); err != nil {
					t.Fatal(err)
				}
			})
		})
		if strings.Contains(stdout, "No tools") || (tc.want == "") != (stderr == "") || !strings.Contains(stderr, tc.want) {
			t.Fatalf("%+v: stdout=%q stderr=%q", tc, stdout, stderr)
		}
	}
}

func TestTeamFilterAcceptsSlugAndID(t *testing.T) {
	const teamID = "0b7a1d52-6f3e-4c9a-8d21-5e4f3a2b1c0d"
	var gotTeam string
	var teamLookups []string
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("content-type", "application/json")
		switch {
		case r.URL.Path == "/api/v1/runtime/teams/acme":
			teamLookups = append(teamLookups, "acme")
			_, _ = w.Write([]byte(`{"team":{"id":"` + teamID + `","slug":"acme"}}`))
		case strings.HasPrefix(r.URL.Path, "/api/v1/runtime/teams/"):
			teamLookups = append(teamLookups, strings.TrimPrefix(r.URL.Path, "/api/v1/runtime/teams/"))
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":"team not found"}`))
		case r.URL.Path == "/api/v1/runtime/tools":
			gotTeam = r.URL.Query().Get("team")
			_, _ = w.Write([]byte(`{"tools":[]}`))
		default:
			t.Errorf("unexpected %s", r.URL.Path)
		}
	}))
	defer api.Close()
	t.Setenv(authfile.EnvAPIToken, "token-1")
	t.Setenv(authfile.EnvAPIURL, api.URL)
	t.Setenv("MCP_RUNTIME_CONFIG_DIR", t.TempDir())

	for _, tc := range []struct{ in, want string }{
		{"acme", teamID},
		{teamID, teamID},
		{"", ""},
	} {
		gotTeam = "unset"
		capture(t, &os.Stdout, func() {
			capture(t, &os.Stderr, func() {
				if err := (&Manager{}).ListTools(catalogFilters{Team: tc.in, Output: "json"}); err != nil {
					t.Fatalf("team %q: %v", tc.in, err)
				}
			})
		})
		if gotTeam != tc.want && !(tc.want == "" && gotTeam == "") {
			t.Fatalf("team %q sent as %q, want %q", tc.in, gotTeam, tc.want)
		}
	}
	if err := (&Manager{}).ListTools(catalogFilters{Team: "nope"}); err == nil || !strings.Contains(err.Error(), "404") {
		t.Fatalf("unknown slug error = %v", err)
	}
}
