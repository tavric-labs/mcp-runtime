package platformapi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"sync"
	"testing"

	"github.com/getkin/kin-openapi/openapi3"

	"mcp-runtime/pkg/apikit"
	"mcp-runtime/pkg/openapi"
	"mcp-runtime/pkg/sessionstate"
)

// The services share a network contract, not code: platform-api publishes
// openapi.yaml and this client may only call operations that document lists.
// A client call with no matching operation fails here, so the two services
// cannot drift apart without CI noticing. Independent response fixtures also
// check documented statuses, response schemas and decoded client values.

type recordedCall struct{ method, path string }

func loadPlatformAPISpec(t *testing.T) *openapi3.T {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller failed")
	}
	data, err := os.ReadFile(filepath.Join(filepath.Dir(file), "..", "..", "..", "platform-api", "openapi.yaml"))
	if err != nil {
		t.Fatalf("read platform-api openapi.yaml: %v", err)
	}
	doc, err := openapi.Load(data)
	if err != nil {
		t.Fatalf("load platform-api openapi.yaml: %v", err)
	}
	return doc
}

// documentedOperation matches a concrete client path to the provider operation.
func documentedOperation(doc *openapi3.T, method, path string) *openapi3.Operation {
	for template, item := range doc.Paths.Map() {
		pattern := "^" + regexp.MustCompile(`\\\{[^}]+\\\}`).ReplaceAllString(regexp.QuoteMeta(template), `[^/]+`) + "$"
		if !regexp.MustCompile(pattern).MatchString(path) {
			continue
		}
		if operation := item.GetOperation(method); operation != nil {
			return operation
		}
	}
	return nil
}

