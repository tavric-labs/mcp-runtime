package imagecache

import (
	"archive/zip"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// v1RegistryReference is the pre-schema-salt hash of the fixture below.
const v1RegistryReference = "5065022a94c2f0c3"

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
	// Resolve the toolchain that is running this test instead of relying on
	// PATH, and put it first on PATH so the production `go list` call agrees.
	goBin := filepath.Join(runtime.GOROOT(), "bin", "go")
	if _, err := os.Stat(goBin); err != nil {
		t.Fatalf("go toolchain missing at %s: %v", goBin, err)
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
	cmd := exec.Command(filepath.Join(runtime.GOROOT(), "bin", "go"), "mod", "download", "all")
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
