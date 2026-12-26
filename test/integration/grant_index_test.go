package integration

import (
	"context"
	"testing"
	"time"

	mcpv1alpha1 "mcp-runtime/api/v1alpha1"
	"mcp-runtime/test/integration/harness"

	"sigs.k8s.io/controller-runtime/pkg/client"
)

// Exercise the actual manager field index and informer updates, rather than
// the fake client's field-selector implementation. No existing cluster is used.
func TestGrantTargetCacheIndex(t *testing.T) {
	t.Parallel()
	a := harness.NewNamespace(t)
	b := harness.NewNamespace(t)
	recipient := harness.NewNamespace(t)
	c := harness.Client()
	ctx := context.Background()

	cross := harness.MCPAccessGrant(recipient, "cross", "server", harness.TargetNamespace(a))
	local := harness.MCPAccessGrant(a, "local", "server")
	for _, g := range []*mcpv1alpha1.MCPAccessGrant{cross, local} {
		if err := c.Create(ctx, g); err != nil {
			t.Fatal(err)
		}
	}

	wait := func(wantA, wantB int) {
		t.Helper()
		harness.Eventually(t, 10*time.Second, func() (bool, string) {
			counts := []int{}
			for _, ns := range []string{a, b} {
				var list mcpv1alpha1.MCPAccessGrantList
				if err := c.List(ctx, &list, client.MatchingFields{"mcpruntime.org/effective-target-server": ns + "/server"}); err != nil {
					t.Fatal(err)
				}
				counts = append(counts, len(list.Items))
			}
			return counts[0] == wantA && counts[1] == wantB, "index counts mismatch"
		})
	}
	wait(2, 0)

	// Use the uncached reader to avoid updating a stale resource version.
	if err := harness.APIReader().Get(ctx, client.ObjectKeyFromObject(cross), cross); err != nil {
		t.Fatal(err)
	}
	cross.Spec.ServerRef.Namespace = b
	if err := c.Update(ctx, cross); err != nil {
		t.Fatal(err)
	}
	wait(1, 1)
	if err := c.Delete(ctx, cross); err != nil {
		t.Fatal(err)
	}
	wait(1, 0)
}
