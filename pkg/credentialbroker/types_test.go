package credentialbroker

import (
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"testing"
)

const testHuman = "11111111-1111-1111-1111-111111111111"
const testTeam = "22222222-2222-2222-2222-222222222222"

// Cloud reference checks run through validateReference: those providers are
// disabled (see registry_test.go) but their reference rules are retained.
func TestProviderReferencesCannotSelectAnotherNamespaceOrEndpoint(t *testing.T) {
	valid := []Source{
		{Provider: "kubernetes", Resource: "upstream-token", Key: "token"},
		{Provider: "gcp", Resource: "projects/project-1/secrets/upstream", Version: "latest"},
		{Provider: "aws", Resource: "arn:aws:secretsmanager:us-east-1:123456789012:secret:upstream-Abc123"},
		{Provider: "azure", Resource: "https://fixture.vault.azure.net/secrets/upstream"},
		{Provider: "vault", Resource: "secret/team/upstream", Key: "token"},
	}
	for _, source := range valid {
		source.Namespace, source.Name, source.TeamID = "team-one", "upstream", testTeam
		if err := source.validateReference(); err != nil {
			t.Fatalf("provider %s: %v", source.Provider, err)
		}
	}
	for _, source := range []Source{
		{Provider: "kubernetes", Resource: "foreign/secret", Key: "token"}, {Provider: "kubernetes", Resource: "secret", Key: "token", Version: "v1"},
		{Provider: "azure", Resource: "https://fixture.vault.azure.net.evil.test/secrets/name"}, {Provider: "azure", Resource: "https://fixture.vault.azure.net/secrets/name?token=hidden"},
		{Provider: "gcp", Resource: "https://evil.test/secret"}, {Provider: "vault", Resource: "secret/../private", Key: "token"}, {Provider: "missing", Resource: "secret"},
	} {
		source.Namespace, source.Name, source.TeamID = "team-one", "upstream", testTeam
		if source.validateReference() == nil {
			t.Fatalf("accepted unsafe %s reference", source.Provider)
		}
	}
}

func TestProviderVersionCannotTraverseOrNest(t *testing.T) {
	resources := map[string]string{
		"gcp":   "projects/project-1/secrets/upstream",
		"aws":   "arn:aws:secretsmanager:us-east-1:123456789012:secret:upstream-Abc123",
		"azure": "https://fixture.vault.azure.net/secrets/upstream",
	}
	for provider, resource := range resources {
		for version, ok := range map[string]bool{"latest": true, "3": true, "AWSCURRENT": true, "a_b-C9": true, "..": false, ".": false, "a/b": false, "": true, "a.b": false, "v:x": false} {
			source := Source{Provider: provider, Resource: resource, Version: version, Namespace: "team-one", Name: "upstream", TeamID: testTeam}
			if got := source.validateReference() == nil; got != ok {
				t.Errorf("%s version %q: accepted=%v want %v", provider, version, got, ok)
			}
		}
	}
}

func TestBindingRequiresExplicitFullIdentityToolsAndReservedDeliveryHeader(t *testing.T) {
	base := Binding{Namespace: "team-one", Name: "upstream", Source: "source", Server: "server", ServerUID: "uid", Tools: []string{"search"}, HumanID: testHuman, AgentID: "agt_01arz3ndektsv4rrffq69g5fav", TeamID: testTeam, Header: HeaderPrefix + "Token"}
	if err := base.Validate(); err != nil {
		t.Fatal(err)
	}
	for _, change := range []func(*Binding){func(b *Binding) { b.HumanID = "" }, func(b *Binding) { b.AgentID = "unverified-agent" }, func(b *Binding) { b.TeamID = "" }, func(b *Binding) { b.Tools = []string{"*"} }, func(b *Binding) { b.Header = "Authorization" }, func(b *Binding) { b.Header = HeaderPrefix + "Token\r\nBad" }, func(b *Binding) { b.SessionID = "session" }} {
		candidate := base
		change(&candidate)
		if candidate.Validate() == nil {
			t.Fatal("incomplete binding accepted")
		}
	}
	if !base.Matches(testHuman, base.AgentID, testTeam, "team-one/session", "search") || base.Matches(testHuman, "other", testTeam, "team-one/session", "search") || base.Matches(testHuman, base.AgentID, testTeam, "team-one/session", "delete") {
		t.Fatal("binding subject/tool narrowing failed")
	}
	base.SessionID = "team-one/session"
	if base.Matches(testHuman, base.AgentID, testTeam, "team-one/other", "search") {
		t.Fatal("foreign session accepted")
	}
}

