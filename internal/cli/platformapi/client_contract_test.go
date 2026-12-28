package platformapi

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/getkin/kin-openapi/openapi3"

	mcpv1alpha1 "mcp-runtime/api/v1alpha1"
	"mcp-runtime/pkg/openapi"
	"mcp-runtime/pkg/registryauth"
)

// The CLI client is the third consumer of the platform HTTP contract: it must
// only call operations that platform-api or runtime-api document in their
// openapi.yaml files. This test drives EVERY exported PlatformClient method
// against a recording httptest server and checks method, path, query names and
// JSON body against those documents, so a renamed path segment or a new
// undocumented method fails here instead of in a live cluster. Operations the
// providers serve but do not yet document are listed in knownUndocumented with
// the reason; an entry that becomes documented must be deleted.

type cliCall struct {
	Method, Path string
	Query        url.Values
	ContentType  string
	Body         any // decoded JSON, nil when the body is empty or not JSON
	RawBody      []byte
}

// cliOperation is one exported client method plus the HTTP calls it must make.
type cliOperation struct {
	call func(ctx context.Context, c *PlatformClient) error
	// calls are "METHOD /path" in order. Empty for methods that never reach the network.
	calls []string
	// okStatus is the success status the method accepts (default 200).
	okStatus int
	// okBody is a response body the method can decode on success (default "{}").
	okBody string
	// statusOnly means errors carry the HTTP status but not the server message.
	statusOnly bool
	// single marks methods that make exactly one request and can be re-driven
	// with every documented status.
	single bool
}

const (
	cliNS      = "ns-1"
	cliName    = "demo"
	cliPullOK  = `{"id":"c1","username":"u","password":"p"}`
	cliAPIBase = "/api/v1"
)