func TestClientCallsOnlyDocumentedPlatformAPIOperations(t *testing.T) {
	doc := loadPlatformAPISpec(t)

	var mu sync.Mutex
	var calls []recordedCall
	var current contractResponse
	var currentTest *testing.T
	fixtures := contractResponses()
	check := func(values ...any) { checkContractValues(currentTest, current, values...) }
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		calls = append(calls, recordedCall{r.Method, r.URL.Path})
		fixture, test := current, currentTest
		operation := documentedOperation(doc, r.Method, r.URL.Path)
		mu.Unlock()
		if operation == nil || operation.Responses.Status(fixture.status) == nil {
			test.Errorf("undocumented response: %s %s status %d", r.Method, r.URL.Path, fixture.status)
		} else if err := openapi.ValidateResponse(doc, r.Method, r.URL.Path, fixture.status, []byte(fixture.body), "application/json"); err != nil {
			test.Errorf("invalid response fixture: %v", err)
		}
		if fixture.body != "" {
			w.Header().Set("Content-Type", "application/json")
		}
		w.WriteHeader(fixture.status)
		_, _ = w.Write([]byte(fixture.body))
	}))
	defer server.Close()

	c := &Client{BaseURL: server.URL, Token: "internal-token"}
	ctx := context.Background()
	filter := sessionstate.Filter{GrantNamespace: "ns", GrantName: "grant"}

	// Every exported operation of the client appears here once. A new client
	// method that is not listed is caught by TestContractCoversEveryClientOperation.
	operations := map[string]func(){
		"ListTeams":                 func() { check(c.ListTeams(ctx)) },
		"GetTeamBySlug":             func() { check(c.GetTeamBySlug(ctx, "team")) },
		"CreateTeam":                func() { check(c.CreateTeam(ctx, "team", "Team", "user")) },
		"DeleteTeamBySlug":          func() { check(c.DeleteTeamBySlug(ctx, "team")) },
		"CreateAgent":               func() { check(c.CreateAgent(ctx, "team", "agent", "user")) },
		"ListAgents":                func() { check(c.ListAgents(ctx, "team", "", "", "", 10)) },
		"AgentCertificates":         func() { check(c.AgentCertificates(ctx, "agent", "human")) },
		"GetAgent":                  func() { check(c.GetAgent(ctx, "agent")) },
		"RenameAgent":               func() { check(c.RenameAgent(ctx, "agent", "renamed")) },
		"SetAgentStatus":            func() { check(c.SetAgentStatus(ctx, "agent", "inactive", "actor")) },
		"PrincipalForUserID":        func() { check(c.PrincipalForUserID(ctx, "user")) },
		"ListNamespaces":            func() { check(c.ListNamespaces(ctx)) },
		"GetNamespace":              func() { check(c.GetNamespace(ctx, "ns")) },
		"ListTeamMemberships":       func() { check(c.ListTeamMemberships(ctx, "team")) },
		"UpsertTeamMembership":      func() { check(c.UpsertTeamMembership(ctx, "team", "user", "member")) },
		"DeleteTeamMembership":      func() { check(c.DeleteTeamMembership(ctx, "team", "user")) },
		"CreatePasswordUser":        func() { check(c.CreatePasswordUser(ctx, "a@example.com", "pw", "user")) },
		"CreateTeamUser":            func() { check(c.CreateTeamUser(ctx, "team", "a@example.com", "pw", "member")) },
		"WriteAudit":                func() { c.WriteAudit(ctx, AuditEvent{Action: "a", Resource: "r", Status: "success"}) },
		"OperationsSnapshot":        func() { check(c.OperationsSnapshot(ctx, OperationsFilter{})) },
		"OverviewCounts":            func() { check(c.OverviewCounts(ctx)) },
		"PutSession":                func() { check(c.PutSession(ctx, sessionstate.Session{ID: "ns/s", Namespace: "ns"})) },
		"GetSession":                func() { check(c.GetSession(ctx, "ns", "s")) },
		"ListSessions":              func() { check(c.ListSessions(ctx, "ns")) },
		"ListSessionsFiltered":      func() { check(c.ListSessionsFiltered(ctx, filter)) },
		"SetSessionRevoked":         func() { check(c.SetSessionRevoked(ctx, "ns", "s", true, "cause")) },
		"RevokeSession":             func() { check(c.RevokeSession(ctx, "ns", "s", "cause")) },
		"DeleteSession":             func() { check(c.DeleteSession(ctx, "ns", "s")) },
		"CompleteSessionEnrollment": func() { check(c.CompleteSessionEnrollment(ctx, "ns", "s", "uid")) },
		"DeletePendingSession":      func() { check(c.DeletePendingSession(ctx, "ns", "s", "uid", "human")) },
		"DeleteSessionIfUID":        func() { check(c.DeleteSessionIfUID(ctx, "ns", "s", "uid")) },
		"RevokeSessions":            func() { check(c.RevokeSessions(ctx, filter, "cause")) },
		"ListTeamIntents":           func() { check(c.ListTeamIntents(ctx)) },
		"GetTeamIntent":             func() { check(c.GetTeamIntent(ctx, "team-1")) },
		"ClaimTeamIntentFence":      func() { check(c.ClaimTeamIntentFence(ctx, "team-1", "worker-1")) },
		"RecordTeamIntentReceipt": func() {
			check(c.RecordTeamIntentReceipt(ctx, "team-1", apikit.TeamIntentReceiptRequest{DesiredRevisionID: "rev-1", FenceEpoch: 1, Outcome: apikit.TeamIntentOutcomeApplied, WorkerID: "worker-1"}))
		},
		"ClaimTeamIntentObserverLease": func() { check(c.ClaimTeamIntentObserverLease(ctx, "default", "observer-1")) },
		"RecordTeamIntentObservation": func() {
			check(c.RecordTeamIntentObservation(ctx, "team-1", apikit.TeamIntentObservationRequest{ObserverID: "observer-1", ObserverEpoch: 1, Health: apikit.TeamIntentHealthReady}))
		},
		"ListGrantIntents":      func() { check(c.ListGrantIntents(ctx)) },
		"UpsertGrantIntent":     func() { check(c.UpsertGrantIntent(ctx, apikit.GrantIntentUpsertRequest{Namespace: "ns", Name: "g"})) },
		"GetGrantIntent":        func() { check(c.GetGrantIntent(ctx, "grant-1")) },
		"RevokeGrantIntent":     func() { check(c.RevokeGrantIntent(ctx, "grant-1", true)) },
		"ClaimGrantIntentFence": func() { check(c.ClaimGrantIntentFence(ctx, "grant-1", "w1")) },
		"RecordGrantIntentReceipt": func() {
			check(c.RecordGrantIntentReceipt(ctx, "grant-1", apikit.GrantIntentReceiptRequest{DesiredRevisionID: "r1", FenceEpoch: 1, Outcome: apikit.AccessIntentOutcomeApplied, WorkerID: "w1"}))
		},
		"RecordGrantIntentObservation": func() {
			check(c.RecordGrantIntentObservation(ctx, "grant-1", apikit.GrantIntentObservationRequest{ObserverID: "o1", ObserverEpoch: 1, Health: apikit.AccessIntentHealthReady, PropagationStatus: apikit.GrantPropagationVerified}))
		},
		"ListEnrollmentIntents": func() { check(c.ListEnrollmentIntents(ctx)) },
		"CreateEnrollmentIntent": func() {
			check(c.CreateEnrollmentIntent(ctx, apikit.EnrollmentIntentCreateRequest{SessionUID: "s1", ServerUID: "u1", Namespace: "ns", SessionName: "sn", CSRSHA256: "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"}))
		},
		"GetEnrollmentIntent":        func() { check(c.GetEnrollmentIntent(ctx, "op-1")) },
		"ClaimEnrollmentIntentFence": func() { check(c.ClaimEnrollmentIntentFence(ctx, "op-1", "w1")) },
		"RecordEnrollmentIntentReceipt": func() {
			check(c.RecordEnrollmentIntentReceipt(ctx, "op-1", apikit.EnrollmentIntentReceiptRequest{DesiredRevisionID: "r1", FenceEpoch: 1, Outcome: apikit.AccessIntentOutcomeApplied, WorkerID: "w1"}))
		},
		"ActivateEnrollmentIntent": func() {
			check(c.ActivateEnrollmentIntent(ctx, "op-1", apikit.EnrollmentIntentActivateRequest{DesiredRevisionID: "r1", FenceEpoch: 1, WorkerID: "w1"}))
		},
		"GetAgentCleanupIntent":        func() { check(c.GetAgentCleanupIntent(ctx, "agt-1")) },
		"ClaimAgentCleanupIntentFence": func() { check(c.ClaimAgentCleanupIntentFence(ctx, "agt-1", "w1")) },
		"RecordAgentCleanupIntentReceipt": func() {
			check(c.RecordAgentCleanupIntentReceipt(ctx, "agt-1", apikit.AgentCleanupReceiptRequest{DesiredRevisionID: "r1", FenceEpoch: 1, Outcome: apikit.AccessIntentOutcomeCleaned, WorkerID: "w1"}))
		},
		"ClaimAccessIntentObserverLease": func() { check(c.ClaimAccessIntentObserverLease(ctx, "default", "obs-1")) },

		"ClaimWorkloadObserverLease": func() { check(c.ClaimWorkloadObserverLease(ctx, "default", "obs-1")) },
		"ListServerIntents":          func() { check(c.ListServerIntents(ctx)) },
		"UpsertServerIntent": func() {
			check(c.UpsertServerIntent(ctx, apikit.ServerIntentUpsertRequest{ServerID: "srv-1", Namespace: "ns", Name: "app"}))
		},
		"GetServerIntent": func() { check(c.GetServerIntent(ctx, "srv-1")) },
		"RetireServerIntent": func() {
			check(c.RetireServerIntent(ctx, "srv-1", apikit.ServerIntentRetireRequest{TargetCRUID: "uid-1"}))
		},
		"ClaimServerIntentFence": func() { check(c.ClaimServerIntentFence(ctx, "srv-1", "w-1")) },
		"RecordServerRetirementCheckpoint": func() {
			check(c.RecordServerRetirementCheckpoint(ctx, "srv-1", apikit.ServerRetirementCheckpointRequest{DesiredRevisionID: "r1", FenceEpoch: 1, WorkerID: "w-1"}))
		},
		"RecordServerIntentReceipt": func() {
			check(c.RecordServerIntentReceipt(ctx, "srv-1", apikit.ServerIntentReceiptRequest{DesiredRevisionID: "r1", FenceEpoch: 1, Outcome: apikit.WorkloadIntentOutcomeApplied, WorkerID: "w-1"}))
		},
		"RecordServerIntentObservation": func() {
			check(c.RecordServerIntentObservation(ctx, "srv-1", apikit.ServerIntentObservationRequest{ObserverID: "obs-1", ObserverEpoch: 1, Health: apikit.WorkloadIntentHealthReady}))
		},
		"ListDeploymentIntents": func() { check(c.ListDeploymentIntents(ctx)) },
		"UpsertDeploymentIntent": func() {
			check(c.UpsertDeploymentIntent(ctx, apikit.DeploymentIntentUpsertRequest{DeploymentID: "dep-1", Namespace: "ns", Name: "app", Image: "img:v1"}))
		},
		"GetDeploymentIntent": func() { check(c.GetDeploymentIntent(ctx, "dep-1")) },
		"DeleteDeploymentIntent": func() {
			check(c.DeleteDeploymentIntent(ctx, "dep-1", apikit.DeploymentIntentDeleteRequest{TargetDeploymentUID: "uid-1"}))
		},
		"ClaimDeploymentIntentFence": func() { check(c.ClaimDeploymentIntentFence(ctx, "dep-1", "w-1")) },
		"RecordDeploymentIntentReceipt": func() {
			check(c.RecordDeploymentIntentReceipt(ctx, "dep-1", apikit.DeploymentIntentReceiptRequest{DesiredRevisionID: "r1", FenceEpoch: 1, Outcome: apikit.WorkloadIntentOutcomeApplied, WorkerID: "w-1"}))
		},
		"RecordDeploymentIntentObservation": func() {
			check(c.RecordDeploymentIntentObservation(ctx, "dep-1", apikit.DeploymentIntentObservationRequest{ObserverID: "obs-1", ObserverEpoch: 1, Health: apikit.WorkloadIntentHealthReady}))
		},
		"ListImagePublicationIntents": func() { check(c.ListImagePublicationIntents(ctx)) },
		"BeginImagePublication": func() {
			check(c.BeginImagePublication(ctx, apikit.ImagePublicationBeginRequest{PublicationID: "pub-1", Namespace: "ns", Registry: "r", Repository: "repo", Tag: "v1"}))
		},
		"GetImagePublicationIntent": func() { check(c.GetImagePublicationIntent(ctx, "pub-1")) },
		"FinalizeImagePublication": func() {
			check(c.FinalizeImagePublication(ctx, "pub-1", apikit.ImagePublicationFinalizeRequest{ArtifactRef: "finalized/pub-1/sha.tar", ArtifactSHA256: "abc", ArtifactSizeBytes: 10}))
		},
		"AbortImagePublication":      func() { check(c.AbortImagePublication(ctx, "pub-1", apikit.ImagePublicationAbortRequest{})) },
		"ClaimImagePublicationFence": func() { check(c.ClaimImagePublicationFence(ctx, "pub-1", "w-1")) },
		"RecordImagePublicationReceipt": func() {
			check(c.RecordImagePublicationReceipt(ctx, "pub-1", apikit.ImagePublicationReceiptRequest{DesiredRevisionID: "r1", FenceEpoch: 1, Outcome: apikit.WorkloadIntentOutcomeApplied, VerifiedDigest: "sha256:abc", WorkerID: "w-1"}))
		},
		"ListRestartOperationIntents": func() { check(c.ListRestartOperationIntents(ctx)) },
		"CreateRestartOperation": func() {
			check(c.CreateRestartOperation(ctx, apikit.RestartOperationCreateRequest{OperationID: "op-1", RequestedBy: "admin", TargetComponents: []string{"gateway"}}))
		},
		"GetRestartOperationIntent":  func() { check(c.GetRestartOperationIntent(ctx, "op-1")) },
		"ClaimRestartOperationFence": func() { check(c.ClaimRestartOperationFence(ctx, "op-1", "w-1")) },
		"RecordRestartComponentCheckpoint": func() {
			check(c.RecordRestartComponentCheckpoint(ctx, "op-1", apikit.RestartComponentCheckpointRequest{DesiredRevisionID: "r1", FenceEpoch: 1, WorkerID: "w-1", Checkpoint: apikit.ComponentRestartCheckpoint{Component: "gateway", Completed: true}}))
		},
		"RecordRestartOperationReceipt": func() {
			check(c.RecordRestartOperationReceipt(ctx, "op-1", apikit.RestartOperationReceiptRequest{DesiredRevisionID: "r1", FenceEpoch: 1, Outcome: apikit.WorkloadIntentOutcomeApplied, WorkerID: "w-1"}))
		},
	}

	names := make([]string, 0, len(operations))
	for name := range operations {
		names = append(names, name)
	}
	sort.Strings(names)

	for _, name := range names {
		t.Run(name, func(t *testing.T) {
			fixture, ok := fixtures[name]
			if !ok {
				t.Fatal("missing explicit response fixture")
			}
			mu.Lock()
			calls, current, currentTest = nil, fixture, t
			mu.Unlock()
			operations[name]()
			mu.Lock()
			got := append([]recordedCall(nil), calls...)
			mu.Unlock()
			if len(got) == 0 {
				t.Fatal("client operation made no request")
			}
			for _, call := range got {
				if !strings.HasPrefix(call.path, "/internal/") {
					t.Errorf("service calls must use /internal/: %s %s", call.method, call.path)
				}
			}
		})
	}
	for name := range fixtures {
		if _, ok := operations[name]; !ok {
			t.Errorf("response fixture %s has no client operation", name)
		}
	}
}

