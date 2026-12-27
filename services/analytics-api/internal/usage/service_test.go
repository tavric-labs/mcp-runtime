package usage_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"
	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"
	"mcp-analytics-api/internal/identity"
	"mcp-analytics-api/internal/usage"
	"mcp-runtime/pkg/passport"
)

// recordedQuery is one statement the service sent to the ClickHouse boundary.
type recordedQuery struct {
	sql  string
	args []any
}

// fakeClickHouse is an in-memory ClickHouse connection. It records every
// statement, returns toolRows for the per-tool query, empty results for the
// rest, and fails every statement when err is set.
type fakeClickHouse struct {
	clickhouse.Conn
	err      error
	toolRows []usage.ToolUsage

	mu      sync.Mutex
	queries []recordedQuery
}

func (f *fakeClickHouse) record(sql string, args []any) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.queries = append(f.queries, recordedQuery{sql: sql, args: args})
}

func (f *fakeClickHouse) Query(_ context.Context, sql string, args ...any) (driver.Rows, error) {
	f.record(sql, args)
	if f.err != nil {
		return nil, f.err
	}
	if strings.Contains(sql, "GROUP BY server, tool_name, human_id, team_id, agent_id") {
		return &fakeRows{rows: f.toolRows}, nil
	}
	return &fakeRows{}, nil
}

func (f *fakeClickHouse) QueryRow(_ context.Context, sql string, args ...any) driver.Row {
	f.record(sql, args)
	return fakeRow{err: f.err}
}

// first returns the first recorded statement containing marker.
func (f *fakeClickHouse) first(t *testing.T, marker string) recordedQuery {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, q := range f.queries {
		if strings.Contains(q.sql, marker) {
			return q
		}
	}
	t.Fatalf("no recorded query contains %q (recorded %d queries)", marker, len(f.queries))
	return recordedQuery{}
}

// allArgs returns the string arguments of every recorded statement.
func (f *fakeClickHouse) allStringArgs() map[string]bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := map[string]bool{}
	for _, q := range f.queries {
		for _, a := range q.args {
			if s, ok := a.(string); ok {
				out[s] = true
			}
		}
	}
	return out
}

type fakeRow struct {
	driver.Row
	err error
}

func (r fakeRow) Scan(...any) error { return r.err }

type fakeRows struct {
	driver.Rows
	rows []usage.ToolUsage
	next int
}

func (r *fakeRows) Next() bool {
	if r.next >= len(r.rows) {
		return false
	}
	r.next++
	return true
}

func (r *fakeRows) Scan(dest ...any) error {
	row := r.rows[r.next-1]
	*(dest[0].(*string)) = row.Server
	*(dest[1].(*string)) = row.ToolName
	*(dest[2].(*string)) = row.HumanID
	*(dest[3].(*string)) = row.TeamID
	*(dest[4].(*string)) = row.AgentID
	return nil
}

func (r *fakeRows) Close() error { return nil }
func (r *fakeRows) Err() error   { return nil }

func serve(h func(http.ResponseWriter, *http.Request), target string, p *passport.Principal) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, target, nil)
	if p != nil {
		req = req.WithContext(passport.WithPrincipal(req.Context(), *p))
	}
	rec := httptest.NewRecorder()
	h(rec, req)
	return rec
}

func decode(t *testing.T, rec *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode %q: %v", rec.Body.String(), err)
	}
	return body
}

var member = passport.Principal{
	Role:      passport.RoleUser,
	Namespace: "user-a",
	Teams:     []passport.PrincipalTeam{{ID: "team-acme-id", Namespace: "mcp-team-acme"}},
}

func TestUsageHandlersRejectNonGETWithAllowHeader(t *testing.T) {
	svc := &usage.Service{DBName: "mcp"}
	for name, h := range map[string]func(http.ResponseWriter, *http.Request){"admin": svc.HandleAdminUsage, "user": svc.HandleUserUsage} {
		t.Run(name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			h(rec, httptest.NewRequest(http.MethodDelete, "/usage", nil))
			if rec.Code != http.StatusMethodNotAllowed || rec.Header().Get("Allow") != http.MethodGet {
				t.Fatalf("status=%d allow=%q, want 405 and GET", rec.Code, rec.Header().Get("Allow"))
			}
			if got := decode(t, rec)["error"]; got != "method_not_allowed" {
				t.Fatalf("error = %v, want method_not_allowed", got)
			}
		})
	}
}

