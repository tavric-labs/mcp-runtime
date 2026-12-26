package kubebinding

import (
	"os"
	"path/filepath"
	"strings"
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

func TestSaveErrorsNameTheFlagsNotBindAgain(t *testing.T) {
	t.Setenv("MCP_RUNTIME_CONFIG_DIR", t.TempDir())
	_, err := Save("", "")
	if err == nil || !strings.Contains(err.Error(), "Example: mcp-runtime cluster bind --kubeconfig") {
		t.Fatalf("missing-flag error = %v", err)
	}
	_, err = Save(filepath.Join(t.TempDir(), "absent"), "ctx")
	if err == nil || !strings.Contains(err.Error(), "--kubeconfig path") || strings.Contains(err.Error(), "bind` again") {
		t.Fatalf("save-time unreadable error = %v", err)
	}
	if err := (Binding{Kubeconfig: filepath.Join(t.TempDir(), "absent"), Context: "ctx"}).Validate(); err == nil || !strings.Contains(err.Error(), "bind` again") {
		t.Fatalf("load-time error must keep bind-again wording: %v", err)
	}
}
