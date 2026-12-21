package platformapi

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"mcp-runtime/pkg/openapi"
)

type contractResponse struct {
	status int
	body   string
	// want is a JSON subset of the client's returned values, excluding error.
	want string
}

func TestContractRejectsResponseShapeDrift(t *testing.T) {
	doc := loadPlatformAPISpec(t)
	for name, body := range map[string]string{
		"missing required field": `{"teams":2,"users":3,"agents":4}`,
		"wrong field type":       `{"teams":"two","users":3,"agents":4,"active_sessions":5}`,
	} {
		t.Run(name, func(t *testing.T) {
			if err := openapi.ValidateResponse(doc, "GET", "/internal/operations/counts", 200, []byte(body), "application/json"); err == nil {
				t.Fatal("response shape drift was accepted")
			}
		})
	}
}

// Fixtures are intentionally independent of the Go response structs and the
// provider schema. Schema validation catches provider drift; checking decoded
// values catches lost fields and changed response envelopes in the client.
func contractResponses() map[string]contractResponse {
	fixtures := map[string]contractResponse{}
	add := func(names string, status int, body, want string) {
		for _, name := range strings.Fields(names) {
			fixtures[name] = contractResponse{status, body, want}
		}
	}
	const team = `{"id":"team-1","slug":"team","name":"Team","namespace":"ns"}`
	const agent = `{"id":"agent-1","team_id":"team-1","name":"agent","status":"active"}`
	const member = `{"team_id":"team-1","user_id":"user-1","role":"member"}`
	const user = `{"id":"user-1","email":"a@example.com","role":"user"}`
	const session = `{"id":"ns/s","namespace":"ns","server_namespace":"servers","server_name":"app","server_uid":"server-1","binding":{"name":"s","human_id":"user-1"},"created_at":"2026-12-21T00:00:00Z"}`
	add("ListTeams", 200, `{"teams":[`+team+`]}`, `[[{"id":"team-1","slug":"team"}]]`)
	add("GetTeamBySlug", 200, team, `[{"id":"team-1","namespace":"ns"},true]`)
	add("CreateTeam", 201, team, `[{"id":"team-1","namespace":"ns"}]`)
	add("CreateAgent", 201, agent, `[{"id":"agent-1","status":"active"}]`)
	add("GetAgent", 200, agent, `[{"id":"agent-1","team_id":"team-1"},true]`)
	add("RenameAgent SetAgentStatus", 200, agent, `[{"id":"agent-1","status":"active"}]`)
	add("ListAgents", 200, `{"agents":[`+agent+`],"next_cursor":"agent-2"}`, `[{"agents":[{"id":"agent-1"}],"next_cursor":"agent-2"}]`)
	add("AgentCertificates", 200, `{"recorded":2,"since":"2026-12-14T00:00:00Z","until":"2026-12-21T00:00:00Z","recent":[]}`, `[{"recorded":2,"since":"2026-12-14T00:00:00Z"}]`)
	add("PrincipalForUserID", 200, `{"principal":{"subject":"user-1","role":"admin"}}`, `[{"subject":"user-1","role":"admin"}]`)
	add("ListNamespaces", 200, `{"namespaces":[{"name":"ns"}]}`, `[[{"name":"ns"}]]`)
	add("GetNamespace", 200, `{"name":"ns"}`, `[{"name":"ns"},true]`)
	add("ListTeamMemberships", 200, `{"members":[`+member+`]}`, `[[{"team_id":"team-1","role":"member"}]]`)
	add("UpsertTeamMembership", 200, `{"membership":`+member+`}`, `[{"user_id":"user-1","role":"member"}]`)
	add("CreatePasswordUser", 201, `{"user":`+user+`}`, `[{"id":"user-1","email":"a@example.com"}]`)
	add("CreateTeamUser", 201, `{"user":`+user+`,"membership":`+member+`}`, `[{"id":"user-1"},{"user_id":"user-1","role":"member"}]`)
	add("DeleteTeamBySlug DeleteTeamMembership SetSessionRevoked RevokeSession DeleteSession CompleteSessionEnrollment DeletePendingSession DeleteSessionIfUID", 204, "", `[]`)
	add("WriteAudit", 202, "", "")
	add("OperationsSnapshot", 200, `{"users":[{"id":"user-1","email":"a@example.com"}],"audit_logs":[],"images":[]}`, `[{"users":[{"id":"user-1"}],"audit_logs":[],"images":[]}]`)
	add("OverviewCounts", 200, `{"teams":2,"users":3,"agents":4,"active_sessions":5}`, `[{"teams":2,"users":3,"agents":4,"active_sessions":5}]`)
	add("PutSession", 201, session, `[{"id":"ns/s","server_uid":"server-1","binding":{"human_id":"user-1"}}]`)
	add("GetSession", 200, session, `[{"id":"ns/s","server_uid":"server-1"},true]`)
	add("ListSessions ListSessionsFiltered", 200, `{"sessions":[`+session+`]}`, `[[{"id":"ns/s","binding":{"human_id":"user-1"}}]]`)
	add("RevokeSessions", 200, `{"count":2}`, `[2]`)
	add("ListTeamIntents", 200, `{"intents":[{"team_id":"team-1","namespace":"ns"}]}`, `[[{"team_id":"team-1","namespace":"ns"}]]`)
	add("GetTeamIntent", 200, `{"team_id":"team-1","namespace":"ns"}`, `[{"team_id":"team-1","namespace":"ns"},true]`)
	add("ListGrantIntents", 200, `{"grants":[{"grant_id":"grant-1","namespace":"ns"}]}`, `[[{"grant_id":"grant-1","namespace":"ns"}]]`)
	add("GetGrantIntent", 200, `{"grant_id":"grant-1","namespace":"ns"}`, `[{"grant_id":"grant-1"},true]`)
	add("UpsertGrantIntent", 201, `{"grant_id":"grant-1","namespace":"ns"}`, `[{"grant_id":"grant-1","namespace":"ns"}]`)
	add("RevokeGrantIntent", 200, `{"grant_id":"grant-1","namespace":"ns"}`, `[{"grant_id":"grant-1","namespace":"ns"}]`)
	add("ListEnrollmentIntents", 200, `{"enrollments":[{"operation_id":"op-1"}]}`, `[[{"operation_id":"op-1"}]]`)
	add("GetEnrollmentIntent", 200, `{"operation_id":"op-1"}`, `[{"operation_id":"op-1"},true]`)
	add("CreateEnrollmentIntent", 201, `{"operation_id":"op-1"}`, `[{"operation_id":"op-1"}]`)
	add("ActivateEnrollmentIntent", 200, `{"operation_id":"op-1"}`, `[{"operation_id":"op-1"}]`)
	add("GetAgentCleanupIntent", 200, `{"agent_id":"agent-1"}`, `[{"agent_id":"agent-1"},true]`)
	add("ClaimTeamIntentFence ClaimGrantIntentFence ClaimEnrollmentIntentFence ClaimAgentCleanupIntentFence ClaimServerIntentFence ClaimDeploymentIntentFence ClaimImagePublicationFence ClaimRestartOperationFence", 200, `{"fence_epoch":7,"intent":{"namespace":"ns","team_id":"team-1","grant_id":"grant-1","operation_id":"op-1","agent_id":"agent-1","server_id":"srv-1","deployment_id":"dep-1","publication_id":"pub-1"}}`, `[{"fence_epoch":7}]`)
	add("RecordTeamIntentReceipt RecordGrantIntentReceipt RecordEnrollmentIntentReceipt RecordAgentCleanupIntentReceipt RecordServerIntentReceipt RecordDeploymentIntentReceipt RecordImagePublicationReceipt RecordRestartOperationReceipt", 200, `{"fence_epoch":7,"worker_id":"worker-1","outcome":"Applied"}`, `[{"fence_epoch":7,"worker_id":"worker-1","outcome":"Applied"}]`)
	add("ClaimTeamIntentObserverLease ClaimAccessIntentObserverLease ClaimWorkloadObserverLease", 200, `{"cluster_key":"default","observer_id":"observer-1","observer_epoch":3}`, `[{"cluster_key":"default","observer_id":"observer-1","observer_epoch":3}]`)
	add("RecordTeamIntentObservation RecordGrantIntentObservation RecordServerIntentObservation RecordDeploymentIntentObservation", 200, `{"observer_id":"observer-1","observer_epoch":3,"health":"Ready"}`, `[{"observer_id":"observer-1","observer_epoch":3,"health":"Ready"}]`)
	add("ListServerIntents", 200, `{"intents":[{"server_id":"srv-1","namespace":"ns"}]}`, `[[{"server_id":"srv-1","namespace":"ns"}]]`)
	add("GetServerIntent", 200, `{"server_id":"srv-1","namespace":"ns"}`, `[{"server_id":"srv-1"},true]`)
	add("UpsertServerIntent", 202, `{"server_id":"srv-1","namespace":"ns"}`, `[{"server_id":"srv-1","namespace":"ns"}]`)
	add("RetireServerIntent", 202, `{"server_id":"srv-1","namespace":"ns"}`, `[{"server_id":"srv-1","namespace":"ns"}]`)
	add("ListDeploymentIntents", 200, `{"intents":[{"deployment_id":"dep-1","namespace":"ns"}]}`, `[[{"deployment_id":"dep-1","namespace":"ns"}]]`)
	add("GetDeploymentIntent", 200, `{"deployment_id":"dep-1","namespace":"ns"}`, `[{"deployment_id":"dep-1"},true]`)
	add("UpsertDeploymentIntent", 202, `{"deployment_id":"dep-1","namespace":"ns"}`, `[{"deployment_id":"dep-1","namespace":"ns"}]`)
	add("DeleteDeploymentIntent", 202, `{"deployment_id":"dep-1","namespace":"ns"}`, `[{"deployment_id":"dep-1","namespace":"ns"}]`)
	add("ListImagePublicationIntents", 200, `{"intents":[{"publication_id":"pub-1","namespace":"ns"}]}`, `[[{"publication_id":"pub-1","namespace":"ns"}]]`)
	add("GetImagePublicationIntent", 200, `{"publication_id":"pub-1","namespace":"ns"}`, `[{"publication_id":"pub-1"},true]`)
	add("BeginImagePublication", 201, `{"publication_id":"pub-1","namespace":"ns"}`, `[{"publication_id":"pub-1","namespace":"ns"}]`)
	add("FinalizeImagePublication", 202, `{"publication_id":"pub-1","namespace":"ns"}`, `[{"publication_id":"pub-1","namespace":"ns"}]`)
	add("ListRestartOperationIntents", 200, `{"intents":[{"operation_id":"op-1","status":"Queued"}]}`, `[[{"operation_id":"op-1","status":"Queued"}]]`)
	add("GetRestartOperationIntent", 200, `{"operation_id":"op-1","status":"Queued"}`, `[{"operation_id":"op-1","status":"Queued"},true]`)
	add("CreateRestartOperation", 201, `{"operation_id":"op-1","status":"Queued"}`, `[{"operation_id":"op-1","status":"Queued"}]`)
	add("RecordRestartComponentCheckpoint", 200, `{"operation_id":"op-1","status":"Queued"}`, `[{"operation_id":"op-1","status":"Queued"}]`)
	add("RecordServerRetirementCheckpoint", 200, `{"server_id":"srv-1","namespace":"ns"}`, `[{"server_id":"srv-1","namespace":"ns"}]`)
	add("AbortImagePublication", 200, `{"publication_id":"pub-1","namespace":"ns"}`, `[{"publication_id":"pub-1","namespace":"ns"}]`)
	return fixtures
}

func containsContractJSON(got, want any) bool {
	switch want := want.(type) {
	case map[string]any:
		object, ok := got.(map[string]any)
		if !ok {
			return false
		}
		for key, value := range want {
			actual, exists := object[key]
			if !exists || !containsContractJSON(actual, value) {
				return false
			}
		}
		return true
	case []any:
		array, ok := got.([]any)
		if !ok || len(array) != len(want) {
			return false
		}
		for i := range want {
			if !containsContractJSON(array[i], want[i]) {
				return false
			}
		}
		return true
	default:
		return reflect.DeepEqual(got, want)
	}
}

func checkContractValues(t *testing.T, fixture contractResponse, values ...any) {
	t.Helper()
	if len(values) == 0 {
		t.Fatal("client operation returned no values")
	}
	if err := values[len(values)-1]; err != nil {
		t.Fatalf("client operation failed: %v", err)
	}
	data, err := json.Marshal(values[:len(values)-1])
	if err != nil {
		t.Fatal(err)
	}
	var got, want any
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(fixture.want), &want); err != nil {
		t.Fatal(err)
	}
	if !containsContractJSON(got, want) {
		t.Fatalf("decoded values %s do not contain fixture expectations %s", data, fixture.want)
	}
}
