package analytics_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"mcp-analytics-api/internal/analytics"
	"mcp-runtime/pkg/apikit"
	clickhousepkg "mcp-runtime/pkg/clickhouse"
)

// listPage is a QueryEvents (unfiltered) request the reader received.
type listPage struct{ limit, offset int }

// memoryEvents is an in-memory ClickHouse event store. It serves rows with
// real offset/limit paging, and records what it was asked so tests can assert
// on state ("no query reached the store") instead of call counts.
type memoryEvents struct {
	rows    []clickhousepkg.EventRow
	total   uint64
	sources []clickhousepkg.SourceStat
	types   []clickhousepkg.EventTypeStat
	err     error

	mu       sync.Mutex
	filtered []clickhousepkg.EventFilters
	listed   []listPage
}

func (m *memoryEvents) page(offset, limit int) []clickhousepkg.EventRow {
	if offset > len(m.rows) {
		offset = len(m.rows)
	}
	end := offset + limit
	if end > len(m.rows) {
		end = len(m.rows)
	}
	return m.rows[offset:end]
}

func (m *memoryEvents) QueryEvents(_ context.Context, limit, offset int) ([]clickhousepkg.EventRow, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.listed = append(m.listed, listPage{limit, offset})
	if m.err != nil {
		return nil, m.err
	}
	return m.page(offset, limit), nil
}

func (m *memoryEvents) QueryEventsFiltered(_ context.Context, f clickhousepkg.EventFilters) ([]clickhousepkg.EventRow, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.filtered = append(m.filtered, f)
	if m.err != nil {
		return nil, m.err
	}
	return m.page(f.Offset, f.Limit), nil
}

func (m *memoryEvents) QueryStats(context.Context) (uint64, error) { return m.total, m.err }
func (m *memoryEvents) QuerySources(context.Context) ([]clickhousepkg.SourceStat, error) {
	return m.sources, m.err
}
func (m *memoryEvents) QueryEventTypes(context.Context) ([]clickhousepkg.EventTypeStat, error) {
	return m.types, m.err
}

// reachedStore reports whether any events query reached the store.
func (m *memoryEvents) reachedStore() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.filtered) > 0 || len(m.listed) > 0
}

func (m *memoryEvents) onlyFilter(t *testing.T) clickhousepkg.EventFilters {
	t.Helper()
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.filtered) != 1 {
		t.Fatalf("filtered queries received = %#v, want exactly one", m.filtered)
	}
	return m.filtered[0]
}

