package kubebinding

import (
	"os"
	"path/filepath"
	"testing"
)

func TestInvalidBindingFailsClosed(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("MCP_RUNTIME_CONFIG_DIR", dir)
	for _, data := range []string{"broken json", "{}", `{"kubeconfig":"relative","context":"prod"}`} {
		if err := os.WriteFile(filepath.Join(dir, fileName), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		b, err := Load()
		if err == nil && b != nil {
			err = b.Validate()
		}
		if err == nil {
			t.Fatalf("accepted invalid binding %s", data)
		}
	}
}

func TestSavePinsContextAndStoresOnlyReferences(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("MCP_RUNTIME_CONFIG_DIR", dir)
	path := filepath.Join(t.TempDir(), "config")
	data := "apiVersion: v1\nkind: Config\nclusters:\n- name: prod\n  cluster:\n    server: https://production.invalid\ncontexts:\n- name: production\n  context:\n    cluster: prod\n"
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Save(path, ""); err == nil {
		t.Fatal("accepted unpinned context")
	}
	if _, err := Save("", "production"); err == nil {
		t.Fatal("accepted implicit kubeconfig")
	}
	if _, err := Save(path, "production"); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(filepath.Join(dir, fileName))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0600 {
		t.Fatalf("binding permissions = %v", info.Mode())
	}
	b, err := Load()
	if err != nil || b == nil || b.Kubeconfig != path || b.Context != "production" {
		t.Fatalf("round trip: %+v %v", b, err)
	}
	if err := Remove(); err != nil {
		t.Fatal(err)
	}
	if err := Remove(); err != nil {
		t.Fatal(err)
	}
}
