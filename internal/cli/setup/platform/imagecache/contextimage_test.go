package imagecache

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// ctxRegistry is an in-memory registry and local docker daemon.
type ctxRegistry struct {
	remote     map[string]string // ref -> hash label
	local      map[string]string // image -> hash label
	existsErr  error
	pushes     []string
	stamped    []string
	pulled     []string
	labelValue func(ref, stored string) string
}

func newCtxRegistry() *ctxRegistry {
	return &ctxRegistry{remote: map[string]string{}, local: map[string]string{}}
}

func (f *ctxRegistry) options(platform string) Options {
	return Options{
		Registry: "ghcr.io/acme/mcp-runtime",
		Platform: platform,
		Push:     true,
		ManifestExists: func(_ context.Context, image string) (bool, error) {
			if f.existsErr != nil {
				return false, f.existsErr
			}
			_, ok := f.remote[image]
			return ok, nil
		},
		Pull: func(_ context.Context, image string) error {
			f.pulled = append(f.pulled, image)
			f.local[image] = f.remote[image]
			return nil
		},
		Tag: func(_ context.Context, source, target string) error {
			f.local[target] = f.local[source]
			return nil
		},
		PushImage: func(_ context.Context, image string) error {
			f.pushes = append(f.pushes, image)
			f.remote[image] = f.local[image]
			return nil
		},
		InspectLabel: func(_ context.Context, image, label string) (string, bool, error) {
			if label != ContentHashLabel {
				return "", false, nil
			}
			v, ok := f.local[image]
			if ok && f.labelValue != nil {
				v = f.labelValue(image, v)
			}
			return v, ok && v != "", nil
		},
		StampLabel: func(_ context.Context, image, _, value string) error {
			f.stamped = append(f.stamped, image)
			f.local[image] = value
			return nil
		},
	}
}

func newContext(t *testing.T) (dir, dockerfile string) {
	t.Helper()
	dir = t.TempDir()
	mustWrite(t, filepath.Join(dir, "Dockerfile"), "FROM scratch\nCOPY app /app\n")
	mustWrite(t, filepath.Join(dir, "app"), "binary-v1")
	mustWrite(t, filepath.Join(dir, "notes", "README.md"), "ignored docs")
	mustWrite(t, filepath.Join(dir, "src", "main.py"), "print(1)")
	mustWrite(t, filepath.Join(dir, ".dockerignore"), "# docs\n\nnotes/\n*.log\n")
	return dir, filepath.Join(dir, "Dockerfile")
}

func hashOf(t *testing.T, dir, df string, args map[string]string, platform string) string {
	t.Helper()
	h, err := ContextHash(dir, df, args, platform)
	if err != nil {
		t.Fatalf("ContextHash: %v", err)
	}
	return h
}

func TestContextHashIgnoredFilesDoNotChangeHash(t *testing.T) {
	dir, df := newContext(t)
	base := hashOf(t, dir, df, nil, "linux/amd64")
	mustWrite(t, filepath.Join(dir, "notes", "README.md"), "different docs")
	mustWrite(t, filepath.Join(dir, "build.log"), "noise")
	if got := hashOf(t, dir, df, nil, "linux/amd64"); got != base {
		t.Fatalf("ignored file changed hash: %s vs %s", got, base)
	}
}