func newServer(t *testing.T, store *memoryEvents) *httptest.Server {
	t.Helper()
	h := analytics.NewHandler(store)
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v1/events", h.Events)
	mux.HandleFunc("/api/v1/stats", h.Stats)
	mux.HandleFunc("/api/v1/sources", h.Sources)
	mux.HandleFunc("/api/v1/event-types", h.EventTypes)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func get(t *testing.T, srv *httptest.Server, target string) (int, string) {
	t.Helper()
	resp, err := http.Get(srv.URL + target)
	if err != nil {
		t.Fatalf("GET %s: %v", target, err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(raw)
}

func decode(t *testing.T, raw string) map[string]any {
	t.Helper()
	var body map[string]any
	if err := json.Unmarshal([]byte(raw), &body); err != nil {
		t.Fatalf("decode %q: %v", raw, err)
	}
	return body
}

func mustTime(t *testing.T, s string) time.Time {
	t.Helper()
	v, err := time.Parse(time.RFC3339, s)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func TestAccessEventsReceiveExactNamesAndBoundedWindow(t *testing.T) {
	store := &memoryEvents{}
	srv := newServer(t, store)
	status, body := get(t, srv, "/api/v1/events?matched_grant=same-name&matched_grant_namespace=grant-team&matched_session=same-name&matched_session_namespace=session-team&since=2026-10-07T12:00:00Z&until=2026-10-14T12:00:00Z&limit=1000")
	if status != http.StatusOK {
		t.Fatalf("status=%d body=%s", status, body)
	}
	f := store.onlyFilter(t)
	checks := []struct {
		field     string
		got, want any
	}{
		{"MatchedGrant", f.MatchedGrant, "same-name"},
		{"MatchedGrantNamespace", f.MatchedGrantNamespace, "grant-team"},
		{"MatchedSession", f.MatchedSession, "same-name"},
		{"MatchedSessionNamespace", f.MatchedSessionNamespace, "session-team"},
		{"Limit", f.Limit, 1000},
		{"Since", f.Since.Format(time.RFC3339), "2026-10-07T12:00:00Z"},
		{"Until", f.Until.Format(time.RFC3339), "2026-10-14T12:00:00Z"},
		{"Offset", f.Offset, 0},
	}
	for _, c := range checks {
		if c.got != c.want {
			t.Errorf("filter %s = %v, want %v", c.field, c.got, c.want)
		}
	}
}

func TestAccessEventsDefaultToSevenDayWindow(t *testing.T) {
	until := mustTime(t, "2026-10-14T12:00:00Z")
	since := mustTime(t, "2026-10-07T12:00:00Z")
	tests := []struct {
		name  string
		query string
		check func(t *testing.T, f clickhousepkg.EventFilters, before, after time.Time)
	}{
		{"matched session alone ends now", "matched_session=sess&matched_session_namespace=team",
			func(t *testing.T, f clickhousepkg.EventFilters, before, after time.Time) {
				if f.Until.Before(before) || f.Until.After(after) {
					t.Errorf("Until = %v, want the request time between %v and %v", f.Until, before, after)
				}
				if got := f.Until.Sub(f.Since); got != 7*24*time.Hour {
					t.Errorf("window = %v, want 168h", got)
				}
			}},
		{"matched grant alone ends now", "matched_grant=g&matched_grant_namespace=team",
			func(t *testing.T, f clickhousepkg.EventFilters, before, after time.Time) {
				if got := f.Until.Sub(f.Since); got != 7*24*time.Hour || f.Until.Before(before) || f.Until.After(after) {
					t.Errorf("Since=%v Until=%v, want a 168h window ending now", f.Since, f.Until)
				}
			}},
		{"until only looks back seven days", "until=2026-10-14T12:00:00Z",
			func(t *testing.T, f clickhousepkg.EventFilters, _, _ time.Time) {
				if !f.Until.Equal(until) || !f.Since.Equal(since) {
					t.Errorf("Since=%v Until=%v, want %v..%v", f.Since, f.Until, since, until)
				}
			}},
		{"since only ends now", "since=2026-10-07T12:00:00Z",
			func(t *testing.T, f clickhousepkg.EventFilters, before, after time.Time) {
				if !f.Since.Equal(since) || f.Until.Before(before) || f.Until.After(after) {
					t.Errorf("Since=%v Until=%v, want since fixed and until = now", f.Since, f.Until)
				}
			}},
		{"general feed filters keep an open window", "server=demo",
			func(t *testing.T, f clickhousepkg.EventFilters, _, _ time.Time) {
				if !f.Since.IsZero() || !f.Until.IsZero() {
					t.Errorf("Since=%v Until=%v, want both zero for a non-access filter", f.Since, f.Until)
				}
			}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			store := &memoryEvents{}
			srv := newServer(t, store)
			before := time.Now().UTC().Add(-time.Second)
			status, body := get(t, srv, "/api/v1/events?"+tc.query)
			after := time.Now().UTC().Add(time.Second)
			if status != http.StatusOK {
				t.Fatalf("status=%d body=%s", status, body)
			}
			tc.check(t, store.onlyFilter(t), before, after)
		})
	}
}

func TestAccessEventsRejectAmbiguousOrUnboundedFiltersBeforeQuery(t *testing.T) {
	tests := []struct {
		name  string
		query string
	}{
		{"grant without namespace", "matched_grant=grant"},
		{"grant namespace without grant", "matched_grant_namespace=team"},
		{"session without namespace", "matched_session=sess"},
		{"session namespace without session", "matched_session_namespace=team"},
		{"grant name has leading space", "matched_grant=%20grant&matched_grant_namespace=team"},
		{"session name over 256 bytes", "matched_session=" + strings.Repeat("a", 257) + "&matched_session_namespace=team"},
		{"since is not a date", "since=not-a-date"},
		{"until is not a date", "until=not-a-date"},
		{"empty window", "since=2026-10-14T12:00:00Z&until=2026-10-14T12:00:00Z"},
		{"inverted window", "since=2026-10-15T12:00:00Z&until=2026-10-14T12:00:00Z"},
		{"window over 365 days", "since=2024-10-14T12:00:00Z&until=2026-10-14T12:00:00Z"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			store := &memoryEvents{}
			status, body := get(t, newServer(t, store), "/api/v1/events?"+tc.query)
			if status != http.StatusBadRequest {
				t.Fatalf("status = %d body = %s, want 400", status, body)
			}
			if code := decode(t, body)["error"]; code != "invalid_query_param" {
				t.Fatalf("error code = %v, want invalid_query_param", code)
			}
			if store.reachedStore() {
				t.Fatal("the event store received a query for a rejected request")
			}
		})
	}
}

func TestEventsBuildsFiltersFromQueryParams(t *testing.T) {
	store := &memoryEvents{}
	status, body := get(t, newServer(t, store), "/api/v1/events?server=payments&team_id=team-1&limit=100")
	if status != http.StatusOK {
		t.Fatalf("status = %d body = %s, want 200", status, body)
	}
	f := store.onlyFilter(t)
	if f.Server != "payments" || f.TeamID != "team-1" || f.Limit != 100 {
		t.Fatalf("filters Server=%q TeamID=%q Limit=%d, want payments/team-1/100", f.Server, f.TeamID, f.Limit)
	}
}

func TestEventsUseDistinctActorAndAuthorityFilters(t *testing.T) {
	store := &memoryEvents{}
	status, body := get(t, newServer(t, store), "/api/v1/events?subject_team_id=actor-b&resource_team_id=resource-a&team_id=resource-a")
	if status != http.StatusOK {
		t.Fatalf("status = %d body = %s, want 200", status, body)
	}
	f := store.onlyFilter(t)
	for field, pair := range map[string][2]string{
		"SubjectTeamID":  {f.SubjectTeamID, "actor-b"},
		"ResourceTeamID": {f.ResourceTeamID, "resource-a"},
		"TeamID":         {f.TeamID, "resource-a"},
	} {
		if pair[0] != pair[1] {
			t.Errorf("filter %s = %q, want %q", field, pair[0], pair[1])
		}
	}
}

func TestEventsRejectMalformedActorAndAuthorityFilters(t *testing.T) {
	tests := []struct {
		name  string
		query string
	}{
		{"subject team over 256 bytes", "subject_team_id=" + strings.Repeat("a", 257)},
		{"resource team over 256 bytes", "resource_team_id=" + strings.Repeat("a", 257)},
		{"subject team padded with space", "subject_team_id=%20actor"},
		{"resource team padded with space", "resource_team_id=res%20"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			store := &memoryEvents{}
			status, body := get(t, newServer(t, store), "/api/v1/events?"+tc.query)
			if status != http.StatusBadRequest || decode(t, body)["error"] != "invalid_query_param" {
				t.Fatalf("status = %d body = %s, want 400 invalid_query_param", status, body)
			}
			if store.reachedStore() {
				t.Fatal("the event store received a query for a rejected request")
			}
		})
	}
}

func TestEventsRejectsInvalidLimitAndCursor(t *testing.T) {
	tests := []struct {
		name  string
		query string
	}{
		{"limit above maximum", "server=payments&limit=5000"},
		{"limit not a number", "limit=many"},
		{"cursor not base64", "cursor=not-valid"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			store := &memoryEvents{}
			status, body := get(t, newServer(t, store), "/api/v1/events?"+tc.query)
			if status != http.StatusBadRequest {
				t.Fatalf("status = %d body = %s, want 400", status, body)
			}
			if code := decode(t, body)["error"]; code != "invalid_query_param" {
				t.Fatalf("error code = %v, want invalid_query_param", code)
			}
			if store.reachedStore() {
				t.Fatal("the event store received a query for a rejected request")
			}
		})
	}
}

