package imagecache

// TODO(open requirement, security review fix 2): digest recording and
// verification of pulled cache images is NOT implemented. The content-hash
// label is provenance-by-convention only and must not be treated as
// authenticity: anyone able to push to a read registry can stamp any label.
// Until a digest manifest or attestation is recorded at push time and verified
// after pull, the trusted GHCR namespace must stay writable only by the warm
// workflow, and no consumer (release gate, staging) may rely on
// E2E_IMAGE_CACHE_REQUIRE_LABEL=1 as a trust boundary. Implement this before
// any consumer sets REQUIRE_LABEL=1. Tracked by
// TestDigestVerificationOpenRequirement.

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"

	"mcp-runtime/internal/platformrelease"
)

const (
	ActionReuse = "reuse"
	ActionBuild = "build"

	// ContentHashLabel is stored on the single local :latest image. The next
	// run compares the checkout hash to this label and rebuilds only on a miss.
	ContentHashLabel = "mcp-runtime.e2e-content-hash"

	envImageCache         = "E2E_IMAGE_CACHE"
	envSetupImageCache    = "MCP_SETUP_IMAGE_CACHE"
	envGHCRPush           = "E2E_GHCR_PUSH"
	envImageCacheRegistry = "E2E_IMAGE_CACHE_REGISTRY"
	envRepoOwner          = "GITHUB_REPOSITORY_OWNER"
)

// Options controls GHCR pull/push behavior for EnsureLocalImage.
type Options struct {
	// Registry is the GHCR prefix without trailing slash, e.g.
	// ghcr.io/mcp-runtime/mcp-runtime. Empty uses DefaultRegistry().
	Registry string
	// Platform is the architecture of the image being built or reused.
	Platform string
	// Push enables pushing newly built images to GHCR.
	Push bool
	// Progress receives human-readable status lines (may be nil).
	Progress func(string)
	// Out receives docker command output (may be nil).
	Out io.Writer
	// ReadRegistries are probed in order for a cache hit. Empty means only
	// Registry. Images are never pushed to a read registry.
	ReadRegistries []string
	// Scope (e.g. pr-123) redirects writes to <Registry>/pr-cache/<scope>/ and
	// adds that scratch ref as the last read ref.
	Scope string
	// RequireLabel treats a pulled image without a content-hash label as a miss.
	RequireLabel bool
	// PushAllowed gates pushing; nil means allowed.
	PushAllowed func() bool

	// Injectable for tests.
	ManifestExists func(ctx context.Context, image string) (bool, error)
	Pull           func(ctx context.Context, image string) error
	Tag            func(ctx context.Context, source, target string) error
	PushImage      func(ctx context.Context, image string) error
	InspectLabel   func(ctx context.Context, image, label string) (value string, found bool, err error)
	StampLabel     func(ctx context.Context, image, label, value string) error
	PruneDangling  func(ctx context.Context) error
}

// Result describes whether EnsureLocalImage reused or built.
type Result struct {
	Action     string
	Hash       string
	CacheRef   string
	LocalImage string
}

// Enabled reports whether content-hash GHCR caching is turned on.
// Opt in with E2E_IMAGE_CACHE=1 or MCP_SETUP_IMAGE_CACHE=1.
// E2E_IMAGE_CACHE=0 disables even when setup cache is set.
// E2E_IMAGE_CACHE=local is the VM Docker cache and is not GHCR.
func Enabled() bool {
	switch strings.TrimSpace(os.Getenv(envImageCache)) {
	case "0", "local":
		return false
	case "1":
		return true
	default:
		return strings.TrimSpace(os.Getenv(envSetupImageCache)) == "1"
	}
}

// LocalLatest reports whether reuse compares the checkout hash to the single
// local Docker image instead of a registry of historical tags.
func LocalLatest() bool {
	return strings.TrimSpace(os.Getenv(envImageCache)) == "local"
}

// PushEnabled reports whether newly built images should be pushed to GHCR.
func PushEnabled() bool {
	return strings.TrimSpace(os.Getenv(envGHCRPush)) == "1"
}

