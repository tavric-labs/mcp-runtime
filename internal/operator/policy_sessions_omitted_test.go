package operator

import (
	"context"
	"encoding/json"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	mcpv1alpha1 "mcp-runtime/api/v1alpha1"
	"mcp-runtime/pkg/policy"
)

// Runtime sessions are owned by platform-api and synchronized to the gateway
// over its own channel. The rendered policy ConfigMap must never carry them:
// the document declares the platform session store and has no "sessions" key.

func renderPolicyForSessionsTest(t *testing.T) *policy.Document {
	t.Helper()
	scheme := runtime.NewScheme()
	_ = mcpv1alpha1.AddToScheme(scheme)
	server := &mcpv1alpha1.MCPServer{
		ObjectMeta: metav1.ObjectMeta{Name: "payments", Namespace: "servers", UID: "server-uid"},
		Spec: mcpv1alpha1.MCPServerSpec{
			Tools: []mcpv1alpha1.ToolConfig{{Name: "refund_invoice", SideEffect: mcpv1alpha1.ToolSideEffectWrite}},
		},
	}
	grant := &mcpv1alpha1.MCPAccessGrant{
		ObjectMeta: metav1.ObjectMeta{Name: "agent-grant", Namespace: "servers"},
		Spec: mcpv1alpha1.MCPAccessGrantSpec{
			ServerRef:          mcpv1alpha1.ServerReference{Name: "payments"},
			Subject:            mcpv1alpha1.SubjectRef{AgentID: "agent-1"},
			MaxTrust:           mcpv1alpha1.TrustLevelMedium,
			AllowedSideEffects: []mcpv1alpha1.ToolSideEffect{mcpv1alpha1.ToolSideEffectWrite},
		},
	}
	kube := fake.NewClientBuilder().WithScheme(scheme).
		WithIndex(&mcpv1alpha1.MCPAccessGrant{}, grantTargetServerIndex, grantTargetServerKeys).
		WithObjects(server, grant).Build()
	r := MCPServerReconciler{GatewayProxyImage: "example.com/mcp-gateway:test", Client: kube, Scheme: scheme}
	doc, err := r.renderGatewayPolicy(context.Background(), server)
	if err != nil {
		t.Fatalf("renderGatewayPolicy() error = %v", err)
	}
	return doc
}

func topLevelKeys(t *testing.T, data string) map[string]json.RawMessage {
	t.Helper()
	var keys map[string]json.RawMessage
	if err := json.Unmarshal([]byte(data), &keys); err != nil {
		t.Fatalf("policy ConfigMap data is not a JSON object: %v", err)
	}
	return keys
}

func TestRenderedGatewayPolicyOmitsSessions(t *testing.T) {
	doc := renderPolicyForSessionsTest(t)
	if len(doc.Sessions) != 0 {
		t.Fatalf("rendered document carries %d sessions, want none", len(doc.Sessions))
	}
	if doc.Session == nil || doc.Session.Store != "platform" {
		t.Fatalf("Session = %#v, want store=platform", doc.Session)
	}
	if len(doc.Grants) != 1 {
		t.Fatalf("Grants = %d, want the fixture grant rendered", len(doc.Grants))
	}

	data, err := renderPolicyConfigMapData("", doc)
	if err != nil {
		t.Fatalf("renderPolicyConfigMapData() error = %v", err)
	}
	keys := topLevelKeys(t, data)
	if _, ok := keys["sessions"]; ok {
		t.Fatalf("policy ConfigMap data has a sessions key:\n%s", data)
	}
	if _, ok := keys["grants"]; !ok {
		t.Fatalf("policy ConfigMap data lost its grants key:\n%s", data)
	}
}

func TestRenderPolicyConfigMapDataDropsStoredSessions(t *testing.T) {
	doc := renderPolicyForSessionsTest(t)
	first, err := renderPolicyConfigMapData("", doc)
	if err != nil {
		t.Fatalf("renderPolicyConfigMapData() error = %v", err)
	}

	// A ConfigMap written by an older operator may carry a sessions array while
	// still claiming the current revision. It must not survive a re-render.
	stored := topLevelKeys(t, first)
	stored["sessions"] = json.RawMessage(`[{"name":"stale","agent_id":"agent-1"}]`)
	tampered, err := json.MarshalIndent(stored, "", "  ")
	if err != nil {
		t.Fatal(err)
	}

	out, err := renderPolicyConfigMapData(string(tampered), renderPolicyForSessionsTest(t))
	if err != nil {
		t.Fatalf("renderPolicyConfigMapData() error = %v", err)
	}
	if _, ok := topLevelKeys(t, out)["sessions"]; ok {
		t.Fatalf("stored sessions survived re-render:\n%s", out)
	}
}
