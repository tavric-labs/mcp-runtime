package imagecache

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"hash"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"mcp-runtime/internal/platformrelease"
)

// contextHashSchemaVersion invalidates every context-image cache entry when
// the hashing rules below change. It follows the same bump-on-any-input-change
// semantics as hashSchemaVersion in hash_inputs.go. v2 added the
// Dockerfile-adjacent ignore file, presence-tagged ignore bytes and the
// floating-base freshness epoch.
const contextHashSchemaVersion = "mcp-runtime-context-image-v2"

// maxContextComponentLen bounds the ctx-<name> repository component.
const maxContextComponentLen = 64

// ErrContextUncacheable means the build context cannot be hashed completely
// (for example a symlink points outside it), so it must never be reused.
var ErrContextUncacheable = errors.New("build context cannot be content-hashed safely")

// ContextHash returns a content hash of a Docker build context: the schema
// version, target platform, sorted build args, the Dockerfile bytes and every
// file under ctxDir that .dockerignore does not exclude (relative path, mode,
// size and bytes), plus both ignore files' bytes and, for a floating base image,
// the weekly base epoch. Only .git directories are skipped. Symlinks contribute their
// link text and are never followed; a symlink resolving outside ctxDir returns
// ErrContextUncacheable.
func ContextHash(ctxDir, dockerfile string, buildArgs map[string]string, platform string) (string, error) {
	if platform != "linux/amd64" && platform != "linux/arm64" {
		return "", fmt.Errorf("unsupported image cache platform %q", platform)
	}
	root, err := filepath.Abs(ctxDir)
	if err != nil {
		return "", err
	}
	resolvedRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return "", err
	}
	h := sha256.New()
	writeField(h, contextHashSchemaVersion)
	writeField(h, platform)
	names := make([]string, 0, len(buildArgs))
	for name := range buildArgs {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		writeField(h, name+"="+buildArgs[name])
	}
	dfBytes, err := os.ReadFile(dockerfile) // #nosec G304 -- reads files of the explicit Docker build context being hashed, from a directory walk rooted at it.
	if err != nil {
		return "", fmt.Errorf("read Dockerfile: %w", err)
	}
	writeField(h, string(dfBytes))
	// Floating base tags change upstream without any repository change, so
	// they rotate weekly (shared with the component hashes). An unreadable
	// Dockerfile cannot get here, but would count as floating.
	if dockerfileHasFloatingBase("", dockerfile) {
		writeField(h, "base-epoch")
		writeField(h, baseEpoch())
	}

	// BuildKit uses <Dockerfile>.dockerignore instead of the context
	// .dockerignore when it exists. Both files' bytes always enter the hash
	// (presence-tagged, so absent differs from empty); only the one BuildKit
	// would use drives exclusion.
	ctxIgnore, ctxIgnoreFound, err := readOptional(filepath.Join(root, ".dockerignore"))
	if err != nil {
		return "", fmt.Errorf("read .dockerignore: %w", err)
	}
	adjIgnore, adjIgnoreFound, err := readOptional(dockerfile + ".dockerignore")
	if err != nil {
		return "", fmt.Errorf("read Dockerfile ignore file: %w", err)
	}
	writeOptionalField(h, "ctx-dockerignore", ctxIgnore, ctxIgnoreFound)
	writeOptionalField(h, "dockerfile-dockerignore", adjIgnore, adjIgnoreFound)
	ignoreText := ctxIgnore
	if adjIgnoreFound {
		ignoreText = adjIgnore
	}
	matcher := parseDockerignore(ignoreText)

	var rels []string
	err = filepath.WalkDir(root, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		if rel == "." {
			return nil
		}
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			if d.Name() == ".git" || matcher.skipDir(rel) {
				return filepath.SkipDir
			}
			return nil
		}
		if matcher.excluded(rel) && !alwaysIncluded(rel) {
			return nil
		}
		rels = append(rels, rel)
		return nil
	})
	if err != nil {
		return "", err
	}
	sort.Strings(rels)
	for _, rel := range rels {
		abs := filepath.Join(root, filepath.FromSlash(rel))
		info, err := os.Lstat(abs)
		if err != nil {
			return "", err
		}
		writeField(h, rel)
		writeField(h, fmt.Sprintf("%o", uint32(info.Mode())))
		switch {
		case info.Mode()&os.ModeSymlink != 0:
			link, err := os.Readlink(abs)
			if err != nil {
				return "", err
			}
			if symlinkEscapes(resolvedRoot, abs, link) {
				return "", fmt.Errorf("%w: %s -> %s", ErrContextUncacheable, rel, link)
			}
			writeField(h, link)
		case info.Mode().IsRegular():
			writeField(h, fmt.Sprintf("%d", info.Size()))
			f, err := os.Open(abs) // #nosec G304 -- reads files of the explicit Docker build context being hashed, from a directory walk rooted at it.
			if err != nil {
				return "", err
			}
			_, copyErr := io.Copy(h, f)
			closeErr := f.Close()
			if copyErr != nil {
				return "", copyErr
			}
			if closeErr != nil {
				return "", closeErr
			}
			writeField(h, "")
		default:
			writeField(h, "special")
		}
	}
	return fmt.Sprintf("%x", h.Sum(nil))[:hashHexLen], nil
}

