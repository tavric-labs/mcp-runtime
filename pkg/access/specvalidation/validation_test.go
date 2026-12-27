package specvalidation_test

import (
	"reflect"
	"strings"
	"testing"
	"time"

	"mcp-runtime/pkg/access/specvalidation"
)

var b4Now = time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)

func b4Str(s string) *string { return &s }

func b4ValidGrant() specvalidation.Grant {
	return specvalidation.Grant{
		ServerName:         "srv",
		Subject:            specvalidation.Subject{HumanID: "h1"},
		Mode:               b4Str("enforce"),
		MaxTrust:           "medium",
		AllowedSideEffects: []string{"read"},
		ToolRules:          []specvalidation.ToolRule{{Name: "t", Decision: "allow", RequiredTrust: "low"}},
	}
}

func TestValidateGrant(t *testing.T) {
	past, future := b4Now.Add(-time.Second), b4Now.Add(time.Hour)
	cases := []struct {
		name     string
		boundary specvalidation.Boundary
		mutate   func(*specvalidation.Grant)
		want     []string // exact messages
	}{
		{"valid apply", specvalidation.Apply, func(*specvalidation.Grant) {}, nil},
		{"valid admission legacy empty effects", specvalidation.Admission, func(g *specvalidation.Grant) {
			g.AllowedSideEffects = nil
			g.Subject = specvalidation.Subject{}
			g.Mode = b4Str("")
		}, nil},
		{"missing server name", specvalidation.Apply, func(g *specvalidation.Grant) { g.ServerName = " " }, []string{"serverRef.name is required"}},
		{"apply missing subject", specvalidation.Apply, func(g *specvalidation.Grant) { g.Subject = specvalidation.Subject{} }, []string{"one of subject.humanID, subject.agentID, or subject.teamID is required"}},
		{"team id whitespace", specvalidation.Apply, func(g *specvalidation.Grant) { g.Subject.TeamID = "a b" }, []string{"subject.teamID must not contain whitespace"}},
		{"team id too long", specvalidation.Apply, func(g *specvalidation.Grant) { g.Subject.TeamID = strings.Repeat("a", 129) }, []string{"subject.teamID must be at most 128 characters"}},
		{"bad mode", specvalidation.Apply, func(g *specvalidation.Grant) { g.Mode = b4Str("off") }, []string{"mode must be enforce or monitor"}},
		{"apply bad max trust", specvalidation.Apply, func(g *specvalidation.Grant) { g.MaxTrust = "ultra" }, []string{"maxTrust must be low, medium, or high"}},
		{"expires equal now", specvalidation.Apply, func(g *specvalidation.Grant) { g.ExpiresAt = &b4Now }, []string{"expiresAt must be in the future"}},
		{"expires in past", specvalidation.Apply, func(g *specvalidation.Grant) { g.ExpiresAt = &past }, []string{"expiresAt must be in the future"}},
		{"expires in future", specvalidation.Apply, func(g *specvalidation.Grant) { g.ExpiresAt = &future }, nil},
		{"apply no side effects", specvalidation.Apply, func(g *specvalidation.Grant) { g.AllowedSideEffects = nil }, []string{"at least one allowed side effect is required"}},
		{"empty side effect", specvalidation.Apply, func(g *specvalidation.Grant) { g.AllowedSideEffects = []string{" "} }, []string{"allowedSideEffects[0] is required"}},
		{"invalid side effect", specvalidation.Apply, func(g *specvalidation.Grant) { g.AllowedSideEffects = []string{"nuke"} }, []string{"allowedSideEffects[0] must be read, write, or destructive"}},
		{"duplicate side effect", specvalidation.Apply, func(g *specvalidation.Grant) { g.AllowedSideEffects = []string{"read", "read"} }, []string{"allowedSideEffects[1] is a duplicate"}},
		{"tool rule without name", specvalidation.Apply, func(g *specvalidation.Grant) { g.ToolRules = []specvalidation.ToolRule{{Decision: "allow"}} }, []string{"toolRules[0].name is required"}},
		{"apply invalid decision and trust", specvalidation.Apply, func(g *specvalidation.Grant) {
			g.ToolRules = []specvalidation.ToolRule{{Name: "t", Decision: "maybe", RequiredTrust: "x"}}
		}, []string{"toolRules[0].decision must be allow or deny", "toolRules[0].requiredTrust must be low, medium, or high"}},
		{"admission missing decision", specvalidation.Admission, func(g *specvalidation.Grant) { g.ToolRules = []specvalidation.ToolRule{{Name: "t"}} }, []string{"toolRules[0].decision is required"}},
		{"admission duplicate tool name", specvalidation.Admission, func(g *specvalidation.Grant) {
			g.ToolRules = []specvalidation.ToolRule{{Name: "t", Decision: "allow"}, {Name: "t", Decision: "deny"}}
		}, []string{"toolRules[1].name is a duplicate"}},
		{"admission skips apply-only checks", specvalidation.Admission, func(g *specvalidation.Grant) { g.MaxTrust = "ultra"; g.ExpiresAt = &past }, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			g := b4ValidGrant()
			tc.mutate(&g)
			res := specvalidation.ValidateGrant(g, tc.boundary, b4Now)
			got := res.Messages()
			if len(tc.want) == 0 {
				if len(got) != 0 || res.FirstError() != nil || len(res.FieldErrors()) != 0 {
					t.Fatalf("expected no violations, got %v", got)
				}
				return
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("messages=%q want %q", got, tc.want)
			}
			if res.FirstError().Error() != tc.want[0] || len(res.FieldErrors()) != len(tc.want) {
				t.Fatalf("FirstError=%v fieldErrors=%d", res.FirstError(), len(res.FieldErrors()))
			}
		})
	}
}

