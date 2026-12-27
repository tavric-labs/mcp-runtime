package update

import (
	"bytes"
	"strings"
	"testing"

	"k8s.io/client-go/kubernetes/fake"
	"sigs.k8s.io/yaml"

	"mcp-runtime/internal/platformrelease"
)

func TestCentralGatewayRequiredManifestBlocksUpdateBeforeAnyMutation(t *testing.T) {
	for _, deployed := range []bool{false, true} {
		objects := installed("v0.4.0")
		if deployed {
			objects = append(objects, deployment("mcp-platform", "mcp-central-gateway", "central-gateway", reg+"/mcp-central-gateway:v0.4.0", nil))
		}
		cs := fake.NewClientset(objects...)
		m := manifest(t, "v0.5.0", func(m *platformrelease.Manifest) {
			m.RequiresCentralGateway = true
			m.ConfigMaps = []platformrelease.ManifestConfigMap{{Namespace: "mcp-platform", Name: "must-not-write", Data: map[string]string{"key": "value"}}}
		})
		plan, err := BuildPlan(t.Context(), cs, m, Selection{})
		if (err == nil) != deployed || deployed && plan == nil {
			t.Fatalf("deployed=%t plan=%v err=%v", deployed, plan, err)
		}
		for _, action := range cs.Actions() {
			if action.GetVerb() != "get" && action.GetVerb() != "list" {
				t.Fatalf("update wrote before preflight: %v", action)
			}
		}
		if deployed {
			continue
		}
		for _, want := range []string{
			"mcp-platform/mcp-central-gateway", "no update changes were made",
			"`mcp-runtime setup`", "`mcp-runtime update`", "setup first, then update",
			"docs/internals/central-gateway-design.md",
		} {
			if !strings.Contains(err.Error(), want) {
				t.Fatalf("message missing %q: %v", want, err)
			}
		}
		if _, err := BuildPlan(t.Context(), cs, m, Selection{Only: []string{"ui"}}); err == nil {
			t.Fatal("component selection bypassed the central gateway guard")
		}
	}
}

// An operator-only install has no platform stack, so setup never deployed the
// gateway and never turned it on; the operator there stays on direct routing.
func TestCentralGatewayGuardAllowsOperatorOnlyInstall(t *testing.T) {
	objects := installed("v0.4.0")[:2] // namespace and operator
	cs := fake.NewClientset(objects...)
	if err := requireCentralGateway(t.Context(), cs); err != nil {
		t.Fatalf("operator-only install must not be refused: %v", err)
	}
}

func TestReleaseRequiresCentralGatewayAndSurvivesStrictRoundTrip(t *testing.T) {
	m, err := platformrelease.GenerateReleaseManifest(platformrelease.ReleaseOptions{Version: "v9.9.9", Commit: strings.Repeat("a", 40), K8sDir: "../../../k8s", WiringPath: "../../../config/release/wiring.yaml"})
	if err != nil {
		t.Fatal(err)
	}
	data, err := yaml.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := platformrelease.ParseManifest(bytes.TrimSpace(data))
	if err != nil || !parsed.RequiresCentralGateway {
		t.Fatalf("marker lost in generated release: %v", err)
	}
	objects, err := platformrelease.ParsePlatformObjects(parsed.PlatformObjects)
	if err != nil {
		t.Fatal(err)
	}
	found := map[string]bool{}
	for _, object := range objects {
		found[object.Key()] = true
	}
	for _, key := range []string{
		"ServiceAccount/mcp-platform/mcp-central-gateway",
		"NetworkPolicy/mcp-platform/mcp-central-gateway-ingress",
		"NetworkPolicy/mcp-platform/mcp-central-gateway-egress",
	} {
		if !found[key] {
			t.Errorf("release does not manage %s", key)
		}
	}
	for _, configMap := range parsed.ConfigMaps {
		if configMap.Name == "mcp-central-gateway-routes" {
			t.Fatal("the route table is owned by the operator and must never be release-managed")
		}
	}
	for _, component := range parsed.Components {
		if component.Name != "mcp-central-gateway" {
			continue
		}
		w := component.Wiring
		if w == nil || w.ServiceAccountName != "mcp-central-gateway" || w.AutomountServiceAccountToken == nil || *w.AutomountServiceAccountToken ||
			len(w.DNSOptions) != 1 || w.DNSOptions[0].Name != "ndots" {
			t.Fatalf("central gateway wiring = %+v", w)
		}
		return
	}
	t.Fatal("release manifest has no mcp-central-gateway component")
}
