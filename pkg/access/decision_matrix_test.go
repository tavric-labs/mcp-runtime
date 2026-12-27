package access

import (
	"strings"
	"testing"
	"time"
)

// Accept/reject matrix for the grant and session apply inputs the QA fixtures
// submit: trust levels, side-effect allow lists, tool allow/deny rules, subject
// scopes, expiry and session consent. These inputs become the policy decisions
// pkg/policy evaluates, so a value accepted here must be one the evaluator
// understands and a value rejected here must never reach it.

func fixtureGrant(mutate func(*GrantApplyRequest)) GrantApplyRequest {
	g := GrantApplyRequest{
		Name:               "grant-a",
		ServerRef:          ServerReference{Name: "server-a"},
		Subject:            SubjectRef{AgentID: "agent-1"},
		MaxTrust:           TrustMedium,
		AllowedSideEffects: []ToolSideEffect{SideEffectRead},
		ToolRules:          []ToolRule{{Name: "ping", Decision: DecisionAllow}},
	}
	if mutate != nil {
		mutate(&g)
	}
	return g
}

func TestGrantApplyDecisionMatrix(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 10, 17, 12, 0, 0, 0, time.UTC)
	future := NewTime(now.Add(time.Hour))
	past := NewTime(now.Add(-time.Hour))
	monitor, enforce, shadow := GrantMode("monitor"), GrantMode("enforce"), GrantMode("shadow")
	rows := []struct {
		name    string
		mutate  func(*GrantApplyRequest)
		wantErr string // substring; empty means accepted
	}{
		{name: "agent scoped allow"},
		{name: "human scoped", mutate: func(g *GrantApplyRequest) { g.Subject = SubjectRef{HumanID: "alice"} }},
		{name: "team scoped", mutate: func(g *GrantApplyRequest) { g.Subject = SubjectRef{TeamID: "team-a"} }},
		{name: "no subject is rejected", mutate: func(g *GrantApplyRequest) { g.Subject = SubjectRef{} }, wantErr: "one of subject.humanID, subject.agentID, or subject.teamID is required"},
		{name: "team id with whitespace rejected", mutate: func(g *GrantApplyRequest) { g.Subject = SubjectRef{TeamID: "team a"} }, wantErr: "subject.teamID must not contain whitespace"},
		{name: "trust low", mutate: func(g *GrantApplyRequest) { g.MaxTrust = TrustLow }},
		{name: "trust high", mutate: func(g *GrantApplyRequest) { g.MaxTrust = TrustHigh }},
		{name: "trust padded is normalized", mutate: func(g *GrantApplyRequest) { g.MaxTrust = " high " }},
		{name: "trust unknown rejected", mutate: func(g *GrantApplyRequest) { g.MaxTrust = "root" }, wantErr: "maxTrust must be low, medium, or high"},
		{name: "side effects write and destructive", mutate: func(g *GrantApplyRequest) {
			g.AllowedSideEffects = []ToolSideEffect{SideEffectRead, SideEffectWrite, SideEffectDestructive}
		}},
		{name: "empty side effects rejected", mutate: func(g *GrantApplyRequest) { g.AllowedSideEffects = nil }, wantErr: "at least one allowed side effect is required"},
		{name: "unknown side effect rejected", mutate: func(g *GrantApplyRequest) { g.AllowedSideEffects = []ToolSideEffect{"erase"} }, wantErr: "must be read, write, or destructive"},
		{name: "duplicate side effect rejected", mutate: func(g *GrantApplyRequest) {
			g.AllowedSideEffects = []ToolSideEffect{SideEffectRead, SideEffectRead}
		}, wantErr: "is a duplicate"},
		{name: "tool deny rule accepted", mutate: func(g *GrantApplyRequest) { g.ToolRules = []ToolRule{{Name: "drop", Decision: DecisionDeny}} }},
		{name: "tool rule with required trust", mutate: func(g *GrantApplyRequest) {
			g.ToolRules = []ToolRule{{Name: "pay", Decision: DecisionAllow, RequiredTrust: TrustHigh}}
		}},
		{name: "tool rule unknown trust rejected", mutate: func(g *GrantApplyRequest) {
			g.ToolRules = []ToolRule{{Name: "pay", Decision: DecisionAllow, RequiredTrust: "root"}}
		}, wantErr: "requiredTrust must be low, medium, or high"},
		{name: "audit decision rejected at the API", mutate: func(g *GrantApplyRequest) { g.ToolRules = []ToolRule{{Name: "pay", Decision: DecisionAudit}} }, wantErr: "decision must be allow or deny"},
		{name: "blank tool name rejected", mutate: func(g *GrantApplyRequest) { g.ToolRules = []ToolRule{{Name: " ", Decision: DecisionAllow}} }, wantErr: "name is required"},
		{name: "future expiry accepted", mutate: func(g *GrantApplyRequest) { g.ExpiresAt = &future }},
		{name: "past expiry rejected", mutate: func(g *GrantApplyRequest) { g.ExpiresAt = &past }, wantErr: "expiresAt must be in the future"},
		{name: "expiry exactly now rejected", mutate: func(g *GrantApplyRequest) { n := NewTime(now); g.ExpiresAt = &n }, wantErr: "expiresAt must be in the future"},
		{name: "monitor mode accepted", mutate: func(g *GrantApplyRequest) { g.Mode = &monitor }},
		{name: "enforce mode accepted", mutate: func(g *GrantApplyRequest) { g.Mode = &enforce }},
		{name: "unknown mode rejected", mutate: func(g *GrantApplyRequest) { g.Mode = &shadow }, wantErr: "mode must be enforce or monitor"},
		{name: "missing server rejected", mutate: func(g *GrantApplyRequest) { g.ServerRef = ServerReference{} }, wantErr: "name"},
	}
	for _, row := range rows {
		row := row
		t.Run(row.name, func(t *testing.T) {
			t.Parallel()
			req := fixtureGrant(row.mutate)
			err := ValidateGrantApplyRequest(&req, now)
			if row.wantErr == "" {
				if err != nil {
					t.Fatalf("ValidateGrantApplyRequest() = %v, want accepted", err)
				}
				return
			}
			if err == nil {
				t.Fatalf("ValidateGrantApplyRequest() accepted, want error containing %q", row.wantErr)
			}
			if !strings.Contains(err.Error(), row.wantErr) {
				t.Fatalf("ValidateGrantApplyRequest() = %q, want substring %q", err, row.wantErr)
			}
		})
	}
}

