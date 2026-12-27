package imagecache

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestContentHashStableAndSensitive(t *testing.T) {
	root := t.TempDir()
	mustWrite(t, filepath.Join(root, "services", "ingest", "Dockerfile"), "FROM scratch\n")
	mustWrite(t, filepath.Join(root, "go.mod"), "module example\n")
	mustWrite(t, filepath.Join(root, "go.sum"), "")
	mustWrite(t, filepath.Join(root, "api", "doc.go"), "package api\n")
	mustWrite(t, filepath.Join(root, "pkg", "used", "used.go"), "package used\n")
	mustWrite(t, filepath.Join(root, "pkg", "unused", "unused.go"), "package unused\n")
	mustWrite(t, filepath.Join(root, "services", "ingest", "main.go"), "package main\nimport _ \"example/pkg/used\"\n")
	mustWrite(t, filepath.Join(root, "test", "e2e", "registry.Dockerfile"), "FROM registry:2.8.3\n")

	h1, err := ContentHash(root, "ingest")
	if err != nil {
		t.Fatalf("ContentHash: %v", err)
	}
	h2, err := ContentHash(root, "ingest")
	if err != nil {
		t.Fatalf("ContentHash second: %v", err)
	}
	if h1 != h2 {
		t.Fatalf("hash not stable: %q vs %q", h1, h2)
	}
	if len(h1) != hashHexLen {
		t.Fatalf("hash length %d, want %d", len(h1), hashHexLen)
	}
	mustWrite(t, filepath.Join(root, "pkg", "unused", "unused.go"), "package unused\n// patchset changes another package\n")
	if got, err := ContentHash(root, "ingest"); err != nil || got != h1 {
		t.Fatalf("unrelated package changed ingest hash: got %q, err %v, want %q", got, err, h1)
	}
	mustWrite(t, filepath.Join(root, "pkg", "used", "used.go"), "package used\n// patchset changes an import\n")
	hUsed, err := ContentHash(root, "ingest")
	if err != nil || hUsed == h1 {
		t.Fatalf("imported package did not change ingest hash: got %q, err %v", hUsed, err)
	}
	registryHash, err := ContentHash(root, "e2e-registry")
	if err != nil {
		t.Fatalf("registry ContentHash: %v", err)
	}

	mustWrite(t, filepath.Join(root, "services", "ingest", "main.go"), "package main\n// change\n")
	h3, err := ContentHash(root, "ingest")
	if err != nil {
		t.Fatalf("ContentHash after change: %v", err)
	}
	if h3 == hUsed {
		t.Fatalf("hash did not change after source edit")
	}
	if got, err := ContentHash(root, "e2e-registry"); err != nil || got != registryHash {
		t.Fatalf("unrelated registry hash changed: got %q, err %v, want %q", got, err, registryHash)
	}

	mustWrite(t, filepath.Join(root, ".dockerignore"), "pkg/generated/\n")
	h4, err := ContentHash(root, "ingest")
	if err != nil {
		t.Fatalf("ContentHash after .dockerignore change: %v", err)
	}
	if h4 == h3 {
		t.Fatal("hash did not change after .dockerignore change")
	}
	if got, err := ContentHash(root, "e2e-registry"); err != nil || got == registryHash {
		t.Fatalf("shared .dockerignore change did not invalidate registry: got %q, err %v", got, err)
	}
}

