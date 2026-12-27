package kube

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func TestNormalizePatchDocumentCases(t *testing.T) {
	for _, tc := range []struct {
		name    string
		raw     string
		want    string
		wantErr string
	}{
		{name: "yaml map", raw: "foo: bar\nnested:\n  x: 1\n", want: `{"foo":"bar","nested":{"x":1}}`},
		{name: "json input", raw: `{"spec":{"replicas":3}}`, want: `{"spec":{"replicas":3}}`},
		{name: "nested list of maps", raw: "ops:\n- op: add\n  path: /a\n- op: remove\n  path: /b\n", want: `{"ops":[{"op":"add","path":"/a"},{"op":"remove","path":"/b"}]}`},
		{name: "non-string keys become strings", raw: "1: one\ntrue: yes-key\n", want: `{"1":"one","true":"yes-key"}`},
		{name: "non-string keys nested in a list", raw: "- 2: two\n", want: `[{"2":"two"}]`},
		{name: "empty document is null", raw: "", want: "null"},
		{name: "malformed yaml is wrapped", raw: "a: [1, 2\n", wantErr: "parse patch document"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := NormalizePatchDocument(tc.raw)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("error = %v, want contains %q", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got != tc.want {
				t.Fatalf("got %s want %s", got, tc.want)
			}
		})
	}
}

func TestNormalizePatchFile(t *testing.T) {
	dir := t.TempDir()
	regular := filepath.Join(dir, "patch.yaml")
	if err := os.WriteFile(regular, []byte("spec:\n  replicas: 2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	fifo := filepath.Join(dir, "patch.pipe")
	fifoErr := syscall.Mkfifo(fifo, 0o600)

	for _, tc := range []struct {
		name    string
		path    string
		want    string
		wantErr string
		skip    bool
	}{
		{name: "regular file", path: regular, want: `{"spec":{"replicas":2}}`},
		{name: "directory is rejected", path: dir, wantErr: "is a directory"},
		{name: "missing file is rejected", path: filepath.Join(dir, "missing.yaml"), wantErr: "stat patch file"},
		{name: "fifo is rejected as non-regular", path: fifo, wantErr: "not a regular file", skip: fifoErr != nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.skip {
				t.Skipf("Mkfifo unavailable: %v", fifoErr)
			}
			got, err := NormalizePatchFile(tc.path)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("error = %v, want contains %q", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got != tc.want {
				t.Fatalf("got %s want %s", got, tc.want)
			}
		})
	}
}

func TestWriteOutputFileErrors(t *testing.T) {
	t.Run("parent path is a regular file", func(t *testing.T) {
		blocker := filepath.Join(t.TempDir(), "blocker")
		if err := os.WriteFile(blocker, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		err := WriteOutputFile(filepath.Join(blocker, "out.yaml"), []byte("x"))
		if err == nil || !strings.Contains(err.Error(), "create output directory") {
			t.Fatalf("error = %v", err)
		}
	})
	t.Run("target is a directory", func(t *testing.T) {
		dir := t.TempDir()
		err := WriteOutputFile(dir, []byte("x"))
		if err == nil || !strings.Contains(err.Error(), "write output file") {
			t.Fatalf("error = %v", err)
		}
	})
	t.Run("overwrite truncates previous content", func(t *testing.T) {
		target := filepath.Join(t.TempDir(), "out.yaml")
		if err := WriteOutputFile(target, []byte("long previous content")); err != nil {
			t.Fatal(err)
		}
		if err := WriteOutputFile(target, []byte("new")); err != nil {
			t.Fatal(err)
		}
		if got, _ := os.ReadFile(target); string(got) != "new" {
			t.Fatalf("content = %q", got)
		}
	})
}