func TestCredentialHeadersAndValuesRejectInjection(t *testing.T) {
	h := http.Header{"x-mcp-credential-token": []string{"forged"}, "X-Mcp-Credential-Other": []string{"forged"}, "Accept": []string{"application/json"}}
	StripHeaders(h)
	for key := range h {
		if strings.HasPrefix(strings.ToLower(key), "x-mcp-credential-") {
			t.Fatal("forged credential survived")
		}
	}
	if !ValidValue([]byte("opaque upstream token")) {
		t.Fatal("safe opaque value rejected")
	}
	for _, value := range []string{"", "secret\r\nInjected: true", "secret\x00", " secret", "secret ", string([]byte{0xff}), strings.Repeat("a", MaxValueBytes+1)} {
		if ValidValue([]byte(value)) {
			t.Fatal("unsafe value accepted")
		}
	}
}

func TestCredentialUpstreamMustStayInTheServerPod(t *testing.T) {
	for _, raw := range []string{"http://127.0.0.1:8088", "http://[::1]:8088/mcp"} {
		if !LocalUpstream(raw, 8088) {
			t.Fatal("same-Pod upstream rejected")
		}
	}
	for _, raw := range []string{"http://foreign.namespace.svc:8088", "http://127.0.0.1.evil.test:8088", "http://127.0.0.1:8089", "http://user:secret@127.0.0.1:8088", "https://127.0.0.1:8088", "http://127.0.0.1:8088?destination=foreign"} {
		if LocalUpstream(raw, 8088) {
			t.Fatal("credential can escape its workload")
		}
	}
}

func TestSourceAllows(t *testing.T) {
	const otherHuman = "33333333-3333-3333-3333-333333333333"
	const otherTeam = "44444444-4444-4444-4444-444444444444"
	tests := []struct {
		name   string
		source Source
		human  string
		team   string
		want   bool
	}{
		{"user source allows matching human", Source{UserID: testHuman}, testHuman, "", true},
		{"user source allows matching human regardless of team", Source{UserID: testHuman}, testHuman, otherTeam, true},
		{"user source denies other human", Source{UserID: testHuman}, otherHuman, testTeam, false},
		{"user source denies right team with wrong human", Source{UserID: testHuman}, otherHuman, testHuman, false},
		{"team source allows matching team", Source{TeamID: testTeam}, "", testTeam, true},
		{"team source allows matching team regardless of human", Source{TeamID: testTeam}, otherHuman, testTeam, true},
		{"team source denies other team", Source{TeamID: testTeam}, testHuman, otherTeam, false},
		{"team source denies matching human value in team position", Source{TeamID: testTeam}, testTeam, otherTeam, false},
		{"disabled user source denies matching human", Source{UserID: testHuman, Disabled: true}, testHuman, testTeam, false},
		{"disabled team source denies matching team", Source{TeamID: testTeam, Disabled: true}, testHuman, testTeam, false},
		{"empty source with empty subject fails closed", Source{}, "", "", false},
		{"empty source with real subject denies", Source{}, testHuman, testTeam, false},
		{"user source never matches empty human", Source{UserID: testHuman}, "", "", false},
		{"team source never matches empty team", Source{TeamID: testTeam}, "", "", false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.source.Allows(tc.human, tc.team); got != tc.want {
				t.Fatalf("Allows(%q, %q) = %v, want %v", tc.human, tc.team, got, tc.want)
			}
		})
	}
}

