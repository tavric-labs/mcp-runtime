package runtimeapi

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/runtime"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	"mcp-runtime-api/internal/k8sstore"
	mcpaccess "mcp-runtime/pkg/access"
)

func TestValidateGrantRequestDefaultsAndNormalizes(t *testing.T) {
	req := &accessGrantRequest{
		Name: " grant-a ",
		ServerRef: mcpaccess.ServerReference{
			Name: " demo ",
		},
		Subject: mcpaccess.SubjectRef{
			HumanID: " user-1 ",
		},
		MaxTrust: mcpaccess.TrustLevel(" high "),
		AllowedSideEffects: []mcpaccess.ToolSideEffect{
			mcpaccess.ToolSideEffect(" read "),
			mcpaccess.ToolSideEffect("write"),
		},
		ToolRules: []mcpaccess.ToolRule{
			{Name: " aaa-ping ", Decision: mcpaccess.PolicyDecision(" allow ")},
		},
	}

	if err := validateGrantRequest(req); err != nil {
		t.Fatalf("validateGrantRequest returned error: %v", err)
	}
	if req.Name != "grant-a" {
		t.Fatalf("Name = %q, want grant-a", req.Name)
	}
	if req.Namespace != mcpaccess.DefaultMCPResourceNamespace {
		t.Fatalf("Namespace = %q, want mcp-servers-org", req.Namespace)
	}
	if req.PolicyVersion != "v1" {
		t.Fatalf("PolicyVersion = %q, want v1", req.PolicyVersion)
	}
	if req.ToolRules[0].Name != "aaa-ping" || req.ToolRules[0].Decision != "allow" {
		t.Fatalf("tool rule was not normalized: %#v", req.ToolRules[0])
	}
	if len(req.AllowedSideEffects) != 2 || req.AllowedSideEffects[0] != "read" || req.AllowedSideEffects[1] != "write" {
		t.Fatalf("allowed side effects were not normalized: %#v", req.AllowedSideEffects)
	}
}

func TestValidateGrantRequestRejectsInvalidToolRule(t *testing.T) {
	req := &accessGrantRequest{
		Name:               "grant-a",
		ServerRef:          mcpaccess.ServerReference{Name: "demo"},
		Subject:            mcpaccess.SubjectRef{HumanID: "user-1"},
		AllowedSideEffects: []mcpaccess.ToolSideEffect{"read"},
		ToolRules: []mcpaccess.ToolRule{
			{Name: "aaa-ping", Decision: mcpaccess.PolicyDecision("audit")},
		},
	}

	err := validateGrantRequest(req)
	if err == nil || !strings.Contains(err.Error(), "decision must be allow or deny") {
		t.Fatalf("validateGrantRequest error = %v, want invalid decision", err)
	}
}

func TestValidateGrantRequestRequiresAllowedSideEffect(t *testing.T) {
	req := &accessGrantRequest{
		Name:      "grant-a",
		ServerRef: mcpaccess.ServerReference{Name: "demo"},
		Subject:   mcpaccess.SubjectRef{HumanID: "user-1"},
	}

	err := validateGrantRequest(req)
	if err == nil || !strings.Contains(err.Error(), "at least one allowed side effect is required") {
		t.Fatalf("validateGrantRequest error = %v, want allowed side effect requirement", err)
	}
}

func TestValidateGrantRequestRejectsExpiredAtCreation(t *testing.T) {
	req := &accessGrantRequest{
		Name:               "grant-a",
		ServerRef:          mcpaccess.ServerReference{Name: "demo"},
		Subject:            mcpaccess.SubjectRef{TeamID: "team-acme"},
		AllowedSideEffects: []mcpaccess.ToolSideEffect{"read"},
		ExpiresAt:          &mcpaccess.Time{Time: time.Now().Add(-time.Second)},
	}
	if err := validateGrantRequest(req); err == nil || !strings.Contains(err.Error(), "expiresAt must be in the future") {
		t.Fatalf("validateGrantRequest error = %v, want expired grant rejection", err)
	}
}

func TestValidateGrantRequestRejectsInvalidAllowedSideEffect(t *testing.T) {
	req := &accessGrantRequest{
		Name:               "grant-a",
		ServerRef:          mcpaccess.ServerReference{Name: "demo"},
		Subject:            mcpaccess.SubjectRef{HumanID: "user-1"},
		AllowedSideEffects: []mcpaccess.ToolSideEffect{"read", "delete"},
	}

	err := validateGrantRequest(req)
	if err == nil || !strings.Contains(err.Error(), "allowedSideEffects[1] must be read, write, or destructive") {
		t.Fatalf("validateGrantRequest error = %v, want invalid side effect", err)
	}
}

