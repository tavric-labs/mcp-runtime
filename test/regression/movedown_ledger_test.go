package regression

import (
	"bytes"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The move-down ledger is the mechanical safety net for shrinking live E2E
// coverage: a live check may only be removed when the ledger names a lower
// layer test that still exists, the mutation that proves it fails on the same
// regression, and the representative case that stays live.

type ledgerTest struct {
	Dir      string   `json:"dir"`      // repo-relative package directory
	Func     string   `json:"func"`     // top-level Test function name
	Subtests []string `json:"subtests"` // optional t.Run names, informational
}

type ledgerEntry struct {
	E2ECheck       string       `json:"e2eCheck"`
	E2EFile        string       `json:"e2eFile"`
	E2EStep        string       `json:"e2eStep"`
	NewTests       []ledgerTest `json:"newTests"`
	Mutation       string       `json:"mutation"`
	RemainsLive    string       `json:"remainsLive"`
	Status         string       `json:"status"` // proven-local | CI-proven-only
	CatalogueHolds bool         `json:"catalogueHolds"`
	Verified       bool         `json:"verified"`
}

type moveDownLedger struct {
	Description string        `json:"description"`
	Entries     []ledgerEntry `json:"entries"`
}

func ledgerRepoRoot(t testing.TB) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("repository root (go.mod) not found")
		}
		dir = parent
	}
}

// testFuncExists reports whether dir holds a top-level func name in a _test.go file.
func testFuncExists(dir, name string) (bool, error) {
	fset := token.NewFileSet()
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false, err
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, filepath.Join(dir, e.Name()), nil, 0)
		if err != nil {
			return false, err
		}
		for _, d := range f.Decls {
			if fn, ok := d.(*ast.FuncDecl); ok && fn.Recv == nil && fn.Name.Name == name {
				return true, nil
			}
		}
	}
	return false, nil
}

func validateLedger(root string, l moveDownLedger) []string {
	var problems []string
	seen := map[string]bool{}
	for i, e := range l.Entries {
		id := fmt.Sprintf("entry %d (%q)", i, e.E2ECheck)
		add := func(format string, a ...any) { problems = append(problems, id+": "+fmt.Sprintf(format, a...)) }
		if strings.TrimSpace(e.E2ECheck) == "" {
			add("e2eCheck is empty")
		} else if seen[e.E2ECheck] {
			add("duplicate e2eCheck")
		}
		seen[e.E2ECheck] = true
		if strings.TrimSpace(e.E2EFile) == "" || strings.TrimSpace(e.E2EStep) == "" {
			add("e2eFile and e2eStep are required")
		}
		if strings.TrimSpace(e.Mutation) == "" {
			add("mutation is empty")
		}
		if strings.TrimSpace(e.RemainsLive) == "" {
			add("remainsLive is empty")
		}
		if e.Status != "proven-local" && e.Status != "CI-proven-only" {
			add("status %q must be proven-local or CI-proven-only", e.Status)
		}
		if e.Verified && !e.CatalogueHolds {
			add("verified requires the catalogue claim holds=true")
		}
		if len(e.NewTests) == 0 {
			add("no newTests listed")
		}
		for _, nt := range e.NewTests {
			clean := filepath.Clean(nt.Dir)
			if nt.Dir == "" || filepath.IsAbs(clean) || strings.HasPrefix(clean, "..") {
				add("test dir %q must be repo-relative", nt.Dir)
				continue
			}
			if !strings.HasPrefix(nt.Func, "Test") {
				add("%s/%s is not a Test function", nt.Dir, nt.Func)
				continue
			}
			ok, err := testFuncExists(filepath.Join(root, clean), nt.Func)
			if err != nil {
				add("parse %s: %v", nt.Dir, err)
			} else if !ok {
				add("test %s in %s does not exist", nt.Func, nt.Dir)
			}
		}
	}
	return problems
}

func TestMoveDownLedger(t *testing.T) {
	root := ledgerRepoRoot(t)
	raw, err := os.ReadFile(filepath.Join(root, "test", "regression", "testdata", "movedown_ledger.json"))
	if err != nil {
		t.Fatal(err)
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var l moveDownLedger
	if err := dec.Decode(&l); err != nil {
		t.Fatalf("decode ledger: %v", err)
	}
	for _, p := range validateLedger(root, l) {
		t.Error(p)
	}
}

func TestMoveDownLedgerValidator(t *testing.T) {
	root := ledgerRepoRoot(t)
	good := ledgerEntry{
		E2ECheck: "c", E2EFile: "f", E2EStep: "s",
		NewTests: []ledgerTest{{Dir: "test/regression", Func: "TestMoveDownLedger"}},
		Mutation: "m", RemainsLive: "r", Status: "proven-local", CatalogueHolds: true, Verified: true,
	}
	tests := []struct {
		name   string
		mutate func(*ledgerEntry)
		want   string
	}{
		{"valid", func(*ledgerEntry) {}, ""},
		{"missing test func", func(e *ledgerEntry) { e.NewTests[0].Func = "TestDoesNotExist" }, "does not exist"},
		{"missing dir", func(e *ledgerEntry) { e.NewTests[0].Dir = "test/nope" }, "parse"},
		{"escaping dir", func(e *ledgerEntry) { e.NewTests[0].Dir = "../x" }, "repo-relative"},
		{"empty mutation", func(e *ledgerEntry) { e.Mutation = " " }, "mutation is empty"},
		{"empty remainsLive", func(e *ledgerEntry) { e.RemainsLive = "" }, "remainsLive is empty"},
		{"verified without claim", func(e *ledgerEntry) { e.CatalogueHolds = false }, "holds=true"},
		{"bad status", func(e *ledgerEntry) { e.Status = "ok" }, "status"},
		{"no tests", func(e *ledgerEntry) { e.NewTests = nil }, "no newTests"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			e := good
			e.NewTests = append([]ledgerTest(nil), good.NewTests...)
			tc.mutate(&e)
			problems := strings.Join(validateLedger(root, moveDownLedger{Entries: []ledgerEntry{e}}), "\n")
			if tc.want == "" && problems != "" {
				t.Fatalf("unexpected problems: %s", problems)
			}
			if tc.want != "" && !strings.Contains(problems, tc.want) {
				t.Fatalf("want problem containing %q, got %q", tc.want, problems)
			}
		})
	}
}
