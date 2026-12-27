package manifest_test

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sort"
	"testing"

	"gopkg.in/yaml.v3"
)

// Static posture of the checked-in platform manifests. These are cheap,
// cluster-free guards; the installed posture (admission, applied policies)
// remains checked live.

var hardeningPlatformNamespaces = []string{"mcp-platform", "mcp-observability"}

type manifestObject map[string]any

func loadHardeningManifests(t *testing.T, patterns ...string) map[string][]manifestObject {
	t.Helper()
	out := map[string][]manifestObject{}
	for _, pattern := range patterns {
		files, err := filepath.Glob(filepath.Join("..", "..", pattern))
		if err != nil || len(files) == 0 {
			t.Fatalf("no manifests match %s (err=%v)", pattern, err)
		}
		for _, file := range files {
			raw, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			dec := yaml.NewDecoder(bytes.NewReader(raw))
			for {
				var doc manifestObject
				err := dec.Decode(&doc)
				if errors.Is(err, io.EOF) {
					break
				}
				if err != nil {
					// Installer templates with placeholder blocks are not valid
					// YAML until rendered; rendered output is covered elsewhere.
					t.Logf("skipping template %s: %v", file, err)
					break
				}
				if doc != nil {
					out[file] = append(out[file], doc)
				}
			}
		}
	}
	return out
}

func asMap(v any) map[string]any {
	switch m := v.(type) {
	case manifestObject:
		return m
	case map[string]any:
		return m
	}
	return nil
}

func TestPlatformNamespacesHaveNetworkPolicies(t *testing.T) {
	docs := loadHardeningManifests(t, "k8s/*.yaml")
	policies := map[string]int{}
	for _, list := range docs {
		for _, d := range list {
			if d["kind"] == "NetworkPolicy" {
				ns, _ := asMap(d["metadata"])["namespace"].(string)
				policies[ns]++
			}
		}
	}
	for _, ns := range hardeningPlatformNamespaces {
		if policies[ns] == 0 {
			t.Errorf("namespace %s has no NetworkPolicy in k8s/*.yaml", ns)
		}
	}
}

func TestClusterRoleBindingsNeverGrantAnonymousOrAllAuthenticated(t *testing.T) {
	docs := loadHardeningManifests(t, "k8s/*.yaml", "config/rbac/*.yaml")
	checked := 0
	for file, list := range docs {
		for _, d := range list {
			if d["kind"] != "ClusterRoleBinding" && d["kind"] != "RoleBinding" {
				continue
			}
			checked++
			subjects, _ := d["subjects"].([]any)
			for _, s := range subjects {
				name, _ := asMap(s)["name"].(string)
				if name == "system:authenticated" || name == "system:unauthenticated" {
					t.Errorf("%s: %v binds %s", file, d["kind"], name)
				}
			}
		}
	}
	if checked == 0 {
		t.Fatal("no bindings found; test would be vacuous")
	}
}

func TestPlatformWorkloadsNeverRunPrivileged(t *testing.T) {
	docs := loadHardeningManifests(t, "k8s/*.yaml")
	var offenders []string
	var walk func(file string, v any)
	walk = func(file string, v any) {
		switch x := v.(type) {
		case manifestObject:
			walk(file, map[string]any(x))
		case map[string]any:
			if x["privileged"] == true {
				offenders = append(offenders, file)
			}
			if x["hostNetwork"] == true || x["hostPID"] == true {
				offenders = append(offenders, file+" (host namespace)")
			}
			for _, c := range x {
				walk(file, c)
			}
		case []any:
			for _, c := range x {
				walk(file, c)
			}
		}
	}
	for file, list := range docs {
		for _, d := range list {
			walk(file, map[string]any(d))
		}
	}
	sort.Strings(offenders)
	if len(offenders) > 0 {
		t.Fatalf("privileged or host-namespace workloads: %v", offenders)
	}
}