// DefaultRegistry returns ghcr.io/<owner>/mcp-runtime.
func DefaultRegistry() string {
	if v := strings.TrimSpace(os.Getenv(envImageCacheRegistry)); v != "" {
		return strings.TrimRight(v, "/")
	}
	owner := strings.TrimSpace(os.Getenv(envRepoOwner))
	if owner == "" {
		owner = "mcp-runtime"
	}
	return fmt.Sprintf("ghcr.io/%s/mcp-runtime", owner)
}

// CacheRef builds ghcr.io/.../<component>:<hash>-<architecture>.
func CacheRef(registry, component, hash, platform string) string {
	reg := strings.TrimRight(strings.TrimSpace(registry), "/")
	if reg == "" {
		reg = DefaultRegistry()
	}
	return fmt.Sprintf("%s/%s:%s-%s", reg, component, hash, strings.TrimPrefix(platform, "linux/"))
}

// EnsureLocalImage makes localImage available: on GHCR hash hit pull+retag;
// otherwise run buildFn then optionally push the hash-tagged ref to GHCR.
func EnsureLocalImage(ctx context.Context, repoRoot, component, localImage string, opts Options, buildFn func() error) (Result, error) {
	if opts.Platform != "linux/amd64" && opts.Platform != "linux/arm64" {
		return Result{}, fmt.Errorf("unsupported image cache platform %q", opts.Platform)
	}
	if _, ok := Specs[component]; !ok {
		return Result{}, fmt.Errorf("unknown image cache component %q", component)
	}
	if err := validateImageReference("local image", localImage); err != nil {
		return Result{}, err
	}
	progress := opts.Progress
	if progress == nil {
		progress = func(string) {}
	}
	hash, err := ContentHashForPlatform(repoRoot, component, opts.Platform)
	if err != nil {
		return Result{}, err
	}
	registry := opts.Registry
	if registry == "" {
		registry = DefaultRegistry()
	}
	writeRef := CacheRef(registry, component, hash, opts.Platform)
	if opts.Scope != "" {
		if err := ValidateScope(opts.Scope); err != nil {
			return Result{}, err
		}
		writeRef = scratchRef(registry, opts.Scope, component, hash, opts.Platform)
	}
	if err := validateImageReference("cache image", writeRef); err != nil {
		return Result{}, err
	}
	result := Result{Hash: hash, CacheRef: writeRef, LocalImage: localImage}

	existsFn := opts.ManifestExists
	if existsFn == nil {
		existsFn = dockerManifestExists
	}
	pullFn := opts.Pull
	if pullFn == nil {
		pullFn = dockerPull
	}
	tagFn := opts.Tag
	if tagFn == nil {
		tagFn = dockerTag
	}
	pushFn := opts.PushImage
	if pushFn == nil {
		pushFn = dockerPush
	}

	// Read refs: trusted registries in order, then the scratch ref last.
	readRegs := opts.ReadRegistries
	if len(readRegs) == 0 {
		readRegs = []string{registry}
	}
	var readRefs []string
	seen := map[string]bool{}
	addRead := func(ref string) {
		if seen[ref] {
			return
		}
		seen[ref] = true
		if err := validateImageReference("cache image", ref); err != nil {
			progress(fmt.Sprintf("[image] ignoring invalid read ref: %v", err))
			return
		}
		readRefs = append(readRefs, ref)
	}
	for _, reg := range readRegs {
		addRead(CacheRef(reg, component, hash, opts.Platform))
	}
	if opts.Scope != "" {
		addRead(writeRef)
	}

	for _, ref := range readRefs {
		exists, err := existsFn(ctx, ref)
		if err != nil {
			progress(fmt.Sprintf("[image] cache probe failed for %s (%s) at %s: %v", component, hash, ref, err))
			continue
		}
		if !exists {
			continue
		}
		progress(fmt.Sprintf("[image] cache hit %s %s at %s", component, hash, ref))
		if err := pullFn(ctx, ref); err != nil {
			progress(fmt.Sprintf("[image] cached pull failed for %s: %v; building", ref, err))
			continue
		}
		if opts.InspectLabel != nil {
			got, found, err := opts.InspectLabel(ctx, ref, ContentHashLabel)
			switch {
			case err != nil:
				progress(fmt.Sprintf("[image] cached label check failed for %s: %v; building", ref, err))
				continue
			case found && got != hash:
				progress(fmt.Sprintf("[image] cached %s has content hash %s, want %s; discarding", ref, got, hash))
				continue
			case !found && opts.RequireLabel:
				progress(fmt.Sprintf("[image] cached %s has no %s label; discarding", ref, ContentHashLabel))
				continue
			}
		}
		if err := tagFn(ctx, ref, localImage); err != nil {
			progress(fmt.Sprintf("[image] cached tag failed %s -> %s: %v; building", ref, localImage, err))
			continue
		}
		result.CacheRef = ref
		result.Action = ActionReuse
		return result, nil
	}

	progress(fmt.Sprintf("[image] cache miss %s %s; building", component, hash))
	if buildFn == nil {
		return Result{}, fmt.Errorf("build function required for cache miss on %s", component)
	}
	if err := buildFn(); err != nil {
		return Result{}, err
	}
	if err := tagFn(ctx, localImage, writeRef); err != nil {
		return Result{}, fmt.Errorf("tag %s -> %s: %w", localImage, writeRef, err)
	}
	result.Action = ActionBuild
	if !opts.Push {
		return result, nil
	}
	if opts.PushAllowed != nil && !opts.PushAllowed() {
		progress("[image] push skipped: not trusted ref")
		return result, nil
	}
	if opts.StampLabel != nil {
		// Stamp the cache ref (never :latest) so consumers can verify provenance.
		if err := opts.StampLabel(ctx, writeRef, ContentHashLabel, hash); err != nil {
			progress(fmt.Sprintf("[image] label stamp failed for %s: %v; not pushing", writeRef, err))
			return result, nil
		}
	}
	progress(fmt.Sprintf("[image] pushing cache %s", writeRef))
	if err := pushFn(ctx, writeRef); err != nil {
		// Push failure must not block Kind publish; warn via progress.
		progress(fmt.Sprintf("[image] cache push failed for %s: %v (continuing)", writeRef, err))
	}
	return result, nil
}