func TestValidateSessionRequestRequiresSubject(t *testing.T) {
	req := &accessSessionRequest{
		Name:           "session-a",
		ServerRef:      mcpaccess.ServerReference{Name: "demo"},
		ConsentedTrust: mcpaccess.TrustLevel("low"),
	}

	err := validateSessionRequest(req)
	if err == nil || !strings.Contains(err.Error(), "one of subject.humanID, subject.agentID, or subject.teamID is required") {
		t.Fatalf("validateSessionRequest error = %v, want subject requirement", err)
	}
}

func TestAccessApplyRequestPointersDecodeOmittedState(t *testing.T) {
	var grant accessGrantRequest
	if err := json.Unmarshal([]byte(`{"disabled":false}`), &grant); err != nil {
		t.Fatalf("unmarshal grant: %v", err)
	}
	if grant.Disabled == nil || *grant.Disabled {
		t.Fatalf("disabled pointer = %#v, want explicit false", grant.Disabled)
	}

	var session accessSessionRequest
	if err := json.Unmarshal([]byte(`{}`), &session); err != nil {
		t.Fatalf("unmarshal session: %v", err)
	}
	if session.Revoked != nil {
		t.Fatalf("revoked pointer = %#v, want nil for omitted field", session.Revoked)
	}
}

func TestValidateGrantRequestRejectsInvalidName(t *testing.T) {
	cases := map[string]*accessGrantRequest{
		"underscore in name": {
			Name:      "grant_a",
			ServerRef: mcpaccess.ServerReference{Name: "demo"},
			Subject:   mcpaccess.SubjectRef{HumanID: "user-1"},
		},
		"uppercase serverRef.name": {
			Name:      "grant-a",
			ServerRef: mcpaccess.ServerReference{Name: "Demo"},
			Subject:   mcpaccess.SubjectRef{HumanID: "user-1"},
		},
		"invalid serverRef.namespace": {
			Name:      "grant-a",
			ServerRef: mcpaccess.ServerReference{Name: "demo", Namespace: "Bad_NS"},
			Subject:   mcpaccess.SubjectRef{HumanID: "user-1"},
		},
	}
	for label, req := range cases {
		t.Run(label, func(t *testing.T) {
			if err := validateGrantRequest(req); err == nil {
				t.Fatalf("expected validation error for %q", label)
			}
		})
	}
}

func TestValidateSessionRequestRejectsInvalidName(t *testing.T) {
	req := &accessSessionRequest{
		Name:           "Session-A",
		ServerRef:      mcpaccess.ServerReference{Name: "demo"},
		Subject:        mcpaccess.SubjectRef{HumanID: "user-1"},
		ConsentedTrust: mcpaccess.TrustLevel("low"),
	}
	if err := validateSessionRequest(req); err == nil {
		t.Fatal("expected validation error for uppercase session name")
	}
}

func TestRuntimeGrantApplyRejectsOversizedBody(t *testing.T) {
	server := &RuntimeServer{accessMgr: k8sstore.NewManager(dynamicfake.NewSimpleDynamicClient(runtime.NewScheme()), nil)}
	body := oversizedJSON(accessApplyMaxBytes + 1)
	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPost, "/api/runtime/grants", bytes.NewReader(body))
	server.Access().handleRuntimeGrantApply(recorder, request)
	if recorder.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("status = %d, want 413; body=%s", recorder.Code, recorder.Body.String())
	}
	if !strings.Contains(recorder.Body.String(), "exceeds") {
		t.Fatalf("body should mention size limit, got %q", recorder.Body.String())
	}
}

func TestRuntimeSessionApplyRejectsOversizedBody(t *testing.T) {
	server := &RuntimeServer{accessMgr: k8sstore.NewManager(dynamicfake.NewSimpleDynamicClient(runtime.NewScheme()), nil)}
	body := oversizedJSON(accessApplyMaxBytes + 1)
	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPost, "/api/runtime/sessions", bytes.NewReader(body))
	server.Access().handleRuntimeSessionApply(recorder, request)
	if recorder.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("status = %d, want 413; body=%s", recorder.Code, recorder.Body.String())
	}
}

// oversizedJSON returns a syntactically-valid JSON object whose serialized size
// exceeds approxBytes, so http.MaxBytesReader trips before json decoding fails
// on a structural error.
func oversizedJSON(approxBytes int) []byte {
	pad := strings.Repeat("x", approxBytes)
	return []byte(`{"name":"grant-a","note":"` + pad + `"}`)
}
