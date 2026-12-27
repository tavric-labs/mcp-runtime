package blueprint

import (
	"mcp-runtime/pkg/topology"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadFromFileRejectsInvalidScope(t *testing.T) {
	tmpDir := t.TempDir()
	metadataFile := filepath.Join(tmpDir, "servers.yaml")
	if err := os.WriteFile(metadataFile, []byte(`version: v1
servers:
  - name: bad-scope
    scope: internet
`), 0o600); err != nil {
		t.Fatalf("write metadata: %v", err)
	}

	if _, err := LoadFromFile(metadataFile); err == nil {
		t.Fatal("expected invalid scope error")
	} else if !strings.Contains(err.Error(), "scope") {
		t.Fatalf("error = %v, want scope validation", err)
	}
}

func TestSetDefaultsRejectsInvalidScope(t *testing.T) {
	err := setDefaults(&ServerMetadata{Name: "bad-scope", Scope: topology.Scope("internet")})
	if err == nil {
		t.Fatal("expected invalid scope error")
	}
	if !strings.Contains(err.Error(), "scope") {
		t.Fatalf("error = %v, want scope validation", err)
	}
}
