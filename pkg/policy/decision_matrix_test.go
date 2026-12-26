package policy

import (
	"net/http"
	"testing"
	"time"
)

// The matrix below encodes the allow and deny scenarios the QA E2E grant
// fixtures exercise (grants, trust levels, tool allow and deny lists, scopes
// and required sessions) and drives them through the entry points the gateway
// calls: Compile followed by Authorize, with the session binding delivered
// either on the request (platform-synchronized store, what the gateway does) or
// embedded in the document. rpc_inspection_failed is decided in the gateway
// module before Authorize runs, so it is not part of this matrix.

var matrixNow = time.Date(2026, 10, 17, 12, 0, 0, 0, time.UTC)

type matrixRow struct {
	name string
	// grants replaces the default fixture grants when non-nil.
	grants []Grant
	// sessionRequired defaults to true; noSession switches it off.
	noSession bool
	mode      string
	identity  Identity
	tool      ToolName
	method    string
	// binding is the stored session the platform would resolve for the caller.
	binding *Binding

	wantAllowed  bool
	wantStatus   int
	wantReason   string
	wantGrant    string
	wantEffTrust string
}

func matrixTools() []Tool {
	return []Tool{
		{Name: "read_tool", RequiredTrust: "low", SideEffect: "read"},
		{Name: "write_tool", RequiredTrust: "medium", SideEffect: "write"},
		{Name: "admin_tool", RequiredTrust: "high", SideEffect: "destructive"},
	}
}

func matrixGrant(mutate func(*Grant)) Grant {
	g := Grant{Name: "agent-grant", Namespace: "team-a", AgentID: "agent-1", MaxTrust: "medium", AllowedSideEffects: []string{"read", "write"}}
	if mutate != nil {
		mutate(&g)
	}
	return g
}

func matrixBinding(mutate func(*Binding)) *Binding {
	b := &Binding{Name: "sess-1", Namespace: "team-a", AgentID: "agent-1", ConsentedTrust: "high"}
	if mutate != nil {
		mutate(b)
	}
	return b
}

func agentIdentity(session SessionID) Identity {
	return Identity{AgentID: "agent-1", SessionID: session}
}

