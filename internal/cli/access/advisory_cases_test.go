package access

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAccessManifestWarningsCases(t *testing.T) {
	grant := func(humanID string) string {
		return "kind: MCPAccessGrant\nmetadata: {name: g, namespace: ns1}\nspec:\n  subject:\n    humanID: " + humanID + "\n"
	}
	cases := []struct {
		name     string
		manifest string
		want     []string // substrings, one per expected warning, in order
	}{
		{"leading whitespace", grant(`" alice"`), []string{"contains whitespace"}},
		{"inner whitespace", grant(`"a b"`), []string{"contains whitespace"}},
		{"bad email shape", grant(`a@b`), []string{"does not match the recommended email shape"}},
		{"uppercase email", grant(`Alice@example.com`), []string{"contains uppercase characters"}},
		{"valid lowercase email", grant(`alice@example.com`), nil},
		{"team namespace encoded", grant(`MCP-Team-acme`), []string{"encode a team namespace"}},
		{"whitespace only humanID is ignored", grant(`"  "`), nil},
		{"other kinds are ignored", "kind: ConfigMap\nspec:\n  subject:\n    humanID: A B\n", nil},
		{"missing humanID", "kind: MCPAccessGrant\nspec:\n  subject: {agentID: bot}\n", nil},
		{"kind is trimmed", "kind: \" MCPAgentSession \"\nspec:\n  subject: {humanID: \"a b\"}\n", []string{"contains whitespace"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := accessManifestWarnings([]byte(tc.manifest))
			if err != nil {
				t.Fatal(err)
			}
			if len(got) != len(tc.want) {
				t.Fatalf("warnings = %q, want %d", got, len(tc.want))
			}
			for i, w := range tc.want {
				if !strings.Contains(got[i], w) {
					t.Errorf("warning %d = %q, want containing %q", i, got[i], w)
				}
			}
		})
	}
}

func TestAccessManifestWarningsNamesDocumentAndDefaults(t *testing.T) {
	manifest := "---\n---\nkind: ConfigMap\n---\nkind: MCPAgentSession\nspec:\n  subject: {humanID: \"a b\"}\n"
	got, err := accessManifestWarnings([]byte(manifest))
	if err != nil || len(got) != 1 {
		t.Fatalf("warnings = %q, err = %v", got, err)
	}
	// Empty documents are not counted; the session is the second real document.
	// Missing metadata falls back to the default namespace and <unnamed>.
	for _, want := range []string{"document 2 ", "MCPAgentSession ", "/<unnamed> ", `subject.humanID "a b"`} {
		if !strings.Contains(got[0], want) {
			t.Errorf("warning %q missing %q", got[0], want)
		}
	}
	if strings.Contains(got[0], " /<unnamed>") {
		t.Errorf("default namespace not applied: %q", got[0])
	}
}

func TestAccessManifestWarningsReportsMalformedManifestAndKeepsEarlierWarnings(t *testing.T) {
	manifest := "kind: MCPAccessGrant\nspec: {subject: {humanID: \"a b\"}}\n---\nkind: [unterminated\n"
	got, err := accessManifestWarnings([]byte(manifest))
	if err == nil {
		t.Fatal("expected a parse error")
	}
	if len(got) != 1 {
		t.Fatalf("warnings before the failure were dropped: %q", got)
	}
}

func TestAccessManifestWarningsFromFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "grant.yaml")
	if err := os.WriteFile(path, []byte("kind: MCPAccessGrant\nspec: {subject: {humanID: \"a b\"}}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := accessManifestWarningsFromFile(path)
	if err != nil || len(got) != 1 {
		t.Fatalf("warnings = %q, err = %v", got, err)
	}
	if _, err := accessManifestWarningsFromFile(dir); err == nil {
		t.Fatal("directory accepted as manifest")
	}
	if _, err := accessManifestWarningsFromFile(filepath.Join(dir, "missing.yaml")); err == nil {
		t.Fatal("missing file accepted")
	}
}