func TestHandleUserUsageWithoutPrincipalIsUnauthorized(t *testing.T) {
	rec := serve((&usage.Service{DBName: "mcp"}).HandleUserUsage, "/usage", nil)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d body = %s, want 401", rec.Code, rec.Body.String())
	}
	if got := decode(t, rec)["error"]; got != "unauthorized" {
		t.Fatalf("error = %v, want unauthorized", got)
	}
}

func TestUsageInvalidFilterIsBadRequestWithMessage(t *testing.T) {
	svc := &usage.Service{DBName: "mcp"}
	tests := []struct {
		name    string
		query   string
		message string
	}{
		{"oversize server", "server=" + strings.Repeat("a", 257), "server must be at most 256 characters"},
		{"oversize agent", "agent_id=" + strings.Repeat("a", 257), "agent_id must be at most 256 characters"},
		{"window hours zero", "window_hours=0", "window_hours must be between 1 and 8760"},
		{"window hours too large", "window_hours=8761", "window_hours must be between 1 and 8760"},
		{"unknown scope", "scope=public", "scope must be org or tenant"},
		{"bad http status", "http_status=3xx", "http_status must be 2xx, 4xx, or 5xx"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			handlers := map[string]*httptest.ResponseRecorder{
				"admin": serve(svc.HandleAdminUsage, "/usage?"+tc.query, nil),
				"user":  serve(svc.HandleUserUsage, "/usage?"+tc.query, &member),
			}
			for who, rec := range handlers {
				body := decode(t, rec)
				if rec.Code != http.StatusBadRequest || body["error"] != "invalid_filter" || body["message"] != tc.message {
					t.Fatalf("%s: status=%d body=%v, want 400 invalid_filter %q", who, rec.Code, body, tc.message)
				}
			}
		})
	}
}

func TestUserWithoutAnyNamespaceGetsEmptyUsageWithoutDatabaseRead(t *testing.T) {
	tests := []struct {
		name       string
		query      string
		windowDays float64
		filters    map[string]any
	}{
		{"defaults", "", 30, map[string]any{}},
		{"window clamped high", "window_days=9999", 365, map[string]any{}},
		{"window clamped low", "window_days=0", 1, map[string]any{}},
		{"window not a number", "window_days=abc", 30, map[string]any{}},
		{"filters echoed and trimmed", "server=%20pay%20&agent_id=a1&rpc_method=tools/call&policy_version=v2&http_status=5xx&decision=deny&tool_name=refund",
			30, map[string]any{"server": "pay", "agent_id": "a1", "rpc_method": "tools/call", "policy_version": "v2", "http_status": "5xx", "decision": "deny", "tool_name": "refund"}},
		{"status alias for decision", "status=allow", 30, map[string]any{"decision": "allow"}},
		{"outcome alias for decision", "outcome=deny", 30, map[string]any{"decision": "deny"}},
		{"decision wins over aliases", "decision=allow&status=deny&outcome=deny", 30, map[string]any{"decision": "allow"}},
		{"tool alias", "tool=refund", 30, map[string]any{"tool_name": "refund"}},
		{"tool_name wins over alias", "tool_name=a&tool=b", 30, map[string]any{"tool_name": "a"}},
	}
	// DB is nil: reaching the database would panic, so a 200 proves the early return.
	svc := &usage.Service{DBName: "mcp"}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			rec := serve(svc.HandleUserUsage, "/usage?"+tc.query, &passport.Principal{Role: passport.RoleUser, Subject: "nobody"})
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d body = %s", rec.Code, rec.Body.String())
			}
			body := decode(t, rec)
			if body["window_days"] != tc.windowDays {
				t.Errorf("window_days = %v, want %v", body["window_days"], tc.windowDays)
			}
			for _, key := range []string{"servers", "actors", "tools", "decisions"} {
				if arr, ok := body[key].([]any); !ok || len(arr) != 0 {
					t.Errorf("%s = %#v, want empty non-null array", key, body[key])
				}
			}
			filters, _ := body["filters"].(map[string]any)
			if filters == nil {
				filters = map[string]any{}
			}
			if !reflect.DeepEqual(filters, tc.filters) {
				t.Errorf("filters = %#v, want %#v", filters, tc.filters)
			}
		})
	}
}