func TestSourceValidate(t *testing.T) {
	valid := Source{Namespace: "team-one", Name: "upstream", Provider: "kubernetes", Resource: "upstream-token", Key: "token", TeamID: testTeam}
	tests := []struct {
		name    string
		mutate  func(*Source)
		wantErr string // substring; empty means accepted
		is      error
	}{
		{name: "valid team kubernetes source", mutate: func(*Source) {}},
		{name: "valid user kubernetes source", mutate: func(s *Source) { s.TeamID, s.UserID = "", testHuman }},
		{name: "non-UUID user id", mutate: func(s *Source) { s.TeamID, s.UserID = "", "not-a-uuid" }, wantErr: "stable user or team UUID"},
		{name: "non-UUID team id", mutate: func(s *Source) { s.TeamID = "not-a-uuid" }, wantErr: "stable user or team UUID"},
		{name: "both user and team set", mutate: func(s *Source) { s.UserID = testHuman }, wantErr: "exactly one authorized user_id or team_id"},
		{name: "neither user nor team set", mutate: func(s *Source) { s.TeamID = "" }, wantErr: "exactly one authorized user_id or team_id"},
		{name: "invalid namespace", mutate: func(s *Source) { s.Namespace = "Team_One" }, wantErr: "namespace, name"},
		{name: "empty namespace", mutate: func(s *Source) { s.Namespace = "" }, wantErr: "namespace, name"},
		{name: "invalid name", mutate: func(s *Source) { s.Name = "-bad" }, wantErr: "namespace, name"},
		{name: "CR in resource", mutate: func(s *Source) { s.Resource = "a\rb" }, wantErr: "invalid provider reference"},
		{name: "LF in key", mutate: func(s *Source) { s.Key = "a\nb" }, wantErr: "invalid provider reference"},
		{name: "NUL in version", mutate: func(s *Source) { s.Version = "a\x00b" }, wantErr: "invalid provider reference"},
		{name: "resource over 1024 bytes", mutate: func(s *Source) { s.Resource = strings.Repeat("a", 1025) }, wantErr: "invalid provider reference"},
		{name: "version over 128 bytes", mutate: func(s *Source) { s.Version = strings.Repeat("a", 129) }, wantErr: "invalid provider reference"},
		{name: "known unsupported gcp provider", mutate: func(s *Source) { s.Provider = "gcp" }, is: ErrProviderNotSupported},
		{name: "known unsupported aws provider", mutate: func(s *Source) { s.Provider = "aws" }, is: ErrProviderNotSupported},
		{name: "known unsupported azure provider", mutate: func(s *Source) { s.Provider = "azure" }, is: ErrProviderNotSupported},
		{name: "known unsupported vault provider", mutate: func(s *Source) { s.Provider = "vault" }, is: ErrProviderNotSupported},
		{name: "unknown provider", mutate: func(s *Source) { s.Provider = "mystery" }, wantErr: "unsupported credential provider"},
		{name: "empty provider", mutate: func(s *Source) { s.Provider = "" }, wantErr: "unsupported credential provider"},
		{name: "kubernetes source with version", mutate: func(s *Source) { s.Version = "v1" }, wantErr: "version must be omitted"},
		{name: "kubernetes source with bad key", mutate: func(s *Source) { s.Key = "bad/key" }, wantErr: "same-namespace Secret name and key"},
		{name: "kubernetes source with empty key", mutate: func(s *Source) { s.Key = "" }, wantErr: "same-namespace Secret name and key"},
		{name: "kubernetes source selecting a foreign namespace", mutate: func(s *Source) { s.Resource = "other/secret" }, wantErr: "same-namespace Secret name and key"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			source := valid
			tc.mutate(&source)
			err := source.Validate()
			switch {
			case tc.is != nil:
				if !errors.Is(err, tc.is) {
					t.Fatalf("Validate() = %v, want errors.Is %v", err, tc.is)
				}
			case tc.wantErr == "":
				if err != nil {
					t.Fatalf("Validate() = %v, want accepted", err)
				}
			default:
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("Validate() = %v, want error containing %q", err, tc.wantErr)
				}
			}
		})
	}
}

