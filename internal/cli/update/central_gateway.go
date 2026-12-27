package update

import (
	"context"
	"fmt"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"

	"mcp-runtime/internal/platformrelease"
)

func centralGatewayRequired(detail string) error {
	return fmt.Errorf("central MCP gateway setup required (%s); no update changes were made: next, run `mcp-runtime setup` from this release with the installation's existing TLS, host, storage and mcp-auth options (setup first, then update) so it deploys the gateway, its route table and, with adapter certificates, its certificates, then re-run `mcp-runtime update`; see docs/internals/central-gateway-design.md", detail)
}

// This is a read-only guard. update maintains an installed central gateway
// (image, ServiceAccount, NetworkPolicies, pod wiring) but never creates one:
// the Deployment, the operator-owned route table and the mTLS certificates
// come from setup. An install without the platform stack has no gateway by
// design and its operator keeps direct routing, so it is not refused.
func requireCentralGateway(ctx context.Context, cs kubernetes.Interface) error {
	gateway, ok := platformrelease.Lookup("mcp-central-gateway")
	if !ok {
		return centralGatewayRequired("this CLI does not know the central gateway component")
	}
	target := gateway.Namespace + "/" + gateway.Deployment
	_, err := cs.AppsV1().Deployments(gateway.Namespace).Get(ctx, gateway.Deployment, metav1.GetOptions{})
	if err == nil {
		return nil
	}
	if !apierrors.IsNotFound(err) {
		return centralGatewayRequired("deployment " + target + " cannot be inspected")
	}
	api, _ := platformrelease.Lookup("platform-api")
	_, err = cs.AppsV1().Deployments(api.Namespace).Get(ctx, api.Deployment, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return nil
	}
	if err != nil {
		return centralGatewayRequired("the platform installation cannot be inspected")
	}
	return centralGatewayRequired("deployment " + target + " not found")
}