func matrixRows() []matrixRow {
	future := matrixNow.Add(time.Hour).Format(time.RFC3339)
	past := matrixNow.Add(-time.Hour).Format(time.RFC3339)
	return []matrixRow{
		// Identity and session gates.
		{name: "allowed read with live session", identity: agentIdentity("sess-1"), tool: "read_tool", binding: matrixBinding(nil), wantAllowed: true, wantStatus: 200, wantReason: "allowed", wantGrant: "agent-grant", wantEffTrust: "medium"},
		{name: "missing_identity", identity: Identity{SessionID: "sess-1"}, tool: "read_tool", binding: matrixBinding(nil), wantStatus: 401, wantReason: "missing_identity"},
		{name: "missing_session", identity: agentIdentity(""), tool: "read_tool", wantStatus: 401, wantReason: "missing_session"},
		{name: "session_not_found", identity: agentIdentity("sess-unknown"), tool: "read_tool", wantStatus: 401, wantReason: "session_not_found"},
		{name: "session_not_found for another agent's session", identity: Identity{AgentID: "agent-2", SessionID: "sess-1"}, tool: "read_tool", binding: matrixBinding(nil), wantStatus: 401, wantReason: "session_not_found"},
		{name: "session_revoked", identity: agentIdentity("sess-1"), tool: "read_tool", binding: matrixBinding(func(b *Binding) { b.Revoked = true }), wantStatus: 401, wantReason: "session_revoked"},
		{name: "session_expired", identity: agentIdentity("sess-1"), tool: "read_tool", binding: matrixBinding(func(b *Binding) { b.ExpiresAt = past }), wantStatus: 401, wantReason: "session_expired"},
		{name: "session not yet expired is allowed", identity: agentIdentity("sess-1"), tool: "read_tool", binding: matrixBinding(func(b *Binding) { b.ExpiresAt = future }), wantAllowed: true, wantStatus: 200, wantReason: "allowed"},
		{name: "sessions optional: no session id still allowed", noSession: true, identity: agentIdentity(""), tool: "read_tool", wantAllowed: true, wantStatus: 200, wantReason: "allowed"},
		{name: "sessions optional: missing identity still denied", noSession: true, identity: Identity{}, tool: "read_tool", wantStatus: 401, wantReason: "missing_identity"},
		{name: "observe mode allows without identity", mode: "observe", identity: Identity{}, tool: "admin_tool", wantAllowed: true, wantStatus: 200, wantReason: "allowed"},

		// Trust levels.
		{name: "trust_too_low: grant max below tool requirement", identity: agentIdentity("sess-1"), tool: "admin_tool",
			grants:  []Grant{matrixGrant(func(g *Grant) { g.AllowedSideEffects = []string{"read", "write", "destructive"} })},
			binding: matrixBinding(nil), wantStatus: 403, wantReason: "trust_too_low", wantEffTrust: "medium"},
		{name: "trust_too_low: session consent below tool requirement", identity: agentIdentity("sess-1"), tool: "write_tool",
			binding: matrixBinding(func(b *Binding) { b.ConsentedTrust = "low" }), wantStatus: 403, wantReason: "trust_too_low", wantEffTrust: "low"},
		{name: "trust exactly meets requirement", identity: agentIdentity("sess-1"), tool: "write_tool",
			binding: matrixBinding(func(b *Binding) { b.ConsentedTrust = "medium" }), wantAllowed: true, wantStatus: 200, wantReason: "allowed", wantEffTrust: "medium"},
		{name: "high grant and high consent reach high tool", identity: agentIdentity("sess-1"), tool: "admin_tool",
			grants:  []Grant{matrixGrant(func(g *Grant) { g.MaxTrust = "high"; g.AllowedSideEffects = []string{"destructive"} })},
			binding: matrixBinding(nil), wantAllowed: true, wantStatus: 200, wantReason: "allowed", wantEffTrust: "high"},
		{name: "per-rule required trust raises the bar", identity: agentIdentity("sess-1"), tool: "read_tool",
			grants: []Grant{matrixGrant(func(g *Grant) {
				g.ToolRules = []ToolAccess{{Name: "read_tool", Decision: "allow", RequiredTrust: "high"}}
			})},
			binding: matrixBinding(nil), wantStatus: 403, wantReason: "trust_too_low"},
		{name: "empty max_trust normalizes to low and allows a low tool", identity: agentIdentity("sess-1"), tool: "read_tool",
			grants:  []Grant{matrixGrant(func(g *Grant) { g.MaxTrust = "" })},
			binding: matrixBinding(nil), wantAllowed: true, wantStatus: 200, wantReason: "allowed"},

		// Tool allow and deny lists.
		{name: "tool_not_granted: allow-list excludes tool", identity: agentIdentity("sess-1"), tool: "write_tool",
			grants:  []Grant{matrixGrant(func(g *Grant) { g.ToolRules = []ToolAccess{{Name: "read_tool", Decision: "allow"}} })},
			binding: matrixBinding(nil), wantStatus: 403, wantReason: "tool_not_granted"},
		{name: "tool_not_granted: disabled grant grants nothing", identity: agentIdentity("sess-1"), tool: "read_tool",
			grants:  []Grant{matrixGrant(func(g *Grant) { g.Disabled = true })},
			binding: matrixBinding(nil), wantStatus: 403, wantReason: "tool_not_granted"},
		{name: "allow-list includes tool", identity: agentIdentity("sess-1"), tool: "read_tool",
			grants:  []Grant{matrixGrant(func(g *Grant) { g.ToolRules = []ToolAccess{{Name: "read_tool", Decision: "allow"}} })},
			binding: matrixBinding(nil), wantAllowed: true, wantStatus: 200, wantReason: "allowed", wantGrant: "agent-grant"},
		{name: "tool_denied: explicit deny rule", identity: agentIdentity("sess-1"), tool: "write_tool",
			grants:  []Grant{matrixGrant(func(g *Grant) { g.ToolRules = []ToolAccess{{Name: "write_tool", Decision: "deny"}} })},
			binding: matrixBinding(nil), wantStatus: 403, wantReason: "tool_denied", wantGrant: "agent-grant"},
		{name: "tool_denied: deny wins over a broader allow grant", identity: agentIdentity("sess-1"), tool: "write_tool",
			grants: []Grant{
				matrixGrant(func(g *Grant) { g.Name = "broad" }),
				matrixGrant(func(g *Grant) {
					g.Name = "deny-write"
					g.ToolRules = []ToolAccess{{Name: "write_tool", Decision: "deny"}}
				}),
			},
			binding: matrixBinding(nil), wantStatus: 403, wantReason: "tool_denied", wantGrant: "deny-write"},
		{name: "deny rule for another tool does not affect this one", identity: agentIdentity("sess-1"), tool: "read_tool",
			grants: []Grant{matrixGrant(func(g *Grant) {
				g.ToolRules = []ToolAccess{{Name: "write_tool", Decision: "deny"}, {Name: "read_tool", Decision: "allow"}}
			})},
			binding: matrixBinding(nil), wantAllowed: true, wantStatus: 200, wantReason: "allowed"},

		// Side effects, expiry and scopes.
		{name: "side_effect_not_allowed", identity: agentIdentity("sess-1"), tool: "write_tool",
			grants:  []Grant{matrixGrant(func(g *Grant) { g.AllowedSideEffects = []string{"read"} })},
			binding: matrixBinding(nil), wantStatus: 403, wantReason: "side_effect_not_allowed", wantGrant: "agent-grant"},
		{name: "tool_side_effect_unknown for undeclared tool", identity: agentIdentity("sess-1"), tool: "undeclared_tool",
			binding: matrixBinding(nil), wantStatus: 403, wantReason: "tool_side_effect_unknown"},
		{name: "grant_expired", identity: agentIdentity("sess-1"), tool: "read_tool",
			grants:  []Grant{matrixGrant(func(g *Grant) { g.ExpiresAt = past })},
			binding: matrixBinding(nil), wantStatus: 403, wantReason: "grant_expired"},
		{name: "unexpired grant allows", identity: agentIdentity("sess-1"), tool: "read_tool",
			grants:  []Grant{matrixGrant(func(g *Grant) { g.ExpiresAt = future })},
			binding: matrixBinding(nil), wantAllowed: true, wantStatus: 200, wantReason: "allowed"},
		{name: "no_matching_grant: different agent", identity: Identity{AgentID: "agent-2", SessionID: "sess-1"}, tool: "read_tool",
			binding: matrixBinding(func(b *Binding) { b.AgentID = "agent-2" }), wantStatus: 403, wantReason: "no_matching_grant"},
		{name: "team scope: member agent allowed", identity: Identity{AgentID: "agent-9", TeamID: "team-a", SessionID: "sess-1"}, tool: "read_tool",
			grants:  []Grant{matrixGrant(func(g *Grant) { g.AgentID = ""; g.TeamID = "team-a" })},
			binding: matrixBinding(func(b *Binding) { b.AgentID = "agent-9"; b.TeamID = "team-a" }), wantAllowed: true, wantStatus: 200, wantReason: "allowed"},
		{name: "team scope: other team gets no_matching_grant", identity: Identity{AgentID: "agent-9", TeamID: "team-b", SessionID: "sess-1"}, tool: "read_tool",
			grants:  []Grant{matrixGrant(func(g *Grant) { g.AgentID = ""; g.TeamID = "team-a" })},
			binding: matrixBinding(func(b *Binding) { b.AgentID = "agent-9"; b.TeamID = "team-b" }), wantStatus: 403, wantReason: "no_matching_grant"},
		{name: "human scope: human subject matches", identity: Identity{HumanID: "alice", AgentID: "agent-1", SessionID: "sess-1"}, tool: "read_tool",
			grants:  []Grant{matrixGrant(func(g *Grant) { g.AgentID = ""; g.HumanID = "alice" })},
			binding: matrixBinding(func(b *Binding) { b.HumanID = "alice" }), wantAllowed: true, wantStatus: 200, wantReason: "allowed"},
	}
}

