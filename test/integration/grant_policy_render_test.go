package integration

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	mcpv1alpha1 "mcp-runtime/api/v1alpha1"
	"mcp-runtime/pkg/policy"
)

// readPolicy returns the current policy document and raw top-level keys for a
// server, read back from the API server (never from the operator's memory).
func (e *renderEnv) readPolicy(ns, server string) (*policy.Document, map[string]json.RawMessage, error) {
	var cm corev1.ConfigMap
	if err := e.apiReader.Get(context.Background(), types.NamespacedName{Namespace: ns, Name: policy.ConfigMapName(server)}, &cm); err != nil {
		return nil, nil, err
	}
	raw := cm.Data[policyFileName]
	var doc policy.Document
	if err := json.Unmarshal([]byte(raw), &doc); err != nil {
		return nil, nil, err
	}
	var keys map[string]json.RawMessage
	if err := json.Unmarshal([]byte(raw), &keys); err != nil {
		return nil, nil, err
	}
	return &doc, keys, nil
}

func (e *renderEnv) waitForGrants(t *testing.T, ns, server string, what string, ok func(*policy.Document) bool) *policy.Document {
	t.Helper()
	var got *policy.Document
	eventually(t, renderTimeout, what, func() (bool, string) {
		doc, keys, err := e.readPolicy(ns, server)
		if err != nil {
			return false, err.Error()
		}
		if _, present := keys["sessions"]; present {
			t.Fatalf("policy contains a sessions key: sessions are platform-owned and must never be rendered")
		}
		if !ok(doc) {
			names := []string{}
			for _, g := range doc.Grants {
				names = append(names, g.Name)
			}
			return false, "grants=" + strings.Join(names, ",")
		}
		got = doc
		return true, ""
	})
	return got
}

func grantByName(doc *policy.Document, name string) *policy.Grant {
	for i := range doc.Grants {
		if doc.Grants[i].Name == name {
			return &doc.Grants[i]
		}
	}
	return nil
}

func newGrant(ns, name, serverNS, server, human string) *mcpv1alpha1.MCPAccessGrant {
	return &mcpv1alpha1.MCPAccessGrant{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns},
		Spec: mcpv1alpha1.MCPAccessGrantSpec{
			ServerRef: mcpv1alpha1.ServerReference{Name: server, Namespace: serverNS},
			Subject:   mcpv1alpha1.SubjectRef{HumanID: human},
		},
	}
}

func (e *renderEnv) createServerWithPolicy(t *testing.T, ns, name string) *mcpv1alpha1.MCPServer {
	t.Helper()
	srv := e.renderServer(ns, name)
	if err := e.client.Create(context.Background(), srv); err != nil {
		t.Fatal(err)
	}
	e.policyDocument(t, ns, name) // waits for the first render
	e.waitFor(t, srv, types.NamespacedName{Namespace: ns, Name: name})
	return srv
}

// An MCPAccessGrant must be rendered by the production renderer into the
// gateway policy ConfigMap, field by field.
func (e *renderEnv) testGrantRendersIntoPolicy(t *testing.T) {
	ns := e.newRenderNamespace(t, t.Name())
	ctx := context.Background()
	e.createServerWithPolicy(t, ns, "api")

	expires := metav1.NewTime(time.Now().Add(time.Hour).UTC().Truncate(time.Second))
	g := newGrant(ns, "alice-grant", "", "api", "alice")
	g.Spec.Subject.AgentID = "agent-1"
	g.Spec.Mode = mcpv1alpha1.GrantModeMonitor
	g.Spec.MaxTrust = mcpv1alpha1.TrustLevelMedium
	g.Spec.PolicyVersion = "v7"
	g.Spec.ExpiresAt = &expires
	g.Spec.AllowedSideEffects = []mcpv1alpha1.ToolSideEffect{"read"}
	g.Spec.ToolRules = []mcpv1alpha1.ToolRule{
		{Name: "search", Decision: mcpv1alpha1.PolicyDecisionAllow, RequiredTrust: mcpv1alpha1.TrustLevelLow},
		{Name: "purge", Decision: mcpv1alpha1.PolicyDecisionDeny},
	}
	g.Spec.PrimitiveRules = []mcpv1alpha1.PrimitiveRule{{Kind: "resource", Pattern: "file:///docs/*", Decision: mcpv1alpha1.PolicyDecisionAllow}}
	if err := e.client.Create(ctx, g); err != nil {
		t.Fatal(err)
	}

	doc := e.waitForGrants(t, ns, "api", "grant to be rendered", func(d *policy.Document) bool { return grantByName(d, "alice-grant") != nil })
	got := grantByName(doc, "alice-grant")
	if len(doc.Grants) != 1 {
		t.Errorf("rendered %d grants, want 1", len(doc.Grants))
	}
	if string(got.HumanID) != "alice" || string(got.AgentID) != "agent-1" {
		t.Errorf("subject = human %q agent %q, want alice/agent-1", got.HumanID, got.AgentID)
	}
	if got.Mode != "monitor" || got.MaxTrust != "medium" || got.PolicyVersion != "v7" || got.Disabled {
		t.Errorf("grant mode/trust/version/disabled = %q/%q/%q/%v", got.Mode, got.MaxTrust, got.PolicyVersion, got.Disabled)
	}
	if string(got.Namespace) != ns {
		t.Errorf("grant namespace = %q, want %q", got.Namespace, ns)
	}
	if got.ExpiresAt != expires.UTC().Format(time.RFC3339) {
		t.Errorf("expires_at = %q, want %q", got.ExpiresAt, expires.UTC().Format(time.RFC3339))
	}
	if len(got.AllowedSideEffects) != 1 || got.AllowedSideEffects[0] != "read" {
		t.Errorf("allowed side effects = %v", got.AllowedSideEffects)
	}
	if len(got.ToolRules) != 2 || got.ToolRules[0].Name != "search" || got.ToolRules[0].Decision != "allow" || got.ToolRules[0].RequiredTrust != "low" ||
		got.ToolRules[1].Name != "purge" || got.ToolRules[1].Decision != "deny" {
		t.Errorf("tool rules = %#v", got.ToolRules)
	}
	if len(got.PrimitiveRules) != 1 || got.PrimitiveRules[0].Kind != "resource" || got.PrimitiveRules[0].Decision != "allow" {
		t.Errorf("primitive rules = %#v", got.PrimitiveRules)
	}
	if err := policy.Validate(doc); err != nil {
		t.Errorf("rendered policy invalid: %v", err)
	}
}