func cliOperations(t *testing.T) map[string]cliOperation {
	t.Helper()
	dir := t.TempDir()
	tarPath := filepath.Join(dir, "image.tar")
	if err := os.WriteFile(tarPath, []byte("tar"), 0o600); err != nil {
		t.Fatal(err)
	}
	limit := 5
	spec := mcpv1alpha1.MCPServerSpec{Image: "registry.example/core/demo", ImageTag: "latest"}
	one := func(call string, f func(context.Context, *PlatformClient) error) cliOperation {
		return cliOperation{call: f, calls: []string{call}, single: true}
	}
	get := func(path string, f func(context.Context, *PlatformClient) error) cliOperation {
		return one("GET "+cliAPIBase+path, f)
	}
	ops := map[string]cliOperation{
		"PreflightAdapter": one("POST /api/v1/runtime/adapter/preflight", func(ctx context.Context, c *PlatformClient) error {
			_, err := c.PreflightAdapter(ctx, AdapterPreflightRequest{ServerName: cliName, Namespace: cliNS, AgentID: "agt-1"})
			return err
		}),
		"CleanupAdapterSession": one("DELETE /api/v1/runtime/adapter/sessions/ns-1/s1", func(ctx context.Context, c *PlatformClient) error {
			return c.CleanupAdapterSession(ctx, cliNS, "s1")
		}),
		"CreateAdapterSession": one("POST /api/v1/runtime/adapter/sessions", func(ctx context.Context, c *PlatformClient) error {
			_, err := c.CreateAdapterSession(ctx, AdapterSessionRequest{ServerName: cliName, Namespace: cliNS, AgentID: "agt-1"})
			return err
		}),
		"IssueAdapterCertificate": one("POST /api/v1/runtime/adapter/certificates", func(ctx context.Context, c *PlatformClient) error {
			_, err := c.IssueAdapterCertificate(ctx, AdapterCertificateRequest{Namespace: cliNS, Session: "s1", CSR: "csr"})
			return err
		}),
		"ListGrants": get("/runtime/grants", func(ctx context.Context, c *PlatformClient) error {
			_, err := c.ListGrants(ctx, cliNS)
			return err
		}),
		"ListSessions": get("/runtime/sessions", func(ctx context.Context, c *PlatformClient) error {
			_, err := c.ListSessions(ctx, cliNS)
			return err
		}),
		"GetGrant": get("/runtime/grants/ns-1/demo", func(ctx context.Context, c *PlatformClient) error {
			_, err := c.GetGrant(ctx, cliNS, cliName)
			return err
		}),
		"GetSession": get("/runtime/sessions/ns-1/demo", func(ctx context.Context, c *PlatformClient) error {
			_, err := c.GetSession(ctx, cliNS, cliName)
			return err
		}),
		"DeleteGrant": one("DELETE /api/v1/runtime/grants/ns-1/demo", func(ctx context.Context, c *PlatformClient) error {
			return c.DeleteGrant(ctx, cliNS, cliName)
		}),
		"DeleteSession": one("DELETE /api/v1/runtime/sessions/ns-1/demo", func(ctx context.Context, c *PlatformClient) error {
			return c.DeleteSession(ctx, cliNS, cliName)
		}),
		"PatchGrant": one("PATCH /api/v1/runtime/grants/ns-1/demo", func(ctx context.Context, c *PlatformClient) error {
			return c.PatchGrant(ctx, cliNS, cliName, true)
		}),
		"PatchSession": one("PATCH /api/v1/runtime/sessions/ns-1/demo", func(ctx context.Context, c *PlatformClient) error {
			return c.PatchSession(ctx, cliNS, cliName, true)
		}),
		"ApplyAccessFromYAMLFile": {
			call: func(ctx context.Context, c *PlatformClient) error {
				return c.ApplyAccessFromYAMLFile(ctx, filepath.Join("testdata", "access-apply.yaml"))
			},
			calls: []string{"POST /api/v1/runtime/grants", "POST /api/v1/runtime/sessions"},
		},
		"ListAgents": get("/runtime/teams/team-1/agents", func(ctx context.Context, c *PlatformClient) error {
			_, err := c.ListAgents(ctx, "team-1", "active", "bot", "cur", limit)
			return err
		}),
		"GetAgent": get("/runtime/agents/agt-1", func(ctx context.Context, c *PlatformClient) error {
			_, err := c.GetAgent(ctx, "agt-1")
			return err
		}),
		"CreateAgent": one("POST /api/v1/runtime/teams/team-1/agents", func(ctx context.Context, c *PlatformClient) error {
			_, err := c.CreateAgent(ctx, "team-1", "bot")
			return err
		}),
		"RenameAgent": one("PATCH /api/v1/runtime/agents/agt-1", func(ctx context.Context, c *PlatformClient) error {
			_, err := c.RenameAgent(ctx, "agt-1", "bot2")
			return err
		}),
		"SetAgentActive": one("POST /api/v1/runtime/agents/agt-1/deactivate", func(ctx context.Context, c *PlatformClient) error {
			_, err := c.SetAgentActive(ctx, "agt-1", false)
			return err
		}),
		"RevokeGrantSessions": one("POST /api/v1/runtime/grants/ns-1/demo/revoke-sessions", func(ctx context.Context, c *PlatformClient) error {
			_, err := c.RevokeGrantSessions(ctx, cliNS, cliName)
			return err
		}),
		"ValidateCredentials": get("/auth/me", func(ctx context.Context, c *PlatformClient) error {
			return c.ValidateCredentials(ctx)
		}),
		"CurrentPrincipal": get("/auth/me", func(ctx context.Context, c *PlatformClient) error {
			_, err := c.CurrentPrincipal(ctx)
			return err
		}),
		"CredentialMetadata": one("DELETE /api/v1/credentials/ns-1/sources/src-1", func(ctx context.Context, c *PlatformClient) error {
			_, err := c.CredentialMetadata(ctx, http.MethodDelete, cliNS, "sources", "src-1", nil, 3)
			return err
		}),
		"PublicOrigin": {call: func(_ context.Context, c *PlatformClient) error {
			if c.PublicOrigin() == "" {
				return fmt.Errorf("empty origin")
			}
			return nil
		}},
		"QueryRuntimeLogs": {
			call: func(ctx context.Context, c *PlatformClient) error {
				_, err := c.QueryRuntimeLogs(ctx, RuntimeLogsQuery{Namespace: cliNS, Server: cliName, Since: "1h", Limit: &limit})
				return err
			},
			calls: []string{"GET /api/v1/runtime/observability/logs/query"}, single: true, statusOnly: true,
			okBody: `{"namespace":"ns-1","server":"demo","start":"2026-12-24T09:00:00Z","end":"2026-12-24T10:00:00Z","limit":5,"returned":0,"limit_reached":false,"entries":[]}`,
		},
		"GetRuntimeObservabilityMetrics": {
			call: func(ctx context.Context, c *PlatformClient) error {
				_, err := c.GetRuntimeObservabilityMetrics(ctx, cliNS, cliName)
				return err
			},
			calls: []string{"GET /api/v1/runtime/observability/metrics"}, single: true, statusOnly: true,
			okBody: `{"window":"1h","tools_call_rate_per_second":null,"tools_call_p95_seconds":null,"upstream_5xx_rate_per_second":null,"policy_deny_count":null}`,
		},
		"GetRuntimeObservabilityLinks": {
			call: func(ctx context.Context, c *PlatformClient) error {
				_, err := c.GetRuntimeObservabilityLinks(ctx, cliNS, cliName)
				return err
			},
			calls: []string{"GET /api/v1/runtime/observability/links"}, single: true, statusOnly: true,
			okBody: `{"namespace":"ns-1","server":"demo","prometheus":{"queries":[],"direct_admin_only":true},"grafana":{"available":false,"direct_admin_only":true,"reason":"unavailable"}}`,
		},
		"PushRegistryImage": one("POST /api/v1/runtime/registry/push", func(ctx context.Context, c *PlatformClient) error {
			return c.PushRegistryImage(ctx, tarPath, "registry.example/core/demo:v1", "tenant")
		}),
		"RecordImagePublish": one("POST /api/v1/user/activity/image-publish", func(ctx context.Context, c *PlatformClient) error {
			return c.RecordImagePublish(ctx, ImagePublishRecord{ImageRef: "registry.example/core/demo:v1", Mode: "push"})
		}),
		"CheckRegistryAdmin": {
			call: func(ctx context.Context, c *PlatformClient) error { return c.CheckRegistryAdmin(ctx) },
			// The preflight succeeds on 405: the route exists but rejects GET.
			calls: []string{"GET /api/v1/registry/pull-credentials"}, okStatus: http.StatusMethodNotAllowed, single: true, statusOnly: true,
		},
		"WaitRegistryAdminReady": {
			call: func(ctx context.Context, c *PlatformClient) error {
				return c.WaitRegistryAdminReady(ctx, nil)
			},
			calls:    []string{"GET /api/v1/registry/pull-credentials", "GET /api/v1/registry/pull-credentials", "GET /api/v1/registry/pull-credentials"},
			okStatus: http.StatusMethodNotAllowed,
		},
		"CreateRegistryPullCredential": {
			call: func(ctx context.Context, c *PlatformClient) error {
				_, err := c.CreateRegistryPullCredential(ctx, registryauth.PullScope{Namespace: cliNS, Repositories: []string{"core/demo"}, Prefixes: []string{}})
				return err
			},
			calls: []string{"POST /api/v1/registry/pull-credentials"}, okStatus: http.StatusCreated, okBody: cliPullOK, single: true, statusOnly: true,
		},
		"DeactivateUser": one("POST /api/v1/users/user-1/deactivate", func(ctx context.Context, c *PlatformClient) error {
			_, err := c.DeactivateUser(ctx, "user-1")
			return err
		}),
		"ListRuntimeServers": get("/runtime/servers", func(ctx context.Context, c *PlatformClient) error {
			_, err := c.ListRuntimeServers(ctx, cliNS)
			return err
		}),
		"GetRuntimeServer": get("/runtime/servers/ns-1/demo", func(ctx context.Context, c *PlatformClient) error {
			_, err := c.GetRuntimeServer(ctx, cliNS, cliName)
			return err
		}),
		"ListRuntimeTools": get("/runtime/tools", func(ctx context.Context, c *PlatformClient) error {
			_, err := c.ListRuntimeTools(ctx, map[string]string{"namespace": cliNS, "server": cliName})
			return err
		}),
		"ApplyRuntimeServer": one("POST /api/v1/runtime/servers", func(ctx context.Context, c *PlatformClient) error {
			_, err := c.ApplyRuntimeServer(ctx, cliName, cliNS, spec)
			return err
		}),
		"ApplyRuntimeServerWithScope": one("POST /api/v1/runtime/servers", func(ctx context.Context, c *PlatformClient) error {
			_, err := c.ApplyRuntimeServerWithScope(ctx, cliName, cliNS, "tenant", spec)
			return err
		}),
		"ApplyRuntimeServerWithScopeUpdate": one("POST /api/v1/runtime/servers", func(ctx context.Context, c *PlatformClient) error {
			_, err := c.ApplyRuntimeServerWithScopeUpdate(ctx, cliName, cliNS, "tenant", spec, true)
			return err
		}),
		"DeleteRuntimeServer": one("DELETE /api/v1/runtime/servers/ns-1/demo", func(ctx context.Context, c *PlatformClient) error {
			return c.DeleteRuntimeServer(ctx, cliNS, cliName)
		}),
		"GetRuntimePolicy": get("/runtime/policy", func(ctx context.Context, c *PlatformClient) error {
			_, err := c.GetRuntimePolicy(ctx, cliNS, cliName)
			return err
		}),
		"ListTeams": get("/runtime/teams", func(ctx context.Context, c *PlatformClient) error {
			_, err := c.ListTeams(ctx)
			return err
		}),
		"GetTeam": get("/runtime/teams/team-1", func(ctx context.Context, c *PlatformClient) error {
			_, err := c.GetTeam(ctx, "team-1")
			return err
		}),
		"CreateTeam": one("POST /api/v1/runtime/teams", func(ctx context.Context, c *PlatformClient) error {
			_, err := c.CreateTeam(ctx, "team-1", "Team One")
			return err
		}),
		"CreateUser": one("POST /api/v1/users", func(ctx context.Context, c *PlatformClient) error {
			_, err := c.CreateUser(ctx, "a@example.com", "pw", "user")
			return err
		}),
		"DeleteTeam": {
			call:  func(ctx context.Context, c *PlatformClient) error { return c.DeleteTeam(ctx, "team-1") },
			calls: []string{"DELETE /api/v1/runtime/teams/team-1"}, okStatus: http.StatusNoContent, single: true,
		},
		"ListTeamMembers": get("/runtime/teams/team-1/members", func(ctx context.Context, c *PlatformClient) error {
			_, err := c.ListTeamMembers(ctx, "team-1")
			return err
		}),
		"CreateTeamUser": {
			call: func(ctx context.Context, c *PlatformClient) error {
				_, err := c.CreateTeamUser(ctx, "team-1", "a@example.com", "pw", "member")
				return err
			},
			calls: []string{"POST /api/v1/runtime/teams/team-1/users"}, okStatus: http.StatusCreated, single: true,
		},
		"UpsertTeamMember": one("PUT /api/v1/runtime/teams/team-1/members/user-1", func(ctx context.Context, c *PlatformClient) error {
			_, err := c.UpsertTeamMember(ctx, "team-1", "user-1", "member")
			return err
		}),
		"DeleteTeamMember": one("DELETE /api/v1/runtime/teams/team-1/members/user-1", func(ctx context.Context, c *PlatformClient) error {
			return c.DeleteTeamMember(ctx, "team-1", "user-1")
		}),
		"ListNamespaces": get("/runtime/namespaces", func(ctx context.Context, c *PlatformClient) error {
			_, err := c.ListNamespaces(ctx)
			return err
		}),
	}
	return ops
}

