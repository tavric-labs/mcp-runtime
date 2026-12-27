package v1alpha1

import (
	"fmt"
	"strings"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// b3HeaderServer is a minimal valid header-mode server with an allow-list/deny
// policy. Cases mutate it; the result is validated through ValidateCreate.
func b3HeaderServer(mutate func(*MCPServer)) *MCPServer {
	server := &MCPServer{
		ObjectMeta: metav1.ObjectMeta{Name: "hdr"},
		Spec: MCPServerSpec{
			Image:            "example.com/mcp-server",
			Port:             8088,
			PublicPathPrefix: "hdr",
			Auth:             &AuthConfig{Mode: "header", Headers: []string{"X-User"}},
			Policy:           &PolicyConfig{Mode: PolicyModeAllowList, DefaultDecision: PolicyDecisionDeny},
			Tools: []ToolConfig{
				{Name: "Read_File", RequiredTrust: TrustLevelLow, SideEffect: ToolSideEffectRead},
			},
		},
	}
	if mutate != nil {
		mutate(server)
	}
	return server
}

func TestMCPServerHeaderAuthValidation(t *testing.T) {
	cases := []struct {
		name    string
		mutate  func(*MCPServer)
		wantErr string // empty means the server must be admitted
	}{
		{name: "minimal header mode is admitted"},
		{name: "delegated rule matches declared tool case-insensitively", mutate: func(s *MCPServer) {
			s.Spec.Policy.DelegatedToolRules = []DelegatedToolRule{{Name: "read_file", Decision: PolicyDecisionAllow}}
		}},
		{name: "maxSideEffect read", mutate: func(s *MCPServer) { s.Spec.Policy.MaxSideEffect = ToolSideEffectRead }},
		{name: "maxSideEffect write", mutate: func(s *MCPServer) { s.Spec.Policy.MaxSideEffect = ToolSideEffectWrite }},
		{name: "maxSideEffect destructive", mutate: func(s *MCPServer) { s.Spec.Policy.MaxSideEffect = ToolSideEffectDestructive }},

		{name: "tokenHeader forbidden", wantErr: "header mode cannot set tokenHeader, issuerURL, audience, or scopes",
			mutate: func(s *MCPServer) { s.Spec.Auth.TokenHeader = "Authorization" }},
		{name: "issuerURL forbidden", wantErr: "header mode cannot set tokenHeader, issuerURL, audience, or scopes",
			mutate: func(s *MCPServer) { s.Spec.Auth.IssuerURL = "https://issuer.example.com" }},
		{name: "audience forbidden", wantErr: "header mode cannot set tokenHeader, issuerURL, audience, or scopes",
			mutate: func(s *MCPServer) { s.Spec.Auth.Audience = "https://mcp.example.com/hdr" }},
		{name: "scopes forbidden", wantErr: "header mode cannot set tokenHeader, issuerURL, audience, or scopes",
			mutate: func(s *MCPServer) { s.Spec.Auth.Scopes = []string{"mcp"} }},
		{name: "invalid header name", wantErr: "spec.auth.headers",
			mutate: func(s *MCPServer) { s.Spec.Auth.Headers = []string{"bad header"} }},
		{name: "no headers", wantErr: "credential headers require between 1 and 16 names",
			mutate: func(s *MCPServer) { s.Spec.Auth.Headers = nil }},
		{name: "invalid credentialPresence", wantErr: "spec.auth.credentialPresence: Invalid value: \"sometimes\": credentialPresence must be any or all",
			mutate: func(s *MCPServer) { s.Spec.Auth.CredentialPresence = "sometimes" }},
		{name: "credentialGateway bad validationPath", wantErr: "spec.auth.credentialGateway",
			mutate: func(s *MCPServer) {
				s.Spec.Auth.CredentialGateway = &CredentialGatewayConfig{ValidationPath: "no-slash"}
			}},
		{name: "credentialGateway unknown secretHeaders", wantErr: "is not one of auth.headers",
			mutate: func(s *MCPServer) {
				s.Spec.Auth.CredentialGateway = &CredentialGatewayConfig{ValidationPath: "/check", SecretHeaders: []string{"x-other"}}
			}},
		{name: "session cannot be required", wantErr: "header mode cannot require a Runtime session",
			mutate: func(s *MCPServer) { s.Spec.Session = &SessionConfig{Required: true} }},
		{name: "policy mode other than allow-list", wantErr: "header mode requires allow-list enforcement",
			mutate: func(s *MCPServer) { s.Spec.Policy.Mode = "observe" }},
		{name: "default decision other than deny", wantErr: "header mode requires default decision deny",
			mutate: func(s *MCPServer) { s.Spec.Policy.DefaultDecision = PolicyDecisionAllow }},
		{name: "delegated rule without name", wantErr: "spec.policy.delegatedToolRules[0].name: Required value: tool name is required",
			mutate: func(s *MCPServer) {
				s.Spec.Policy.DelegatedToolRules = []DelegatedToolRule{{Name: "  ", Decision: PolicyDecisionAllow}}
			}},
		{name: "delegated rule duplicate differing in case", wantErr: "spec.policy.delegatedToolRules[1].name: Duplicate value: \"READ_FILE\"",
			mutate: func(s *MCPServer) {
				s.Spec.Policy.DelegatedToolRules = []DelegatedToolRule{
					{Name: "read_file", Decision: PolicyDecisionAllow},
					{Name: "READ_FILE", Decision: PolicyDecisionDeny},
				}
			}},
		{name: "delegated rule decision invalid", wantErr: "decision must be allow or deny",
			mutate: func(s *MCPServer) {
				s.Spec.Policy.DelegatedToolRules = []DelegatedToolRule{{Name: "read_file", Decision: "maybe"}}
			}},
		{name: "delegated rule names no tool", wantErr: "delegated tool rule must name a tool with a declared side effect",
			mutate: func(s *MCPServer) {
				s.Spec.Policy.DelegatedToolRules = []DelegatedToolRule{{Name: "ghost", Decision: PolicyDecisionAllow}}
			}},
		{name: "delegated rule names tool without side effect", wantErr: "delegated tool rule must name a tool with a declared side effect",
			mutate: func(s *MCPServer) {
				// The tool itself is also rejected; the rule error must be reported alongside it.
				s.Spec.Tools = append(s.Spec.Tools, ToolConfig{Name: "undeclared", RequiredTrust: TrustLevelLow})
				s.Spec.Policy.DelegatedToolRules = []DelegatedToolRule{{Name: "undeclared", Decision: PolicyDecisionAllow}}
			}},
		{name: "unknown maxSideEffect", wantErr: "maxSideEffect must be read, write, or destructive",
			mutate: func(s *MCPServer) { s.Spec.Policy.MaxSideEffect = "erase" }},
		{name: "delegated rules outside header mode", wantErr: "delegated tool rules require auth.mode header",
			mutate: func(s *MCPServer) {
				s.Spec.Auth = nil
				s.Spec.Policy.DelegatedToolRules = []DelegatedToolRule{{Name: "read_file", Decision: PolicyDecisionAllow}}
			}},
		{name: "credentialGateway outside header mode", wantErr: "credentialGateway requires auth.mode header",
			mutate: func(s *MCPServer) {
				s.Spec.Auth = &AuthConfig{CredentialGateway: &CredentialGatewayConfig{ValidationPath: "/check"}}
			}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := b3HeaderServer(tc.mutate).ValidateCreate()
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("ValidateCreate() = %v, want admitted", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("ValidateCreate() = %v, want error containing %q", err, tc.wantErr)
			}
		})
	}
}

