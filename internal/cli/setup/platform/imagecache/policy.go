package imagecache

import (
	"fmt"
	"os"
	"regexp"
	"runtime"
	"strings"
)

const (
	envReadRegistries  = "E2E_IMAGE_CACHE_READ_REGISTRIES"
	envImageCacheScope = "E2E_IMAGE_CACHE_SCOPE"
	envRequireLabel    = "E2E_IMAGE_CACHE_REQUIRE_LABEL"
	envPushRefGuard    = "E2E_GHCR_PUSH_REF_GUARD"
	envGithubRef       = "GITHUB_REF"

	trustedPushRef = "refs/heads/main"
	scratchPrefix  = "pr-cache"
)

var scopePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)

// ValidateScope checks a scratch cache scope such as pr-123.
func ValidateScope(scope string) error {
	if !scopePattern.MatchString(scope) {
		return fmt.Errorf("invalid image cache scope %q: must match %s", scope, scopePattern.String())
	}
	return nil
}

// PushRefAllowed reports whether the current GITHUB_REF may publish cache
// images: only refs/heads/main. Unset or any other ref is untrusted.
func PushRefAllowed() bool {
	return strings.TrimSpace(os.Getenv(envGithubRef)) == trustedPushRef
}

// ParseReadRegistries splits a comma list, trimming blanks, slashes and
// duplicates while keeping order.
func ParseReadRegistries(raw string) []string {
	var out []string
	seen := map[string]bool{}
	for _, part := range strings.Split(raw, ",") {
		reg := strings.TrimRight(strings.TrimSpace(part), "/")
		if reg == "" || seen[reg] {
			continue
		}
		seen[reg] = true
		out = append(out, reg)
	}
	return out
}

// scratchRef is the PR-scoped cache ref under the write registry.
func scratchRef(registry, scope, component, hash, platform string) string {
	return CacheRef(registry+"/"+scratchPrefix+"/"+scope, component, hash, platform)
}

// OptionsFromEnv fills registries, scope, push policy and docker label
// helpers from environment defaults. With none of the policy variables set the
// behavior is: read and write the trusted registry only.
func OptionsFromEnv() Options {
	platform := strings.TrimSpace(os.Getenv("MCP_IMAGE_PLATFORM"))
	if platform == "" {
		platform = strings.TrimSpace(os.Getenv("DOCKER_DEFAULT_PLATFORM"))
	}
	if platform == "" {
		platform = "linux/" + runtime.GOARCH
	}
	opts := Options{
		Registry:       DefaultRegistry(),
		Platform:       platform,
		Push:           PushEnabled(),
		ReadRegistries: ParseReadRegistries(os.Getenv(envReadRegistries)),
		Scope:          strings.TrimSpace(os.Getenv(envImageCacheScope)),
		RequireLabel:   strings.TrimSpace(os.Getenv(envRequireLabel)) == "1",
		InspectLabel:   dockerInspectLabel,
		StampLabel:     dockerStampLabel,
	}
	if strings.TrimSpace(os.Getenv(envPushRefGuard)) == "1" {
		opts.PushAllowed = PushRefAllowed
	}
	return opts
}