// Updating and deleting a grant must re-render the policy (the grant watch and
// field index path), changing the deterministic revision each time.
func (e *renderEnv) testGrantUpdateAndDelete(t *testing.T) {
	ns := e.newRenderNamespace(t, t.Name())
	ctx := context.Background()
	e.createServerWithPolicy(t, ns, "api")
	base, _, err := e.readPolicy(ns, "api")
	if err != nil {
		t.Fatal(err)
	}

	g := newGrant(ns, "bob", "", "api", "bob")
	if err := e.client.Create(ctx, g); err != nil {
		t.Fatal(err)
	}
	withGrant := e.waitForGrants(t, ns, "api", "grant added", func(d *policy.Document) bool { return grantByName(d, "bob") != nil })
	if withGrant.Revision == base.Revision {
		t.Errorf("policy revision did not change when a grant was added: %s", base.Revision)
	}
	if grantByName(withGrant, "bob").Disabled {
		t.Errorf("new grant rendered disabled")
	}

	key := types.NamespacedName{Namespace: ns, Name: "bob"}
	eventually(t, renderTimeout, "disable grant", func() (bool, string) {
		var cur mcpv1alpha1.MCPAccessGrant
		if err := e.apiReader.Get(ctx, key, &cur); err != nil {
			return false, err.Error()
		}
		cur.Spec.Disabled = true
		if err := e.client.Update(ctx, &cur); err != nil {
			return false, err.Error()
		}
		return true, ""
	})
	disabled := e.waitForGrants(t, ns, "api", "grant rendered disabled", func(d *policy.Document) bool {
		g := grantByName(d, "bob")
		return g != nil && g.Disabled
	})
	if disabled.Revision == withGrant.Revision {
		t.Errorf("policy revision did not change when a grant was disabled")
	}

	var cur mcpv1alpha1.MCPAccessGrant
	if err := e.apiReader.Get(ctx, key, &cur); err != nil {
		t.Fatal(err)
	}
	if err := e.client.Delete(ctx, &cur); err != nil {
		t.Fatal(err)
	}
	removed := e.waitForGrants(t, ns, "api", "grant removed", func(d *policy.Document) bool { return len(d.Grants) == 0 })
	if removed.Revision != base.Revision {
		t.Errorf("policy revision after removing the only grant = %s, want the original %s", removed.Revision, base.Revision)
	}
}

// Only grants that actually target this server and UID are rendered:
// cross-namespace references resolve, other servers' grants and grants pinned
// to a different server UID are excluded.
func (e *renderEnv) testGrantRenderingFilters(t *testing.T) {
	ns := e.newRenderNamespace(t, t.Name()+"-srv")
	other := e.newRenderNamespace(t, t.Name()+"-other")
	ctx := context.Background()
	srv := e.createServerWithPolicy(t, ns, "api")
	e.createServerWithPolicy(t, ns, "sibling")

	grants := []*mcpv1alpha1.MCPAccessGrant{
		newGrant(ns, "local", "", "api", "u-local"),
		newGrant(other, "cross-ns", ns, "api", "u-cross"),
		newGrant(ns, "for-sibling", "", "sibling", "u-sibling"),
		newGrant(other, "wrong-ns", other, "api", "u-wrong-ns"),
	}
	stale := newGrant(ns, "stale-uid", "", "api", "u-stale")
	stale.Annotations = map[string]string{"mcpruntime.org/server-uid": "00000000-0000-0000-0000-000000000000"}
	pinned := newGrant(ns, "pinned-uid", "", "api", "u-pinned")
	pinned.Annotations = map[string]string{"mcpruntime.org/server-uid": string(srv.UID)}
	grants = append(grants, stale, pinned)
	for _, g := range grants {
		if err := e.client.Create(ctx, g); err != nil {
			t.Fatal(err)
		}
	}

	// A sibling grant lands in the sibling's policy; wait for it so that the
	// api policy has had every chance to (wrongly) include it.
	e.waitForGrants(t, ns, "sibling", "sibling grant", func(d *policy.Document) bool { return grantByName(d, "for-sibling") != nil })
	doc := e.waitForGrants(t, ns, "api", "api grants", func(d *policy.Document) bool {
		return grantByName(d, "local") != nil && grantByName(d, "cross-ns") != nil && grantByName(d, "pinned-uid") != nil
	})
	var names []string
	for _, g := range doc.Grants {
		names = append(names, g.Name)
	}
	for _, unwanted := range []string{"for-sibling", "wrong-ns", "stale-uid"} {
		if grantByName(doc, unwanted) != nil {
			t.Errorf("api policy rendered grant %q that does not target it: %v", unwanted, names)
		}
	}
	if len(doc.Grants) != 3 {
		t.Errorf("api policy grants = %v, want exactly local, cross-ns, pinned-uid", names)
	}
	if g := grantByName(doc, "cross-ns"); g != nil && string(g.Namespace) != other {
		t.Errorf("cross-namespace grant namespace = %q, want %q", g.Namespace, other)
	}
}
