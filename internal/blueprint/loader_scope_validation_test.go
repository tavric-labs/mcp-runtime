package blueprint

import (
	"mcp-runtime/pkg/topology"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadFromFileRejectsInvalidScope(t *testing.T) {
	// Subtest names are the former top-level test names.
	cases := []struct {
		name    string
		doc     string
		wantErr string
	}{
		{
			name:    "TestLoadFromFileRejectsInvalidScope",
			doc:     "version: v1\nservers:\n  - name: bad-scope\n    scope: internet\n",
			wantErr: "scope",
		},
		{
			name:    "TestServerScopeRejectsUnknownValue",
			doc:     "version: v1\nservers:\n  - name: demo\n    image: demo\n    imageTag: v1\n    scope: internet\n",
			wantErr: "scope",
		},
		{
			name:    "TestServerScopeRejectsPublic",
			doc:     "version: v1\nservers:\n  - name: demo\n    image: demo\n    imageTag: v1\n    scope: public\n",
			wantErr: "use tenant or org",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "servers.yaml")
			if err := os.WriteFile(path, []byte(tc.doc), 0o600); err != nil {
				t.Fatalf("write metadata: %v", err)
			}
			if _, err := LoadFromFile(path); err == nil {
				t.Fatal("expected invalid scope error")
			} else if !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("error = %v, want it to contain %q", err, tc.wantErr)
			}
		})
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