// knownDrift lists client methods whose request is not (fully) described by the
// provider openapi.yaml files today: the route, a query parameter, a request
// property or the success status is missing from the document. Their method and
// path are still pinned by cliOperations; the document check is skipped until
// the provider publishes the operation. An entry whose method passes the strict
// check fails as stale, so the list can only shrink as the specs catch up.
const routeUndocumented = "route is served but no openapi.yaml documents it"

var knownDrift = map[string]string{
	// Route undocumented: grants and sessions (runtime-api).
	"ListGrants":              routeUndocumented,
	"GetGrant":                routeUndocumented,
	"DeleteGrant":             routeUndocumented,
	"PatchGrant":              routeUndocumented,
	"RevokeGrantSessions":     routeUndocumented,
	"ListSessions":            routeUndocumented,
	"GetSession":              routeUndocumented,
	"DeleteSession":           routeUndocumented,
	"PatchSession":            routeUndocumented,
	"ApplyAccessFromYAMLFile": routeUndocumented,
	// Route undocumented: adapter sessions (runtime-api).
	"PreflightAdapter":        routeUndocumented,
	"CreateAdapterSession":    routeUndocumented,
	"CleanupAdapterSession":   routeUndocumented,
	"IssueAdapterCertificate": routeUndocumented,
	// Route undocumented: servers and policy (runtime-api).
	"ApplyRuntimeServer":                routeUndocumented,
	"ApplyRuntimeServerWithScope":       routeUndocumented,
	"ApplyRuntimeServerWithScopeUpdate": routeUndocumented,
	"DeleteRuntimeServer":               routeUndocumented,
	"GetRuntimeServer":                  routeUndocumented,
	"GetRuntimePolicy":                  routeUndocumented,
	// Route undocumented: teams, members and namespaces (runtime-api).
	"CreateTeam":       routeUndocumented,
	"GetTeam":          routeUndocumented,
	"ListTeams":        routeUndocumented,
	"ListTeamMembers":  routeUndocumented,
	"UpsertTeamMember": routeUndocumented,
	"DeleteTeamMember": routeUndocumented,
	"ListNamespaces":   routeUndocumented,
	// Route undocumented: registry image push (runtime-api).
	"PushRegistryImage": routeUndocumented,
	// Route undocumented: registry admin preflight (platform-api).
	"CheckRegistryAdmin":     routeUndocumented,
	"WaitRegistryAdminReady": routeUndocumented,
	"CreateTeamUser":         routeUndocumented,
	// Documented operation, but the client sends more than the document declares.
	"ListRuntimeServers":           "client sends a namespace filter that GET /runtime/servers does not declare",
	"ListRuntimeTools":             "client sends namespace and server filters that GET /runtime/tools does not declare",
	"CreateRegistryPullCredential": "client sends a prefixes property that the additionalProperties:false request schema rejects",
}

