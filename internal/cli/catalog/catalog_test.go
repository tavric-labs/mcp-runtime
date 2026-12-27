package catalog

import (
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strconv"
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
		name     string
		output   string
		filtered bool
		want     string
	}{
		{"table unfiltered", "table", false, "No tools found. Check published servers with: mcp-runtime server list"},
		{"table filtered", "table", true, "No tools match these filters. Remove the filters to see all."},
		{"json has no hint", "json", false, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var stdout string
			stderr := capture(t, &os.Stderr, func() {
				stdout = capture(t, &os.Stdout, func() {
					if err := printToolRows([]platformapi.RuntimeToolRow{}, tc.output, tc.filtered); err != nil {
						t.Fatal(err)
					}
				})
			})
			if strings.Contains(stdout, "No tools") || (tc.want == "") != (stderr == "") || !strings.Contains(stderr, tc.want) {
				t.Fatalf("stdout=%q stderr=%q", stdout, stderr)
			}
		})
	}
}

const b1catTeamID = "0b7a1d52-6f3e-4c9a-8d21-5e4f3a2b1c0d"

// b1catAPI serves team lookups and the tools listing. teamStatus maps a team
// path segment to a canned status+body; tools is the canned tools body.
type b1catAPI struct {
	teams map[string][2]string
	tools string
	query url.Values
}

func b1catServe(t *testing.T, api *b1catAPI) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("content-type", "application/json")
		switch {
		case strings.HasPrefix(r.URL.Path, "/api/v1/runtime/teams/"):
			slug := strings.TrimPrefix(r.URL.Path, "/api/v1/runtime/teams/")
			if canned, ok := api.teams[slug]; ok {
				code, _ := strconv.Atoi(canned[0])
				w.WriteHeader(code)
				_, _ = w.Write([]byte(canned[1]))
				return
			}
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":"team not found"}`))
		case r.URL.Path == "/api/v1/runtime/tools":
			api.query = r.URL.Query()
			_, _ = w.Write([]byte(api.tools))
		default:
			t.Errorf("unexpected %s", r.URL.Path)
		}
	}))
	t.Cleanup(srv.Close)
	t.Setenv(authfile.EnvAPIToken, "token-1")
	t.Setenv(authfile.EnvAPIURL, srv.URL)
	t.Setenv("MCP_RUNTIME_CONFIG_DIR", t.TempDir())
}

func TestTeamFilterResolution(t *testing.T) {
	teams := map[string][2]string{
		"acme":             {"200", `{"team":{"id":"` + b1catTeamID + `","slug":"acme"}}`},
		"noid":             {"200", `{"team":{"slug":"noid"}}`},
		b1catTeamID + "-x": {"200", `{}`},
	}
	const otherUUID = "11111111-2222-4333-8444-555555555555"
	teams[otherUUID] = [2]string{"500", `{"error":"boom"}`}
	for _, tc := range []struct {
		name    string
		in      string
		want    string
		wantErr string
	}{
		{name: "slug resolves to id", in: "acme", want: b1catTeamID},
		{name: "uuid with 404 passes through as id", in: b1catTeamID, want: b1catTeamID},
		{name: "empty means no team filter", in: "", want: ""},
		{name: "whitespace means no team filter", in: "   ", want: ""},
		{name: "unknown slug returns the 404", in: "nope", wantErr: "404"},
		{name: "team without id fails closed", in: "noid", wantErr: "has no ID"},
		{name: "uuid with server error is not passed through", in: otherUUID, wantErr: "500"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			api := &b1catAPI{teams: teams, tools: `{"tools":[]}`}
			b1catServe(t, api)
			var err error
			capture(t, &os.Stdout, func() {
				capture(t, &os.Stderr, func() {
					err = (&Manager{}).ListTools(catalogFilters{Team: tc.in, Output: "json"})
				})
			})
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("error = %v, want contains %q", err, tc.wantErr)
				}
				if api.query != nil {
					t.Fatalf("tools listed despite team resolution failure: %v", api.query)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got := api.query.Get("team"); got != tc.want {
				t.Fatalf("team sent as %q, want %q", got, tc.want)
			}
		})
	}
}

const b1catTools = `{"tools":[
 {"tool_name":"list_invoices","server_name":"payments","namespace":"acme","required_trust":"high","side_effect":"read","risk_level":"","drift_status":"declared"},
 {"tool_name":"list_invoices","server_name":"billing","namespace":"acme"},
 {"tool_name":"list_invoices_v2","server_name":"payments","namespace":"acme"}
]}`