func TestContextHashSensitivity(t *testing.T) {
	dir, df := newContext(t)
	base := hashOf(t, dir, df, nil, "linux/amd64")
	if got := hashOf(t, dir, df, nil, "linux/arm64"); got == base {
		t.Fatal("platform did not change hash")
	}
	if got := hashOf(t, dir, df, map[string]string{"A": "1"}, "linux/amd64"); got == base {
		t.Fatal("build arg did not change hash")
	}
	if a, b := hashOf(t, dir, df, map[string]string{"A": "1"}, "linux/amd64"), hashOf(t, dir, df, map[string]string{"A": "2"}, "linux/amd64"); a == b {
		t.Fatal("build arg value did not change hash")
	}
	args := map[string]string{"A": "1", "B": "2", "C": "3"}
	first := hashOf(t, dir, df, args, "linux/amd64")
	for i := 0; i < 20; i++ {
		if hashOf(t, dir, df, args, "linux/amd64") != first {
			t.Fatal("build arg ordering is not deterministic")
		}
	}
	mustWrite(t, filepath.Join(dir, "src", "main.py"), "print(2)")
	changed := hashOf(t, dir, df, nil, "linux/amd64")
	if changed == base {
		t.Fatal("included file did not change hash")
	}
	mustWrite(t, filepath.Join(dir, "Dockerfile"), "FROM scratch\nCOPY app /app2\n")
	if got := hashOf(t, dir, df, nil, "linux/amd64"); got == changed {
		t.Fatal("Dockerfile did not change hash")
	}
	if err := os.Chmod(filepath.Join(dir, "app"), 0o755); err != nil {
		t.Fatal(err)
	}
	before := hashOf(t, dir, df, nil, "linux/amd64")
	if err := os.Chmod(filepath.Join(dir, "app"), 0o600); err != nil {
		t.Fatal(err)
	}
	if hashOf(t, dir, df, nil, "linux/amd64") == before {
		t.Fatal("file mode did not change hash")
	}
}

func TestContextHashDeterministicAcrossCopies(t *testing.T) {
	a, dfa := newContext(t)
	b, dfb := newContext(t)
	if hashOf(t, a, dfa, nil, "linux/amd64") != hashOf(t, b, dfb, nil, "linux/amd64") {
		t.Fatal("identical trees in different temp dirs hash differently")
	}
}

func TestContextHashExternalDockerfileBytes(t *testing.T) {
	dir, _ := newContext(t)
	ext := filepath.Join(t.TempDir(), "custom.Dockerfile")
	mustWrite(t, ext, "FROM scratch\n")
	h1 := hashOf(t, dir, ext, nil, "linux/amd64")
	mustWrite(t, ext, "FROM busybox\n")
	if hashOf(t, dir, ext, nil, "linux/amd64") == h1 {
		t.Fatal("external Dockerfile bytes did not change hash")
	}
}

func TestContextHashUnparseableIgnorePatternIncludesMore(t *testing.T) {
	dir, df := newContext(t)
	mustWrite(t, filepath.Join(dir, "secret.txt"), "v1")
	mustWrite(t, filepath.Join(dir, ".dockerignore"), "secret.txt\n[unterminated\n")
	// secret.txt is validly ignored; the broken pattern is skipped.
	h1 := hashOf(t, dir, df, nil, "linux/amd64")
	mustWrite(t, filepath.Join(dir, "secret.txt"), "v2")
	if hashOf(t, dir, df, nil, "linux/amd64") != h1 {
		t.Fatal("validly ignored file changed hash")
	}
	// A pattern we cannot parse must not exclude the file it appears to name.
	mustWrite(t, filepath.Join(dir, ".dockerignore"), "[unterminated\n")
	mustWrite(t, filepath.Join(dir, "[unterminated"), "v1")
	h2 := hashOf(t, dir, df, nil, "linux/amd64")
	mustWrite(t, filepath.Join(dir, "[unterminated"), "v2")
	if hashOf(t, dir, df, nil, "linux/amd64") == h2 {
		t.Fatal("unparseable pattern excluded a file")
	}
	// An unparseable negation disables every exclusion.
	mustWrite(t, filepath.Join(dir, ".dockerignore"), "secret.txt\n![bad\n")
	h3 := hashOf(t, dir, df, nil, "linux/amd64")
	mustWrite(t, filepath.Join(dir, "secret.txt"), "v3")
	if hashOf(t, dir, df, nil, "linux/amd64") == h3 {
		t.Fatal("unparseable negation did not include previously excluded file")
	}
}