func TestEventsPaginationFollowsNextLinkToTheNextOffset(t *testing.T) {
	store := &memoryEvents{}
	for i := 0; i < 5; i++ {
		store.rows = append(store.rows, clickhousepkg.EventRow{Source: "gateway", EventType: fmt.Sprintf("e%d", i)})
	}
	srv := newServer(t, store)

	type page struct {
		types   []string
		hasMore bool
		cursor  string
		next    string
	}
	fetch := func(target string) page {
		status, raw := get(t, srv, target)
		if status != http.StatusOK {
			t.Fatalf("GET %s: status = %d body = %s", target, status, raw)
		}
		body := decode(t, raw)
		meta, _ := body["meta"].(map[string]any)
		if meta == nil {
			t.Fatalf("meta missing in %s", raw)
		}
		var p page
		for _, e := range body["events"].([]any) {
			p.types = append(p.types, e.(map[string]any)["event_type"].(string))
		}
		p.hasMore, _ = meta["has_more"].(bool)
		p.cursor, _ = meta["next_cursor"].(string)
		p.next, _ = body["next"].(string)
		return p
	}

	first := fetch("/api/v1/events?limit=2")
	if strings.Join(first.types, ",") != "e0,e1" || !first.hasMore {
		t.Fatalf("first page = %+v, want e0,e1 with has_more", first)
	}
	if off, err := apikit.ParseCursor(first.cursor); err != nil || off != 2 {
		t.Fatalf("first next_cursor decodes to offset %d (err %v), want 2", off, err)
	}
	nextURL, err := url.Parse(first.next)
	if err != nil || nextURL.Path != "/api/v1/events" || nextURL.Query().Get("limit") != "2" || nextURL.Query().Get("cursor") != first.cursor {
		t.Fatalf("next link = %q (err %v), want /api/v1/events with the cursor and limit=2", first.next, err)
	}

	second := fetch(first.next)
	if strings.Join(second.types, ",") != "e2,e3" || !second.hasMore {
		t.Fatalf("second page = %+v, want e2,e3 with has_more", second)
	}
	if off, _ := apikit.ParseCursor(second.cursor); off != 4 {
		t.Fatalf("second next_cursor decodes to offset %d, want 4", off)
	}

	last := fetch(second.next)
	if strings.Join(last.types, ",") != "e4" || last.hasMore || last.cursor != "" || last.next != "" {
		t.Fatalf("last page = %+v, want only e4 with no more pages, cursor or next link", last)
	}
}