func TestContentHashTracksTargetArchitecture(t *testing.T) {
	root := t.TempDir()
	mustWrite(t, filepath.Join(root, "go.mod"), "module example\n")
	mustWrite(t, filepath.Join(root, "services", "ingest", "Dockerfile"), "FROM scratch\n")
	mustWrite(t, filepath.Join(root, "services", "ingest", "main.go"), "package main\n")
	mustWrite(t, filepath.Join(root, "services", "ingest", "amd64.go"), "//go:build amd64\n\npackage main\n")
	mustWrite(t, filepath.Join(root, "services", "ingest", "arm64.go"), "//go:build arm64\n\npackage main\n")
	amdBefore, err := ContentHashForPlatform(root, "ingest", "linux/amd64")
	if err != nil {
		t.Fatal(err)
	}
	armBefore, err := ContentHashForPlatform(root, "ingest", "linux/arm64")
	if err != nil {
		t.Fatal(err)
	}
	mustWrite(t, filepath.Join(root, "services", "ingest", "amd64.go"), "//go:build amd64\n\npackage main\n// changed\n")
	amdAfter, err := ContentHashForPlatform(root, "ingest", "linux/amd64")
	if err != nil || amdAfter == amdBefore {
		t.Fatalf("amd64 source change did not invalidate amd64: %q, %v", amdAfter, err)
	}
	armAfter, err := ContentHashForPlatform(root, "ingest", "linux/arm64")
	if err != nil || armAfter != armBefore {
		t.Fatalf("amd64 source change invalidated arm64: %q, %v", armAfter, err)
	}
}

func TestComponentFromLocalImage(t *testing.T) {
	cases := map[string]string{
		"docker.io/library/mcp-runtime-operator:latest": "operator",
		"mcp-gateway:latest":                            "gateway-proxy",
		"mcp-platform-api:latest":                       "platform-api",
		"registry.local/mcp-ui:dev":                     "ui",
		"mcp-runtime-registry:latest":                   "e2e-registry",
		"unknown:latest":                                "",
	}
	for image, want := range cases {
		if got := ComponentFromLocalImage(image); got != want {
			t.Fatalf("ComponentFromLocalImage(%q)=%q want %q", image, got, want)
		}
	}
}

func TestEnsureLocalImageReuseAndBuild(t *testing.T) {
	root := t.TempDir()
	mustWrite(t, filepath.Join(root, "test", "e2e", "registry.Dockerfile"), "FROM registry:2.8.3\n")

	var pulled, tagged, pushed []string
	var builds int
	opts := Options{
		Registry: "ghcr.io/test/mcp-runtime",
		Platform: "linux/amd64",
		Push:     true,
		ManifestExists: func(_ context.Context, image string) (bool, error) {
			return true, nil
		},
		Pull: func(_ context.Context, image string) error {
			pulled = append(pulled, image)
			return nil
		},
		Tag: func(_ context.Context, source, target string) error {
			tagged = append(tagged, source+"->"+target)
			return nil
		},
		PushImage: func(_ context.Context, image string) error {
			pushed = append(pushed, image)
			return nil
		},
	}

	res, err := EnsureLocalImage(context.Background(), root, "e2e-registry", "mcp-runtime-registry:latest", opts, func() error {
		builds++
		return nil
	})
	if err != nil {
		t.Fatalf("reuse: %v", err)
	}
	if res.Action != ActionReuse {
		t.Fatalf("action=%q want reuse", res.Action)
	}
	if builds != 0 {
		t.Fatalf("build called on cache hit")
	}
	if len(pulled) != 1 || len(pushed) != 0 {
		t.Fatalf("pulled=%v pushed=%v", pulled, pushed)
	}
	if res.CacheRef != "ghcr.io/test/mcp-runtime/e2e-registry:"+res.Hash+"-amd64" {
		t.Fatalf("cache reference %q does not include target architecture", res.CacheRef)
	}
	if armRef := CacheRef(opts.Registry, "e2e-registry", res.Hash, "linux/arm64"); armRef == res.CacheRef {
		t.Fatal("different target architectures share a cache reference")
	}

	opts.ManifestExists = func(_ context.Context, image string) (bool, error) {
		return false, nil
	}
	res, err = EnsureLocalImage(context.Background(), root, "e2e-registry", "mcp-runtime-registry:latest", opts, func() error {
		builds++
		return nil
	})
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	if res.Action != ActionBuild {
		t.Fatalf("action=%q want build", res.Action)
	}
	if builds != 1 {
		t.Fatalf("builds=%d want 1", builds)
	}
	if len(pushed) != 1 {
		t.Fatalf("expected push on miss, got %v", pushed)
	}
}

