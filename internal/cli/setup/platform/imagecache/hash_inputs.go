package imagecache

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// hashSchemaVersion is written first into every content hash. Bump it when the
// hash inputs change in a way that must stop old (possibly stale or poisoned)
// tags from being reused.
const hashSchemaVersion = "v2"

// baseEpochEnv overrides the freshness epoch mixed into hashes of images whose
// Dockerfile builds from a floating (not digest-pinned) base.
const baseEpochEnv = "E2E_IMAGE_CACHE_BASE_EPOCH"

// now is the clock used for the weekly base-image epoch; tests replace it.
var now = time.Now

// baseEpoch returns the freshness epoch for floating base images: the
// E2E_IMAGE_CACHE_BASE_EPOCH override when set, otherwise the UTC ISO year-week.
//
// Floating tags such as distroless, alpine (with apk upgrade) and golang are
// patched upstream without any change in this repository, so a cache hit older
// than a week is rebuilt once per week and pushed to the trusted registry by
// the warm workflow. Fully digest-pinned Dockerfiles never see the epoch.
func baseEpoch() string {
	if v := strings.TrimSpace(os.Getenv(baseEpochEnv)); v != "" {
		return "env:" + v
	}
	year, week := now().UTC().ISOWeek()
	return fmt.Sprintf("week:%04d-W%02d", year, week)
}

// dockerfileHasFloatingBase reports whether the Dockerfile at rel (relative to
// root) builds from at least one base that is not digest-pinned. An empty path
// or an unreadable Dockerfile is treated as floating: never reuse on doubt.
func dockerfileHasFloatingBase(root, rel string) bool {
	if rel == "" {
		return true
	}
	data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel))) // #nosec G304 -- path is a fixed repository-relative build input joined to the checkout root.
	if err != nil {
		return true
	}
	for _, ref := range parseDockerfileBases(string(data)) {
		if !strings.Contains(ref, "@sha256:") {
			return true
		}
	}
	return false
}

// parseDockerfileBases returns the external base image references of the FROM
// lines in a Dockerfile. It skips FROM flags (--platform=...), `scratch`, and
// references to earlier build stages. ARG-substituted references are returned
// as written (they contain no digest, so callers treat them as floating).
func parseDockerfileBases(dockerfile string) []string {
	var bases []string
	stages := map[string]struct{}{}
	for _, line := range dockerfileInstructions(dockerfile) {
		fields := strings.Fields(line)
		if len(fields) < 2 || !strings.EqualFold(fields[0], "FROM") {
			continue
		}
		rest := fields[1:]
		for len(rest) > 0 && strings.HasPrefix(rest[0], "--") {
			rest = rest[1:]
		}
		if len(rest) == 0 {
			continue
		}
		ref := rest[0]
		_, isStage := stages[strings.ToLower(ref)]
		if !isStage && !strings.EqualFold(ref, "scratch") {
			bases = append(bases, ref)
		}
		if len(rest) >= 3 && strings.EqualFold(rest[1], "AS") {
			stages[strings.ToLower(rest[2])] = struct{}{}
		}
	}
	return bases
}

// dockerfileInstructions joins backslash continuations and drops comments and
// blank lines.
func dockerfileInstructions(dockerfile string) []string {
	var out []string
	var cur strings.Builder
	scanner := bufio.NewScanner(strings.NewReader(dockerfile))
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if cur.Len() == 0 && (line == "" || strings.HasPrefix(line, "#")) {
			continue
		}
		if cur.Len() > 0 && strings.HasPrefix(line, "#") {
			continue
		}
		if strings.HasSuffix(line, "\\") {
			cur.WriteString(strings.TrimSuffix(line, "\\"))
			cur.WriteByte(' ')
			continue
		}
		cur.WriteString(line)
		out = append(out, cur.String())
		cur.Reset()
	}
	if cur.Len() > 0 {
		out = append(out, cur.String())
	}
	return out
}