func TestUserUsageScopesQueriesToPrincipalOwnership(t *testing.T) {
	const orClause = "(namespace IN (?) OR JSONExtractString(payload, 'team_id') IN (?))"
	tests := []struct {
		name      string
		principal passport.Principal
		query     string
		wantWhere string
		wantArgs  []any // after the leading since/until timestamps
	}{
		{"own namespace has no team clause", member, "namespace=user-a",
			"(namespace IN (?))", []any{"user-a"}},
		{"team namespace carries the team id", member, "namespace=mcp-team-acme",
			orClause, []any{"mcp-team-acme", "team-acme-id"}},
		{"namespace is trimmed", member, "namespace=%20mcp-team-acme%20",
			orClause, []any{"mcp-team-acme", "team-acme-id"}},
		{"allowed namespace has no team clause", passport.Principal{Role: passport.RoleUser, Namespace: "user-a", AllowedNamespaces: []string{"shared-ns"}}, "namespace=shared-ns",
			"(namespace IN (?))", []any{"shared-ns"}},
		{"no namespace uses every owned namespace once", passport.Principal{Role: passport.RoleUser, Namespace: "user-a",
			Teams:             []passport.PrincipalTeam{{ID: "team-acme-id", Namespace: "mcp-team-acme"}, {ID: " team-acme-id ", Namespace: "mcp-team-acme"}},
			AllowedNamespaces: []string{"user-a", "shared-ns", " "}}, "",
			"(namespace IN (?, ?, ?) OR JSONExtractString(payload, 'team_id') IN (?))", []any{"user-a", "mcp-team-acme", "shared-ns", "team-acme-id"}},
		{"team without namespace still scopes by id", passport.Principal{Role: passport.RoleUser, Teams: []passport.PrincipalTeam{{ID: "team-x"}}}, "",
			"(JSONExtractString(payload, 'team_id') IN (?))", []any{"team-x"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			db := &fakeClickHouse{}
			svc := &usage.Service{DB: db, DBName: "mcp"}
			rec := serve(svc.HandleUserUsage, "/usage?"+tc.query, &tc.principal)
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d body = %s", rec.Code, rec.Body.String())
			}
			q := db.first(t, "SELECT count(),")
			if !strings.Contains(q.sql, tc.wantWhere) {
				t.Errorf("sql = %q, want it to contain %q", q.sql, tc.wantWhere)
			}
			if len(q.args) != 2+len(tc.wantArgs) {
				t.Fatalf("args = %#v, want 2 timestamps then %#v", q.args, tc.wantArgs)
			}
			if !reflect.DeepEqual(q.args[2:], tc.wantArgs) {
				t.Errorf("args[2:] = %#v, want %#v", q.args[2:], tc.wantArgs)
			}
		})
	}
}

func TestNonAdminCannotWidenScopeWithAdminFilters(t *testing.T) {
	db := &fakeClickHouse{}
	svc := &usage.Service{DB: db, DBName: "mcp"}
	rec := serve(svc.HandleUserUsage, "/usage?scope=org&team_id=someone-elses-team", &member)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body = %s", rec.Code, rec.Body.String())
	}
	q := db.first(t, "SELECT count(),")
	for _, forbidden := range []string{"NOT IN", "endsWith(source, '-gateway')"} {
		if strings.Contains(q.sql, forbidden) {
			t.Errorf("sql = %q, must not contain admin-only clause %q", q.sql, forbidden)
		}
	}
	if args := db.allStringArgs(); args["someone-elses-team"] || args["mcp-servers-org"] {
		t.Errorf("non-admin args %v include admin-only filter values", args)
	}
	if body := decode(t, rec); body["filters"].(map[string]any)["scope"] != nil {
		t.Errorf("filters = %v, want scope not echoed for non-admin", body["filters"])
	}
}