func TestBindingValidate(t *testing.T) {
	valid := Binding{Namespace: "team-one", Name: "upstream", Source: "source", Server: "server", ServerUID: "uid-1", Tools: []string{"search", "fetch"}, HumanID: testHuman, AgentID: "agt_01arz3ndektsv4rrffq69g5fav", TeamID: testTeam, Header: HeaderPrefix + "Token"}
	manyTools := make([]string, 65)
	for i := range manyTools {
		manyTools[i] = fmt.Sprintf("tool-%d", i)
	}
	tests := []struct {
		name    string
		mutate  func(*Binding)
		wantErr string // substring; empty means accepted
	}{
		{name: "valid binding", mutate: func(*Binding) {}},
		{name: "valid binding with session", mutate: func(b *Binding) { b.SessionID = "team-one/session" }},
		{name: "bad human uuid", mutate: func(b *Binding) { b.HumanID = "nope" }, wantErr: "canonical human, team and managed agent"},
		{name: "bad team uuid", mutate: func(b *Binding) { b.TeamID = "nope" }, wantErr: "canonical human, team and managed agent"},
		{name: "agent id without prefix", mutate: func(b *Binding) { b.AgentID = "01arz3ndektsv4rrffq69g5fav" }, wantErr: "canonical human, team and managed agent"},
		{name: "agent id uppercase", mutate: func(b *Binding) { b.AgentID = "agt_01ARZ3NDEKTSV4RRFFQ69G5FAV" }, wantErr: "canonical human, team and managed agent"},
		{name: "agent id too short", mutate: func(b *Binding) { b.AgentID = "agt_01arz3ndektsv4rrffq69g5fa" }, wantErr: "canonical human, team and managed agent"},
		{name: "agent id too long", mutate: func(b *Binding) { b.AgentID = "agt_01arz3ndektsv4rrffq69g5favv" }, wantErr: "canonical human, team and managed agent"},
		{name: "agent id with excluded letter i", mutate: func(b *Binding) { b.AgentID = "agt_i1arz3ndektsv4rrffq69g5fav" }, wantErr: "canonical human, team and managed agent"},
		{name: "agent id with excluded letter l", mutate: func(b *Binding) { b.AgentID = "agt_l1arz3ndektsv4rrffq69g5fav" }, wantErr: "canonical human, team and managed agent"},
		{name: "agent id with excluded letter o", mutate: func(b *Binding) { b.AgentID = "agt_o1arz3ndektsv4rrffq69g5fav" }, wantErr: "canonical human, team and managed agent"},
		{name: "agent id with excluded letter u", mutate: func(b *Binding) { b.AgentID = "agt_u1arz3ndektsv4rrffq69g5fav" }, wantErr: "canonical human, team and managed agent"},
		{name: "empty server uid", mutate: func(b *Binding) { b.ServerUID = "" }, wantErr: "immutable server UID"},
		{name: "server uid over 128 bytes", mutate: func(b *Binding) { b.ServerUID = strings.Repeat("u", 129) }, wantErr: "canonical human, team and managed agent"},
		{name: "server uid of exactly 128 bytes", mutate: func(b *Binding) { b.ServerUID = strings.Repeat("u", 128) }},
		{name: "session id without slash", mutate: func(b *Binding) { b.SessionID = "session" }, wantErr: "namespace/name"},
		{name: "session id with three parts", mutate: func(b *Binding) { b.SessionID = "a/b/c" }, wantErr: "namespace/name"},
		{name: "session id with invalid namespace", mutate: func(b *Binding) { b.SessionID = "Bad_NS/session" }, wantErr: "namespace/name"},
		{name: "session id with invalid name", mutate: func(b *Binding) { b.SessionID = "team-one/Bad_Name" }, wantErr: "namespace/name"},
		{name: "invalid namespace", mutate: func(b *Binding) { b.Namespace = "Bad" }, wantErr: "immutable server UID"},
		{name: "invalid source name", mutate: func(b *Binding) { b.Source = "" }, wantErr: "immutable server UID"},
		{name: "invalid server name", mutate: func(b *Binding) { b.Server = "-x" }, wantErr: "immutable server UID"},
		{name: "nil tools", mutate: func(b *Binding) { b.Tools = nil }, wantErr: "explicit tools"},
		{name: "empty tools", mutate: func(b *Binding) { b.Tools = []string{} }, wantErr: "explicit tools"},
		{name: "more than 64 tools", mutate: func(b *Binding) { b.Tools = manyTools }, wantErr: "explicit tools"},
		{name: "wildcard tool", mutate: func(b *Binding) { b.Tools = []string{"*"} }, wantErr: "unique explicit names"},
		{name: "partial wildcard tool", mutate: func(b *Binding) { b.Tools = []string{"read_*"} }, wantErr: "unique explicit names"},
		{name: "tool with newline", mutate: func(b *Binding) { b.Tools = []string{"a\nb"} }, wantErr: "unique explicit names"},
		{name: "duplicate tool", mutate: func(b *Binding) { b.Tools = []string{"search", "fetch", "search"} }, wantErr: "unique explicit names"},
		{name: "empty tool name", mutate: func(b *Binding) { b.Tools = []string{"search", ""} }, wantErr: "unique explicit names"},
		{name: "tool name over 256 bytes", mutate: func(b *Binding) { b.Tools = []string{strings.Repeat("t", 257)} }, wantErr: "unique explicit names"},
		{name: "tool name of exactly 256 bytes", mutate: func(b *Binding) { b.Tools = []string{strings.Repeat("t", 256)} }},
		{name: "header without reserved prefix", mutate: func(b *Binding) { b.Header = "Authorization" }, wantErr: "delivery header must use"},
		{name: "header X- but not reserved prefix", mutate: func(b *Binding) { b.Header = "X-Token" }, wantErr: "delivery header must use"},
		{name: "header that is only the prefix", mutate: func(b *Binding) { b.Header = HeaderPrefix }, wantErr: "delivery header must use"},
		{name: "header with underscore", mutate: func(b *Binding) { b.Header = HeaderPrefix + "My_Token" }, wantErr: "delivery header must use"},
		{name: "header with dot", mutate: func(b *Binding) { b.Header = HeaderPrefix + "My.Token" }, wantErr: "delivery header must use"},
		{name: "header with CRLF", mutate: func(b *Binding) { b.Header = HeaderPrefix + "Token\r\nBad" }, wantErr: "delivery header must use"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			binding := valid
			tc.mutate(&binding)
			err := binding.Validate()
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("Validate() = %v, want accepted", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("Validate() = %v, want error containing %q", err, tc.wantErr)
			}
		})
	}
}

