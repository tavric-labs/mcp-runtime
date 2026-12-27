package platform

import (
	"context"
	"strings"
	"testing"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
)

func unstructuredObject(apiVersion, kind, name string) *unstructured.Unstructured {
	obj := &unstructured.Unstructured{}
	obj.SetAPIVersion(apiVersion)
	obj.SetKind(kind)
	obj.SetName(name)
	return obj
}

func TestCheckRegistryHostForTLS(t *testing.T) {
	tests := []struct {
		name      string
		env       map[string]string
		wantFatal bool
		wantInMsg string
	}{
		{name: "no host configured falls back to the dev registry name", wantFatal: true, wantInMsg: `"registry.local"`},
		{name: "explicit dev host is refused", env: map[string]string{"MCP_REGISTRY_INGRESS_HOST": "registry.local"}, wantFatal: true, wantInMsg: `"registry.local"`},
		{name: "platform domain yields a public registry host", env: map[string]string{"MCP_PLATFORM_DOMAIN": "mcpruntime.org"}},
		{name: "explicit public ingress host is accepted", env: map[string]string{"MCP_REGISTRY_INGRESS_HOST": "registry.prod.example.com"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			clearProductionSetupEnv(t)
			for key, value := range tc.env {
				t.Setenv(key, value)
			}
			issues := checkRegistryHostForTLS()
			if !tc.wantFatal {
				if len(issues) != 0 {
					t.Fatalf("issues = %+v, want none", issues)
				}
				return
			}
			if len(issues) != 1 || !issues[0].fatal || !strings.Contains(issues[0].message, tc.wantInMsg) {
				t.Fatalf("issues = %+v, want one fatal issue naming %s", issues, tc.wantInMsg)
			}
		})
	}
}

func TestCheckClusterIssuerExists(t *testing.T) {
	existing := unstructuredObject("cert-manager.io/v1", "ClusterIssuer", "company-ca")
	tests := []struct {
		name      string
		issuer    string
		wantFatal bool
	}{
		{name: "blank issuer name means none was requested", issuer: "  "},
		{name: "existing issuer passes", issuer: "company-ca"},
		{name: "missing issuer is fatal", issuer: "no-such-issuer", wantFatal: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			clients := newPlatformKubernetesTestClients(nil, []runtime.Object{existing})
			issues := checkClusterIssuerExists(context.Background(), clients, tc.issuer)
			if !tc.wantFatal {
				if len(issues) != 0 {
					t.Fatalf("issues = %+v, want none", issues)
				}
				return
			}
			if len(issues) != 1 || !issues[0].fatal || !strings.Contains(issues[0].message, `"no-such-issuer" not found`) {
				t.Fatalf("issues = %+v, want one fatal not-found issue", issues)
			}
		})
	}
}

func TestCheckCertManagerCRDs(t *testing.T) {
	crd := unstructuredObject("apiextensions.k8s.io/v1", "CustomResourceDefinition", "certificates.cert-manager.io")
	tests := []struct {
		name               string
		installCertManager bool
		dynamicObjects     []runtime.Object
		wantFatal          bool
	}{
		{name: "setup installs cert-manager itself", installCertManager: true},
		{name: "skip-install with CRDs present passes", dynamicObjects: []runtime.Object{crd}},
		{name: "skip-install without CRDs is fatal", wantFatal: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			clients := newPlatformKubernetesTestClients(nil, tc.dynamicObjects)
			issues := checkCertManagerCRDs(context.Background(), clients, tc.installCertManager)
			if !tc.wantFatal {
				if len(issues) != 0 {
					t.Fatalf("issues = %+v, want none", issues)
				}
				return
			}
			if len(issues) != 1 || !issues[0].fatal || !strings.Contains(issues[0].message, "cert-manager CRDs not found") {
				t.Fatalf("issues = %+v, want one fatal missing-CRD issue", issues)
			}
		})
	}
}
