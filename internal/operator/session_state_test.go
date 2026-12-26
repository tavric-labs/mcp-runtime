package operator

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	mcpv1alpha1 "mcp-runtime/api/v1alpha1"
	"mcp-runtime/pkg/policy"
)

func TestPolicyUsesPlatformSessionsWithoutSessionCRD(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = mcpv1alpha1.AddToScheme(scheme)
	server := &mcpv1alpha1.MCPServer{ObjectMeta: metav1.ObjectMeta{Name: "server", Namespace: "team", UID: "server-uid"}, Spec: mcpv1alpha1.MCPServerSpec{Session: &mcpv1alpha1.SessionConfig{Required: true}}}
	kube := fake.NewClientBuilder().WithScheme(scheme).WithIndex(&mcpv1alpha1.MCPAccessGrant{}, grantTargetServerIndex, grantTargetServerKeys).WithObjects(server).Build()
	reconciler := &MCPServerReconciler{Client: kube, Scheme: scheme}
	before, err := reconciler.renderGatewayPolicy(context.Background(), server)
	if err != nil {
		t.Fatal(err)
	}
	if before.SchemaVersion != policy.SchemaVersionSessionSync || before.Session.Store != "platform" {
		t.Fatalf("policy=%+v", before)
	}
	old, err := renderPolicyConfigMapData("", before)
	if err != nil {
		t.Fatal(err)
	}
	after, err := reconciler.renderGatewayPolicy(context.Background(), server)
	if err != nil {
		t.Fatal(err)
	}
	updated, err := renderPolicyConfigMapData(old, after)
	if err != nil {
		t.Fatal(err)
	}
	if old != updated {
		t.Error("re-rendering ConfigMap data after a session change altered the rendered policy bytes")
	}
	if before.Revision != after.Revision {
		t.Errorf("policy revision changed from %q to %q after a session change", before.Revision, after.Revision)
	}
	if len(after.Sessions) != 0 {
		t.Errorf("policy embeds %d sessions, want 0", len(after.Sessions))
	}
	var payload map[string]any
	if err := json.Unmarshal([]byte(updated), &payload); err != nil {
		t.Fatalf("rendered policy is not valid JSON: %v", err)
	}
	if _, ok := payload["sessions"]; ok {
		t.Error("rendered policy JSON contains a sessions key")
	}
}

func TestPolicySizeGuardRejectsOversizedGrants(t *testing.T) {
	doc := &policy.Document{Server: policy.Server{Name: "server"}, Grants: []policy.Grant{{Name: "oversized", HumanID: policy.HumanID(strings.Repeat("x", maxGatewayPolicyBytes))}}}
	if err := policy.Stamp(doc, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := renderPolicyConfigMapData("", doc); err == nil || !strings.Contains(err.Error(), "size guard") {
		t.Fatalf("oversize error=%v", err)
	}
}