func TestStripHeaders(t *testing.T) {
	tests := []struct {
		name string
		in   http.Header
		want http.Header
	}{
		{
			name: "removes reserved headers case-insensitively",
			in:   http.Header{"X-Mcp-Credential-Token": {"a"}, "x-mcp-credential-other": {"b"}, "X-MCP-CREDENTIAL-UP": {"c"}},
			want: http.Header{},
		},
		{
			name: "removes reserved names in trailer form",
			in:   http.Header{http.TrailerPrefix + "X-Mcp-Credential-Token": {"a"}, http.TrailerPrefix + "x-mcp-credential-low": {"b"}},
			want: http.Header{},
		},
		{
			name: "keeps unrelated headers and unrelated trailer-form headers",
			in:   http.Header{"Accept": {"application/json"}, "X-Request-Id": {"1"}, http.TrailerPrefix + "X-Checksum": {"abc"}, "X-Mcp-Credential-Token": {"forged"}},
			want: http.Header{"Accept": {"application/json"}, "X-Request-Id": {"1"}, http.TrailerPrefix + "X-Checksum": {"abc"}},
		},
		{
			name: "trailer declaration drops reserved names and keeps the rest",
			in:   http.Header{"Trailer": {"X-Checksum, X-Mcp-Credential-Token ,  x-mcp-credential-low,, X-Other"}},
			want: http.Header{"Trailer": {"X-Checksum", "X-Other"}},
		},
		{
			name: "multiple trailer declaration values are filtered individually",
			in:   http.Header{"Trailer": {"X-Mcp-Credential-A", "X-Keep, X-Mcp-Credential-B"}},
			want: http.Header{"Trailer": {"X-Keep"}},
		},
		{
			name: "no trailer header remains when all declarations are reserved",
			in:   http.Header{"Trailer": {"X-Mcp-Credential-A, x-mcp-credential-b"}, "Accept": {"*/*"}},
			want: http.Header{"Accept": {"*/*"}},
		},
		{
			name: "empty trailer declaration items are dropped",
			in:   http.Header{"Trailer": {" , ,"}},
			want: http.Header{},
		},
		{
			name: "empty header is a no-op",
			in:   http.Header{},
			want: http.Header{},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			StripHeaders(tc.in)
			if !reflect.DeepEqual(tc.in, tc.want) {
				t.Fatalf("StripHeaders left %v, want %v", tc.in, tc.want)
			}
		})
	}
}
