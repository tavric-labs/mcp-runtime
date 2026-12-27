package manifest_test

import (
	"bytes"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// b9Doc is a superset view of the manifests this bundle sweeps: NetworkPolicy
// rules (with policyTypes and ipBlock.except) and RBAC roles and bindings
// (with apiGroups and resourceNames).
type b9Doc struct {
	Kind     string `yaml:"kind"`
	Metadata struct {
		Name      string `yaml:"name"`
		Namespace string `yaml:"namespace"`
	} `yaml:"metadata"`
	Spec struct {
		PodSelector struct {
			MatchLabels      map[string]string `yaml:"matchLabels"`
			MatchExpressions []any             `yaml:"matchExpressions"`
		} `yaml:"podSelector"`
		PolicyTypes []string `yaml:"policyTypes"`
		Ingress     []struct {
			From  []b9Peer `yaml:"from"`
			Ports []any    `yaml:"ports"`
		} `yaml:"ingress"`
		Egress []struct {
			To    []b9Peer `yaml:"to"`
			Ports []any    `yaml:"ports"`
		} `yaml:"egress"`
	} `yaml:"spec"`
	Rules []struct {
		APIGroups     []string `yaml:"apiGroups"`
		Resources     []string `yaml:"resources"`
		ResourceNames []string `yaml:"resourceNames"`
		Verbs         []string `yaml:"verbs"`
	} `yaml:"rules"`
	RoleRef struct {
		Kind string `yaml:"kind"`
		Name string `yaml:"name"`
	} `yaml:"roleRef"`
}

type b9Peer struct {
	IPBlock *struct {
		CIDR   string   `yaml:"cidr"`
		Except []string `yaml:"except"`
	} `yaml:"ipBlock"`
}

// b9PlaceholderBlock matches the bare FOO_BLOCK lines the setup renderer
// substitutes into templated manifests; they are not valid YAML on their own.
var b9PlaceholderBlock = regexp.MustCompile(`(?m)^\s*[A-Z][A-Z0-9_]*_BLOCK\s*$`)

type b9File struct {
	Path string // slash-separated, relative to the repo root
	Docs []b9Doc
}

// b9LoadManifests decodes every multi-document YAML file under k8s/ and config/.
func b9LoadManifests(t *testing.T) []b9File {
	t.Helper()
	root := filepath.Join("..", "..")
	var files []b9File
	for _, dir := range []string{"k8s", "config"} {
		err := filepath.WalkDir(filepath.Join(root, dir), func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(path, ".yaml") {
				return err
			}
			raw, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			rel, _ := filepath.Rel(root, path)
			file := b9File{Path: filepath.ToSlash(rel)}
			raw = b9PlaceholderBlock.ReplaceAll(raw, nil)
			dec := yaml.NewDecoder(bytes.NewReader(raw))
			for {
				var node yaml.Node
				if err := dec.Decode(&node); errors.Is(err, io.EOF) {
					break
				} else if err != nil {
					t.Fatalf("decode %s: %v", rel, err)
				}
				// JSON-patch files are sequences, not objects.
				if len(node.Content) == 0 || node.Content[0].Kind != yaml.MappingNode {
					continue
				}
				var doc b9Doc
				if err := node.Decode(&doc); err != nil {
					t.Fatalf("decode %s: %v", rel, err)
				}
				file.Docs = append(file.Docs, doc)
			}
			files = append(files, file)
			return nil
		})
		if err != nil {
			t.Fatalf("walk %s: %v", dir, err)
		}
	}
	return files
}

func b9Find(t *testing.T, files []b9File, path, kind, namespace, name string) b9Doc {
	t.Helper()
	for _, f := range files {
		if f.Path != path {
			continue
		}
		for _, d := range f.Docs {
			if d.Kind == kind && d.Metadata.Name == name && d.Metadata.Namespace == namespace {
				return d
			}
		}
	}
	t.Fatalf("%s %s/%s not found in %s", kind, namespace, name, path)
	return b9Doc{}
}

func b9Has(values []string, want string) bool {
	for _, v := range values {
		if v == want {
			return true
		}
	}
	return false
}

func b9SortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