type cliSpecs []*openapi3.T

func loadCLISpecs(t *testing.T) cliSpecs {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller failed")
	}
	var out cliSpecs
	for _, svc := range []string{"platform-api", "runtime-api"} {
		data, err := os.ReadFile(filepath.Join(filepath.Dir(file), "..", "..", "..", "services", svc, "openapi.yaml"))
		if err != nil {
			t.Fatalf("read %s openapi.yaml: %v", svc, err)
		}
		doc, err := openapi.Load(data)
		if err != nil {
			t.Fatalf("load %s openapi.yaml: %v", svc, err)
		}
		out = append(out, doc)
	}
	return out
}

var pathParamRE = regexp.MustCompile(`\\\{[^}]+\\\}`)

// find matches a concrete request path to a documented operation, preferring
// literal templates over parameterised ones.
func (s cliSpecs) find(method, path string) (*openapi3.T, string, *openapi3.Operation) {
	var bestDoc *openapi3.T
	var bestTemplate string
	var bestOp *openapi3.Operation
	for _, doc := range s {
		for template, item := range doc.Paths.Map() {
			pattern := "^" + pathParamRE.ReplaceAllString(regexp.QuoteMeta(template), `[^/]+`) + "$"
			if !regexp.MustCompile(pattern).MatchString(path) {
				continue
			}
			op := item.GetOperation(method)
			if op == nil {
				continue
			}
			if bestOp == nil || strings.Count(template, "{") < strings.Count(bestTemplate, "{") {
				bestDoc, bestTemplate, bestOp = doc, template, op
			}
		}
	}
	return bestDoc, bestTemplate, bestOp
}