// EnsureLocalLatest reuses localImage when its content-hash label matches this
// checkout. A miss builds once, stamps that same tag, and drops the previous
// dangling image. No registry and no historical tags are kept.
func EnsureLocalLatest(ctx context.Context, repoRoot, component, localImage string, opts Options, buildFn func() error) (Result, error) {
	if opts.Platform != "linux/amd64" && opts.Platform != "linux/arm64" {
		return Result{}, fmt.Errorf("unsupported image cache platform %q", opts.Platform)
	}
	if _, ok := Specs[component]; !ok {
		return Result{}, fmt.Errorf("unknown image cache component %q", component)
	}
	if err := validateImageReference("local image", localImage); err != nil {
		return Result{}, err
	}
	progress := opts.Progress
	if progress == nil {
		progress = func(string) {}
	}
	hash, err := ContentHashForPlatform(repoRoot, component, opts.Platform)
	if err != nil {
		return Result{}, err
	}
	result := Result{Hash: hash, LocalImage: localImage}

	inspect := opts.InspectLabel
	if inspect == nil {
		inspect = dockerInspectLabel
	}
	stamp := opts.StampLabel
	if stamp == nil {
		stamp = dockerStampLabel
	}
	prune := opts.PruneDangling
	if prune == nil {
		prune = dockerPruneDangling
	}

	got, found, inspectErr := inspect(ctx, localImage, ContentHashLabel)
	if inspectErr != nil {
		progress(fmt.Sprintf("[image] local cache probe failed for %s (%s): %v; building", component, hash, inspectErr))
	} else if found && got == hash {
		progress(fmt.Sprintf("[image] local cache hit %s %s", component, hash))
		result.Action = ActionReuse
		return result, nil
	}

	progress(fmt.Sprintf("[image] local cache miss %s %s; building", component, hash))
	if buildFn == nil {
		return Result{}, fmt.Errorf("build function required for local cache miss on %s", component)
	}
	if err := buildFn(); err != nil {
		return Result{}, err
	}
	if err := stamp(ctx, localImage, ContentHashLabel, hash); err != nil {
		return Result{}, fmt.Errorf("stamp %s on %s: %w", ContentHashLabel, localImage, err)
	}
	if err := prune(ctx); err != nil {
		progress(fmt.Sprintf("[image] dangling image prune failed: %v", err))
	}
	result.Action = ActionBuild
	return result, nil
}

