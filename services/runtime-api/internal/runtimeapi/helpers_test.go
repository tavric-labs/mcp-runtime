package runtimeapi

import (
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	"mcp-runtime-api/internal/k8sstore"
	mcpv1alpha1 "mcp-runtime/api/v1alpha1"
	mcpaccess "mcp-runtime/pkg/access"
)

func newTestAccessManager(t *testing.T) *k8sstore.Manager {
	t.Helper()
	srv := &mcpv1alpha1.MCPServer{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "demo",
			Namespace: mcpaccess.DefaultMCPResourceNamespace,
		},
	}
	return newTestAccessManagerWithObjects(t, srv)
}

func newTestAccessManagerWithObjects(t *testing.T, objects ...runtime.Object) *k8sstore.Manager {
	t.Helper()
	scheme := runtime.NewScheme()
	if err := mcpv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatalf("AddToScheme: %v", err)
	}
	return k8sstore.NewManager(dynamicfake.NewSimpleDynamicClient(scheme, objects...), nil).WithSessionBackend(newMemorySessionBackend())
}

func ownedTestMCPServer(name, namespace, userID string) *mcpv1alpha1.MCPServer {
	return &mcpv1alpha1.MCPServer{
		ObjectMeta: metav1.ObjectMeta{
			Name:      name,
			Namespace: namespace,
			UID:       types.UID(namespace + "-" + name + "-uid"),
			Labels: map[string]string{
				platformUserIDLabel: userID,
			},
		},
		Spec: mcpv1alpha1.MCPServerSpec{
			Image:   "registry.example.com/" + namespace + "/" + name,
			Gateway: &mcpv1alpha1.GatewayConfig{Enabled: mcpv1alpha1.BoolPtr(true)},
		},
	}
}