func TestValidateGrantFieldPaths(t *testing.T) {
	g := b4ValidGrant()
	g.ServerName = ""
	g.AllowedSideEffects = []string{"read", "read"}
	res := specvalidation.ValidateGrant(g, specvalidation.Apply, b4Now)
	var fields []string
	for _, e := range res.FieldErrors() {
		fields = append(fields, e.Field+"|"+string(e.Type))
	}
	want := []string{"spec.serverRef.name|FieldValueRequired", "spec.allowedSideEffects[1]|FieldValueDuplicate"}
	if !reflect.DeepEqual(fields, want) {
		t.Fatalf("fields=%q want %q", fields, want)
	}
}

func TestValidateSession(t *testing.T) {
	cases := []struct {
		name     string
		boundary specvalidation.Boundary
		session  specvalidation.Session
		want     []string
	}{
		{"valid", specvalidation.Apply, specvalidation.Session{ServerName: "s", Subject: specvalidation.Subject{AgentID: "a"}, ConsentedTrust: "high"}, nil},
		{"missing server and subject", specvalidation.Apply, specvalidation.Session{}, []string{"serverRef.name is required", "one of subject.humanID, subject.agentID, or subject.teamID is required"}},
		{"apply bad consented trust", specvalidation.Apply, specvalidation.Session{ServerName: "s", Subject: specvalidation.Subject{HumanID: "h"}, ConsentedTrust: "max"}, []string{"consentedTrust must be low, medium, or high"}},
		{"admission ignores consented trust", specvalidation.Admission, specvalidation.Session{ServerName: "s", Subject: specvalidation.Subject{HumanID: "h"}, ConsentedTrust: "max"}, nil},
		{"admission secret ref incomplete", specvalidation.Admission, specvalidation.Session{ServerName: "s", Subject: specvalidation.Subject{HumanID: "h"}, UpstreamTokenSecretRef: &specvalidation.SecretKeyRef{}}, []string{"upstreamTokenSecretRef.name is required", "upstreamTokenSecretRef.key is required"}},
		{"apply ignores secret ref", specvalidation.Apply, specvalidation.Session{ServerName: "s", Subject: specvalidation.Subject{HumanID: "h"}, UpstreamTokenSecretRef: &specvalidation.SecretKeyRef{}}, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := specvalidation.ValidateSession(tc.session, tc.boundary).Messages()
			if len(got) != len(tc.want) || (len(got) > 0 && !reflect.DeepEqual(got, tc.want)) {
				t.Fatalf("messages=%q want %q", got, tc.want)
			}
		})
	}
}