func TestGetToolSelection(t *testing.T) {
	for _, tc := range []struct {
		name        string
		tool        string
		filters     catalogFilters
		wantQuery   map[string]string
		wantRows    []string
		notWantRows []string
		wantErr     string
	}{
		{
			name:        "exact name match is case-insensitive and drops prefix matches",
			tool:        " LIST_INVOICES ",
			filters:     catalogFilters{Output: "table"},
			wantQuery:   map[string]string{"query": "LIST_INVOICES"},
			wantRows:    []string{"list_invoices  payments  acme       high", "list_invoices  billing   acme       -"},
			notWantRows: []string{"list_invoices_v2"},
		},
		{
			name:        "server filter narrows matches",
			tool:        "list_invoices",
			filters:     catalogFilters{Server: "billing", Output: "table"},
			wantQuery:   map[string]string{"server": "billing", "query": "list_invoices"},
			wantRows:    []string{"billing"},
			notWantRows: []string{"payments"},
		},
		{
			name:      "explicit query is not overwritten by the name",
			tool:      "list_invoices",
			filters:   catalogFilters{Query: "inv", Output: "table"},
			wantQuery: map[string]string{"query": "inv"},
			wantRows:  []string{"payments"},
		},
		{name: "no exact match is an error", tool: "list", filters: catalogFilters{Output: "table"}, wantErr: `tool "list" not found. List names with: mcp-runtime catalog tools`},
		{name: "server filter that excludes every row is an error", tool: "list_invoices", filters: catalogFilters{Server: "ghost"}, wantErr: "not found"},
		{name: "invalid output is rejected", tool: "list_invoices", filters: catalogFilters{Output: "xml"}, wantErr: "output must be table, json, or yaml"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			api := &b1catAPI{tools: b1catTools}
			b1catServe(t, api)
			var err error
			stdout := capture(t, &os.Stdout, func() {
				capture(t, &os.Stderr, func() { err = (&Manager{}).GetTool(tc.tool, tc.filters) })
			})
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("error = %v, want contains %q", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			for key, want := range tc.wantQuery {
				if got := api.query.Get(key); got != want {
					t.Errorf("query %s = %q, want %q", key, got, want)
				}
			}
			for _, row := range tc.wantRows {
				if !strings.Contains(stdout, row) {
					t.Errorf("stdout missing %q:\n%s", row, stdout)
				}
			}
			for _, row := range tc.notWantRows {
				if strings.Contains(stdout, row) {
					t.Errorf("stdout unexpectedly contains %q:\n%s", row, stdout)
				}
			}
		})
	}
}

func TestQueryMapOnlyActiveFiltersNarrowListing(t *testing.T) {
	for _, tc := range []struct {
		name    string
		filters catalogFilters
		active  bool
	}{
		{"no filters", catalogFilters{Output: "table"}, false},
		{"whitespace only", catalogFilters{Query: "  "}, false},
		{"side effect", catalogFilters{SideEffect: "destructive"}, true},
		{"drift", catalogFilters{Drift: "missing"}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.filters.active(); got != tc.active {
				t.Fatalf("active = %v, want %v", got, tc.active)
			}
		})
	}
	api := &b1catAPI{tools: `{"tools":[]}`}
	b1catServe(t, api)
	capture(t, &os.Stdout, func() {
		capture(t, &os.Stderr, func() {
			if err := (&Manager{}).ListTools(catalogFilters{SideEffect: "write", Trust: "low", Risk: "high", Drift: "missing", Namespace: "ns", Server: "s", Query: "q", Output: "json"}); err != nil {
				t.Fatal(err)
			}
		})
	})
	for key, want := range map[string]string{"side_effect": "write", "trust": "low", "risk": "high", "drift": "missing", "namespace": "ns", "server": "s", "query": "q"} {
		if got := api.query.Get(key); got != want {
			t.Errorf("query %s = %q, want %q", key, got, want)
		}
	}
}

func TestPrintToolRowsTableDashesBlankFields(t *testing.T) {
	rows := []platformapi.RuntimeToolRow{{ToolName: "t", ServerName: "s", Namespace: "n"}}
	out := capture(t, &os.Stdout, func() {
		if err := printToolRows(rows, "", false); err != nil {
			t.Fatal(err)
		}
	})
	want := "TOOL  SERVER  NAMESPACE  TRUST  SIDE_EFFECT  RISK  DRIFT\nt     s       n          -      -            -     -\n"
	if out != want {
		t.Fatalf("got %q want %q", out, want)
	}
}

func TestToolTableShowsOnlyHintsThatNeedReview(t *testing.T) {
	rows := []platformapi.RuntimeToolRow{
		{ToolName: "purge", SideEffect: "read", Hints: &platformapi.RuntimeToolHints{SuggestedSideEffect: "destructive", Review: "raise"}},
		{ToolName: "lookup", SideEffect: "destructive", Hints: &platformapi.RuntimeToolHints{SuggestedSideEffect: "read", Review: "downgrade_blocked"}},
		{ToolName: "update", SideEffect: "write", Hints: &platformapi.RuntimeToolHints{SuggestedSideEffect: "write", Review: "match"}},
		{ToolName: "plain", SideEffect: "read"},
	}
	out := capture(t, &os.Stdout, func() {
		if err := printToolRows(rows, "table", false); err != nil {
			t.Fatal(err)
		}
	})
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) != 5 || !strings.HasSuffix(strings.TrimSpace(lines[0]), "HINT") {
		t.Fatalf("table = %q", out)
	}
	for i, want := range []string{"destructive (raise)", "read (downgrade_blocked)", "-", "-"} {
		if !strings.HasSuffix(strings.TrimSpace(lines[i+1]), want) {
			t.Errorf("row %d = %q, want HINT %q", i, lines[i+1], want)
		}
	}
	// The managed side effect column is untouched by the hint.
	if !strings.Contains(lines[1], "read") || !strings.Contains(lines[2], "destructive") {
		t.Errorf("managed side effects changed: %q", out)
	}
}

func TestHintReviewFilterIsSentToTheAPI(t *testing.T) {
	if got := (catalogFilters{HintReview: "raise"}).queryMap()["hint_review"]; got != "raise" {
		t.Fatalf("hint_review query = %q", got)
	}
}

func TestToolTableHasNoHintColumnWhenNothingNeedsReview(t *testing.T) {
	rows := []platformapi.RuntimeToolRow{{ToolName: "update", SideEffect: "write", Hints: &platformapi.RuntimeToolHints{SuggestedSideEffect: "write", Review: "match"}}}
	out := capture(t, &os.Stdout, func() {
		if err := printToolRows(rows, "table", false); err != nil {
			t.Fatal(err)
		}
	})
	if strings.Contains(out, "HINT") {
		t.Fatalf("table = %q, want no HINT column", out)
	}
}