func TestEnsureLocalImageRejectsInvalidReferencesBeforeCallingDocker(t *testing.T) {
	root := t.TempDir()
	mustWrite(t, filepath.Join(root, "test", "e2e", "registry.Dockerfile"), "FROM registry:2.8.3\n")
	for _, image := range []string{"-v", "mcp-runtime-registry:latest;echo bad", " mcp-runtime-registry:latest"} {
		t.Run(image, func(t *testing.T) {
			called := false
			_, err := EnsureLocalImage(context.Background(), root, "e2e-registry", image, Options{
				Platform: "linux/amd64",
				ManifestExists: func(context.Context, string) (bool, error) {
					called = true
					return false, nil
				},
			}, func() error { called = true; return nil })
			if err == nil {
				t.Fatal("expected invalid image reference to fail")
			}
			if called {
				t.Fatal("docker/build callback called for invalid image reference")
			}
		})
	}
}

func TestEnabledAndRegistry(t *testing.T) {
	t.Setenv(envImageCache, "")
	t.Setenv(envSetupImageCache, "")
	if Enabled() {
		t.Fatal("expected disabled by default")
	}
	t.Setenv(envSetupImageCache, "1")
	if !Enabled() {
		t.Fatal("expected enabled with MCP_SETUP_IMAGE_CACHE=1")
	}
	t.Setenv(envImageCache, "0")
	if Enabled() {
		t.Fatal("E2E_IMAGE_CACHE=0 should disable")
	}
	t.Setenv(envImageCache, "1")
	t.Setenv(envSetupImageCache, "")
	if !Enabled() {
		t.Fatal("expected enabled with E2E_IMAGE_CACHE=1")
	}
	t.Setenv(envImageCache, "local")
	if Enabled() {
		t.Fatal("E2E_IMAGE_CACHE=local must not enable GHCR")
	}
	if !LocalLatest() {
		t.Fatal("expected local latest mode")
	}

	t.Setenv(envImageCacheRegistry, "")
	t.Setenv(envRepoOwner, "acme")
	if got := DefaultRegistry(); got != "ghcr.io/acme/mcp-runtime" {
		t.Fatalf("DefaultRegistry=%q", got)
	}
	t.Setenv(envImageCacheRegistry, "ghcr.io/acme/cache/")
	if got := DefaultRegistry(); got != "ghcr.io/acme/cache" {
		t.Fatalf("override DefaultRegistry=%q", got)
	}
}

func TestEnsureLocalLatestKeepsOneImage(t *testing.T) {
	root := t.TempDir()
	mustWrite(t, filepath.Join(root, "test", "e2e", "registry.Dockerfile"), "FROM registry:2.8.3\n")

	var builds, stamps, prunes int
	labels := map[string]string{}
	opts := Options{
		Platform: "linux/amd64",
		InspectLabel: func(_ context.Context, image, label string) (string, bool, error) {
			value, ok := labels[image+"\x00"+label]
			return value, ok, nil
		},
		StampLabel: func(_ context.Context, image, label, value string) error {
			stamps++
			labels[image+"\x00"+label] = value
			return nil
		},
		PruneDangling: func(context.Context) error {
			prunes++
			return nil
		},
	}

	res, err := EnsureLocalLatest(context.Background(), root, "e2e-registry", "mcp-runtime-registry:latest", opts, func() error {
		builds++
		return nil
	})
	if err != nil {
		t.Fatalf("miss: %v", err)
	}
	if res.Action != ActionBuild || builds != 1 || stamps != 1 || prunes != 1 {
		t.Fatalf("miss action=%s builds=%d stamps=%d prunes=%d", res.Action, builds, stamps, prunes)
	}
	if labels["mcp-runtime-registry:latest\x00"+ContentHashLabel] != res.Hash {
		t.Fatalf("stamped hash %q, want %q", labels["mcp-runtime-registry:latest\x00"+ContentHashLabel], res.Hash)
	}

	res, err = EnsureLocalLatest(context.Background(), root, "e2e-registry", "mcp-runtime-registry:latest", opts, func() error {
		builds++
		return nil
	})
	if err != nil {
		t.Fatalf("hit: %v", err)
	}
	if res.Action != ActionReuse || builds != 1 || stamps != 1 {
		t.Fatalf("hit action=%s builds=%d stamps=%d", res.Action, builds, stamps)
	}
}