func TestDockerignoreSubset(t *testing.T) {
	cases := []struct {
		patterns string
		path     string
		excluded bool
	}{
		{"node_modules", "node_modules/a/b.js", true},
		{"node_modules/", "node_modules/a.js", true},
		{"*.log", "a.log", true},
		{"*.log", "sub/a.log", false}, // * does not cross /
		{"**/*.log", "sub/deep/a.log", true},
		{"**/*.log", "a.log", true},
		{"docs/**", "docs/x/y.md", true},
		{"/build", "build/out", true},
		{"/build", "src/build/out", false},
		{"*.md\n!README.md", "README.md", false},
		{"*.md\n!README.md", "CHANGES.md", true},
		{"a?c", "abc", true},
		{"# comment", "# comment", false},
		{"", "x", false},
	}
	for _, c := range cases {
		m := parseDockerignore(c.patterns)
		if got := m.excluded(c.path); got != c.excluded {
			t.Errorf("patterns %q path %q: excluded=%v want %v", c.patterns, c.path, got, c.excluded)
		}
	}
}

func TestContextHashEscapingSymlinkIsRejected(t *testing.T) {
	dir, df := newContext(t)
	outside := t.TempDir()
	mustWrite(t, filepath.Join(outside, "x"), "x")
	if err := os.Symlink(filepath.Join(outside, "x"), filepath.Join(dir, "escape")); err != nil {
		requireSymlinks(t, err)
	}
	if _, err := ContextHash(dir, df, nil, "linux/amd64"); !errors.Is(err, ErrContextUncacheable) {
		t.Fatalf("want ErrContextUncacheable, got %v", err)
	}
}