func (row matrixRow) document(delivery string) *Document {
	grants := row.grants
	if grants == nil {
		grants = []Grant{matrixGrant(nil)}
	}
	doc := &Document{
		Policy:  &Config{Mode: "allow-list", DefaultDecision: "deny", PolicyVersion: "matrix-v1"},
		Session: &Session{Required: !row.noSession},
		Tools:   matrixTools(),
		Grants:  grants,
	}
	if row.mode != "" {
		doc.Policy.Mode = row.mode
	}
	if delivery == "platform" {
		doc.Session.Store = "platform"
	} else if row.binding != nil {
		doc.Sessions = []Binding{*row.binding}
	}
	return doc
}

func TestAuthorizeDecisionMatrix(t *testing.T) {
	t.Parallel()
	deliveries := []struct {
		name     string
		delivery string
		compile  bool
	}{
		{"platform-session-compiled", "platform", true},
		{"platform-session-linear", "platform", false},
		{"embedded-session-compiled", "embedded", true},
		{"embedded-session-linear", "embedded", false},
	}
	for _, row := range matrixRows() {
		row := row
		t.Run(row.name, func(t *testing.T) {
			t.Parallel()
			for _, d := range deliveries {
				d := d
				t.Run(d.name, func(t *testing.T) {
					t.Parallel()
					doc := row.document(d.delivery)
					if d.compile {
						compiled, err := Compile(doc)
						if err != nil {
							t.Fatalf("Compile: %v", err)
						}
						doc = compiled
					}
					method := row.method
					if method == "" {
						method = "tools/call"
					}
					request := Request{Identity: row.identity, RPCMethod: method, ToolName: row.tool}
					if d.delivery == "platform" && row.binding != nil {
						request.Session = row.binding
					}
					got := Authorize(doc, request, matrixNow)
					if got.Allowed != row.wantAllowed || got.Status != row.wantStatus || got.Reason != row.wantReason {
						t.Fatalf("Authorize = allowed=%v status=%d reason=%q, want allowed=%v status=%d reason=%q (full: %+v)",
							got.Allowed, got.Status, got.Reason, row.wantAllowed, row.wantStatus, row.wantReason, got)
					}
					if row.wantGrant != "" && got.MatchedGrant != row.wantGrant {
						t.Fatalf("MatchedGrant = %q, want %q", got.MatchedGrant, row.wantGrant)
					}
					if row.wantEffTrust != "" && got.EffectiveTrust != row.wantEffTrust {
						t.Fatalf("EffectiveTrust = %q, want %q", got.EffectiveTrust, row.wantEffTrust)
					}
					if got.PolicyVersion == "" {
						t.Fatalf("PolicyVersion empty in %+v", got)
					}
				})
			}
		})
	}
}