// cliRecorder is an httptest server that records every request and answers with
// the configured status and body.
type cliRecorder struct {
	mu     sync.Mutex
	calls  []cliCall
	status int
	body   string
	server *httptest.Server
}

func newCLIRecorder(t *testing.T) *cliRecorder {
	t.Helper()
	r := &cliRecorder{status: http.StatusOK, body: "{}"}
	r.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		raw, _ := io.ReadAll(req.Body)
		call := cliCall{Method: req.Method, Path: req.URL.Path, Query: req.URL.Query(), ContentType: req.Header.Get("content-type"), RawBody: raw}
		if strings.Contains(call.ContentType, "json") && len(raw) > 0 {
			if err := json.Unmarshal(raw, &call.Body); err != nil {
				t.Errorf("%s %s: request body is not JSON: %v", req.Method, req.URL.Path, err)
			}
		}
		r.mu.Lock()
		r.calls = append(r.calls, call)
		status, body := r.status, r.body
		r.mu.Unlock()
		if body != "" {
			w.Header().Set("content-type", "application/json")
		}
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(r.server.Close)
	return r
}

func (r *cliRecorder) reset(status int, body string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls, r.status, r.body = nil, status, body
}

func (r *cliRecorder) recorded() []cliCall {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]cliCall(nil), r.calls...)
}

func (r *cliRecorder) client() *PlatformClient {
	return &PlatformClient{baseURL: r.server.URL, token: "token-1", http: r.server.Client(), apiPrefix: cliAPIBase}
}