func TestMCPServerCredentialBindingAdmission(t *testing.T) {
	const bindingErr = "credential bindings require an enabled gateway and explicit allow-list/deny policy"
	const nameErr = "binding names must be unique namespace-local names"
	bindings := func(n int) []string {
		out := make([]string, n)
		for i := range out {
			out[i] = fmt.Sprintf("bind-%d", i)
		}
		return out
	}
	// bound is a gateway-enabled OAuth-mode server with an allow-list/deny policy.
	bound := func(mutate func(*MCPServer)) *MCPServer {
		return b3HeaderServer(func(s *MCPServer) {
			s.Spec.Auth = nil
			s.Spec.CredentialBindings = []string{"github"}
			if mutate != nil {
				mutate(s)
			}
		})
	}
	cases := []struct {
		name    string
		mutate  func(*MCPServer)
		wantErr string
	}{
		{name: "sixteen bindings admitted", mutate: func(s *MCPServer) { s.Spec.CredentialBindings = bindings(16) }},
		{name: "loopback upstream on the server port admitted", mutate: func(s *MCPServer) {
			s.Spec.Gateway = &GatewayConfig{UpstreamURL: "http://127.0.0.1:8088"}
		}},
		{name: "seventeen bindings", wantErr: bindingErr, mutate: func(s *MCPServer) { s.Spec.CredentialBindings = bindings(17) }},
		{name: "duplicate binding", wantErr: nameErr, mutate: func(s *MCPServer) { s.Spec.CredentialBindings = []string{"github", "github"} }},
		{name: "invalid binding name", wantErr: nameErr, mutate: func(s *MCPServer) { s.Spec.CredentialBindings = []string{"Not_Valid"} }},
		{name: "non-loopback upstream", wantErr: "credential delivery requires the server's same-Pod loopback upstream", mutate: func(s *MCPServer) {
			s.Spec.Gateway = &GatewayConfig{UpstreamURL: "http://example.com:8088"}
		}},
		{name: "loopback upstream on another port", wantErr: "credential delivery requires the server's same-Pod loopback upstream", mutate: func(s *MCPServer) {
			s.Spec.Gateway = &GatewayConfig{UpstreamURL: "http://127.0.0.1:9999"}
		}},
		{name: "gateway disabled", wantErr: bindingErr, mutate: func(s *MCPServer) {
			disabled := false
			s.Spec.Gateway = &GatewayConfig{Enabled: &disabled}
		}},
		{name: "header mode", wantErr: bindingErr, mutate: func(s *MCPServer) { s.Spec.Auth = &AuthConfig{Mode: "header", Headers: []string{"X-User"}} }},
		{name: "no policy", wantErr: bindingErr, mutate: func(s *MCPServer) { s.Spec.Policy = nil }},
		{name: "policy not allow-list", wantErr: bindingErr, mutate: func(s *MCPServer) { s.Spec.Policy.Mode = "observe" }},
		{name: "policy default allow", wantErr: bindingErr, mutate: func(s *MCPServer) { s.Spec.Policy.DefaultDecision = PolicyDecisionAllow }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := bound(tc.mutate).ValidateCreate()
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("ValidateCreate() = %v, want admitted", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("ValidateCreate() = %v, want error containing %q", err, tc.wantErr)
			}
		})
	}
}
