package platformrelease

import (
	"slices"
	"testing"
)

// `mcp-runtime update` must deliver the runtime-api egress to the ingress
// controller: an install that only updates never reruns setup (#1118).
func TestReleaseDeliversRuntimeAPIIngressEgress(t *testing.T) {
	const key = "NetworkPolicy/mcp-platform/mcp-runtime-api-ingress-egress"
	wiring, err := LoadWiring("../../config/release/wiring.yaml")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(wiring.PlatformObjects, key) {
		t.Fatalf("config/release/wiring.yaml does not list %s", key)
	}
	bundle, err := BundlePlatformObjects("../../k8s", []string{key})
	if err != nil {
		t.Fatal(err)
	}
	objects, err := ParsePlatformObjects(bundle)
	if err != nil || len(objects) != 1 || objects[0].Key() != key {
		t.Fatalf("release bundle: %v (%d objects)", err, len(objects))
	}
}
