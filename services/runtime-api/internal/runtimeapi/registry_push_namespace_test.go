package runtimeapi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/kubernetes/fake"
	ktesting "k8s.io/client-go/testing"

	"mcp-runtime/pkg/topology"
)

// A failure to confirm the helper namespace is a server-side dependency
// failure: the client did nothing wrong and must not see apiserver text.
func TestRegistryPushHandlerReportsHelperNamespaceFailureAsUnavailable(t *testing.T) {
	t.Setenv("PLATFORM_MODE", "org")
	t.Setenv("MCP_REGISTRY_PUSH_HELPER_NAMESPACE", "secret-helper-ns")
	namespaces := schema.GroupResource{Resource: "namespaces"}
	cases := map[string]error{
		"forbidden": apierrors.NewForbidden(namespaces, "secret-helper-ns", context.Canceled),
		"timeout":   context.DeadlineExceeded,
		"not found": apierrors.NewNotFound(namespaces, "secret-helper-ns"),
	}
	for name, getErr := range cases {
		t.Run(name, func(t *testing.T) {
			tmpDir := t.TempDir()
			t.Setenv(registryPushTempDirEnv, tmpDir)
			client := fake.NewSimpleClientset()
			client.PrependReactor("get", "namespaces", func(ktesting.Action) (bool, runtime.Object, error) {
				return true, nil, getErr
			})
			svc := registryPushServiceWithClient(client)

			rec := httptest.NewRecorder()
			svc.HandleRuntimeRegistryPush(rec, registryPushHandlerRequest(t, principal{Role: roleAdmin}, "registry.example.com/acme/demo:v1", topology.ScopeTenant))

			if rec.Code != http.StatusServiceUnavailable {
				t.Fatalf("status = %d, want 503; body=%s", rec.Code, rec.Body.String())
			}
			body := rec.Body.String()
			if !strings.Contains(body, "registry helper namespace unavailable") {
				t.Fatalf("body = %s, want the generic message", body)
			}
			for _, leak := range []string{"secret-helper-ns", "forbidden", "deadline", "not found", "namespaces"} {
				if strings.Contains(strings.ToLower(body), leak) {
					t.Fatalf("body leaks %q: %s", leak, body)
				}
			}
			for _, action := range client.Actions() {
				if action.GetResource().Resource == "pods" || action.GetResource().Resource == "secrets" {
					t.Fatalf("push continued after the namespace check failed: %s %s", action.GetVerb(), action.GetResource().Resource)
				}
			}
			assertRegistryPushLeftNothingBehind(t, tmpDir)
		})
	}
}