func dockerInspectLabel(ctx context.Context, image, label string) (string, bool, error) {
	// #nosec G204 -- image and label are validated or constant; no shell is used.
	cmd := exec.CommandContext(ctx, "docker", "image", "inspect", "--format", fmt.Sprintf(`{{ index .Config.Labels %q }}`, label), image)
	output, err := cmd.CombinedOutput()
	if err != nil {
		text := strings.ToLower(string(output) + err.Error())
		if strings.Contains(text, "no such image") || strings.Contains(text, "no such object") {
			return "", false, nil
		}
		return "", false, fmt.Errorf("docker image inspect %s: %w\n%s", image, err, strings.TrimSpace(string(output)))
	}
	value := strings.TrimSpace(string(output))
	if value == "" || value == "<no value>" {
		return "", false, nil
	}
	return value, true, nil
}

func dockerStampLabel(ctx context.Context, image, label, value string) error {
	// A one-layer stamp replaces :latest in place. The previous image ID becomes
	// dangling and is removed, so the daemon keeps a single version.
	dockerfile := fmt.Sprintf("FROM %s\nLABEL %s=%s\n", image, label, value)
	// #nosec G204 -- image is validated before this call; no shell is used.
	cmd := exec.CommandContext(ctx, "docker", "build", "-t", image, "-")
	cmd.Stdin = strings.NewReader(dockerfile)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("docker build label stamp %s: %w\n%s", image, err, strings.TrimSpace(string(out)))
	}
	return nil
}

func dockerPruneDangling(ctx context.Context) error {
	cmd := exec.CommandContext(ctx, "docker", "image", "prune", "-f")
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("docker image prune: %w\n%s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

func dockerManifestExists(ctx context.Context, image string) (bool, error) {
	// #nosec G204 -- image references are parsed and validated before reaching Docker; no shell is used.
	cmd := exec.CommandContext(ctx, "docker", "manifest", "inspect", image)
	output, err := cmd.CombinedOutput()
	if err == nil {
		return true, nil
	}
	text := strings.ToLower(string(output) + err.Error())
	if isRegistryNotFound(text) {
		return false, nil
	}
	return false, fmt.Errorf("docker manifest inspect %s: %w\n%s", image, err, strings.TrimSpace(string(output)))
}

func dockerPull(ctx context.Context, image string) error {
	// #nosec G204 -- image references are parsed and validated before reaching Docker; no shell is used.
	cmd := exec.CommandContext(ctx, "docker", "pull", image)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("docker pull %s: %w\n%s", image, err, strings.TrimSpace(string(out)))
	}
	return nil
}

func dockerTag(ctx context.Context, source, target string) error {
	// #nosec G204 -- both image references are parsed and validated before reaching Docker; no shell is used.
	cmd := exec.CommandContext(ctx, "docker", "tag", source, target)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("docker tag %s %s: %w\n%s", source, target, err, strings.TrimSpace(string(out)))
	}
	return nil
}

func dockerPush(ctx context.Context, image string) error {
	// #nosec G204 -- image references are parsed and validated before reaching Docker; no shell is used.
	cmd := exec.CommandContext(ctx, "docker", "push", image)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("docker push %s: %w\n%s", image, err, strings.TrimSpace(string(out)))
	}
	return nil
}

func validateImageReference(label, image string) error {
	ref, err := platformrelease.ParseImageRef(image)
	if err != nil || ref.String() != image {
		if err == nil {
			err = fmt.Errorf("reference is not canonical")
		}
		return fmt.Errorf("invalid %s %q: %w", label, image, err)
	}
	return nil
}

func isRegistryNotFound(text string) bool {
	for _, needle := range []string{
		"manifest unknown",
		"not found",
		"no such manifest",
		"does not exist",
		"name unknown",
		"401",
		"403",
		"404",
	} {
		if strings.Contains(text, needle) {
			return true
		}
	}
	return false
}