func readOptional(p string) (string, bool, error) {
	b, err := os.ReadFile(p) // #nosec G304 -- reads files of the explicit Docker build context being hashed.
	if err == nil {
		return string(b), true, nil
	}
	if errors.Is(err, fs.ErrNotExist) {
		return "", false, nil
	}
	return "", false, err
}

func writeOptionalField(h hash.Hash, name, body string, found bool) {
	if !found {
		writeField(h, name+":absent")
		return
	}
	writeField(h, name+":present")
	writeField(h, body)
}

func writeField(h hash.Hash, s string) {
	_, _ = fmt.Fprintf(h, "%d:%s\x00", len(s), s)
}

// alwaysIncluded keeps ignore files in the hash even when a pattern names
// them: they change what Docker sends as the build context. That covers the
// root .dockerignore and any <Dockerfile>.dockerignore file in the context.
func alwaysIncluded(rel string) bool {
	return strings.HasSuffix(rel, ".dockerignore")
}

func symlinkEscapes(resolvedRoot, linkPath, target string) bool {
	if !filepath.IsAbs(target) {
		target = filepath.Join(filepath.Dir(linkPath), target)
	}
	target = filepath.Clean(target)
	if resolved, err := filepath.EvalSymlinks(target); err == nil {
		target = resolved
	} else if dir, err := filepath.EvalSymlinks(filepath.Dir(target)); err == nil {
		target = filepath.Join(dir, filepath.Base(target))
	}
	rel, err := filepath.Rel(resolvedRoot, target)
	return err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// dockerignore is a minimal .dockerignore matcher. Supported: blank lines,
// "#" comments, literal paths, a trailing "/", "*", "?", "[...]" classes, "**"
// and "!" negation; patterns are relative to the context root and also match
// everything below a matching directory. A pattern that cannot be parsed is
// skipped, so the hash only ever includes more files than Docker would send; an
// unparseable negation disables every exclusion for the same reason.
type dockerignore struct {
	rules      []ignoreRule
	hasNegate  bool
	includeAll bool
}

type ignoreRule struct {
	re     *regexp.Regexp
	negate bool
}

func parseDockerignore(text string) *dockerignore {
	m := &dockerignore{}
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(strings.TrimSuffix(line, "\r"))
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		negate := false
		if strings.HasPrefix(line, "!") {
			negate = true
			line = strings.TrimSpace(line[1:])
		}
		re, ok := compileIgnorePattern(line)
		if !ok {
			if negate {
				m.includeAll = true
			}
			continue
		}
		if negate {
			m.hasNegate = true
		}
		m.rules = append(m.rules, ignoreRule{re: re, negate: negate})
	}
	return m
}