func TestAdminUsageAppliesNamespaceTeamAndCatalogScope(t *testing.T) {
	tests := []struct {
		name         string
		query        string
		wantWhere    []string
		wantNotWhere []string
		wantArgs     []any
	}{
		{"no filters is unscoped but gateway only", "",
			[]string{"endsWith(source, '-gateway') OR JSONExtractString(payload, 'rpc_method') != ''"},
			[]string{"namespace IN", "NOT IN", "'team_id') IN"}, nil},
		{"namespace and team intersect", "namespace=%20ns-a%20&team_id=team-a",
			[]string{"(namespace IN (?) AND JSONExtractString(payload, 'team_id') IN (?))"},
			[]string{"NOT IN"}, []any{"ns-a", "team-a"}},
		{"namespace alone", "namespace=ns-a",
			[]string{"(namespace IN (?))"}, nil, []any{"ns-a"}},
		{"tenant scope excludes org catalog", "scope=tenant",
			[]string{"namespace NOT IN (?", "(team_id != '' OR startsWith(namespace, 'mcp-team-'))"},
			[]string{"namespace IN"}, []any{"mcp-servers-org"}},
		{"org scope limits to org catalog", "scope=org",
			[]string{"namespace IN (?"}, []string{"NOT IN"}, []any{"mcp-servers-org"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			db := &fakeClickHouse{}
			svc := &usage.Service{DB: db, DBName: "mcp"}
			rec := serve(svc.HandleAdminUsage, "/usage?"+tc.query, nil)
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d body = %s", rec.Code, rec.Body.String())
			}
			q := db.first(t, "SELECT count(),")
			for _, w := range tc.wantWhere {
				if !strings.Contains(q.sql, w) {
					t.Errorf("sql = %q, want it to contain %q", q.sql, w)
				}
			}
			for _, w := range tc.wantNotWhere {
				if strings.Contains(q.sql, w) {
					t.Errorf("sql = %q, must not contain %q", q.sql, w)
				}
			}
			if len(q.args) < 2 {
				t.Fatalf("args = %#v, want at least since/until", q.args)
			}
			got := q.args[2:]
			for _, want := range tc.wantArgs {
				if !containsArg(got, want) {
					t.Errorf("args[2:] = %#v, want it to contain %#v", got, want)
				}
			}
			if len(tc.wantArgs) == 0 && len(got) != 0 {
				t.Errorf("args[2:] = %#v, want none", got)
			}
		})
	}
}

func containsArg(args []any, want any) bool {
	for _, a := range args {
		if a == want {
			return true
		}
	}
	return false
}

func TestAdminUsageIncludesRequestsAndFacetsButUserUsageDoesNot(t *testing.T) {
	adminDB, userDB := &fakeClickHouse{}, &fakeClickHouse{}
	serve((&usage.Service{DB: adminDB, DBName: "mcp"}).HandleAdminUsage, "/usage", nil)
	serve((&usage.Service{DB: userDB, DBName: "mcp"}).HandleUserUsage, "/usage", &member)
	adminDB.first(t, "GROUP BY server, namespace, team_id, rpc_method")
	adminDB.first(t, "groupUniqArray(200)")
	for _, marker := range []string{"GROUP BY server, namespace, team_id, rpc_method", "groupUniqArray(200)"} {
		userDB.mu.Lock()
		for _, q := range userDB.queries {
			if strings.Contains(q.sql, marker) {
				t.Errorf("user usage ran admin-only query containing %q", marker)
			}
		}
		userDB.mu.Unlock()
	}
}

func TestUsageQueryFailureIsInternalErrorWithoutDetail(t *testing.T) {
	svc := &usage.Service{DB: &fakeClickHouse{err: errors.New("clickhouse says secret-host:9000 refused")}, DBName: "mcp"}
	for name, rec := range map[string]*httptest.ResponseRecorder{
		"admin": serve(svc.HandleAdminUsage, "/usage", nil),
		"user":  serve(svc.HandleUserUsage, "/usage", &member),
	} {
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("%s: status = %d, want 500", name, rec.Code)
		}
		if got := strings.TrimSpace(rec.Body.String()); got != `{"error":"query_failed"}` {
			t.Fatalf("%s: body = %s, want only the query_failed code", name, got)
		}
	}
}

