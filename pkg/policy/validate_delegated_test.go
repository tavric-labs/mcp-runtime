package policy

import (
	"strings"
	"testing"
	"time"
)

func b4Stamped(t *testing.T, mutate func(*Document)) *Document {
	t.Helper()
	doc := delegatedDoc(DelegatedToolRule{Name: "list_projects", Decision: "allow"})
	mutate(doc)
	if err := Stamp(doc, ""); err != nil {
		t.Fatalf("Stamp: %v", err)
	}
	return doc
}

func TestValidateDelegatedPolicy(t *testing.T) {
	cases := []struct {
		name    string
		mutate  func(*Document)
		wantSub string // empty means valid
	}{
		{"valid", func(*Document) {}, ""},
		{"no headers", func(d *Document) { d.Auth.Headers = nil }, "credential headers require"},
		{"bad presence", func(d *Document) { d.Auth.CredentialPresence = "sometimes" }, "policy:"},
		{"oauth field on header auth", func(d *Document) { d.Auth.IssuerURL = "https://issuer.example.com" }, "header auth cannot set OAuth fields"},
		{"trust domain on header auth", func(d *Document) { d.Auth.TrustDomain = "example.org" }, "header auth cannot set OAuth fields"},
		{"invalid auth mode", func(d *Document) { d.Auth.Mode = "basic" }, `invalid auth mode "basic"`},
		{"not allow-list", func(d *Document) { d.Policy.Mode = "observe" }, "header auth requires allow-list mode and default decision deny"},
		{"default allow", func(d *Document) { d.Policy.DefaultDecision = "allow" }, "header auth requires allow-list mode and default decision deny"},
		{"missing policy", func(d *Document) { d.Policy = nil }, "header auth requires allow-list mode"},
		{"grants present", func(d *Document) { d.Grants = []Grant{{Name: "g", HumanID: "h", MaxTrust: "low"}} }, "cannot use grants, sessions, or session identity"},
		{"session identity present", func(d *Document) { d.Session = &Session{} }, "cannot use grants, sessions, or session identity"},
		{"invalid max side effect", func(d *Document) { d.Policy.MaxSideEffect = "nuke" }, `invalid max_side_effect "nuke"`},
		{"rule without name", func(d *Document) { d.Policy.DelegatedToolRules = []DelegatedToolRule{{Name: " ", Decision: "allow"}} }, "delegated_tool_rules[0] name is required"},
		{"duplicate rule ignoring case", func(d *Document) {
			d.Policy.DelegatedToolRules = []DelegatedToolRule{{Name: "A", Decision: "allow"}, {Name: "a", Decision: "deny"}}
		}, `duplicate delegated tool rule "a"`},
		{"invalid rule decision", func(d *Document) { d.Policy.DelegatedToolRules = []DelegatedToolRule{{Name: "a", Decision: "maybe"}} }, `delegated tool rule "a" has invalid decision`},
		{"delegated rules without header auth", func(d *Document) { d.Auth = nil }, "delegated tool rules require header auth"},
		{"public paths with header auth", func(d *Document) {
			d.Auth.PublicPaths = []PublicPath{{PathPrefix: "/p/u/", MaxBodyBytes: 1, MaxDurationSeconds: 1}}
		}, "public_paths are not supported with header auth"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := Validate(b4Stamped(t, tc.mutate))
			if tc.wantSub == "" {
				if err != nil {
					t.Fatalf("Validate() = %v, want nil", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.wantSub) {
				t.Fatalf("Validate() = %v, want it to contain %q", err, tc.wantSub)
			}
		})
	}
}

func TestValidateRejectsMalformedGrantToolAndSessionEntries(t *testing.T) {
	baseGrant := func() Grant {
		return Grant{Name: "g", HumanID: "h", MaxTrust: "low", AllowedSideEffects: []string{"read"}}
	}
	cases := []struct {
		name    string
		mutate  func(*Document)
		wantSub string
	}{
		{"tool without name", func(d *Document) { d.Tools = []Tool{{Name: " "}} }, "tools[0] name is required"},
		{"duplicate tool", func(d *Document) { d.Tools = []Tool{{Name: "a"}, {Name: "a"}} }, `duplicate tool name "a"`},
		{"grant without name", func(d *Document) { g := baseGrant(); g.Name = ""; d.Grants = []Grant{g} }, "grants[0] name is required"},
		{"duplicate grant", func(d *Document) { d.Grants = []Grant{baseGrant(), baseGrant()} }, `duplicate grant name "g"`},
		{"grant tool rule without name", func(d *Document) {
			g := baseGrant()
			g.ToolRules = []ToolAccess{{Name: "", Decision: "allow"}}
			d.Grants = []Grant{g}
		}, "tool_rules[0] name is required"},
		{"grant duplicate tool rule", func(d *Document) {
			g := baseGrant()
			g.ToolRules = []ToolAccess{{Name: "t", Decision: "allow"}, {Name: "t", Decision: "deny"}}
			d.Grants = []Grant{g}
		}, `duplicate tool rule "t"`},
		{"primitive rule duplicate", func(d *Document) {
			g := baseGrant()
			g.PrimitiveRules = []PrimitiveRule{{Kind: PrimitiveSkill, Pattern: "a", Decision: "allow"}, {Kind: PrimitiveSkill, Pattern: "a", Decision: "allow"}}
			d.Grants = []Grant{g}
		}, "duplicate skill rule"},
		{"primitive rule missing pattern", func(d *Document) {
			g := baseGrant()
			g.PrimitiveRules = []PrimitiveRule{{Kind: PrimitiveSkill, Pattern: " ", Decision: "allow"}}
			d.Grants = []Grant{g}
		}, "pattern is required"},
		{"primitive inner wildcard", func(d *Document) {
			g := baseGrant()
			g.PrimitiveRules = []PrimitiveRule{{Kind: PrimitiveSkill, Pattern: "a*b", Decision: "allow"}}
			d.Grants = []Grant{g}
		}, "may use * only as a trailing wildcard"},
		{"session without name", func(d *Document) { d.Sessions = []Binding{{Name: ""}} }, "sessions[0] name is required"},
		{"duplicate session", func(d *Document) { d.Sessions = []Binding{{Name: "s"}, {Name: "s"}} }, `duplicate session name "s"`},
		{"session bad trust", func(d *Document) { d.Sessions = []Binding{{Name: "s", ConsentedTrust: "ultra"}} }, `invalid consented_trust "ultra"`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			doc := &Document{SchemaVersion: SchemaVersion, Server: Server{Name: "demo"}}
			tc.mutate(doc)
			if err := Stamp(doc, ""); err != nil {
				t.Fatalf("Stamp: %v", err)
			}
			err := Validate(doc)
			if err == nil || !strings.Contains(err.Error(), tc.wantSub) {
				t.Fatalf("Validate() = %v, want it to contain %q", err, tc.wantSub)
			}
		})
	}
}

