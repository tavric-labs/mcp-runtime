package harness

import (
	mcpv1alpha1 "mcp-runtime/api/v1alpha1"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// ServerOption mutates an MCPServer fixture.
type ServerOption func(*mcpv1alpha1.MCPServer)

// MCPServer builds a minimal valid MCPServer in ns. The ingress host and path
// include the namespace: envtest never finishes deleting namespaces, so routes
// must be unique across tests and -count iterations or the operator reports a
// public route conflict.
func MCPServer(ns, name string, opts ...ServerOption) *mcpv1alpha1.MCPServer {
	s := &mcpv1alpha1.MCPServer{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns},
		Spec: mcpv1alpha1.MCPServerSpec{
			Image:       "nginx",
			IngressHost: ns + ".example.com",
			IngressPath: "/" + ns + "/" + name + "/mcp",
		},
	}
	for _, o := range opts {
		o(s)
	}
	return s
}

// GrantOption mutates an MCPAccessGrant fixture.
type GrantOption func(*mcpv1alpha1.MCPAccessGrant)

// MCPAccessGrant builds a grant in ns referencing server serverName. By default
// the server is in the grant's own namespace; use TargetNamespace to cross namespaces.
func MCPAccessGrant(ns, name, serverName string, opts ...GrantOption) *mcpv1alpha1.MCPAccessGrant {
	g := &mcpv1alpha1.MCPAccessGrant{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns},
		Spec: mcpv1alpha1.MCPAccessGrantSpec{
			ServerRef: mcpv1alpha1.ServerReference{Name: serverName},
			Subject:   mcpv1alpha1.SubjectRef{HumanID: "human"},
		},
	}
	for _, o := range opts {
		o(g)
	}
	return g
}

// TargetNamespace points the grant at a server in another namespace.
func TargetNamespace(ns string) GrantOption {
	return func(g *mcpv1alpha1.MCPAccessGrant) { g.Spec.ServerRef.Namespace = ns }
}