func TestSessionApplyDecisionMatrix(t *testing.T) {
	t.Parallel()
	rows := []struct {
		name    string
		mutate  func(*SessionApplyRequest)
		wantErr string
	}{
		{name: "consent low", mutate: func(s *SessionApplyRequest) { s.ConsentedTrust = TrustLow }},
		{name: "consent high", mutate: func(s *SessionApplyRequest) { s.ConsentedTrust = TrustHigh }},
		{name: "consent padded is normalized", mutate: func(s *SessionApplyRequest) { s.ConsentedTrust = " medium " }},
		{name: "consent unset accepted", mutate: func(s *SessionApplyRequest) { s.ConsentedTrust = "" }},
		{name: "consent unknown rejected", mutate: func(s *SessionApplyRequest) { s.ConsentedTrust = "root" }, wantErr: "consentedTrust must be low, medium, or high"},
		{name: "session without subject rejected", mutate: func(s *SessionApplyRequest) { s.Subject = SubjectRef{} }, wantErr: "one of subject.humanID, subject.agentID, or subject.teamID is required"},
		{name: "session without server rejected", mutate: func(s *SessionApplyRequest) { s.ServerRef = ServerReference{} }, wantErr: "name"},
		{name: "past expiry still importable", mutate: func(s *SessionApplyRequest) { p := NewTime(time.Now().Add(-time.Hour)); s.ExpiresAt = &p }},
		{name: "revoked import accepted", mutate: func(s *SessionApplyRequest) { r := true; s.Revoked = &r }},
	}
	for _, row := range rows {
		row := row
		t.Run(row.name, func(t *testing.T) {
			t.Parallel()
			req := SessionApplyRequest{Name: "sess-1", ServerRef: ServerReference{Name: "server-a"}, Subject: SubjectRef{AgentID: "agent-1"}, ConsentedTrust: TrustMedium}
			row.mutate(&req)
			err := ValidateSessionApplyRequest(&req)
			if row.wantErr == "" {
				if err != nil {
					t.Fatalf("ValidateSessionApplyRequest() = %v, want accepted", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), row.wantErr) {
				t.Fatalf("ValidateSessionApplyRequest() = %v, want substring %q", err, row.wantErr)
			}
		})
	}
}