func TestToolUsageResolvesIdentityLabelsAndFailsOpen(t *testing.T) {
	rows := []usage.ToolUsage{
		{Server: "pay", ToolName: "refund", HumanID: "human-1", TeamID: "team-1", AgentID: "a1"},
		{Server: "pay", ToolName: "charge", HumanID: "human-1", TeamID: "", AgentID: "a2"},
		{Server: "pay", ToolName: "audit", HumanID: "ada@example.test", TeamID: "team-2", AgentID: "a3"},
		{Server: "pay", ToolName: "void", HumanID: "", TeamID: "team-1", AgentID: "a4"},
	}
	t.Run("labels replace ids and unknown ids are kept", func(t *testing.T) {
		var mu sync.Mutex
		var requests []map[string][]string
		idp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			raw, _ := io.ReadAll(r.Body)
			var req map[string][]string
			_ = json.Unmarshal(raw, &req)
			mu.Lock()
			requests = append(requests, req)
			mu.Unlock()
			_, _ = io.WriteString(w, `{"users":{"human-1":"Ada"},"teams":{"team-1":"Acme"}}`)
		}))
		defer idp.Close()
		svc := &usage.Service{DB: &fakeClickHouse{toolRows: rows}, DBName: "mcp", Resolver: &identity.HTTPResolver{BaseURL: idp.URL, Token: "t"}}
		rec := serve(svc.HandleUserUsage, "/usage", &member)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d body = %s", rec.Code, rec.Body.String())
		}
		type tool struct{ Tool, Human, Team string }
		var got []tool
		for _, raw := range decode(t, rec)["tools"].([]any) {
			m := raw.(map[string]any)
			got = append(got, tool{m["tool_name"].(string), m["human_id"].(string), m["team_id"].(string)})
		}
		want := []tool{
			{"refund", "Ada", "Acme"},
			{"charge", "Ada", ""},
			{"audit", "ada@example.test", "team-2"},
			{"void", "", "Acme"},
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("tools = %#v, want %#v", got, want)
		}
		mu.Lock()
		defer mu.Unlock()
		wantReqs := []map[string][]string{
			{"user_ids": {"human-1", "ada@example.test"}, "team_ids": nil},
			{"user_ids": nil, "team_ids": {"team-1", "team-2"}},
		}
		if !reflect.DeepEqual(requests, wantReqs) {
			t.Fatalf("identity requests = %#v, want %#v (unique, non-empty, first-seen order)", requests, wantReqs)
		}
	})
	t.Run("resolver failure leaves raw ids", func(t *testing.T) {
		idp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusInternalServerError)
		}))
		defer idp.Close()
		svc := &usage.Service{DB: &fakeClickHouse{toolRows: rows}, DBName: "mcp", Resolver: &identity.HTTPResolver{BaseURL: idp.URL, Token: "t"}}
		rec := serve(svc.HandleUserUsage, "/usage", &member)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d body = %s, want fail-open 200", rec.Code, rec.Body.String())
		}
		first := decode(t, rec)["tools"].([]any)[0].(map[string]any)
		if first["human_id"] != "human-1" || first["team_id"] != "team-1" {
			t.Fatalf("first tool = %v, want raw ids when resolver fails", first)
		}
	})
}

func TestWhereClauseDedupesAndTrimsScopeValues(t *testing.T) {
	where, args := usage.WhereClause(usage.QueryScope{
		Since:      time.Unix(100, 0),
		Namespaces: []string{"a", " a ", "", "b"},
		TeamIDs:    []string{"t", "t", " "},
	})
	const want = "WHERE timestamp >= ? AND (namespace IN (?, ?) OR JSONExtractString(payload, 'team_id') IN (?))"
	if where != want {
		t.Fatalf("where = %q, want %q", where, want)
	}
	if !reflect.DeepEqual(args[1:], []any{"a", "b", "t"}) {
		t.Fatalf("args[1:] = %#v, want [a b t]", args[1:])
	}
}

