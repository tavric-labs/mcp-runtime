package assetpath

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestResolveRepoAssetPath(t *testing.T) {
	tempDir := t.TempDir()
	repoRoot := filepath.Join(tempDir, "repo")
	pkgDir := filepath.Join(repoRoot, "internal", "cli")

	if err := os.MkdirAll(filepath.Join(repoRoot, "k8s"), 0o755); err != nil {
		t.Fatalf("mkdir repo k8s: %v", err)
	}
	if err := os.MkdirAll(pkgDir, 0o755); err != nil {
		t.Fatalf("mkdir package dir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(repoRoot, "k8s", "08-platform-api.yaml"), []byte("kind: Service\n"), 0o644); err != nil {
		t.Fatalf("write test manifest: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(repoRoot, "services"), 0o755); err != nil {
		t.Fatalf("mkdir services: %v", err)
	}
	if err := os.WriteFile(filepath.Join(repoRoot, "go.mod"), []byte("module example.com/test\n"), 0o644); err != nil {
		t.Fatalf("write go.mod: %v", err)
	}

	origWD, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	if err := os.Chdir(pkgDir); err != nil {
		t.Fatalf("chdir pkg dir: %v", err)
	}
	t.Cleanup(func() {
		_ = os.Chdir(origWD)
	})

	t.Run("walks upward to repo root", func(t *testing.T) {
		got, err := ResolveRepoAssetPath(filepath.Join("k8s", "08-platform-api.yaml"))
		if err != nil {
			t.Fatalf("ResolveRepoAssetPath() error = %v", err)
		}

		want := filepath.Join(repoRoot, "k8s", "08-platform-api.yaml")
		gotEval, err := filepath.EvalSymlinks(got)
		if err != nil {
			t.Fatalf("EvalSymlinks(got) error = %v", err)
		}
		wantEval, err := filepath.EvalSymlinks(want)
		if err != nil {
			t.Fatalf("EvalSymlinks(want) error = %v", err)
		}
		if gotEval != wantEval {
			t.Fatalf("ResolveRepoAssetPath() = %q, want %q", gotEval, wantEval)
		}
	})

	t.Run("accepts absolute paths", func(t *testing.T) {
		want := filepath.Join(repoRoot, "k8s", "08-platform-api.yaml")
		got, err := ResolveRepoAssetPath(want)
		if err != nil {
			t.Fatalf("ResolveRepoAssetPath() error = %v", err)
		}
		if got != want {
			t.Fatalf("ResolveRepoAssetPath() = %q, want %q", got, want)
		}
	})

	t.Run("resolves repo root for dot context", func(t *testing.T) {
		got, err := ResolveRepoAssetPath(".")
		if err != nil {
			t.Fatalf("ResolveRepoAssetPath(.) error = %v", err)
		}

		gotEval, err := filepath.EvalSymlinks(got)
		if err != nil {
			t.Fatalf("EvalSymlinks(got) error = %v", err)
		}
		wantEval, err := filepath.EvalSymlinks(repoRoot)
		if err != nil {
			t.Fatalf("EvalSymlinks(repoRoot) error = %v", err)
		}
		if gotEval != wantEval {
			t.Fatalf("ResolveRepoAssetPath(.) = %q, want %q", gotEval, wantEval)
		}
	})

	t.Run("errors for missing assets", func(t *testing.T) {
		if _, err := ResolveRepoAssetPath(filepath.Join("k8s", "missing.yaml")); err == nil {
			t.Fatal("expected error for missing asset")
		}
	})
}

func TestIsRepoRootRequiresAllMarkers(t *testing.T) {
	cases := []struct {
		name  string
		files []string
		dirs  []string
		want  bool
	}{
		{"all markers", []string{"go.mod"}, []string{"services", "k8s"}, true},
		{"missing go.mod", nil, []string{"services", "k8s"}, false},
		{"missing services", []string{"go.mod"}, []string{"k8s"}, false},
		{"missing k8s", []string{"go.mod"}, []string{"services"}, false},
		{"empty directory", nil, nil, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			for _, f := range tc.files {
				if err := os.WriteFile(filepath.Join(dir, f), []byte("module x\n"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			for _, d := range tc.dirs {
				if err := os.Mkdir(filepath.Join(dir, d), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			if got := IsRepoRoot(dir); got != tc.want {
				t.Fatalf("IsRepoRoot() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestResolveRepoAssetPathFailsOutsideARepo(t *testing.T) {
	t.Chdir(t.TempDir())

	if _, err := ResolveRepoRoot(); err == nil {
		t.Fatal("ResolveRepoRoot() succeeded outside a repository")
	}
	for _, in := range []string{".", "k8s/anything.yaml"} {
		if got, err := ResolveRepoAssetPath(in); err == nil {
			t.Fatalf("ResolveRepoAssetPath(%q) = %q, want an error outside a repository", in, got)
		}
	}
}

func TestResolveRepoAssetPathMissingAbsolutePath(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "absent.yaml")
	got, err := ResolveRepoAssetPath(missing)
	if err == nil {
		t.Fatalf("ResolveRepoAssetPath(%q) = %q, want an error", missing, got)
	}
	if !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("err = %v, want it to wrap os.ErrNotExist", err)
	}
}