func shortenRegistryWait(t *testing.T) {
	t.Helper()
	oldInterval, oldTimeout := registryReadyInterval, registryReadyTimeout
	registryReadyInterval, registryReadyTimeout = time.Millisecond, 5*time.Second
	t.Cleanup(func() { registryReadyInterval, registryReadyTimeout = oldInterval, oldTimeout })
}

func exportedClientMethods() []string {
	typ := reflect.TypeOf(&PlatformClient{})
	names := make([]string, 0, typ.NumMethod())
	for i := 0; i < typ.NumMethod(); i++ {
		names = append(names, typ.Method(i).Name)
	}
	sort.Strings(names)
	return names
}

// TestCLIClientContractCoversEveryExportedMethod fails when a PlatformClient
// method is added without a contract entry (or an entry outlives its method),
// so a new undocumented call cannot ship unnoticed.
func TestCLIClientContractCoversEveryExportedMethod(t *testing.T) {
	isolatePlatformTestEnv(t)
	ops := cliOperations(t)
	registered := map[string]bool{}
	for name := range ops {
		registered[name] = true
	}
	for _, name := range exportedClientMethods() {
		if !registered[name] {
			t.Errorf("exported method %s has no contract entry: add it to cliOperations so its HTTP call is checked against openapi.yaml", name)
		}
		delete(registered, name)
	}
	for name := range registered {
		t.Errorf("contract entry %s does not match any exported PlatformClient method", name)
	}
}

// contractProblems matches every request a method sent against the documents.
func contractProblems(specs cliSpecs, calls []cliCall, status int) []string {
	var problems []string
	for _, c := range calls {
		doc, template, operation := specs.find(c.Method, c.Path)
		if operation == nil {
			problems = append(problems, fmt.Sprintf("%s %s is not documented by any openapi.yaml", c.Method, c.Path))
			continue
		}
		problems = append(problems, queryProblems(operation, c)...)
		problems = append(problems, bodyProblems(doc, operation, template, c)...)
		if operation.Responses.Status(status) == nil {
			problems = append(problems, fmt.Sprintf("%s %s: success status %d is not documented (%s)", c.Method, c.Path, status, template))
		}
	}
	return problems
}

// TestCLIClientCallsOnlyDocumentedOperations runs each method and matches every
// request it sends to a documented operation, query parameter and body schema.
func TestCLIClientCallsOnlyDocumentedOperations(t *testing.T) {
	isolatePlatformTestEnv(t)
	shortenRegistryWait(t)
	specs := loadCLISpecs(t)
	rec := newCLIRecorder(t)
	ops := cliOperations(t)
	names := make([]string, 0, len(ops))
	for name := range ops {
		names = append(names, name)
	}
	sort.Strings(names)

	for name := range knownDrift {
		if _, ok := ops[name]; !ok {
			t.Errorf("knownDrift entry %s does not match any client method", name)
		}
	}
	for _, name := range names {
		op := ops[name]
		t.Run(name, func(t *testing.T) {
			status := successStatus(t, specs, rec, op)
			body := op.okBody
			if body == "" {
				body = "{}"
			}
			rec.reset(status, body)
			if err := op.call(context.Background(), rec.client()); err != nil {
				t.Fatalf("%s returned an error on success status %d: %v", name, status, err)
			}
			got := rec.recorded()
			gotLines := []string{}
			for _, c := range got {
				gotLines = append(gotLines, c.Method+" "+c.Path)
			}
			want := append([]string{}, op.calls...)
			if !reflect.DeepEqual(gotLines, want) {
				t.Fatalf("%s sent %v, want %v", name, gotLines, want)
			}
			problems := contractProblems(specs, got, status)
			reason, drift := knownDrift[name]
			switch {
			case len(problems) > 0 && !drift:
				t.Fatalf("%s breaks the documented contract:\n  %s", name, strings.Join(problems, "\n  "))
			case len(problems) == 0 && drift:
				t.Fatalf("knownDrift entry %s is stale (%s): the operation is documented now, delete the entry", name, reason)
			case drift:
				t.Logf("known drift (%s): %s", reason, strings.Join(problems, "; "))
			}
		})
	}
}