func compileIgnorePattern(p string) (*regexp.Regexp, bool) {
	p = strings.TrimPrefix(p, "/")
	p = strings.TrimSuffix(p, "/")
	if p == "" || p == "." {
		return nil, false
	}
	for _, part := range strings.Split(p, "/") {
		if part == ".." || part == "" {
			return nil, false
		}
	}
	var b strings.Builder
	b.WriteString("^")
	for i := 0; i < len(p); i++ {
		c := p[i]
		switch c {
		case '*':
			if i+1 < len(p) && p[i+1] == '*' {
				i++
				if i+1 < len(p) && p[i+1] == '/' {
					i++
					b.WriteString("(?:.*/)?")
				} else {
					b.WriteString(".*")
				}
			} else {
				b.WriteString("[^/]*")
			}
		case '?':
			b.WriteString("[^/]")
		case '[':
			end := strings.IndexByte(p[i+1:], ']')
			if end <= 0 {
				return nil, false
			}
			class := p[i+1 : i+1+end]
			if strings.HasPrefix(class, "!") || strings.HasPrefix(class, "^") {
				class = "^" + class[1:]
			}
			if strings.ContainsAny(class, "[") {
				return nil, false
			}
			b.WriteString("[" + strings.ReplaceAll(class, `\`, `\\`) + "]")
			i += 1 + end
		case '\\':
			if i+1 >= len(p) {
				return nil, false
			}
			i++
			b.WriteString(regexp.QuoteMeta(string(p[i])))
		default:
			b.WriteString(regexp.QuoteMeta(string(c)))
		}
	}
	b.WriteString("$")
	re, err := regexp.Compile(b.String())
	if err != nil {
		return nil, false
	}
	return re, true
}

// excluded reports whether rel (slash-separated, relative to the context) is
// excluded; the last matching rule wins, and a rule matches a path or any of
// its parent directories.
func (m *dockerignore) excluded(rel string) bool {
	if m.includeAll {
		return false
	}
	excluded := false
	for _, r := range m.rules {
		if r.matches(rel) {
			excluded = !r.negate
		}
	}
	return excluded
}

func (r ignoreRule) matches(rel string) bool {
	rel = path.Clean(rel)
	for cur := rel; ; {
		if r.re.MatchString(cur) {
			return true
		}
		i := strings.LastIndexByte(cur, '/')
		if i < 0 {
			return false
		}
		cur = cur[:i]
	}
}

// skipDir allows pruning an excluded directory only when no negation could
// re-include something below it.
func (m *dockerignore) skipDir(rel string) bool {
	return !m.hasNegate && m.excluded(rel)
}

// contextComponent derives the registry component ctx-<name> from the image
// repository basename.
func contextComponent(localImage string) (string, error) {
	ref, err := platformrelease.ParseImageRef(localImage)
	if err != nil {
		return "", fmt.Errorf("invalid local image %q: %w", localImage, err)
	}
	name := ref.Path
	if i := strings.LastIndexByte(name, '/'); i >= 0 {
		name = name[i+1:]
	}
	var b strings.Builder
	dash := false
	for _, r := range strings.ToLower(name) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '.' {
			b.WriteRune(r)
			dash = false
			continue
		}
		if !dash {
			b.WriteByte('-')
			dash = true
		}
	}
	name = strings.Trim(b.String(), "-.")
	if name == "" {
		return "", fmt.Errorf("image %q has no usable repository name for a cache component", localImage)
	}
	component := "ctx-" + name
	if len(component) > maxContextComponentLen {
		return "", fmt.Errorf("cache component %q exceeds %d characters", component, maxContextComponentLen)
	}
	return component, nil
}

// EnsureContextImage reuses a previously pushed image for an unchanged Docker
// build context. On a registry hit whose stored content-hash label matches, the
// cached image is pulled and tagged as localImage. Any miss, probe or pull
// error, label mismatch or uncacheable context runs buildFn instead, so the
// outcome is always at least as safe as building. A fresh build is stamped with
// the hash, tagged <registry>/ctx-<name>:<hash>-<arch> and, when opts.Push is
// set, pushed; push or stamp failures never fail the build.
func EnsureContextImage(ctx context.Context, ctxDir, dockerfile string, buildArgs map[string]string, localImage string, opts Options, buildFn func() error) (Result, error) {
	if opts.Platform != "linux/amd64" && opts.Platform != "linux/arm64" {
		return Result{}, fmt.Errorf("unsupported image cache platform %q", opts.Platform)
	}
	if err := validateImageReference("local image", localImage); err != nil {
		return Result{}, err
	}
	component, err := contextComponent(localImage)
	if err != nil {
		return Result{}, err
	}
	if buildFn == nil {
		return Result{}, fmt.Errorf("build function required for %s", component)
	}
	progress := opts.Progress
	if progress == nil {
		progress = func(string) {}
	}
	result := Result{LocalImage: localImage}

	hashValue, err := ContextHash(ctxDir, dockerfile, buildArgs, opts.Platform)
	if err != nil {
		progress(fmt.Sprintf("[image] context hash unavailable for %s (%v); building uncached", component, err))
		if err := buildFn(); err != nil {
			return Result{}, err
		}
		result.Action = ActionBuild
		return result, nil
	}
	registry := opts.Registry
	if registry == "" {
		registry = DefaultRegistry()
	}
	cacheRef := CacheRef(registry, component, hashValue, opts.Platform)
	if err := validateImageReference("cache image", cacheRef); err != nil {
		return Result{}, err
	}
	result.Hash, result.CacheRef = hashValue, cacheRef

	existsFn, pullFn, tagFn, pushFn := opts.ManifestExists, opts.Pull, opts.Tag, opts.PushImage
	inspect, stamp := opts.InspectLabel, opts.StampLabel
	if existsFn == nil {
		existsFn = dockerManifestExists
	}
	if pullFn == nil {
		pullFn = dockerPull
	}
	if tagFn == nil {
		tagFn = dockerTag
	}
	if pushFn == nil {
		pushFn = dockerPush
	}
	if inspect == nil {
		inspect = dockerInspectLabel
	}
	if stamp == nil {
		stamp = dockerStampLabel
	}

	if exists, err := existsFn(ctx, cacheRef); err != nil {
		progress(fmt.Sprintf("[image] cache probe failed for %s (%s): %v; building", component, hashValue, err))
	} else if exists {
		if reused := reuseContextImage(ctx, cacheRef, localImage, hashValue, pullFn, tagFn, inspect, progress); reused {
			progress(fmt.Sprintf("[image] cache hit %s %s", component, hashValue))
			result.Action = ActionReuse
			return result, nil
		}
	}

	progress(fmt.Sprintf("[image] cache miss %s %s; building", component, hashValue))
	if err := buildFn(); err != nil {
		return Result{}, err
	}
	result.Action = ActionBuild
	if err := stamp(ctx, localImage, ContentHashLabel, hashValue); err != nil {
		progress(fmt.Sprintf("[image] cache label stamp failed for %s: %v; not caching", localImage, err))
		return result, nil
	}
	if err := tagFn(ctx, localImage, cacheRef); err != nil {
		progress(fmt.Sprintf("[image] cache tag failed for %s: %v; not caching", cacheRef, err))
		return result, nil
	}
	if opts.Push {
		progress(fmt.Sprintf("[image] pushing cache %s", cacheRef))
		if err := pushFn(ctx, cacheRef); err != nil {
			progress(fmt.Sprintf("[image] cache push failed for %s: %v (continuing)", cacheRef, err))
		}
	}
	return result, nil
}

// reuseContextImage pulls cacheRef, verifies its hash label and tags it as
// localImage. Any failure reports false so the caller rebuilds.
func reuseContextImage(ctx context.Context, cacheRef, localImage, hashValue string,
	pullFn func(context.Context, string) error,
	tagFn func(context.Context, string, string) error,
	inspect func(context.Context, string, string) (string, bool, error),
	progress func(string)) bool {
	if err := pullFn(ctx, cacheRef); err != nil {
		progress(fmt.Sprintf("[image] pull of cached %s failed: %v; building", cacheRef, err))
		return false
	}
	got, found, err := inspect(ctx, cacheRef, ContentHashLabel)
	if err != nil || !found || got != hashValue {
		progress(fmt.Sprintf("[image] cached %s has no matching %s label; building", cacheRef, ContentHashLabel))
		return false
	}
	if err := tagFn(ctx, cacheRef, localImage); err != nil {
		progress(fmt.Sprintf("[image] tag %s -> %s failed: %v; building", cacheRef, localImage, err))
		return false
	}
	return true
}
