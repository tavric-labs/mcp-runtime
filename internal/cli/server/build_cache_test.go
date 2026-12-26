package server

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"mcp-runtime/internal/cli/setup/platform/imagecache"
)

func cacheTestContext(t *testing.T) (dir, dockerfile string) {
	t.Helper()
	dir = t.TempDir()
	dockerfile = filepath.Join(dir, "Dockerfile")
	if err := os.WriteFile(dockerfile, []byte("FROM scratch\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir, dockerfile
}

func stubContextCache(t *testing.T) *int {
	t.Helper()
	calls := 0
	orig := ensureContextImage
	ensureContextImage = func(_ context.Context, _, _ string, _ map[string]string, _ string, _ imagecache.Options, buildFn func() error) (imagecache.Result, error) {
		calls++
		return imagecache.Result{Action: imagecache.ActionReuse}, nil
	}
	t.Cleanup(func() { ensureContextImage = orig })
	return &calls
}

func TestMaybeCachedBuildDisabledRunsBuildDirectly(t *testing.T) {
	dir, df := cacheTestContext(t)
	calls := stubContextCache(t)
	for _, env := range []map[string]string{
		{},
		{"E2E_IMAGE_CACHE": "1"},          // contexts flag missing
		{"E2E_IMAGE_CACHE_CONTEXTS": "1"}, // image cache off
		{"E2E_IMAGE_CACHE": "0", "E2E_IMAGE_CACHE_CONTEXTS": "1"},
		{"E2E_IMAGE_CACHE": "1", "E2E_IMAGE_CACHE_CONTEXTS": "0"},
	} {
		t.Setenv("E2E_IMAGE_CACHE", "")
		t.Setenv("MCP_SETUP_IMAGE_CACHE", "")
		t.Setenv("E2E_IMAGE_CACHE_CONTEXTS", "")
		for k, v := range env {
			t.Setenv(k, v)
		}
		builds := 0
		if err := maybeCachedBuild(context.Background(), "reg/app:e2e", df, dir, "linux/amd64", func() error { builds++; return nil }); err != nil {
			t.Fatal(err)
		}
		if builds != 1 {
			t.Fatalf("env %v: builds = %d, want 1", env, builds)
		}
	}
	if *calls != 0 {
		t.Fatalf("cache consulted %d times while disabled", *calls)
	}
}

func TestMaybeCachedBuildEnabledUsesCache(t *testing.T) {
	dir, df := cacheTestContext(t)
	calls := stubContextCache(t)
	t.Setenv("E2E_IMAGE_CACHE", "1")
	t.Setenv("E2E_IMAGE_CACHE_CONTEXTS", "1")
	builds := 0
	if err := maybeCachedBuild(context.Background(), "reg/app:e2e", df, dir, "linux/amd64", func() error { builds++; return nil }); err != nil {
		t.Fatal(err)
	}
	if *calls != 1 || builds != 0 {
		t.Fatalf("calls=%d builds=%d", *calls, builds)
	}
}

func TestMaybeCachedBuildUnsupportedPlatformBuildsDirectly(t *testing.T) {
	dir, df := cacheTestContext(t)
	calls := stubContextCache(t)
	t.Setenv("E2E_IMAGE_CACHE", "1")
	t.Setenv("E2E_IMAGE_CACHE_CONTEXTS", "1")
	builds := 0
	if err := maybeCachedBuild(context.Background(), "reg/app:e2e", df, dir, "linux/s390x", func() error { builds++; return nil }); err != nil {
		t.Fatal(err)
	}
	if *calls != 0 || builds != 1 {
		t.Fatalf("calls=%d builds=%d", *calls, builds)
	}
}

func TestMaybeCachedBuildPropagatesBuildError(t *testing.T) {
	dir, df := cacheTestContext(t)
	boom := errors.New("boom")
	orig := ensureContextImage
	ensureContextImage = func(_ context.Context, _, _ string, _ map[string]string, _ string, _ imagecache.Options, buildFn func() error) (imagecache.Result, error) {
		return imagecache.Result{}, buildFn()
	}
	t.Cleanup(func() { ensureContextImage = orig })
	t.Setenv("E2E_IMAGE_CACHE", "1")
	t.Setenv("E2E_IMAGE_CACHE_CONTEXTS", "1")
	if err := maybeCachedBuild(context.Background(), "reg/app:e2e", df, dir, "linux/amd64", func() error { return boom }); !errors.Is(err, boom) {
		t.Fatalf("got %v", err)
	}
}

func TestMaybeCachedBuildRelativeDockerfile(t *testing.T) {
	dir, _ := cacheTestContext(t)
	t.Chdir(dir)
	var gotDockerfile string
	orig := ensureContextImage
	ensureContextImage = func(_ context.Context, _, df string, _ map[string]string, _ string, _ imagecache.Options, _ func() error) (imagecache.Result, error) {
		gotDockerfile = df
		return imagecache.Result{}, nil
	}
	t.Cleanup(func() { ensureContextImage = orig })
	t.Setenv("E2E_IMAGE_CACHE", "1")
	t.Setenv("E2E_IMAGE_CACHE_CONTEXTS", "1")
	if err := maybeCachedBuild(context.Background(), "reg/app:e2e", "Dockerfile", ".", "linux/arm64", func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	if gotDockerfile != "Dockerfile" {
		t.Fatalf("dockerfile passed as %q", gotDockerfile)
	}
}