func TestWhereClauseBindsExtraConditionsAndHTTPStatusClass(t *testing.T) {
	where, args := usage.WhereClause(usage.QueryScope{Since: time.Unix(100, 0), HTTPStatus: "4xx"}, "  server != ''  ", "   ")
	const want = "WHERE timestamp >= ? AND JSONExtractInt(payload, 'status') >= ? AND JSONExtractInt(payload, 'status') < ? AND server != ''"
	if where != want {
		t.Fatalf("where = %q, want %q", where, want)
	}
	if !reflect.DeepEqual(args[1:], []any{400, 500}) {
		t.Fatalf("args[1:] = %#v, want [400 500]", args[1:])
	}
}

func TestPrincipalOwnedScopeDedupesAndDropsBlanks(t *testing.T) {
	scope := usage.PrincipalOwnedScope(passport.Principal{
		Namespace:         " user-a ",
		Teams:             []passport.PrincipalTeam{{ID: "t1", Namespace: "mcp-team-a"}, {ID: " ", Namespace: " "}, {ID: "t1", Namespace: "mcp-team-a"}},
		AllowedNamespaces: []string{"user-a", "extra", ""},
	})
	if want := []string{"user-a", "mcp-team-a", "extra"}; !reflect.DeepEqual(scope.Namespaces, want) {
		t.Errorf("namespaces = %#v, want %#v", scope.Namespaces, want)
	}
	if want := []string{"t1"}; !reflect.DeepEqual(scope.TeamIDs, want) {
		t.Errorf("team ids = %#v, want %#v", scope.TeamIDs, want)
	}
}

func TestUserUsageForeignNamespaceIsForbiddenEvenWhenOnlyBlankMatches(t *testing.T) {
	tests := []struct {
		name  string
		query string
		p     passport.Principal
	}{
		{"other team namespace", "namespace=mcp-team-other", member},
		{"prefix of own namespace", "namespace=user", member},
		{"case differs", "namespace=USER-A", member},
		{"teams do not widen to unrelated namespace", "namespace=mcp-servers-org", member},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			db := &fakeClickHouse{}
			rec := serve((&usage.Service{DB: db, DBName: "mcp"}).HandleUserUsage, "/usage?"+tc.query, &tc.p)
			if rec.Code != http.StatusForbidden || decode(t, rec)["error"] != "forbidden namespace" {
				t.Fatalf("status = %d body = %s, want 403 forbidden namespace", rec.Code, rec.Body.String())
			}
			if len(db.queries) != 0 {
				t.Fatalf("database received %d queries for a forbidden namespace", len(db.queries))
			}
		})
	}
}

func TestUsageWindowAndBucketSizeFollowRequest(t *testing.T) {
	tests := []struct {
		name       string
		query      string
		wantWindow time.Duration
		wantBucket float64
	}{
		{"window hours of two", "window_hours=2", 2 * time.Hour, 60},
		{"window hours of 48 uses hourly buckets", "window_hours=48", 48 * time.Hour, 3600},
		{"window hours of 72 uses daily buckets", "window_hours=72", 72 * time.Hour, 86400},
		{"window hours override window days", "window_days=30&window_hours=3", 3 * time.Hour, 60},
		{"window days only", "window_days=7", 7 * 24 * time.Hour, 86400},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			svc := &usage.Service{DB: &fakeClickHouse{}, DBName: "mcp"}
			rec := serve(svc.HandleAdminUsage, "/usage?"+tc.query, nil)
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d body = %s", rec.Code, rec.Body.String())
			}
			body := decode(t, rec)
			start, err1 := time.Parse(time.RFC3339Nano, body["window_start"].(string))
			end, err2 := time.Parse(time.RFC3339Nano, body["window_end"].(string))
			if err1 != nil || err2 != nil {
				t.Fatalf("window parse errors: %v %v", err1, err2)
			}
			if got := end.Sub(start); got != tc.wantWindow {
				t.Errorf("window = %v, want %v", got, tc.wantWindow)
			}
			if body["bucket_seconds"] != tc.wantBucket {
				t.Errorf("bucket_seconds = %v, want %v", body["bucket_seconds"], tc.wantBucket)
			}
		})
	}
}