// Every reason code the QA deny-reason loop reaches through Authorize must have
// a row, so deleting a row cannot silently drop a reason from coverage.
func TestDecisionMatrixCoversEveryAuthorizeDenyReason(t *testing.T) {
	t.Parallel()
	covered := map[string]bool{}
	for _, row := range matrixRows() {
		if !row.wantAllowed {
			covered[row.wantReason] = true
		}
	}
	for _, reason := range []string{"missing_identity", "missing_session", "session_not_found", "session_revoked", "session_expired", "trust_too_low", "tool_not_granted", "tool_denied"} {
		if !covered[reason] {
			t.Errorf("no matrix row denies with %q", reason)
		}
	}
}

func TestAuthorizeDenyStatusCodes(t *testing.T) {
	t.Parallel()
	// Identity and session failures are 401; grant, trust and tool failures 403.
	for _, row := range matrixRows() {
		if row.wantAllowed {
			continue
		}
		want := http.StatusForbidden
		switch row.wantReason {
		case "missing_identity", "missing_session", "session_not_found", "session_revoked", "session_expired":
			want = http.StatusUnauthorized
		}
		if row.wantStatus != want {
			t.Errorf("row %q: reason %q expects status %d, row says %d", row.name, row.wantReason, want, row.wantStatus)
		}
	}
}
