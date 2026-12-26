package server

import (
	"context"
	"os"
	"strings"

	"mcp-runtime/internal/cli/core"
	"mcp-runtime/internal/cli/setup/platform/imagecache"
)

const envImageCacheContexts = "E2E_IMAGE_CACHE_CONTEXTS"

// ensureContextImage is a test seam for imagecache.EnsureContextImage.
var ensureContextImage = imagecache.EnsureContextImage

// contextCacheEnabled is true only when the GHCR image cache is on and the
// context-image cache is explicitly requested.
func contextCacheEnabled() bool {
	return imagecache.Enabled() && strings.TrimSpace(os.Getenv(envImageCacheContexts)) == "1"
}

// maybeCachedBuild runs buildFn directly unless the content-hash context cache
// is enabled (E2E_IMAGE_CACHE=1 or MCP_SETUP_IMAGE_CACHE=1, plus
// E2E_IMAGE_CACHE_CONTEXTS=1). When enabled, an unchanged build context pulls
// the previously pushed image and tags it as image; otherwise buildFn builds it.
// The image tag is unchanged either way. `server build image` passes no
// --build-arg values, so none are hashed.
func maybeCachedBuild(ctx context.Context, image, dockerfile, contextDir, platform string, buildFn func() error) error {
	if !contextCacheEnabled() {
		return buildFn()
	}
	opts := imagecache.OptionsFromEnv()
	if platform != "linux/amd64" && platform != "linux/arm64" {
		return buildFn()
	}
	opts.Platform = platform
	opts.Progress = func(msg string) { core.Info(msg) }
	_, err := ensureContextImage(ctx, contextDir, dockerfile, nil, image, opts, buildFn)
	return err
}