// goModuleInfo is the subset of `go list -json` Module data hashed when module
// narrowing is active.
type goModuleInfo struct {
	Path     string
	Version  string
	Sum      string
	GoModSum string
	Dir      string
	Main     bool
	Replace  *goModuleInfo
}

// moduleHashLines turns the modules reported by go list into sorted, unique
// hash lines. ok is false when the data is not trustworthy enough to replace
// hashing the full go.mod/go.sum (the caller then hashes the full files).
func moduleHashLines(repoRoot string, modules []goModuleInfo) (lines []string, ok bool) {
	if len(modules) == 0 {
		return nil, false
	}
	seen := map[string]struct{}{}
	for _, m := range modules {
		if m.Path == "" {
			return nil, false
		}
		var line string
		switch {
		case m.Main:
			line = "main " + m.Path
		case m.Replace != nil && m.Replace.Version == "":
			// Local replacement: its files are hashed as source, but it must be
			// inside the repository or the hash would miss them.
			if _, in := repoRelativeDir(repoRoot, m.Replace.Dir); !in || m.Replace.Dir == "" {
				return nil, false
			}
			line = fmt.Sprintf("%s@%s => %s", m.Path, m.Version, m.Replace.Path)
		case m.Replace != nil:
			if m.Replace.Sum == "" {
				return nil, false
			}
			line = fmt.Sprintf("%s@%s => %s@%s %s %s", m.Path, m.Version, m.Replace.Path, m.Replace.Version, m.Replace.Sum, m.Replace.GoModSum)
		default:
			if m.Version == "" || m.Sum == "" {
				return nil, false
			}
			line = fmt.Sprintf("%s@%s %s %s", m.Path, m.Version, m.Sum, m.GoModSum)
		}
		seen[line] = struct{}{}
	}
	for line := range seen {
		lines = append(lines, line)
	}
	sort.Strings(lines)
	return lines, true
}

// goModDirectiveLines returns the `go` and `toolchain` lines of a go.mod. ok is
// false when the file cannot be read.
func goModDirectiveLines(root, rel string) (lines []string, ok bool) {
	data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel))) // #nosec G304 -- path is a fixed repository-relative build input joined to the checkout root.
	if err != nil {
		return nil, false
	}
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "go ") || strings.HasPrefix(line, "toolchain ") {
			lines = append(lines, rel+": "+line)
		}
	}
	return lines, true
}

// narrowedModuleLines returns the module hash lines that replace the root
// go.mod/go.sum for a NarrowModules spec: the build-graph modules reported by
// go list plus the go/toolchain directives of the root and (when the service is
// a separate module) service go.mod. nil means "do not narrow": the caller
// hashes the full go.mod/go.sum. Any doubt returns nil.
func narrowedModuleLines(root string, spec Spec, deps goDeps) []string {
	if !deps.moduleInfoOK {
		return nil
	}
	lines, ok := moduleHashLines(root, deps.modules)
	if !ok {
		return nil
	}
	directives, ok := goModDirectiveLines(root, "go.mod")
	if !ok {
		return nil
	}
	lines = append(lines, directives...)
	if svc := spec.GoPackage + "/go.mod"; fileExists(filepath.Join(root, filepath.FromSlash(svc))) {
		more, ok := goModDirectiveLines(root, svc)
		if !ok {
			return nil
		}
		lines = append(lines, more...)
	}
	return lines
}

func fileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

func hasAnyPathPrefix(path string, prefixes []string) bool {
	for _, p := range prefixes {
		if path == strings.TrimSuffix(p, "/") || strings.HasPrefix(path, strings.TrimSuffix(p, "/")+"/") {
			return true
		}
	}
	return false
}

func withoutPaths(paths []string, drop ...string) []string {
	out := make([]string, 0, len(paths))
	for _, p := range paths {
		keep := true
		for _, d := range drop {
			if p == d {
				keep = false
				break
			}
		}
		if keep {
			out = append(out, p)
		}
	}
	return out
}
