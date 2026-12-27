package imagecache

import (
	"fmt"
	"sort"
)

// ComponentNames returns every cacheable component name in sorted order.
func ComponentNames() []string {
	names := make([]string, 0, len(Specs))
	for name := range Specs {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// AllComponentHashes returns the content hash of every component in Specs for
// platform. It is the single hash entry point for tools that compare images
// between revisions (impact selection) so they never carry a second copy of the
// hash inputs. The first component that cannot be hashed fails the whole call
// with an error naming it and wrapping the cause; no partial map is returned,
// and callers must treat the error as "rebuild" rather than skip the component.
func AllComponentHashes(repoRoot, platform string) (map[string]string, error) {
	out := make(map[string]string, len(Specs))
	for _, name := range ComponentNames() {
		h, err := ContentHashForPlatform(repoRoot, name, platform)
		if err != nil {
			return nil, fmt.Errorf("hash component %s: %w", name, err)
		}
		out[name] = h
	}
	return out, nil
}
