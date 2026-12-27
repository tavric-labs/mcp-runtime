package imagecache

import (
	"errors"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"testing"
)

func testRepoRoot(t *testing.T) string {
	t.Helper()
	_, thisFile, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("cannot locate test source")
	}
	root := thisFile
	for i := 0; i < 6; i++ {
		root = filepath.Dir(root)
	}
	return root
}

// stubGoList replaces go list so the tests need neither a toolchain nor the
// network; every component resolves to an empty dependency graph.
func stubGoList(t *testing.T, fn func(dir, arch string) ([]byte, error)) {
	t.Helper()
	old := runGoList
	runGoList = fn
	t.Cleanup(func() { runGoList = old })
}

func TestComponentNamesSortedAndMatchSpecs(t *testing.T) {
	names := ComponentNames()
	if len(names) != len(Specs) || !sort.StringsAreSorted(names) {
		t.Fatalf("ComponentNames = %v (specs %d)", names, len(Specs))
	}
	for _, n := range names {
		if _, ok := Specs[n]; !ok {
			t.Errorf("unknown component %q", n)
		}
	}
	names[0] = "mutated"
	if ComponentNames()[0] == "mutated" {
		t.Error("ComponentNames must return a fresh slice")
	}
}

func TestAllComponentHashesOnePerSpecAndDeterministic(t *testing.T) {
	stubGoList(t, func(string, string) ([]byte, error) { return nil, nil })
	root := testRepoRoot(t)
	first, err := AllComponentHashes(root, "linux/amd64")
	if err != nil {
		t.Fatalf("AllComponentHashes: %v", err)
	}
	if len(first) != len(Specs) {
		t.Fatalf("got %d hashes, want %d", len(first), len(Specs))
	}
	for name := range Specs {
		if h := first[name]; len(h) != hashHexLen {
			t.Errorf("component %s hash %q", name, h)
		}
	}
	second, err := AllComponentHashes(root, "linux/amd64")
	if err != nil {
		t.Fatal(err)
	}
	for name, h := range first {
		if second[name] != h {
			t.Errorf("component %s not deterministic: %s vs %s", name, h, second[name])
		}
	}
}

func TestAllComponentHashesUnsupportedPlatform(t *testing.T) {
	if _, err := AllComponentHashes(testRepoRoot(t), "windows/amd64"); err == nil {
		t.Fatal("unsupported platform accepted")
	}
}

func TestAllComponentHashesPropagatesComponentError(t *testing.T) {
	boom := errors.New("go list exploded")
	stubGoList(t, func(string, string) ([]byte, error) { return nil, boom })
	got, err := AllComponentHashes(testRepoRoot(t), "linux/amd64")
	if err == nil {
		t.Fatal("component error swallowed")
	}
	if got != nil {
		t.Errorf("partial map returned alongside error: %v", got)
	}
	if !errors.Is(err, boom) {
		t.Errorf("error does not wrap the cause: %v", err)
	}
	named := false
	for name := range Specs {
		if Specs[name].GoPackage != "" && strings.Contains(err.Error(), name) {
			named = true
		}
	}
	if !named {
		t.Errorf("error does not name the failing component: %v", err)
	}
}