func mustWrite(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// fakeRegistry is an in-memory registry plus local docker store keyed by ref.
type fakeRegistry struct {
	remote  map[string]string // ref -> content-hash label ("" = no label)
	local   map[string]string
	probed  []string
	pulled  []string
	pushed  []string
	stamped []string
	pullErr map[string]error
	tagErr  error
	probeEr map[string]error
}

func newFakeRegistry() *fakeRegistry {
	return &fakeRegistry{remote: map[string]string{}, local: map[string]string{}, pullErr: map[string]error{}, probeEr: map[string]error{}}
}

func (f *fakeRegistry) opts(registry string) Options {
	return Options{
		Registry: registry,
		Platform: "linux/amd64",
		Push:     true,
		ManifestExists: func(_ context.Context, ref string) (bool, error) {
			f.probed = append(f.probed, ref)
			if err := f.probeEr[ref]; err != nil {
				return false, err
			}
			_, ok := f.remote[ref]
			return ok, nil
		},
		Pull: func(_ context.Context, ref string) error {
			f.pulled = append(f.pulled, ref)
			if err := f.pullErr[ref]; err != nil {
				return err
			}
			f.local[ref] = f.remote[ref]
			return nil
		},
		Tag: func(_ context.Context, src, dst string) error {
			if f.tagErr != nil {
				return f.tagErr
			}
			f.local[dst] = f.local[src]
			return nil
		},
		PushImage: func(_ context.Context, ref string) error {
			f.pushed = append(f.pushed, ref)
			f.remote[ref] = f.local[ref]
			return nil
		},
		InspectLabel: func(_ context.Context, ref, _ string) (string, bool, error) {
			v := f.local[ref]
			return v, v != "", nil
		},
		StampLabel: func(_ context.Context, ref, _ string, value string) error {
			f.stamped = append(f.stamped, ref+"="+value)
			f.local[ref] = value
			return nil
		},
	}
}

func registryRoot(t *testing.T) string {
	root := t.TempDir()
	mustWrite(t, filepath.Join(root, "test", "e2e", "registry.Dockerfile"), "FROM registry:2.8.3\n")
	return root
}

const (
	trustedReg = "ghcr.io/acme/mcp-runtime"
	localImg   = "mcp-runtime-registry:latest"
)

func ensure(t *testing.T, root string, o Options, builds *int) Result {
	t.Helper()
	res, err := EnsureLocalImage(context.Background(), root, "e2e-registry", localImg, o, func() error { *builds++; return nil })
	if err != nil {
		t.Fatalf("EnsureLocalImage: %v", err)
	}
	return res
}

func TestEnsureScenariosExactRefs(t *testing.T) {
	root := registryRoot(t)
	h, err := ContentHashForPlatform(root, "e2e-registry", "linux/amd64")
	if err != nil {
		t.Fatal(err)
	}
	trusted := CacheRef(trustedReg, "e2e-registry", h, "linux/amd64")
	scratch := trustedReg + "/pr-cache/pr-7/e2e-registry:" + h + "-amd64"

	t.Run("trusted hit", func(t *testing.T) {
		f := newFakeRegistry()
		f.remote[trusted] = h
		o := f.opts(trustedReg)
		o.Scope = "pr-7"
		var b int
		res := ensure(t, root, o, &b)
		if res.Action != ActionReuse || b != 0 || !reflect.DeepEqual(f.probed, []string{trusted}) ||
			!reflect.DeepEqual(f.pulled, []string{trusted}) || len(f.pushed) != 0 {
			t.Fatalf("res=%+v builds=%d probed=%v pulled=%v pushed=%v", res, b, f.probed, f.pulled, f.pushed)
		}
	})
	t.Run("trusted miss scratch hit", func(t *testing.T) {
		f := newFakeRegistry()
		f.remote[scratch] = h
		o := f.opts(trustedReg)
		o.Scope = "pr-7"
		var b int
		res := ensure(t, root, o, &b)
		if res.Action != ActionReuse || b != 0 || !reflect.DeepEqual(f.probed, []string{trusted, scratch}) ||
			!reflect.DeepEqual(f.pulled, []string{scratch}) || len(f.pushed) != 0 {
			t.Fatalf("res=%+v probed=%v pulled=%v pushed=%v", res, f.probed, f.pulled, f.pushed)
		}
	})
	t.Run("both miss pushes scratch only", func(t *testing.T) {
		f := newFakeRegistry()
		o := f.opts(trustedReg)
		o.Scope = "pr-7"
		var b int
		res := ensure(t, root, o, &b)
		if res.Action != ActionBuild || b != 1 || !reflect.DeepEqual(f.probed, []string{trusted, scratch}) ||
			len(f.pulled) != 0 || !reflect.DeepEqual(f.pushed, []string{scratch}) {
			t.Fatalf("res=%+v probed=%v pulled=%v pushed=%v", res, f.probed, f.pulled, f.pushed)
		}
		if !reflect.DeepEqual(f.stamped, []string{scratch + "=" + h}) {
			t.Fatalf("stamped=%v: must stamp the cache ref, not :latest", f.stamped)
		}
	})
	t.Run("main pushes trusted", func(t *testing.T) {
		f := newFakeRegistry()
		o := f.opts(trustedReg)
		var b int
		ensure(t, root, o, &b)
		if !reflect.DeepEqual(f.probed, []string{trusted}) || !reflect.DeepEqual(f.pushed, []string{trusted}) {
			t.Fatalf("probed=%v pushed=%v", f.probed, f.pushed)
		}
	})
	t.Run("extra read registry probed in order and never pushed to", func(t *testing.T) {
		f := newFakeRegistry()
		other := "ghcr.io/upstream/mcp-runtime"
		otherRef := CacheRef(other, "e2e-registry", h, "linux/amd64")
		f.remote[otherRef] = h
		o := f.opts(trustedReg)
		o.ReadRegistries = []string{trustedReg, other}
		var b int
		res := ensure(t, root, o, &b)
		if res.Action != ActionReuse || !reflect.DeepEqual(f.probed, []string{trusted, otherRef}) || len(f.pushed) != 0 {
			t.Fatalf("res=%+v probed=%v pushed=%v", res, f.probed, f.pushed)
		}
	})
}

func TestEnsureInvalidScopeRejected(t *testing.T) {
	f := newFakeRegistry()
	o := f.opts(trustedReg)
	o.Scope = "../evil"
	var b int
	if _, err := EnsureLocalImage(context.Background(), registryRoot(t), "e2e-registry", localImg, o, func() error { b++; return nil }); err == nil {
		t.Fatal("invalid scope accepted")
	}
	if b != 0 || len(f.probed) != 0 || len(f.pushed) != 0 {
		t.Fatal("invalid scope reached registry or build")
	}
}

func TestEnsurePullFailureFallsBackToBuild(t *testing.T) {
	root := registryRoot(t)
	f := newFakeRegistry()
	o := f.opts(trustedReg)
	var lines []string
	o.Progress = func(s string) { lines = append(lines, s) }
	o.ManifestExists = func(context.Context, string) (bool, error) { return true, nil }
	o.Pull = func(context.Context, string) error { return errors.New("denied") }
	var b int
	res := ensure(t, root, o, &b)
	if res.Action != ActionBuild || b != 1 {
		t.Fatalf("res=%+v builds=%d", res, b)
	}
	if !strings.Contains(strings.Join(lines, "\n"), "cached pull failed") {
		t.Fatalf("missing log: %v", lines)
	}
	// nil build function stays a hard error.
	if _, err := EnsureLocalImage(context.Background(), root, "e2e-registry", localImg, o, nil); err == nil {
		t.Fatal("expected error with nil buildFn")
	}
}

func TestEnsureTagFailureAfterPullFallsBackToBuild(t *testing.T) {
	root := registryRoot(t)
	f := newFakeRegistry()
	o := f.opts(trustedReg)
	h, _ := ContentHashForPlatform(root, "e2e-registry", "linux/amd64")
	f.remote[CacheRef(trustedReg, "e2e-registry", h, "linux/amd64")] = h
	calls := 0
	inner := o.Tag
	o.Tag = func(ctx context.Context, s, d string) error {
		calls++
		if calls == 1 {
			return errors.New("tag boom")
		}
		return inner(ctx, s, d)
	}
	var b int
	res := ensure(t, root, o, &b)
	if res.Action != ActionBuild || b != 1 {
		t.Fatalf("res=%+v builds=%d", res, b)
	}
}

func TestEnsureLabelVerification(t *testing.T) {
	root := registryRoot(t)
	h, _ := ContentHashForPlatform(root, "e2e-registry", "linux/amd64")
	trusted := CacheRef(trustedReg, "e2e-registry", h, "linux/amd64")

	t.Run("mismatch rebuilds", func(t *testing.T) {
		f := newFakeRegistry()
		f.remote[trusted] = "deadbeef"
		var b int
		res := ensure(t, root, f.opts(trustedReg), &b)
		if res.Action != ActionBuild || b != 1 {
			t.Fatalf("res=%+v builds=%d", res, b)
		}
		if f.local[localImg] == "deadbeef" {
			t.Fatal("poisoned image was tagged as local")
		}
	})
	t.Run("matching accepted", func(t *testing.T) {
		f := newFakeRegistry()
		f.remote[trusted] = h
		var b int
		if res := ensure(t, root, f.opts(trustedReg), &b); res.Action != ActionReuse {
			t.Fatalf("res=%+v", res)
		}
	})
	t.Run("absent accepted by default", func(t *testing.T) {
		f := newFakeRegistry()
		f.remote[trusted] = ""
		var b int
		if res := ensure(t, root, f.opts(trustedReg), &b); res.Action != ActionReuse {
			t.Fatalf("res=%+v", res)
		}
	})
	t.Run("absent rejected when required", func(t *testing.T) {
		f := newFakeRegistry()
		f.remote[trusted] = ""
		o := f.opts(trustedReg)
		o.RequireLabel = true
		var b int
		if res := ensure(t, root, o, &b); res.Action != ActionBuild || b != 1 {
			t.Fatalf("res=%+v builds=%d", res, b)
		}
	})
	t.Run("inspect error rebuilds", func(t *testing.T) {
		f := newFakeRegistry()
		f.remote[trusted] = h
		o := f.opts(trustedReg)
		o.InspectLabel = func(context.Context, string, string) (string, bool, error) { return "", false, errors.New("x") }
		var b int
		if res := ensure(t, root, o, &b); res.Action != ActionBuild {
			t.Fatalf("res=%+v", res)
		}
	})
}

func TestEnsurePushGuard(t *testing.T) {
	root := registryRoot(t)
	f := newFakeRegistry()
	o := f.opts(trustedReg)
	o.PushAllowed = func() bool { return false }
	var lines []string
	o.Progress = func(s string) { lines = append(lines, s) }
	var b int
	res := ensure(t, root, o, &b)
	if res.Action != ActionBuild || len(f.pushed) != 0 {
		t.Fatalf("res=%+v pushed=%v", res, f.pushed)
	}
	if !strings.Contains(strings.Join(lines, "\n"), "push skipped: not trusted ref") {
		t.Fatalf("missing log: %v", lines)
	}
}

func TestStampFailureSkipsPush(t *testing.T) {
	f := newFakeRegistry()
	o := f.opts(trustedReg)
	o.StampLabel = func(context.Context, string, string, string) error { return errors.New("stamp") }
	var b int
	res := ensure(t, registryRoot(t), o, &b)
	if res.Action != ActionBuild || len(f.pushed) != 0 {
		t.Fatalf("res=%+v pushed=%v", res, f.pushed)
	}
}

func TestIsRegistryNotFoundAuthIsMiss(t *testing.T) {
	for _, s := range []string{"unauthorized: 401", "denied: 403 forbidden", "manifest unknown", "404"} {
		if !isRegistryNotFound(s) {
			t.Errorf("%q should be a miss", s)
		}
	}
	if isRegistryNotFound("connection reset by peer") {
		t.Error("network error must not be a miss")
	}
}

func TestEnsureReadOrderTrustedFirstScratchLast(t *testing.T) {
	root := registryRoot(t)
	h, _ := ContentHashForPlatform(root, "e2e-registry", "linux/amd64")
	other := "ghcr.io/upstream/mcp-runtime"
	trusted := CacheRef(trustedReg, "e2e-registry", h, "linux/amd64")
	otherRef := CacheRef(other, "e2e-registry", h, "linux/amd64")
	scratch := trustedReg + "/pr-cache/pr-7/e2e-registry:" + h + "-amd64"
	f := newFakeRegistry()
	o := f.opts(trustedReg)
	o.ReadRegistries = []string{trustedReg, other}
	o.Scope = "pr-7"
	var b int
	ensure(t, root, o, &b)
	if want := []string{trusted, otherRef, scratch}; !reflect.DeepEqual(f.probed, want) {
		t.Fatalf("probe order %v, want %v", f.probed, want)
	}
	if !reflect.DeepEqual(f.pushed, []string{scratch}) {
		t.Fatalf("pushed=%v, want scratch only", f.pushed)
	}
}

func TestEnsureProbeAuthErrorIsMissNotFatal(t *testing.T) {
	root := registryRoot(t)
	f := newFakeRegistry()
	o := f.opts(trustedReg)
	// A 401/403 from docker manifest inspect is classified as a miss.
	o.ManifestExists = func(context.Context, string) (bool, error) {
		if isRegistryNotFound("denied: 403 forbidden") {
			return false, nil
		}
		return false, errors.New("unexpected")
	}
	var b int
	if res := ensure(t, root, o, &b); res.Action != ActionBuild || b != 1 {
		t.Fatalf("res=%+v builds=%d", res, b)
	}
}

// TestEnsurePolicyFromEnv drives the real env policy (guard + scope) through
// EnsureLocalImage with fake docker hooks.
func TestEnsurePolicyFromEnv(t *testing.T) {
	root := registryRoot(t)
	h, _ := ContentHashForPlatform(root, "e2e-registry", "linux/amd64")
	trusted := CacheRef(trustedReg, "e2e-registry", h, "linux/amd64")
	scratch := trustedReg + "/pr-cache/pr-7/e2e-registry:" + h + "-amd64"

	run := func(t *testing.T, ghRef, scope string) *fakeRegistry {
		t.Helper()
		t.Setenv(envImageCacheRegistry, trustedReg)
		t.Setenv(envGHCRPush, "1")
		t.Setenv(envPushRefGuard, "1")
		t.Setenv(envGithubRef, ghRef)
		t.Setenv(envImageCacheScope, scope)
		t.Setenv(envReadRegistries, "")
		t.Setenv("MCP_IMAGE_PLATFORM", "linux/amd64")
		f := newFakeRegistry()
		o := f.opts(trustedReg)
		env := OptionsFromEnv()
		o.Push, o.Scope, o.PushAllowed, o.Registry = env.Push, env.Scope, env.PushAllowed, env.Registry
		var b int
		ensure(t, root, o, &b)
		return f
	}

	t.Run("main without scope pushes trusted", func(t *testing.T) {
		if f := run(t, "refs/heads/main", ""); !reflect.DeepEqual(f.pushed, []string{trusted}) {
			t.Fatalf("pushed=%v", f.pushed)
		}
	})
	for _, ref := range []string{"refs/pull/1/merge", "refs/heads/feature", ""} {
		t.Run("untrusted ref "+ref+" never pushes", func(t *testing.T) {
			if f := run(t, ref, ""); len(f.pushed) != 0 {
				t.Fatalf("pushed=%v", f.pushed)
			}
			if f := run(t, ref, "pr-7"); len(f.pushed) != 0 {
				t.Fatalf("scoped pushed=%v", f.pushed)
			}
		})
	}
	t.Run("PR scope never writes trusted ref even on main", func(t *testing.T) {
		f := run(t, "refs/heads/main", "pr-7")
		for _, p := range f.pushed {
			if p == trusted {
				t.Fatalf("scoped run wrote trusted ref %s", p)
			}
		}
		if !reflect.DeepEqual(f.pushed, []string{scratch}) {
			t.Fatalf("pushed=%v want scratch only", f.pushed)
		}
	})
}

func TestEnsureFailSafeNeverUsesCacheOnUncertainty(t *testing.T) {
	root := registryRoot(t)
	h, _ := ContentHashForPlatform(root, "e2e-registry", "linux/amd64")
	trusted := CacheRef(trustedReg, "e2e-registry", h, "linux/amd64")

	t.Run("inspect error on scoped hit builds", func(t *testing.T) {
		f := newFakeRegistry()
		f.remote[trusted] = h
		o := f.opts(trustedReg)
		o.Scope = "pr-7"
		o.InspectLabel = func(context.Context, string, string) (string, bool, error) { return "", false, errors.New("x") }
		var b int
		res := ensure(t, root, o, &b)
		if res.Action != ActionBuild || b != 1 {
			t.Fatalf("res=%+v builds=%d", res, b)
		}
	})
	t.Run("unreadable hash input errors before any registry call", func(t *testing.T) {
		empty := t.TempDir() // no Dockerfile: hash inputs missing
		f := newFakeRegistry()
		f.remote[trusted] = h
		var b int
		_, err := EnsureLocalImage(context.Background(), empty, "e2e-registry", localImg, f.opts(trustedReg), func() error { b++; return nil })
		if err == nil {
			t.Fatal("missing hash inputs must not succeed")
		}
		if len(f.probed) != 0 || len(f.pulled) != 0 || len(f.pushed) != 0 || len(f.local) != 0 {
			t.Fatalf("cache used despite missing inputs: probed=%v pulled=%v", f.probed, f.pulled)
		}
	})
	t.Run("hit has no side effects beyond reuse", func(t *testing.T) {
		f := newFakeRegistry()
		f.remote[trusted] = h
		var b int
		res := ensure(t, root, f.opts(trustedReg), &b)
		if res.Action != ActionReuse || res.Hash != h || res.LocalImage != localImg || res.CacheRef != trusted {
			t.Fatalf("res=%+v", res)
		}
		if b != 0 || len(f.pushed) != 0 || len(f.stamped) != 0 || f.local[localImg] != h {
			t.Fatalf("builds=%d pushed=%v stamped=%v local=%v", b, f.pushed, f.stamped, f.local)
		}
	})
}