func TestEventsPaginationAppliesToFilteredQueries(t *testing.T) {
	store := &memoryEvents{rows: make([]clickhousepkg.EventRow, 3)}
	status, raw := get(t, newServer(t, store), "/api/v1/events?server=pay&limit=2&cursor="+apikit.EncodeCursor(1))
	if status != http.StatusOK {
		t.Fatalf("status = %d body = %s", status, raw)
	}
	f := store.onlyFilter(t)
	if f.Offset != 1 || f.Limit != 2 {
		t.Fatalf("filter Offset=%d Limit=%d, want 1 and 2", f.Offset, f.Limit)
	}
	meta := decode(t, raw)["meta"].(map[string]any)
	if off, _ := apikit.ParseCursor(meta["next_cursor"].(string)); off != 3 {
		t.Fatalf("next_cursor decodes to offset %d, want 3 (offset 1 plus 2 rows)", off)
	}
}

func TestEventsDefaultLimitIsOneHundredAndUnfilteredPathIsUsed(t *testing.T) {
	store := &memoryEvents{}
	status, body := get(t, newServer(t, store), "/api/v1/events")
	if status != http.StatusOK {
		t.Fatalf("status = %d body = %s", status, body)
	}
	if len(store.filtered) != 0 || len(store.listed) != 1 || store.listed[0] != (listPage{limit: 100, offset: 0}) {
		t.Fatalf("store saw filtered=%v listed=%v, want one unfiltered page of limit 100", store.filtered, store.listed)
	}
}

func TestEventsStoreFailureIsQueryFailedEnvelope(t *testing.T) {
	for _, tc := range []struct{ name, query string }{
		{"unfiltered", ""},
		{"filtered", "?server=payments"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			status, body := get(t, newServer(t, &memoryEvents{err: errors.New("unavailable")}), "/api/v1/events"+tc.query)
			assertQueryFailed(t, status, body)
		})
	}
}

func assertQueryFailed(t *testing.T, status int, body string) {
	t.Helper()
	if status != http.StatusInternalServerError {
		t.Fatalf("status = %d body = %s, want 500", status, body)
	}
	got := decode(t, body)
	if got["error"] != "query_failed" || got["message"] != "query failed" {
		t.Fatalf("body = %s, want error query_failed and message \"query failed\"", body)
	}
	if strings.Contains(body, "unavailable") {
		t.Fatalf("body = %s leaks the backend error", body)
	}
}

func TestStatsSourcesAndEventTypesSucceedWithStoreData(t *testing.T) {
	store := &memoryEvents{
		total:   7,
		sources: []clickhousepkg.SourceStat{{Source: "demo-gateway", Count: 4}},
		types:   []clickhousepkg.EventTypeStat{{EventType: "tool_call", Count: 3}},
	}
	srv := newServer(t, store)
	tests := []struct {
		name, path, key string
		want            string
	}{
		{"stats", "/api/v1/stats", "events_total", `7`},
		{"sources", "/api/v1/sources", "sources", `[{"source":"demo-gateway","count":4}]`},
		{"event types", "/api/v1/event-types", "event_types", `[{"event_type":"tool_call","count":3}]`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			status, body := get(t, srv, tc.path)
			if status != http.StatusOK {
				t.Fatalf("status = %d body = %s, want 200", status, body)
			}
			var raw map[string]json.RawMessage
			if err := json.Unmarshal([]byte(body), &raw); err != nil {
				t.Fatalf("decode: %v", err)
			}
			if string(raw[tc.key]) != tc.want || len(raw) != 1 {
				t.Fatalf("body = %s, want only %s = %s", body, tc.key, tc.want)
			}
		})
	}
}

func TestStatsSourcesAndEventTypesReturnQueryFailedEnvelope(t *testing.T) {
	srv := newServer(t, &memoryEvents{err: errors.New("unavailable")})
	for _, path := range []string{"/api/v1/stats", "/api/v1/sources", "/api/v1/event-types"} {
		t.Run(path, func(t *testing.T) {
			status, body := get(t, srv, path)
			assertQueryFailed(t, status, body)
		})
	}
}
