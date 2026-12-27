package manifest_test

import (
	"fmt"
	"sort"
	"strings"
	"testing"
)

func b9IsRole(kind string) bool { return kind == "Role" || kind == "ClusterRole" }

func TestB9NoRoleGrantsWildcardAccess(t *testing.T) {
	t.Parallel()
	// Allowlist keyed by file:role. Each entry needs a reason.
	allowed := map[string]string{}
	for _, f := range b9LoadManifests(t) {
		for _, d := range f.Docs {
			if !b9IsRole(d.Kind) {
				continue
			}
			id := f.Path + ":" + d.Metadata.Name
			if _, ok := allowed[id]; ok {
				continue
			}
			for i, r := range d.Rules {
				for field, vals := range map[string][]string{"verbs": r.Verbs, "resources": r.Resources, "apiGroups": r.APIGroups} {
					if b9Has(vals, "*") {
						t.Errorf("%s rule %d grants wildcard %s", id, i, field)
					}
				}
			}
		}
	}
}

func TestB9NoRoleGrantsPrivilegeEscalation(t *testing.T) {
	t.Parallel()
	forbiddenVerbs := []string{"escalate"}
	forbiddenResources := []string{"pods/exec", "pods/attach", "pods/portforward", "serviceaccounts/token"}
	// Allowlist keyed by file:role. impersonate is allowed only for the
	// runtime API (see behaviorQuestions: it is not narrowed by resourceNames).
	impersonators := map[string]string{
		"k8s/08-runtime-api-rbac.yaml:mcp-runtime-api": "runtime API impersonates users/groups for delegated Kubernetes access",
	}
	for _, f := range b9LoadManifests(t) {
		for _, d := range f.Docs {
			id := f.Path + ":" + d.Metadata.Name
			if d.Kind == "ClusterRoleBinding" && d.RoleRef.Name == "cluster-admin" {
				t.Errorf("%s binds cluster-admin", id)
			}
			if !b9IsRole(d.Kind) {
				continue
			}
			for i, r := range d.Rules {
				for _, v := range forbiddenVerbs {
					if b9Has(r.Verbs, v) {
						t.Errorf("%s rule %d grants verb %s", id, i, v)
					}
				}
				// bind is only acceptable when pinned to named roles.
				if b9Has(r.Verbs, "bind") && len(r.ResourceNames) == 0 {
					t.Errorf("%s rule %d grants bind without resourceNames", id, i)
				}
				if b9Has(r.Verbs, "impersonate") && impersonators[id] == "" {
					t.Errorf("%s rule %d grants impersonate and is not allowlisted", id, i)
				}
				// Namespaced Roles are scoped by the registry-push test; the
				// cluster-wide exec/attach/token surface is swept for ClusterRoles.
				if d.Kind != "ClusterRole" {
					continue
				}
				for _, res := range forbiddenResources {
					if b9Has(r.Resources, res) {
						t.Errorf("%s rule %d grants %s cluster-wide", id, i, res)
					}
				}
			}
		}
	}
}

func TestB9OperatorSecretAccessIsWriteOnlyClusterWide(t *testing.T) {
	t.Parallel()
	files := b9LoadManifests(t)

	managed := b9Find(t, files, "config/rbac/operator_secret_access.yaml", "ClusterRole", "", "mcp-runtime-operator-managed-secrets")
	if len(managed.Rules) != 1 {
		t.Fatalf("managed-secrets ClusterRole has %d rules, want exactly 1", len(managed.Rules))
	}
	got := append([]string(nil), managed.Rules[0].Verbs...)
	sort.Strings(got)
	if want := "create,delete,get,patch,update"; strings.Join(got, ",") != want {
		t.Errorf("managed-secrets verbs = %v, want %s (list/watch would expose every namespace's Secrets)", got, want)
	}
	if fmt.Sprint(managed.Rules[0].Resources) != "[secrets]" {
		t.Errorf("managed-secrets resources = %v, want [secrets]", managed.Rules[0].Resources)
	}

	generated := b9Find(t, files, "config/rbac/role.yaml", "ClusterRole", "", "mcp-runtime-operator-role")
	for i, r := range generated.Rules {
		if !b9Has(r.Resources, "secrets") {
			continue
		}
		for _, v := range []string{"list", "watch"} {
			if b9Has(r.Verbs, v) {
				t.Errorf("config/rbac/role.yaml rule %d grants %s on secrets cluster-wide", i, v)
			}
		}
	}
}

func TestB9RoleBindingsReferenceDefinedRoles(t *testing.T) {
	t.Parallel()
	files := b9LoadManifests(t)
	defined := map[string]bool{}
	for _, f := range files {
		for _, d := range f.Docs {
			if b9IsRole(d.Kind) {
				defined[d.Kind+"/"+d.Metadata.Name] = true
			}
		}
	}
	// Built-in ClusterRoles a binding may reference without defining.
	builtin := map[string]string{}
	var bindings int
	for _, f := range files {
		if !strings.HasPrefix(f.Path, "config/rbac/") && !strings.HasPrefix(f.Path, "k8s/") {
			continue
		}
		for _, d := range f.Docs {
			if d.Kind != "RoleBinding" && d.Kind != "ClusterRoleBinding" {
				continue
			}
			bindings++
			ref := d.RoleRef.Kind + "/" + d.RoleRef.Name
			if !defined[ref] && builtin[ref] == "" {
				t.Errorf("%s:%s references %s, which no walked manifest defines", f.Path, d.Metadata.Name, ref)
			}
		}
	}
	if bindings == 0 {
		t.Fatal("found no RoleBindings to check; the walker is broken")
	}
}
