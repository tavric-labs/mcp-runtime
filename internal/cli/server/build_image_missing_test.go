package server

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"mcp-runtime/internal/cli/core"
)

// A typo in the server name must say which servers the metadata does list, so
// the user does not hunt for a missing file that is actually there.
func TestUpdateMetadataImageMissingServerListsKnownServers(t *testing.T) {
	dir := t.TempDir()
	meta := filepath.Join(dir, "servers.yaml")
	yml := "version: v1\nservers:\n  - name: payments\n    image: example/payments\n    port: 8080\n  - name: billing\n    image: example/billing\n    port: 8080\n"
	if err := os.WriteFile(meta, []byte(yml), 0o600); err != nil {
		t.Fatal(err)
	}

	err := updateMetadataImage("paymnts", "example/paymnts", "v1", "", dir)
	if err == nil {
		t.Fatal("expected an error for an unknown server name")
	}
	if !errors.Is(err, core.ErrMetadataFileNotFound) {
		t.Fatalf("error code must stay ErrMetadataFileNotFound, got %v", err)
	}
	msg := err.Error()
	for _, want := range []string{"metadata file not found for server paymnts", "payments", "billing", dir} {
		if !strings.Contains(msg, want) {
			t.Errorf("error %q should mention %q", msg, want)
		}
	}
}

func TestUpdateMetadataImageEmptyDirSaysSoPlainly(t *testing.T) {
	dir := t.TempDir()
	err := updateMetadataImage("payments", "example/payments", "v1", "", dir)
	if err == nil {
		t.Fatal("expected an error when the directory has no metadata")
	}
	if !strings.Contains(err.Error(), "server init payments") {
		t.Errorf("error %q should point at `server init payments`", err.Error())
	}
}