func TestValidatePublicPathsExported(t *testing.T) {
	ok := PublicPath{PathPrefix: "/mcp/media/u/", MaxBodyBytes: 1, MaxDurationSeconds: 1}
	cases := []struct {
		name    string
		auth    *Auth
		wantSub string
	}{
		{"no paths", &Auth{}, ""},
		{"valid", &Auth{PublicPaths: []PublicPath{ok}}, ""},
		{"header auth", &Auth{Mode: " Header ", PublicPaths: []PublicPath{ok}}, "not supported with header auth"},
		{"traversal", &Auth{PublicPaths: []PublicPath{{PathPrefix: "/a/../b/", MaxBodyBytes: 1, MaxDurationSeconds: 1}}}, "must not contain empty"},
		{"fragment char", &Auth{PublicPaths: []PublicPath{{PathPrefix: "/a#b/", MaxBodyBytes: 1, MaxDurationSeconds: 1}}}, "plain path characters"},
		{"non-ascii", &Auth{PublicPaths: []PublicPath{{PathPrefix: "/é/", MaxBodyBytes: 1, MaxDurationSeconds: 1}}}, "plain path characters"},
		{"duplicate", &Auth{PublicPaths: []PublicPath{ok, ok}}, "duplicate public path"},
		{"nested overlap", &Auth{PublicPaths: []PublicPath{ok, {PathPrefix: "/mcp/", MaxBodyBytes: 1, MaxDurationSeconds: 1}}}, "overlap"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidatePublicPaths(tc.auth)
			if tc.wantSub == "" {
				if err != nil {
					t.Fatalf("err=%v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.wantSub) {
				t.Fatalf("err=%v want %q", err, tc.wantSub)
			}
		})
	}
}

func TestAuthorizeDelegatedMaxSideEffect(t *testing.T) {
	cases := []struct {
		name       string
		max        string
		tool       string
		wantReason string
		wantAllow  bool
	}{
		{"write over read cap", "read", "write_tool", "side_effect_not_allowed", false},
		{"destructive over write cap", "write", "destructive_tool", "side_effect_not_allowed", false},
		{"write within write cap", "write", "write_tool", "delegated_tool_allowed", true},
		{"read within destructive cap", "destructive", "read_tool", "delegated_tool_allowed", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			doc := delegatedDoc(
				DelegatedToolRule{Name: "read_tool", Decision: "allow"},
				DelegatedToolRule{Name: "write_tool", Decision: "allow"},
				DelegatedToolRule{Name: "destructive_tool", Decision: "allow"},
			)
			doc.Policy.MaxSideEffect = tc.max
			doc.Tools = []Tool{{Name: "read_tool", SideEffect: "read"}, {Name: "write_tool", SideEffect: "write"}, {Name: "destructive_tool", SideEffect: "destructive"}}
			if err := Stamp(doc, ""); err != nil {
				t.Fatal(err)
			}
			got := Authorize(doc, Request{RPCMethod: "tools/call", ToolName: ToolName(tc.tool)}, time.Time{})
			if got.Allowed != tc.wantAllow || got.Reason != tc.wantReason {
				t.Fatalf("decision=%+v", got)
			}
		})
	}
}