// TestContractCoversEveryClientOperation fails when someone adds an exported
// Client method without adding it to the contract test above.
func TestContractCoversEveryClientOperation(t *testing.T) {
	covered := map[string]bool{}
	for _, name := range strings.Fields(`ListTeams GetTeamBySlug CreateTeam DeleteTeamBySlug CreateAgent ListAgents
		AgentCertificates GetAgent RenameAgent SetAgentStatus PrincipalForUserID ListNamespaces GetNamespace
		ListTeamMemberships UpsertTeamMembership DeleteTeamMembership CreatePasswordUser CreateTeamUser WriteAudit
		OperationsSnapshot OverviewCounts PutSession GetSession ListSessions ListSessionsFiltered SetSessionRevoked
		RevokeSession DeleteSession CompleteSessionEnrollment DeletePendingSession DeleteSessionIfUID RevokeSessions
		ListTeamIntents GetTeamIntent ClaimTeamIntentFence RecordTeamIntentReceipt ClaimTeamIntentObserverLease
		RecordTeamIntentObservation
		ListGrantIntents UpsertGrantIntent GetGrantIntent RevokeGrantIntent ClaimGrantIntentFence RecordGrantIntentReceipt RecordGrantIntentObservation
		ListEnrollmentIntents CreateEnrollmentIntent GetEnrollmentIntent ClaimEnrollmentIntentFence RecordEnrollmentIntentReceipt ActivateEnrollmentIntent
		GetAgentCleanupIntent ClaimAgentCleanupIntentFence RecordAgentCleanupIntentReceipt ClaimAccessIntentObserverLease
		ClaimWorkloadObserverLease
		ListServerIntents UpsertServerIntent GetServerIntent RetireServerIntent ClaimServerIntentFence RecordServerRetirementCheckpoint RecordServerIntentReceipt RecordServerIntentObservation
		ListDeploymentIntents UpsertDeploymentIntent GetDeploymentIntent DeleteDeploymentIntent ClaimDeploymentIntentFence RecordDeploymentIntentReceipt RecordDeploymentIntentObservation
		ListImagePublicationIntents BeginImagePublication GetImagePublicationIntent FinalizeImagePublication AbortImagePublication ClaimImagePublicationFence RecordImagePublicationReceipt
		ListRestartOperationIntents CreateRestartOperation GetRestartOperationIntent ClaimRestartOperationFence RecordRestartComponentCheckpoint RecordRestartOperationReceipt
		Configured`) {
		covered[name] = true
	}
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	method := regexp.MustCompile(`(?m)^func \(c \*Client\) ([A-Z]\w*)\(`)
	for _, file := range files {
		if strings.HasSuffix(file, "_test.go") {
			continue
		}
		src, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		for _, match := range method.FindAllStringSubmatch(string(src), -1) {
			if !covered[match[1]] {
				t.Errorf("Client.%s is not covered by the contract test; add it to the operations table", match[1])
			}
		}
	}
}
