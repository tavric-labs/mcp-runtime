// Package integration provides controller integration tests using envtest.
//
// These tests use controller-runtime's envtest to spin up a local API server
// and test the operator controller WITHOUT requiring a real Kubernetes cluster.
// The shared harness (test/integration/harness) starts one control plane and
// one manager per package from TestMain; each test works in its own namespace.
//
// envtest provides:
//   - Local API server (kube-apiserver)
//   - Local etcd
//   - CRD registration
//
// envtest does NOT provide:
//   - Kubernetes controllers (Deployment, Service, etc.)
//   - Kubelet or node simulation
//   - Networking
//
// Prerequisites:
//   - Install envtest binaries: setup-envtest use -p path
//   - Set KUBEBUILDER_ASSETS to the path of the binaries
//
// Run with: go test -p 1 -v ./test/integration/...
package integration

import (
	"context"
	"testing"
	"time"

	mcpv1alpha1 "mcp-runtime/api/v1alpha1"
	"mcp-runtime/internal/operator"
	"mcp-runtime/test/integration/harness"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/metrics/server"
)

func TestSetupWithManager(t *testing.T) {
	t.Parallel()
	harness.Skip(t)

	mgr, err := ctrl.NewManager(harness.RESTConfig(), ctrl.Options{
		Scheme:     harness.NewScheme(),
		Metrics:    server.Options{BindAddress: "0"},
		Controller: harness.SkipNameValidation(),
	})
	if err != nil {
		t.Fatalf("failed to create manager: %v", err)
	}
	reconciler := &operator.MCPServerReconciler{
		Client:            mgr.GetClient(),
		Scheme:            mgr.GetScheme(),
		GatewayProxyImage: harness.GatewayProxyImage,
	}
	if err := reconciler.SetupWithManager(mgr); err != nil {
		t.Fatalf("SetupWithManager failed: %v", err)
	}
}

func TestReconcileCreatesResources(t *testing.T) {
	t.Parallel()
	ns := harness.NewNamespace(t)
	c := harness.Client()

	replicas := int32(1)
	mcpServer := harness.MCPServer(ns, "test-server", func(s *mcpv1alpha1.MCPServer) {
		s.Spec.ImageTag = "alpine"
		s.Spec.Port = 80
		s.Spec.ServicePort = 80
		s.Spec.Replicas = &replicas
		s.Spec.IngressHost = ns + ".example.com"
		s.Spec.IngressPath = "/" + ns + "/test"
		s.Spec.IngressClass = "nginx"
	})
	if err := c.Create(context.Background(), mcpServer); err != nil {
		t.Fatalf("failed to create MCPServer: %v", err)
	}
	key := types.NamespacedName{Name: "test-server", Namespace: ns}

	var deployment appsv1.Deployment
	harness.WaitFor(t, 30*time.Second, &deployment, key)
	if len(deployment.OwnerReferences) == 0 {
		t.Error("deployment should have owner reference")
	}
	var service corev1.Service
	harness.WaitFor(t, 30*time.Second, &service, key)
	var ingress networkingv1.Ingress
	harness.WaitFor(t, 30*time.Second, &ingress, key)
}

func TestReconcileHandlesDeletion(t *testing.T) {
	t.Parallel()
	ns := harness.NewNamespace(t)
	c := harness.Client()
	ctx := context.Background()

	replicas := int32(1)
	mcpServer := harness.MCPServer(ns, "delete-test", func(s *mcpv1alpha1.MCPServer) {
		s.Spec.ImageTag = "alpine"
		s.Spec.Port = 80
		s.Spec.ServicePort = 80
		s.Spec.Replicas = &replicas
		s.Spec.IngressHost = ns + ".example.com"
		s.Spec.IngressPath = "/" + ns + "/delete"
		s.Spec.IngressClass = "nginx"
	})
	if err := c.Create(ctx, mcpServer); err != nil {
		t.Fatalf("failed to create MCPServer: %v", err)
	}
	key := types.NamespacedName{Name: "delete-test", Namespace: ns}

	var deployment appsv1.Deployment
	harness.WaitFor(t, 30*time.Second, &deployment, key)

	if err := c.Delete(ctx, mcpServer); err != nil {
		t.Fatalf("failed to delete MCPServer: %v", err)
	}
	harness.Eventually(t, 30*time.Second, func() (bool, string) {
		err := harness.APIReader().Get(ctx, key, &mcpv1alpha1.MCPServer{})
		return apierrors.IsNotFound(err), "MCPServer still present or unexpected error: " + errString(err)
	})
}

func TestReconcileUsesDefaultsWithoutPersistingSpec(t *testing.T) {
	t.Parallel()
	ns := harness.NewNamespace(t)
	c := harness.Client()
	ctx := context.Background()

	mcpServer := harness.MCPServer(ns, "defaults-test", func(s *mcpv1alpha1.MCPServer) {
		s.Spec.IngressHost = ns + ".example.com"
		s.Spec.IngressPath = "/" + ns + "/defaults-test/mcp"
	})
	if err := c.Create(ctx, mcpServer); err != nil {
		t.Fatalf("failed to create MCPServer: %v", err)
	}
	key := types.NamespacedName{Name: "defaults-test", Namespace: ns}

	var deployment appsv1.Deployment
	harness.WaitFor(t, 30*time.Second, &deployment, key)
	if len(deployment.Spec.Template.Spec.Containers) == 0 {
		t.Fatal("deployment should have at least one container")
	}
	ports := deployment.Spec.Template.Spec.Containers[0].Ports
	if len(ports) == 0 || ports[0].ContainerPort != 8088 {
		t.Fatalf("expected default container port 8088, got %#v", ports)
	}

	var service corev1.Service
	harness.WaitFor(t, 30*time.Second, &service, key)
	if len(service.Spec.Ports) == 0 || service.Spec.Ports[0].Port != 80 {
		t.Fatalf("expected default service port 80, got %#v", service.Spec.Ports)
	}

	var updated mcpv1alpha1.MCPServer
	if err := harness.APIReader().Get(ctx, key, &updated); err != nil {
		t.Fatalf("failed to get MCPServer: %v", err)
	}
	if updated.Spec.Port != 0 {
		t.Fatalf("controller should not persist default port, got %d", updated.Spec.Port)
	}
	if updated.Spec.Replicas != nil {
		t.Fatalf("controller should not persist default replicas, got %v", *updated.Spec.Replicas)
	}
	if updated.Spec.ImageTag != "" {
		t.Fatalf("controller should not persist default imageTag, got %q", updated.Spec.ImageTag)
	}
}

func errString(err error) string {
	if err == nil {
		return "<nil>"
	}
	return err.Error()
}
