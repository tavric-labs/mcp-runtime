package runtimeapi

import (
	"testing"

	"mcp-runtime-api/internal/k8sstore"
	mcpaccess "mcp-runtime/pkg/access"
)

func TestB8PrincipalCanReadGrantAndSessionSubject(t *testing.T) {
	const ns = "mcp-team-acme"
	ownerOfNS := []principalTeam{{ID: "team-acme", Namespace: ns, Role: teamRoleOwner}}
	memberOfNS := []principalTeam{{ID: "team-acme", Namespace: ns, Role: teamRoleMember}}
	ownerElsewhere := []principalTeam{{ID: "team-other", Namespace: "mcp-team-other", Role: teamRoleOwner}}

	cases := []struct {
		name        string
		p           principal
		subject     mcpaccess.SubjectRef
		wantGrant   bool
		wantSession bool
	}{
		{name: "admin sees any subject", p: principal{Role: roleAdmin, Subject: "admin"}, subject: mcpaccess.SubjectRef{HumanID: "someone-else"}, wantGrant: true, wantSession: true},
		{name: "owner of the namespace team sees other humans", p: principal{Role: roleUser, Subject: "owner", Teams: ownerOfNS}, subject: mcpaccess.SubjectRef{HumanID: "someone-else"}, wantGrant: true, wantSession: true},
		{name: "owner of a different namespace gets no namespace authority", p: principal{Role: roleUser, Subject: "owner", Teams: ownerElsewhere}, subject: mcpaccess.SubjectRef{HumanID: "someone-else"}},
		{name: "member does not see other humans", p: principal{Role: roleUser, Subject: "member", Teams: memberOfNS}, subject: mcpaccess.SubjectRef{HumanID: "someone-else"}},
		{name: "human sees own subject", p: principal{Role: roleUser, Subject: "u1"}, subject: mcpaccess.SubjectRef{HumanID: "u1"}, wantGrant: true, wantSession: true},
		{name: "human id is trimmed before comparison", p: principal{Role: roleUser, Subject: " u1 "}, subject: mcpaccess.SubjectRef{HumanID: "u1"}, wantGrant: true, wantSession: true},
		{name: "team member sees team-scoped grant but not team-scoped session", p: principal{Role: roleUser, Subject: "member", Teams: memberOfNS}, subject: mcpaccess.SubjectRef{TeamID: "team-acme"}, wantGrant: true},
		{name: "non-member is denied a team-scoped subject", p: principal{Role: roleUser, Subject: "outsider", Teams: ownerElsewhere}, subject: mcpaccess.SubjectRef{TeamID: "team-acme"}},
		{name: "human mismatch denies even for a team member of the subject team", p: principal{Role: roleUser, Subject: "member", Teams: memberOfNS}, subject: mcpaccess.SubjectRef{HumanID: "someone-else", TeamID: "team-acme"}},
		{name: "empty subject is denied", p: principal{Role: roleUser, Subject: "u1", Teams: memberOfNS}, subject: mcpaccess.SubjectRef{}},
		{name: "agent-only subject is denied", p: principal{Role: roleUser, Subject: "u1"}, subject: mcpaccess.SubjectRef{AgentID: "agent-1"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			grant := k8sstore.MCPAccessGrant{}
			grant.Namespace = ns
			grant.Spec.Subject = tc.subject
			if got := principalCanReadGrantSubject(tc.p, grant); got != tc.wantGrant {
				t.Fatalf("principalCanReadGrantSubject = %v, want %v", got, tc.wantGrant)
			}
			session := k8sstore.MCPAgentSession{}
			session.Namespace = ns
			session.Spec.Subject = tc.subject
			if got := principalCanReadSessionSubject(tc.p, session); got != tc.wantSession {
				t.Fatalf("principalCanReadSessionSubject = %v, want %v", got, tc.wantSession)
			}
		})
	}
}
