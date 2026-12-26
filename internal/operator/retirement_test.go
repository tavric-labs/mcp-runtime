package operator

import (
	"context"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	mcpv1alpha1 "mcp-runtime/api/v1alpha1"
	mcpaccess "mcp-runtime/pkg/access"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func TestRepublishedServerRejectsDelayedOldAuthorization(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = mcpv1alpha1.AddToScheme(scheme)
	server := &mcpv1alpha1.MCPServer{ObjectMeta: metav1.ObjectMeta{Name: "demo", Namespace: "team-a", UID: "new-deployment"}}
	grant := &mcpv1alpha1.MCPAccessGrant{ObjectMeta: metav1.ObjectMeta{Name: "delayed-grant", Namespace: "team-a", Annotations: map[string]string{mcpaccess.ServerUIDAnnotation: "old-deployment"}}, Spec: mcpv1alpha1.MCPAccessGrantSpec{ServerRef: mcpv1alpha1.ServerReference{Name: "demo", Namespace: "team-a"}}}
	kube := fake.NewClientBuilder().WithScheme(scheme).WithIndex(&mcpv1alpha1.MCPAccessGrant{}, grantTargetServerIndex, grantTargetServerKeys).WithObjects(server, grant).Build()
	r := MCPServerReconciler{Client: kube, Scheme: scheme}
	doc, err := r.renderGatewayPolicy(context.Background(), server)
	if err != nil {
		t.Fatal(err)
	}
	if len(doc.Grants) != 0 {
		t.Fatalf("grants bound to the old server UID rendered for the republished server: %+v", doc.Grants)
	}
	if len(doc.Sessions) != 0 {
		t.Fatalf("sessions rendered for the republished server: %+v", doc.Sessions)
	}
	grant.Annotations[mcpaccess.ServerUIDAnnotation] = string(server.UID)
	if err := kube.Update(context.Background(), grant); err != nil {
		t.Fatal(err)
	}
	doc, err = r.renderGatewayPolicy(context.Background(), server)
	if err != nil {
		t.Fatal(err)
	}
	if len(doc.Grants) != 1 || doc.Grants[0].Name != "delayed-grant" {
		t.Fatalf("grant rebound to the new server UID should render, got %+v", doc.Grants)
	}
}

func TestRetiringServerRendersNoGrants(t *testing.T) {
	tests := []struct {
		name        string
		annotations map[string]string
		wantGrants  int
	}{
		{name: "retiring server fails closed", annotations: map[string]string{"mcpruntime.org/retiring": "true"}, wantGrants: 0},
		{name: "retiring annotation other than true is ignored", annotations: map[string]string{"mcpruntime.org/retiring": "false"}, wantGrants: 1},
		{name: "server without annotations renders its grants", annotations: nil, wantGrants: 1},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			scheme := runtime.NewScheme()
			_ = mcpv1alpha1.AddToScheme(scheme)
			server := &mcpv1alpha1.MCPServer{ObjectMeta: metav1.ObjectMeta{Name: "demo", Namespace: "team-a", UID: "uid-1", Annotations: test.annotations}}
			grant := &mcpv1alpha1.MCPAccessGrant{ObjectMeta: metav1.ObjectMeta{Name: "grant", Namespace: "team-a", Annotations: map[string]string{mcpaccess.ServerUIDAnnotation: "uid-1"}}, Spec: mcpv1alpha1.MCPAccessGrantSpec{ServerRef: mcpv1alpha1.ServerReference{Name: "demo", Namespace: "team-a"}}}
			kube := fake.NewClientBuilder().WithScheme(scheme).WithIndex(&mcpv1alpha1.MCPAccessGrant{}, grantTargetServerIndex, grantTargetServerKeys).WithObjects(server, grant).Build()
			r := MCPServerReconciler{Client: kube, Scheme: scheme}

			doc, err := r.renderGatewayPolicy(context.Background(), server)
			if err != nil {
				t.Fatalf("renderGatewayPolicy() error = %v", err)
			}
			if len(doc.Grants) != test.wantGrants {
				t.Fatalf("rendered %d grants, want %d: %+v", len(doc.Grants), test.wantGrants, doc.Grants)
			}
		})
	}
}
