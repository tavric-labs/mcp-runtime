package imagecache

import (
	"fmt"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

func TestParseDockerfileBases(t *testing.T) {
	df := `# comment
ARG BASE=golang:1.27
FROM --platform=$BUILDPLATFORM golang:1.27.5 AS build
RUN echo hi
FROM node:22 as frontend
from build AS again
FROM scratch
FROM ${BASE}
FROM \
  --platform=linux/amd64 \
  gcr.io/distroless/static-debian12@sha256:abc AS final
COPY --from=frontend /a /b
FROM frontend
`
	got := parseDockerfileBases(df)
	want := []string{"golang:1.27.5", "node:22", "${BASE}", "gcr.io/distroless/static-debian12@sha256:abc"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("bases = %v, want %v", got, want)
	}
}

func setClock(t *testing.T, at time.Time) {
	t.Helper()
	old := now
	now = func() time.Time { return at }
	t.Cleanup(func() { now = old })
}

func registryFixture(t *testing.T, dockerfile string) string {
	t.Helper()
	root := t.TempDir()
	mustWrite(t, filepath.Join(root, "test", "e2e", "registry.Dockerfile"), dockerfile)
	return root
}

func TestFloatingBaseHashRotatesWeekly(t *testing.T) {
	t.Setenv(baseEpochEnv, "")
	root := registryFixture(t, "FROM registry:2.8.3\n")
	setClock(t, time.Date(2026, 12, 21, 9, 0, 0, 0, time.UTC)) // Monday, week 52
	sameWeekA, err := ContentHash(root, "e2e-registry")
	if err != nil {
		t.Fatal(err)
	}
	setClock(t, time.Date(2026, 12, 27, 23, 0, 0, 0, time.UTC)) // Sunday, same ISO week
	sameWeekB, _ := ContentHash(root, "e2e-registry")
	if sameWeekA != sameWeekB {
		t.Fatalf("same ISO week changed hash: %s vs %s", sameWeekA, sameWeekB)
	}
	setClock(t, time.Date(2026, 12, 28, 0, 0, 1, 0, time.UTC)) // next week
	nextWeek, _ := ContentHash(root, "e2e-registry")
	if nextWeek == sameWeekA {
		t.Fatal("floating base hash did not change in the next week")
	}
}

func TestFloatingBaseEpochEnvOverridesClock(t *testing.T) {
	root := registryFixture(t, "FROM registry:2.8.3\n")
	t.Setenv(baseEpochEnv, "e1")
	setClock(t, time.Date(2026, 1, 5, 0, 0, 0, 0, time.UTC))
	a, _ := ContentHash(root, "e2e-registry")
	setClock(t, time.Date(2026, 6, 5, 0, 0, 0, 0, time.UTC))
	b, _ := ContentHash(root, "e2e-registry")
	if a != b {
		t.Fatalf("explicit epoch must ignore the clock: %s vs %s", a, b)
	}
	t.Setenv(baseEpochEnv, "e2")
	c, _ := ContentHash(root, "e2e-registry")
	if c == a {
		t.Fatal("changing the epoch override did not change the hash")
	}
}

func TestDigestPinnedHashStableAcrossWeeks(t *testing.T) {
	t.Setenv(baseEpochEnv, "")
	root := registryFixture(t, "FROM registry@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef\nFROM scratch\n")
	setClock(t, time.Date(2026, 12, 21, 0, 0, 0, 0, time.UTC))
	a, err := ContentHash(root, "e2e-registry")
	if err != nil {
		t.Fatal(err)
	}
	setClock(t, time.Date(2027, 3, 3, 0, 0, 0, 0, time.UTC))
	b, _ := ContentHash(root, "e2e-registry")
	if a != b {
		t.Fatalf("digest-pinned hash changed across weeks: %s vs %s", a, b)
	}
	t.Setenv(baseEpochEnv, "other")
	if c, _ := ContentHash(root, "e2e-registry"); c != a {
		t.Fatalf("digest-pinned hash must ignore the epoch override: %s vs %s", c, a)
	}
}

func TestMixedPinnedAndFloatingBaseRotates(t *testing.T) {
	t.Setenv(baseEpochEnv, "")
	root := registryFixture(t, "FROM golang:1.27 AS b\nFROM registry@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef\n")
	setClock(t, time.Date(2026, 12, 21, 0, 0, 0, 0, time.UTC))
	a, _ := ContentHash(root, "e2e-registry")
	setClock(t, time.Date(2026, 12, 28, 0, 0, 0, 0, time.UTC))
	b, _ := ContentHash(root, "e2e-registry")
	if a == b {
		t.Fatal("any floating base must rotate the hash")
	}
}

func writeGoMod(t *testing.T, root, rel, body string) {
	t.Helper()
	mustWrite(t, filepath.Join(root, filepath.FromSlash(rel)), body)
}

func TestGoModDirectiveLinesIncludesGodebugBothForms(t *testing.T) {
	root := t.TempDir()
	writeGoMod(t, root, "go.mod", "module example\n\ngo 1.24\n\ntoolchain go1.24.1\n\ngodebug default=go1.21\n\ngodebug (\n\tpanicnil=1\n\t// comment\n\thttplaxcontentlength=1 // trailing\n)\n")
	got, ok := goModDirectiveLines(root, "go.mod")
	if !ok {
		t.Fatal("ok=false for a well-formed go.mod")
	}
	want := []string{
		"go.mod: go 1.24",
		"go.mod: toolchain go1.24.1",
		"go.mod: godebug default=go1.21",
		"go.mod: godebug panicnil=1",
		"go.mod: godebug httplaxcontentlength=1",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("lines = %q, want %q", got, want)
	}
}

func TestGoModDirectiveLinesUnterminatedGodebugBlockIsNotOK(t *testing.T) {
	root := t.TempDir()
	writeGoMod(t, root, "go.mod", "module example\n\ngo 1.24\n\ngodebug (\n\tpanicnil=1\n")
	if _, ok := goModDirectiveLines(root, "go.mod"); ok {
		t.Fatal("unterminated godebug block must return ok=false")
	}
}

func narrowedGodebugFixture(t *testing.T, rootMod string) string {
	t.Helper()
	t.Setenv(baseEpochEnv, "x")
	root := t.TempDir()
	writeGoMod(t, root, "go.mod", rootMod)
	mustWrite(t, filepath.Join(root, "go.sum"), "")
	mustWrite(t, filepath.Join(root, "services", "ingest", "Dockerfile"), "FROM scratch\n")
	mustWrite(t, filepath.Join(root, "services", "ingest", "main.go"), "package main\n")
	old := runGoList
	t.Cleanup(func() { runGoList = old })
	out := fmt.Sprintf(`{"Dir":%q,"GoFiles":["main.go"],"Module":{"Path":"example","Main":true}}`, filepath.Join(root, "services", "ingest"))
	runGoList = func(dir, arch string) ([]byte, error) { return []byte(out), nil }
	return root
}

func TestNarrowModulesRootGodebugEditsChangeHash(t *testing.T) {
	base := "module example\n\ngo 1.24\n"
	root := narrowedGodebugFixture(t, base)
	h0 := hashIngest(t, root)
	writeGoMod(t, root, "go.mod", base+"\ngodebug default=go1.21\n")
	h1 := hashIngest(t, root)
	if h1 == h0 {
		t.Fatal("single-line godebug did not change the hash")
	}
	writeGoMod(t, root, "go.mod", base+"\ngodebug (\n\tpanicnil=1\n)\n")
	h2 := hashIngest(t, root)
	if h2 == h0 || h2 == h1 {
		t.Fatal("block godebug did not change the hash")
	}
	writeGoMod(t, root, "go.mod", base+"\ngodebug (\n\tpanicnil=0\n)\n")
	if hashIngest(t, root) == h2 {
		t.Fatal("editing a block godebug value did not change the hash")
	}
}

func TestNarrowModulesServiceGodebugEditsChangeHash(t *testing.T) {
	root := narrowedGodebugFixture(t, "module example\n\ngo 1.24\n")
	svc := "services/ingest/go.mod"
	writeGoMod(t, root, svc, "module mcp-ingest\n\ngo 1.24\n")
	h0 := hashIngest(t, root)
	writeGoMod(t, root, svc, "module mcp-ingest\n\ngo 1.24\n\ngodebug default=go1.21\n")
	h1 := hashIngest(t, root)
	if h1 == h0 {
		t.Fatal("service single-line godebug did not change the hash")
	}
	writeGoMod(t, root, svc, "module mcp-ingest\n\ngo 1.24\n\ngodebug (\n\tpanicnil=1\n)\n")
	if hashIngest(t, root) == h1 {
		t.Fatal("service block godebug did not change the hash")
	}
}

func TestNarrowModulesUnterminatedGodebugBlockHashesFullFiles(t *testing.T) {
	root := narrowedGodebugFixture(t, "module example\n\ngo 1.24\n\ngodebug (\n\tpanicnil=1\n")
	h0 := hashIngest(t, root)
	mustWrite(t, filepath.Join(root, "go.sum"), "changed\n")
	if hashIngest(t, root) == h0 {
		t.Fatal("go.sum edit must change the hash when the go.mod cannot be parsed")
	}
}

func TestNarrowModulesServiceReachingRootModuleHashesRootFiles(t *testing.T) {
	for name, svcMod := range map[string]string{
		"require": "module mcp-ingest\n\ngo 1.24\n\nrequire mcp-runtime v0.0.0\n",
		"replace": "module mcp-ingest\n\ngo 1.24\n\nreplace mcp-runtime => ../..\n",
		"block":   "module mcp-ingest\n\ngo 1.24\n\nrequire (\n\tmcp-runtime v0.0.0\n)\n\nreplace (\n\tmcp-runtime => ../..\n)\n",
	} {
		root := narrowedGodebugFixture(t, "module mcp-runtime\n\ngo 1.24\n\nrequire example.com/x v1.0.0\n")
		writeGoMod(t, root, "services/ingest/go.mod", svcMod)
		h0 := hashIngest(t, root)
		writeGoMod(t, root, "go.mod", "module mcp-runtime\n\ngo 1.24\n\nrequire example.com/x v1.0.1\n")
		if hashIngest(t, root) == h0 {
			t.Fatalf("%s: root go.mod edit did not change the hash", name)
		}
		h1 := hashIngest(t, root)
		mustWrite(t, filepath.Join(root, "go.sum"), "example.com/x v1.0.1 h1:abc\n")
		if hashIngest(t, root) == h1 {
			t.Fatalf("%s: root go.sum edit did not change the hash", name)
		}
	}
}

func TestNarrowModulesEmptyModulePathHashesFullFiles(t *testing.T) {
	root := narrowedGodebugFixture(t, "module example\n\ngo 1.24\n")
	out := fmt.Sprintf(`{"Dir":%q,"GoFiles":["main.go"],"Module":{"Path":"example","Main":true}}
{"Dir":"/mod/x","GoFiles":["x.go"],"Module":{"Path":"","Version":"v1.0.0","Sum":"h1:a"}}`, filepath.Join(root, "services", "ingest"))
	runGoList = func(dir, arch string) ([]byte, error) { return []byte(out), nil }
	h0 := hashIngest(t, root)
	mustWrite(t, filepath.Join(root, "go.sum"), "edited\n")
	if hashIngest(t, root) == h0 {
		t.Fatal("go.sum edit did not change the hash with an empty module path")
	}
}

func TestBaseEpochWhitespaceOnlyOverrideIsIgnored(t *testing.T) {
	setClock(t, time.Date(2026, 12, 21, 9, 0, 0, 0, time.UTC)) // ISO week 52
	t.Setenv(baseEpochEnv, "")
	clock := baseEpoch()
	for _, v := range []string{" ", "\t", " \n "} {
		t.Setenv(baseEpochEnv, v)
		if got := baseEpoch(); got != clock {
			t.Fatalf("whitespace-only %q: epoch %q, want clock week %q", v, got, clock)
		}
	}
	if clock != "week:2026-W52" {
		t.Fatalf("clock epoch = %q", clock)
	}
}

func TestBaseEpochNonEmptyOverrideIsUsedVerbatim(t *testing.T) {
	setClock(t, time.Date(2026, 12, 21, 9, 0, 0, 0, time.UTC))
	t.Setenv(baseEpochEnv, "2026-W49")
	if got := baseEpoch(); got != "env:2026-W49" {
		t.Fatalf("epoch = %q", got)
	}
}
