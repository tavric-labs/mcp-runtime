package manifest_test

import (
	"strings"
	"testing"
)

func TestB9DefaultDenyAnchorsSelectAllPodsAndBothDirections(t *testing.T) {
	t.Parallel()
	files := b9LoadManifests(t)
	cases := []struct {
		name, file, namespace, policy string
	}{
		{"manager", "config/manager/networkpolicy.yaml", "mcp-runtime", "mcp-runtime-default-deny"},
		{"registry", "config/registry/base/networkpolicy.yaml", "registry", "registry-default-deny"},
		{"traefik", "config/ingress/base/networkpolicy.yaml", "traefik", "traefik-default-deny"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			p := b9Find(t, files, tc.file, "NetworkPolicy", tc.namespace, tc.policy)
			if len(p.Spec.PodSelector.MatchLabels) != 0 || len(p.Spec.PodSelector.MatchExpressions) != 0 {
				t.Errorf("%s must select every pod in the namespace, got %+v", tc.policy, p.Spec.PodSelector)
			}
			if !b9Has(p.Spec.PolicyTypes, "Ingress") || !b9Has(p.Spec.PolicyTypes, "Egress") {
				t.Errorf("%s policyTypes = %v, want both Ingress and Egress", tc.policy, p.Spec.PolicyTypes)
			}
			if len(p.Spec.Ingress) != 0 || len(p.Spec.Egress) != 0 {
				t.Errorf("%s must carry no allow rules, got %d ingress and %d egress", tc.policy, len(p.Spec.Ingress), len(p.Spec.Egress))
			}
		})
	}
}

// b9EgressAnywhere lists the only policies allowed to egress to 0.0.0.0/0.
// Each must be Egress-scoped and restricted to explicit ports.
var b9EgressAnywhere = map[string]string{
	"k8s/22-split-api-networkpolicy.yaml":     "split API services reach the Kubernetes API (443/6443) on arbitrary node addresses",
	"k8s/23-mcp-auth-server.yaml":             "MCP auth server reaches the external identity provider over 443",
	"config/registry/base/networkpolicy.yaml": "registry reaches upstream registries and ACME over 443",
}

func TestB9NoNetworkPolicyAdmitsEveryPeer(t *testing.T) {
	t.Parallel()
	for _, f := range b9LoadManifests(t) {
		for _, d := range f.Docs {
			if d.Kind != "NetworkPolicy" {
				continue
			}
			id := f.Path + ":" + d.Metadata.Name
			for i, r := range d.Spec.Ingress {
				if len(r.From) == 0 && len(r.Ports) == 0 {
					t.Errorf("%s ingress rule %d admits every peer on every port", id, i)
				}
				for _, p := range r.From {
					if p.IPBlock != nil && (p.IPBlock.CIDR == "0.0.0.0/0" || p.IPBlock.CIDR == "::/0") {
						t.Errorf("%s ingress rule %d admits ingress from %s", id, i, p.IPBlock.CIDR)
					}
				}
			}
			for i, r := range d.Spec.Egress {
				if len(r.To) == 0 && len(r.Ports) == 0 {
					t.Errorf("%s egress rule %d admits every destination on every port", id, i)
				}
				for _, p := range r.To {
					if p.IPBlock == nil || (p.IPBlock.CIDR != "0.0.0.0/0" && p.IPBlock.CIDR != "::/0") {
						continue
					}
					reason, ok := b9EgressAnywhere[f.Path]
					if !ok {
						t.Errorf("%s egress rule %d reaches %s and %s is not allowlisted", id, i, p.IPBlock.CIDR, f.Path)
						continue
					}
					if reason == "" || !b9Has(d.Spec.PolicyTypes, "Egress") {
						t.Errorf("%s allowlisted egress needs a reason and an Egress policyType", id)
					}
					if len(r.Ports) == 0 && len(p.IPBlock.Except) == 0 {
						t.Errorf("%s egress rule %d reaches %s on every port", id, i, p.IPBlock.CIDR)
					}
				}
			}
		}
	}
}

// b9ReviewedNetworkPolicyFiles is the reviewed set of files that define
// NetworkPolicy objects. A new policy file must be added here deliberately.
var b9ReviewedNetworkPolicyFiles = []string{
	"config/ingress/base/networkpolicy.yaml",
	"config/manager/networkpolicy.yaml",
	"config/registry/base/acme-networkpolicy.yaml",
	"config/registry/base/networkpolicy.yaml",
	"config/registry/overlays/compatibility/k3s/networkpolicy-k3s-compat.yaml",
	"config/registry/overlays/compatibility/k3s/networkpolicy-k3s-helper-egress.yaml",
	"k8s/05-kafka-networkpolicy.yaml",
	"k8s/22-split-api-networkpolicy.yaml",
	"k8s/23-mcp-auth-server.yaml",
	"k8s/23-scoped-observability-networkpolicy.yaml",
	"k8s/24-resource-history-networkpolicy.yaml",
	"k8s/25-mcp-central-gateway.yaml",
}

func TestB9NetworkPolicyCoverageIsExplicit(t *testing.T) {
	t.Parallel()
	reviewed := map[string]bool{}
	for _, p := range b9ReviewedNetworkPolicyFiles {
		reviewed[p] = true
	}
	found := map[string]bool{}
	for _, f := range b9LoadManifests(t) {
		for _, d := range f.Docs {
			if d.Kind == "NetworkPolicy" {
				found[f.Path] = true
			}
		}
	}
	for _, p := range b9SortedKeys(found) {
		if !reviewed[p] {
			t.Errorf("%s defines NetworkPolicy objects but is not in b9ReviewedNetworkPolicyFiles; review it for default-deny and allow-all and add it", p)
		}
	}
	for _, p := range b9ReviewedNetworkPolicyFiles {
		if !found[p] {
			t.Errorf("%s is listed as reviewed but defines no NetworkPolicy; remove it from the list", strings.TrimSpace(p))
		}
	}
}
