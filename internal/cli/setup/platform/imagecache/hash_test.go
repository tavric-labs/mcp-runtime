package imagecache

import (
	"archive/zip"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// v1RegistryReference is the pre-schema-salt hash of the fixture below.
const v1RegistryReference = "5065022a94c2f0c3"

// v2RegistryReference is the hash of the same fixture under schema v2, before
// godebug lines and the root-module fail-safe were added to the hash inputs.
const v2RegistryReference = "d0117cfa1dfc0bbd"

func TestHashSchemaSaltInvalidatesOldTags(t *testing.T) {
	t.Setenv(baseEpochEnv, "")
	root := registryFixture(t, "FROM scratch\n")
	a, err := ContentHash(root, "e2e-registry")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := ContentHash(root, "e2e-registry")
	if a != b {
		t.Fatalf("hash not stable: %s vs %s", a, b)
	}
	if a == v1RegistryReference {
		t.Fatalf("hash %s equals the v1 (unsalted) value; old tags would still hit", a)
	}
	if a == v2RegistryReference {
		t.Fatalf("hash %s equals the v2 value; v2 tags would still hit", a)
	}
	if hashSchemaVersion != "v3" {
		t.Fatalf("hashSchemaVersion = %q; bump the expectation together with the salt", hashSchemaVersion)
	}
	if hashSchemaVersion == "" || len(a) != hashHexLen {
		t.Fatalf("bad schema version %q or hash %q", hashSchemaVersion, a)
	}
}

func TestContentHashIgnoresUIStaticOutputButNotFrontendSource(t *testing.T) {
	t.Setenv(baseEpochEnv, "x")
	root := t.TempDir()
	mustWrite(t, filepath.Join(root, "go.mod"), "module example\n")
	mustWrite(t, filepath.Join(root, "services", "ui", "Dockerfile"), "FROM scratch\n")
	mustWrite(t, filepath.Join(root, "services", "ui", "main.go"), "package main\nimport _ \"embed\"\n//go:embed static\nvar f string\nfunc main(){}\n")
	mustWrite(t, filepath.Join(root, "services", "ui", "static", "app.js"), "v1")
	mustWrite(t, filepath.Join(root, "services", "ui", "frontend", "src", "app.ts"), "v1")
	mustWrite(t, filepath.Join(root, "services", "ui", "frontend", "package-lock.json"), "{}")
	base, err := ContentHash(root, "ui")
	if err != nil {
		t.Fatal(err)
	}
	mustWrite(t, filepath.Join(root, "services", "ui", "static", "app.js"), "v2 rebuilt by Dockerfile")
	mustWrite(t, filepath.Join(root, "services", "ui", "static", "new.js"), "new")
	if got, _ := ContentHash(root, "ui"); got != base {
		t.Fatalf("static output changed the ui hash: %s vs %s", got, base)
	}
	mustWrite(t, filepath.Join(root, "services", "ui", "frontend", "src", "app.ts"), "v2")
	if got, _ := ContentHash(root, "ui"); got == base {
		t.Fatal("frontend source edit did not change the ui hash")
	}
	afterSrc, _ := ContentHash(root, "ui")
	mustWrite(t, filepath.Join(root, "services", "ui", "frontend", "package-lock.json"), `{"v":2}`)
	if got, _ := ContentHash(root, "ui"); got == afterSrc {
		t.Fatal("package-lock edit did not change the ui hash")
	}
	mustWrite(t, filepath.Join(root, "services", "ui", "main.go"), "package main\nimport _ \"embed\"\n//go:embed static\nvar f string\nfunc main(){ _ = 1 }\n")
	if got, _ := ContentHash(root, "ui"); got == afterSrc {
		t.Fatal("go source edit did not change the ui hash")
	}
}

// --- module narrowing -------------------------------------------------------

func publishModule(t *testing.T, proxy, path, version string, files map[string]string) {
	t.Helper()
	dir := filepath.Join(proxy, filepath.FromSlash(path), "@v")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	mustWrite(t, filepath.Join(dir, version+".info"), fmt.Sprintf(`{"Version":%q,"Time":"2024-01-01T00:00:00Z"}`, version))
	gomod := "module " + path + "\n\ngo 1.21\n"
	mustWrite(t, filepath.Join(dir, version+".mod"), gomod)
	zf, err := os.Create(filepath.Join(dir, version+".zip"))
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(zf)
	all := map[string]string{"go.mod": gomod}
	for k, v := range files {
		all[k] = v
	}
	for name, body := range all {
		w, err := zw.Create(path + "@" + version + "/" + name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := zf.Close(); err != nil {
		t.Fatal(err)
	}
}

type moduleFixture struct {
	root string
	env  []string
}

func newModuleFixture(t *testing.T) *moduleFixture {
	t.Helper()
	// go test puts the running toolchain's bin directory first on PATH, so the
	// resolved binary is the toolchain executing this test.
	goBin, err := exec.LookPath("go")
	if err != nil {
		t.Fatalf("go toolchain missing: %v", err)
	}
	t.Setenv("PATH", filepath.Dir(goBin)+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv(baseEpochEnv, "x")
	proxy := t.TempDir()
	for _, m := range []string{"a", "b", "c"} {
		for _, v := range []string{"v1.0.0", "v1.0.1"} {
			publishModule(t, proxy, "example.com/"+m, v, map[string]string{m + ".go": "package " + m + "\n\nconst V = \"" + v + "\"\n"})
		}
	}
	env := []string{
		"GOPROXY=file://" + proxy, "GOSUMDB=off", "GOFLAGS=-modcacherw", "GOTOOLCHAIN=local",
		"GOMODCACHE=" + t.TempDir(), "GONOSUMDB=*", "GOWORK=off",
	}
	for _, kv := range env {
		k, v, _ := strings.Cut(kv, "=")
		t.Setenv(k, v)
	}
	root := t.TempDir()
	mustWrite(t, filepath.Join(root, "services", "ingest", "Dockerfile"), "FROM scratch\n")
	mustWrite(t, filepath.Join(root, "services", "ingest", "main.go"), "package main\n\nimport (\n\t_ \"example.com/a\"\n\t_ \"example.com/b\"\n)\n\nfunc main() {}\n")
	f := &moduleFixture{root: root, env: env}
	f.setGoMod(t, "go 1.21", "v1.0.0", "v1.0.0", "v1.0.0", "")
	return f
}

func (f *moduleFixture) setGoMod(t *testing.T, goLine, a, b, c, extra string) {
	t.Helper()
	body := fmt.Sprintf("module example\n\n%s\n\nrequire (\n\texample.com/a %s\n\texample.com/b %s\n\texample.com/c %s\n)\n%s", goLine, a, b, c, extra)
	mustWrite(t, filepath.Join(f.root, "go.mod"), body)
	mustWrite(t, filepath.Join(f.root, "go.sum"), "")
	goBin, err := exec.LookPath("go")
	if err != nil {
		t.Fatalf("go toolchain missing: %v", err)
	}
	cmd := exec.Command(goBin, "mod", "download", "all")
	cmd.Dir = f.root
	cmd.Env = append(os.Environ(), "GOFLAGS=-mod=mod -modcacherw")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("go mod download: %v\n%s", err, out)
	}
}

func hashIngest(t *testing.T, root string) string {
	t.Helper()
	h, err := ContentHash(root, "ingest")
	if err != nil {
		t.Fatalf("ContentHash: %v", err)
	}
	return h
}

func TestNarrowModulesUnusedModuleRequireBumpKeepsHash(t *testing.T) {
	f := newModuleFixture(t)
	base := hashIngest(t, f.root)
	f.setGoMod(t, "go 1.21", "v1.0.0", "v1.0.0", "v1.0.1", "")
	if got := hashIngest(t, f.root); got != base {
		t.Fatalf("bumping an unused module changed the hash: %s vs %s", got, base)
	}
}

func TestNarrowModulesImportedModuleBumpChangesHash(t *testing.T) {
	f := newModuleFixture(t)
	base := hashIngest(t, f.root)
	f.setGoMod(t, "go 1.21", "v1.0.0", "v1.0.1", "v1.0.0", "")
	if got := hashIngest(t, f.root); got == base {
		t.Fatal("bumping an imported module did not change the hash")
	}
}

func TestNarrowModulesReplaceDirectiveChangesHash(t *testing.T) {
	f := newModuleFixture(t)
	base := hashIngest(t, f.root)
	f.setGoMod(t, "go 1.21", "v1.0.0", "v1.0.0", "v1.0.0", "\nreplace example.com/b v1.0.0 => example.com/b v1.0.1\n")
	if got := hashIngest(t, f.root); got == base {
		t.Fatal("adding a replace directive did not change the hash")
	}
}

func TestNarrowModulesGoDirectiveChangesHash(t *testing.T) {
	f := newModuleFixture(t)
	base := hashIngest(t, f.root)
	f.setGoMod(t, "go 1.22", "v1.0.0", "v1.0.0", "v1.0.0", "")
	if got := hashIngest(t, f.root); got == base {
		t.Fatal("go directive change did not change the hash")
	}
	f.setGoMod(t, "go 1.22\n\ntoolchain go1.22.1", "v1.0.0", "v1.0.0", "v1.0.0", "")
	if got := hashIngest(t, f.root); got == base {
		t.Fatal("toolchain directive change did not change the hash")
	}
}

func TestNarrowModulesFallsBackToFullFilesWithoutModuleInfo(t *testing.T) {
	root := t.TempDir()
	t.Setenv(baseEpochEnv, "x")
	mustWrite(t, filepath.Join(root, "go.mod"), "module example\n")
	mustWrite(t, filepath.Join(root, "go.sum"), "one\n")
	mustWrite(t, filepath.Join(root, "services", "ingest", "Dockerfile"), "FROM scratch\n")
	mustWrite(t, filepath.Join(root, "services", "ingest", "main.go"), "package main\n")
	old := runGoList
	t.Cleanup(func() { runGoList = old })
	for name, out := range map[string]string{
		"no Module field": fmt.Sprintf(`{"Dir":%q,"GoFiles":["main.go"]}`, filepath.Join(root, "services", "ingest")),
		"module w/o sum": fmt.Sprintf(`{"Dir":%q,"GoFiles":["main.go"],"Module":{"Path":"example"}}
{"Dir":"/mod/x","GoFiles":["x.go"],"Module":{"Path":"x.test/x","Version":"v1.0.0"}}`, filepath.Join(root, "services", "ingest")),
	} {
		out := out
		runGoList = func(dir, arch string) ([]byte, error) { return []byte(out), nil }
		before := hashIngest(t, root)
		mustWrite(t, filepath.Join(root, "go.sum"), "two "+name+"\n")
		if got := hashIngest(t, root); got == before {
			t.Fatalf("%s: go.sum edit did not change the hash (no fallback)", name)
		}
		mustWrite(t, filepath.Join(root, "go.sum"), "one\n")
	}
}

func failSafeFixture(t *testing.T) string {
	t.Helper()
	t.Setenv(baseEpochEnv, "x")
	root := t.TempDir()
	mustWrite(t, filepath.Join(root, "test", "e2e", "registry.Dockerfile"), "FROM registry:2.8.3\n")
	return root
}

// A hash input that cannot be trusted must either error or change the hash;
// it must never silently reproduce the baseline (which would allow a stale hit).
func TestContentHashFailSafeMatrix(t *testing.T) {
	baseline := func(t *testing.T) (string, string) {
		root := failSafeFixture(t)
		h, err := ContentHashForPlatform(root, "e2e-registry", "linux/amd64")
		if err != nil {
			t.Fatal(err)
		}
		return root, h
	}
	cases := map[string]func(t *testing.T, root string) (string, error){
		"unreadable Dockerfile": func(t *testing.T, root string) (string, error) {
			df := filepath.Join(root, "test", "e2e", "registry.Dockerfile")
			if err := os.Remove(df); err != nil {
				t.Fatal(err)
			}
			if err := os.Mkdir(df, 0o755); err != nil { // present but unreadable as a file
				t.Fatal(err)
			}
			return ContentHashForPlatform(root, "e2e-registry", "linux/amd64")
		},
		"missing hash input file": func(t *testing.T, root string) (string, error) {
			if err := os.Remove(filepath.Join(root, "test", "e2e", "registry.Dockerfile")); err != nil {
				t.Fatal(err)
			}
			return ContentHashForPlatform(root, "e2e-registry", "linux/amd64")
		},
		"unknown component": func(t *testing.T, root string) (string, error) {
			return ContentHashForPlatform(root, "no-such-component", "linux/amd64")
		},
		"unsupported platform": func(t *testing.T, root string) (string, error) {
			return ContentHashForPlatform(root, "e2e-registry", "linux/s390x")
		},
		"empty spec.Dockerfile": func(t *testing.T, root string) (string, error) {
			// Digest-pinned baseline: an unknown Dockerfile must be treated as
			// floating (epoch mixed in), so the hash differs from the pinned one.
			df := filepath.Join(root, "test", "e2e", "registry.Dockerfile")
			mustWrite(t, df, "FROM registry@sha256:abc\n")
			pinned, err := ContentHashForPlatform(root, "e2e-registry", "linux/amd64")
			if err != nil {
				t.Fatal(err)
			}
			old := Specs["e2e-registry"]
			t.Cleanup(func() { Specs["e2e-registry"] = old })
			spec := old
			spec.Dockerfile = ""
			Specs["e2e-registry"] = spec
			got, err := ContentHashForPlatform(root, "e2e-registry", "linux/amd64")
			if err == nil && got == pinned {
				t.Fatalf("empty spec.Dockerfile reproduced the pinned hash %s", pinned)
			}
			return "", err
		},
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			root, base := baseline(t)
			got, err := mutate(t, root)
			if err == nil && got == base {
				t.Fatalf("%s silently reproduced the baseline hash %s", name, base)
			}
		})
	}
}
