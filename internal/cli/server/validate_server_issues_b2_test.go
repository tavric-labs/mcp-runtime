package server

import (
	"strings"
	"testing"

	"mcp-runtime/internal/blueprint"
)

func TestValidateServerIssuesB2(t *testing.T) {
	ok := blueprint.ToolConfig{Name: "lookup", SideEffect: blueprint.ToolSideEffectRead}
	cases := []struct {
		name      string
		srv       blueprint.ServerMetadata
		wantFatal bool   // expected fatality of the single expected issue
		want      string // substring of the issue message; empty means no issues
	}{
		{name: "valid_server_has_no_issues", srv: blueprint.ServerMetadata{Name: "s", Tools: []blueprint.ToolConfig{ok}}},
		{name: "empty_name", srv: blueprint.ServerMetadata{Name: "  ", Tools: []blueprint.ToolConfig{ok}}, wantFatal: true, want: "empty name"},
		{name: "empty_tool_name", srv: blueprint.ServerMetadata{Name: "s", Tools: []blueprint.ToolConfig{{Name: " ", SideEffect: blueprint.ToolSideEffectRead}}}, wantFatal: true, want: "tool[0] has an empty name"},
		{name: "duplicate_tool_name", srv: blueprint.ServerMetadata{Name: "s", Tools: []blueprint.ToolConfig{ok, ok}}, wantFatal: true, want: `duplicate tool name "lookup" (entries 0 and 1)`},
		{name: "invalid_side_effect", srv: blueprint.ServerMetadata{Name: "s", Tools: []blueprint.ToolConfig{{Name: "t", SideEffect: "explode"}}}, wantFatal: true, want: `invalid sideEffect "explode"`},
		{name: "invalid_required_trust", srv: blueprint.ServerMetadata{Name: "s", Tools: []blueprint.ToolConfig{{Name: "t", SideEffect: blueprint.ToolSideEffectRead, RequiredTrust: "root"}}}, wantFatal: true, want: `invalid requiredTrust "root"`},
		{name: "declared_risk_below_computed_warns", srv: blueprint.ServerMetadata{Name: "s", Tools: []blueprint.ToolConfig{{Name: "t", SideEffect: blueprint.ToolSideEffectDestructive, RiskLevel: blueprint.ToolRiskLevelLow}}}, want: `declared riskLevel "low" is lower than computed risk "high"`},
		{name: "declared_medium_below_computed_high_warns", srv: blueprint.ServerMetadata{Name: "s", Tools: []blueprint.ToolConfig{{Name: "t", SideEffect: blueprint.ToolSideEffectRead, RequiredTrust: blueprint.TrustLevelHigh, RiskLevel: "medium"}}}, want: `declared riskLevel "medium" is lower than computed risk "high"`},
		{name: "declared_risk_at_computed_is_fine", srv: blueprint.ServerMetadata{Name: "s", Tools: []blueprint.ToolConfig{{Name: "t", SideEffect: blueprint.ToolSideEffectWrite, RiskLevel: "medium"}}}},
		{name: "declared_risk_above_computed_is_fine", srv: blueprint.ServerMetadata{Name: "s", Tools: []blueprint.ToolConfig{{Name: "t", SideEffect: blueprint.ToolSideEffectRead, RiskLevel: "high"}}}},
		{name: "no_tools_warns", srv: blueprint.ServerMetadata{Name: "s"}, want: "no tools defined"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			issues := validateServer(tc.srv)
			if tc.want == "" {
				if len(issues) != 0 {
					t.Fatalf("issues = %+v, want none", issues)
				}
				return
			}
			if len(issues) != 1 {
				t.Fatalf("issues = %+v, want exactly one", issues)
			}
			if issues[0].fatal != tc.wantFatal || !strings.Contains(issues[0].message, tc.want) {
				t.Fatalf("issue = %+v, want fatal=%v containing %q", issues[0], tc.wantFatal, tc.want)
			}
		})
	}
}