func TestContextHashInContextSymlinkUsesLinkText(t *testing.T) {
	dir, df := newContext(t)
	if err := os.Symlink("app", filepath.Join(dir, "link")); err != nil {
		requireSymlinks(t, err)
	}
	h1 := hashOf(t, dir, df, nil, "linux/amd64")
	if err := os.Remove(filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("src/main.py", filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}
	if hashOf(t, dir, df, nil, "linux/amd64") == h1 {
		t.Fatal("symlink target text did not change hash")
	}
}

func TestEnsureContextImageReuseAndRebuild(t *testing.T) {
	dir, df := newContext(t)
	reg := newCtxRegistry()
	opts := reg.options("linux/amd64")
	const local = "registry.registry.svc.cluster.local:5000/policy-mcp-server:e2e"
	builds := 0
	build := func() error {
		builds++
		reg.local[local] = "unstamped"
		return nil
	}
	res, err := EnsureContextImage(context.Background(), dir, df, nil, local, opts, build)
	if err != nil || res.Action != ActionBuild || builds != 1 {
		t.Fatalf("first call: %+v err=%v builds=%d", res, err, builds)
	}
	wantRef := CacheRef(opts.Registry, "ctx-policy-mcp-server", res.Hash, "linux/amd64")
	if res.CacheRef != wantRef {
		t.Fatalf("cache ref %q, want %q", res.CacheRef, wantRef)
	}
	if len(reg.pushes) != 1 || reg.pushes[0] != wantRef {
		t.Fatalf("pushes = %v", reg.pushes)
	}
	if reg.local[wantRef] != res.Hash {
		t.Fatalf("cache image not stamped with hash: %q", reg.local[wantRef])
	}

	delete(reg.local, local)
	res2, err := EnsureContextImage(context.Background(), dir, df, nil, local, opts, build)
	if err != nil || res2.Action != ActionReuse || builds != 1 {
		t.Fatalf("second call: %+v err=%v builds=%d", res2, err, builds)
	}
	if _, ok := reg.local[local]; !ok {
		t.Fatal("local tag not restored on reuse")
	}

	mustWrite(t, filepath.Join(dir, "notes", "README.md"), "ignored edit")
	if res3, err := EnsureContextImage(context.Background(), dir, df, nil, local, opts, build); err != nil || res3.Action != ActionReuse {
		t.Fatalf("ignored edit forced rebuild: %+v %v", res3, err)
	}
	mustWrite(t, filepath.Join(dir, "src", "main.py"), "print(3)")
	if res4, err := EnsureContextImage(context.Background(), dir, df, nil, local, opts, build); err != nil || res4.Action != ActionBuild || builds != 2 {
		t.Fatalf("included edit: %+v %v builds=%d", res4, err, builds)
	}
}

func TestEnsureContextImagePlatformChangesRef(t *testing.T) {
	dir, df := newContext(t)
	reg := newCtxRegistry()
	build := func() error { return nil }
	a, err := EnsureContextImage(context.Background(), dir, df, nil, "demo:e2e", reg.options("linux/amd64"), build)
	if err != nil {
		t.Fatal(err)
	}
	b, err := EnsureContextImage(context.Background(), dir, df, nil, "demo:e2e", reg.options("linux/arm64"), build)
	if err != nil {
		t.Fatal(err)
	}
	if a.CacheRef == b.CacheRef || b.Action != ActionBuild {
		t.Fatalf("platform did not split refs: %+v %+v", a, b)
	}
}

func TestEnsureContextImageRegistryErrorBuilds(t *testing.T) {
	dir, df := newContext(t)
	reg := newCtxRegistry()
	reg.existsErr = errors.New("registry unreachable")
	builds := 0
	res, err := EnsureContextImage(context.Background(), dir, df, nil, "demo:e2e", reg.options("linux/amd64"), func() error { builds++; return nil })
	if err != nil || res.Action != ActionBuild || builds != 1 {
		t.Fatalf("%+v %v builds=%d", res, err, builds)
	}
}

func TestEnsureContextImageMismatchedLabelRebuilds(t *testing.T) {
	dir, df := newContext(t)
	reg := newCtxRegistry()
	builds := 0
	build := func() error { builds++; return nil }
	opts := reg.options("linux/amd64")
	res, err := EnsureContextImage(context.Background(), dir, df, nil, "demo:e2e", opts, build)
	if err != nil {
		t.Fatal(err)
	}
	reg.labelValue = func(string, string) string { return "deadbeef" }
	res2, err := EnsureContextImage(context.Background(), dir, df, nil, "demo:e2e", opts, build)
	if err != nil || res2.Action != ActionBuild || builds != 2 {
		t.Fatalf("mismatched label: %+v %v builds=%d (first %s)", res2, err, builds, res.Hash)
	}
}

func TestEnsureContextImageBuildFailureAndNoPushWhenDisabled(t *testing.T) {
	dir, df := newContext(t)
	reg := newCtxRegistry()
	opts := reg.options("linux/amd64")
	boom := errors.New("boom")
	if _, err := EnsureContextImage(context.Background(), dir, df, nil, "demo:e2e", opts, func() error { return boom }); !errors.Is(err, boom) {
		t.Fatalf("want build error, got %v", err)
	}
	opts.Push = false
	if _, err := EnsureContextImage(context.Background(), dir, df, nil, "demo:e2e", opts, func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	if len(reg.pushes) != 0 {
		t.Fatalf("pushed with Push disabled: %v", reg.pushes)
	}
}

func TestEnsureContextImageEscapingSymlinkBuildsUncached(t *testing.T) {
	dir, df := newContext(t)
	outside := t.TempDir()
	mustWrite(t, filepath.Join(outside, "x"), "x")
	if err := os.Symlink(filepath.Join(outside, "x"), filepath.Join(dir, "escape")); err != nil {
		requireSymlinks(t, err)
	}
	reg := newCtxRegistry()
	builds := 0
	res, err := EnsureContextImage(context.Background(), dir, df, nil, "demo:e2e", reg.options("linux/amd64"), func() error { builds++; return nil })
	if err != nil || res.Action != ActionBuild || builds != 1 || len(reg.pushes) != 0 || res.CacheRef != "" {
		t.Fatalf("%+v %v builds=%d pushes=%v", res, err, builds, reg.pushes)
	}
}

func TestEnsureContextImageRejectsBadInput(t *testing.T) {
	dir, df := newContext(t)
	reg := newCtxRegistry()
	if _, err := EnsureContextImage(context.Background(), dir, df, nil, "demo:e2e", reg.options("linux/s390x"), nil); err == nil {
		t.Fatal("unsupported platform accepted")
	}
	if _, err := EnsureContextImage(context.Background(), dir, df, nil, "not a ref!", reg.options("linux/amd64"), nil); err == nil {
		t.Fatal("invalid local image accepted")
	}
}

func TestContextComponentSanitizes(t *testing.T) {
	cases := map[string]string{
		"registry.local:5000/team/my_server:e2e": "ctx-my-server",
		"policy-mcp-server:e2e":                  "ctx-policy-mcp-server",
	}
	for image, want := range cases {
		got, err := contextComponent(image)
		if err != nil || got != want {
			t.Errorf("%s: got %q err %v, want %q", image, got, err, want)
		}
	}
	if _, err := contextComponent("host/" + strings.Repeat("a", 200) + ":x"); err == nil {
		t.Error("overlong component accepted")
	}
}

func TestSpecsDockerfilesExistAndDoctorSmokeMapped(t *testing.T) {
	_, thisFile, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("cannot locate test source")
	}
	repoRoot := thisFile
	for i := 0; i < 5; i++ { // imagecache -> platform -> setup -> cli -> internal -> repo
		repoRoot = filepath.Dir(repoRoot)
	}
	repoRoot = filepath.Dir(repoRoot)
	if _, err := os.Stat(filepath.Join(repoRoot, "go.mod")); err != nil {
		t.Fatalf("repo root %s has no go.mod: %v", repoRoot, err)
	}
	for name, spec := range Specs {
		if spec.Dockerfile == "" {
			continue
		}
		if _, err := os.Stat(filepath.Join(repoRoot, filepath.FromSlash(spec.Dockerfile))); err != nil {
			t.Errorf("spec %s Dockerfile %s: %v", name, spec.Dockerfile, err)
		}
	}
	if got := ComponentFromLocalImage("mcp-runtime-doctor-smoke:latest"); got != "doctor-smoke" {
		t.Fatalf("doctor-smoke mapping = %q", got)
	}
	if _, ok := Specs["doctor-smoke"]; !ok {
		t.Fatal("doctor-smoke spec missing")
	}
}

// requireSymlinks fails on darwin/linux, where symlinks must work, and skips
// only on other platforms (windows needs developer mode or elevation).
func requireSymlinks(t *testing.T, err error) {
	t.Helper()
	if runtime.GOOS == "darwin" || runtime.GOOS == "linux" {
		t.Fatalf("os.Symlink must work on %s: %v", runtime.GOOS, err)
	}
	t.Skipf("symlinks unsupported on %s: %v", runtime.GOOS, err)
}

func TestContextHashDockerfileAdjacentIgnoreIsHonored(t *testing.T) {
	dir, df := newContext(t)
	mustWrite(t, filepath.Join(dir, "gen", "out.txt"), "generated-v1")
	// BuildKit prefers Dockerfile.dockerignore over the context .dockerignore,
	// so only its patterns decide what is sent: gen/ is excluded, notes/ is not.
	mustWrite(t, df+".dockerignore", "gen/\n")
	base := hashOf(t, dir, df, nil, "linux/amd64")

	mustWrite(t, filepath.Join(dir, "gen", "out.txt"), "generated-v2")
	if got := hashOf(t, dir, df, nil, "linux/amd64"); got != base {
		t.Fatalf("file excluded by Dockerfile.dockerignore changed hash: %s vs %s", got, base)
	}
	// notes/ is excluded only by ctx/.dockerignore, which BuildKit ignores here.
	mustWrite(t, filepath.Join(dir, "notes", "README.md"), "now relevant")
	if got := hashOf(t, dir, df, nil, "linux/amd64"); got == base {
		t.Fatal("file excluded only by the shadowed ctx/.dockerignore must be hashed")
	}
}

func TestContextHashHashesBothIgnoreFilesVerbatim(t *testing.T) {
	dir, df := newContext(t)
	mustWrite(t, df+".dockerignore", "gen/\n")
	base := hashOf(t, dir, df, nil, "linux/amd64")

	// A comment-only edit changes no matcher behavior but must change the hash.
	mustWrite(t, df+".dockerignore", "gen/\n# comment\n")
	afterAdjacent := hashOf(t, dir, df, nil, "linux/amd64")
	if afterAdjacent == base {
		t.Fatal("editing Dockerfile.dockerignore did not change the hash")
	}
	mustWrite(t, filepath.Join(dir, ".dockerignore"), "# docs\n\nnotes/\n*.log\n# comment\n")
	if got := hashOf(t, dir, df, nil, "linux/amd64"); got == afterAdjacent {
		t.Fatal("editing the shadowed ctx/.dockerignore did not change the hash")
	}
}

func TestContextHashAdjacentIgnoreOutsideContextAndAbsence(t *testing.T) {
	ctx := t.TempDir()
	mustWrite(t, filepath.Join(ctx, "app"), "bin")
	dfDir := t.TempDir()
	df := filepath.Join(dfDir, "Dockerfile")
	mustWrite(t, df, "FROM scratch\nCOPY app /app\n")
	base := hashOf(t, ctx, df, nil, "linux/amd64")
	mustWrite(t, df+".dockerignore", "app\n")
	if got := hashOf(t, ctx, df, nil, "linux/amd64"); got == base {
		t.Fatal("adding an adjacent ignore file outside the context did not change the hash")
	}
	// An empty ignore file differs from an absent one.
	mustWrite(t, df+".dockerignore", "")
	empty := hashOf(t, ctx, df, nil, "linux/amd64")
	if err := os.Remove(df + ".dockerignore"); err != nil {
		t.Fatal(err)
	}
	if got := hashOf(t, ctx, df, nil, "linux/amd64"); got != base || got == empty {
		t.Fatalf("absent vs empty ignore file not distinguished (base %s empty %s got %s)", base, empty, got)
	}
}

func ctxHashAt(t *testing.T, at time.Time, dir, df string) string {
	t.Helper()
	old := now
	now = func() time.Time { return at }
	t.Cleanup(func() { now = old })
	return hashOf(t, dir, df, nil, "linux/amd64")
}

func TestContextHashBaseEpoch(t *testing.T) {
	t.Setenv(baseEpochEnv, "")
	week1 := time.Date(2026, 3, 2, 10, 0, 0, 0, time.UTC) // Monday, ISO week 10
	sameWeek := time.Date(2026, 3, 8, 23, 0, 0, 0, time.UTC)
	week2 := time.Date(2026, 3, 9, 1, 0, 0, 0, time.UTC)

	t.Run("floating base rotates weekly", func(t *testing.T) {
		dir, df := newContext(t)
		mustWrite(t, df, "FROM alpine:3.20\nCOPY app /app\n")
		a := ctxHashAt(t, week1, dir, df)
		if b := ctxHashAt(t, sameWeek, dir, df); b != a {
			t.Fatalf("hash changed inside a week: %s vs %s", a, b)
		}
		if c := ctxHashAt(t, week2, dir, df); c == a {
			t.Fatal("floating base hash did not change across ISO weeks")
		}
	})
	t.Run("digest pinned base is stable", func(t *testing.T) {
		dir, df := newContext(t)
		mustWrite(t, df, "FROM alpine:3.20@sha256:"+strings.Repeat("a", 64)+"\nCOPY app /app\n")
		if a, c := ctxHashAt(t, week1, dir, df), ctxHashAt(t, week2, dir, df); a != c {
			t.Fatalf("pinned hash changed across weeks: %s vs %s", a, c)
		}
	})
	t.Run("env override replaces the week", func(t *testing.T) {
		dir, df := newContext(t)
		mustWrite(t, df, "FROM python:3.12-alpine\n")
		t.Setenv(baseEpochEnv, "pinned-1")
		a, c := ctxHashAt(t, week1, dir, df), ctxHashAt(t, week2, dir, df)
		if a != c {
			t.Fatalf("override should freeze the epoch: %s vs %s", a, c)
		}
		t.Setenv(baseEpochEnv, "pinned-2")
		if d := ctxHashAt(t, week1, dir, df); d == a {
			t.Fatal("changing the override did not change the hash")
		}
	})
	t.Run("unresolved ARG base counts as floating", func(t *testing.T) {
		dir, df := newContext(t)
		mustWrite(t, df, "ARG BASE=alpine\nFROM ${BASE}\n")
		if a, c := ctxHashAt(t, week1, dir, df), ctxHashAt(t, week2, dir, df); a == c {
			t.Fatal("ARG-substituted base must be treated as floating")
		}
	})
}