// successStatus picks the status the method is driven with: the one the
// operation pins, else the lowest documented 2xx for the request it sends.
func successStatus(t *testing.T, specs cliSpecs, rec *cliRecorder, op cliOperation) int {
	t.Helper()
	if op.okStatus != 0 {
		return op.okStatus
	}
	if len(op.calls) == 0 {
		return http.StatusOK
	}
	rec.reset(http.StatusOK, "{}")
	_ = op.call(context.Background(), rec.client())
	calls := rec.recorded()
	if len(calls) == 0 {
		return http.StatusOK
	}
	_, _, operation := specs.find(calls[0].Method, calls[0].Path)
	if operation == nil {
		return http.StatusOK
	}
	best := 0
	for code := range operation.Responses.Map() {
		if n, err := strconv.Atoi(code); err == nil && n >= 200 && n < 300 && (best == 0 || n < best) {
			best = n
		}
	}
	if best == 0 {
		return http.StatusOK
	}
	return best
}

func queryProblems(operation *openapi3.Operation, c cliCall) []string {
	declared := map[string]bool{}
	for _, p := range operation.Parameters {
		if p.Value != nil && p.Value.In == "query" {
			declared[p.Value.Name] = true
		}
	}
	var problems []string
	for key := range c.Query {
		if !declared[key] {
			problems = append(problems, fmt.Sprintf("%s %s sends undeclared query parameter %q", c.Method, c.Path, key))
		}
	}
	return problems
}

func bodyProblems(_ *openapi3.T, operation *openapi3.Operation, template string, c cliCall) []string {
	if c.Body == nil {
		return nil
	}
	if operation.RequestBody == nil || operation.RequestBody.Value == nil {
		return []string{fmt.Sprintf("%s %s sends a JSON body but the operation documents none", c.Method, c.Path)}
	}
	media := operation.RequestBody.Value.Content.Get("application/json")
	if media == nil || media.Schema == nil {
		return []string{fmt.Sprintf("%s %s sends JSON but documents no application/json request schema", c.Method, c.Path)}
	}
	if err := media.Schema.Value.VisitJSON(c.Body); err != nil {
		first, _, _ := strings.Cut(err.Error(), "\n")
		return []string{fmt.Sprintf("%s %s body does not match request schema of %s: %s", c.Method, c.Path, template, first)}
	}
	return nil
}

// TestCLIClientDecodesDocumentedErrorStatuses re-drives every single-request
// method with each documented 4xx/5xx status and requires an error that names
// the status (and the server message where the client surfaces it).
func TestCLIClientDecodesDocumentedErrorStatuses(t *testing.T) {
	isolatePlatformTestEnv(t)
	specs := loadCLISpecs(t)
	rec := newCLIRecorder(t)
	ops := cliOperations(t)
	names := make([]string, 0, len(ops))
	for name, op := range ops {
		if op.single {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	checked := 0
	for _, name := range names {
		op := ops[name]
		rec.reset(http.StatusOK, "{}")
		// Learn the concrete request once, then look up its documented statuses.
		okStatus := op.okStatus
		if okStatus == 0 {
			okStatus = http.StatusOK
		}
		body := op.okBody
		if body == "" {
			body = "{}"
		}
		rec.reset(okStatus, body)
		_ = op.call(context.Background(), rec.client())
		calls := rec.recorded()
		if len(calls) != 1 {
			t.Fatalf("%s: single-request method made %d requests", name, len(calls))
		}
		_, _, operation := specs.find(calls[0].Method, calls[0].Path)
		if operation == nil {
			continue // undocumented: nothing to decode against
		}
		var statuses []int
		for code := range operation.Responses.Map() {
			n, err := strconv.Atoi(code)
			if err == nil && n >= 400 && n < 600 {
				statuses = append(statuses, n)
			}
		}
		sort.Ints(statuses)
		for _, status := range statuses {
			t.Run(fmt.Sprintf("%s/%d", name, status), func(t *testing.T) {
				// 3xx-style and 405 preflight semantics do not apply to 4xx/5xx here.
				rec.reset(status, fmt.Sprintf(`{"error":"boom-%d"}`, status))
				err := op.call(context.Background(), rec.client())
				if err == nil {
					t.Fatalf("documented status %d returned no error", status)
				}
				if !strings.Contains(err.Error(), strconv.Itoa(status)) {
					t.Errorf("error for documented %d does not name the status: %v", status, err)
				}
				if !op.statusOnly && !strings.Contains(err.Error(), fmt.Sprintf("boom-%d", status)) {
					t.Errorf("error for documented %d dropped the server message: %v", status, err)
				}
			})
			checked++
		}
	}
	if checked == 0 {
		t.Fatal("no documented error status was exercised")
	}
}