func TestValidatePrimitiveRules(t *testing.T) {
	cases := []struct {
		name  string
		rules []specvalidation.PrimitiveRule
		want  []string
	}{
		{"valid", []specvalidation.PrimitiveRule{{Kind: "resource", Pattern: "docs/*", Decision: "allow"}}, nil},
		{"bad kind", []specvalidation.PrimitiveRule{{Kind: "tool", Pattern: "x", Decision: "allow"}}, []string{"primitiveRules[0].kind must be resource, prompt, or skill"}},
		{"missing pattern", []specvalidation.PrimitiveRule{{Kind: "prompt", Pattern: " ", Decision: "allow"}}, []string{"primitiveRules[0].pattern is required"}},
		{"inner wildcard", []specvalidation.PrimitiveRule{{Kind: "skill", Pattern: "a*b", Decision: "deny"}}, []string{"primitiveRules[0].pattern may use * only as a trailing wildcard"}},
		{"bad decision", []specvalidation.PrimitiveRule{{Kind: "skill", Pattern: "a", Decision: ""}}, []string{"primitiveRules[0].decision must be allow or deny"}},
		{"duplicate", []specvalidation.PrimitiveRule{{Kind: "skill", Pattern: "a", Decision: "allow"}, {Kind: "skill", Pattern: "a", Decision: "deny"}}, []string{"primitiveRules[1] is a duplicate"}},
		{"same pattern other kind is not duplicate", []specvalidation.PrimitiveRule{{Kind: "skill", Pattern: "a", Decision: "allow"}, {Kind: "prompt", Pattern: "a", Decision: "allow"}}, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := specvalidation.ValidatePrimitiveRules(tc.rules).Messages()
			if len(got) != len(tc.want) || (len(got) > 0 && !reflect.DeepEqual(got, tc.want)) {
				t.Fatalf("messages=%q want %q", got, tc.want)
			}
		})
	}
}

func TestSpecValidationPredicates(t *testing.T) {
	for _, v := range []string{"low", "medium", "high"} {
		if !specvalidation.ValidTrust(v) {
			t.Errorf("ValidTrust(%q)=false", v)
		}
	}
	for _, v := range []string{"", "LOW", "max"} {
		if specvalidation.ValidTrust(v) {
			t.Errorf("ValidTrust(%q)=true", v)
		}
	}
	for _, v := range []string{"read", "write", "destructive"} {
		if !specvalidation.ValidSideEffect(v) {
			t.Errorf("ValidSideEffect(%q)=false", v)
		}
	}
	if specvalidation.ValidSideEffect("") || specvalidation.ValidSideEffect("exec") {
		t.Error("invalid side effect accepted")
	}
	if !specvalidation.ValidDecision("allow") || !specvalidation.ValidDecision("deny") || specvalidation.ValidDecision("") || specvalidation.ValidDecision("Allow") {
		t.Error("ValidDecision boundaries wrong")
	}
	modes := []struct {
		name     string
		mode     *string
		boundary specvalidation.Boundary
		wantErr  bool
	}{
		{"nil", nil, specvalidation.Apply, false},
		{"empty admission", b4Str(""), specvalidation.Admission, false},
		{"empty apply", b4Str(""), specvalidation.Apply, true},
		{"enforce", b4Str("enforce"), specvalidation.Apply, false},
		{"monitor", b4Str("monitor"), specvalidation.Admission, false},
		{"other", b4Str("audit"), specvalidation.Admission, true},
	}
	for _, tc := range modes {
		t.Run("mode "+tc.name, func(t *testing.T) {
			if err := specvalidation.ModeError(tc.mode, tc.boundary); (err != nil) != tc.wantErr {
				t.Fatalf("err=%v wantErr=%v", err, tc.wantErr)
			}
		})
	}
}
