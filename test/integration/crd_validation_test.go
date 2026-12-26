package integration

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/envtest"

	mcpv1alpha1 "mcp-runtime/api/v1alpha1"
)

// startCRDEnv starts a dedicated API server with only the CRDs installed (no
// controllers), or skips when envtest assets are unavailable.
func startCRDEnv(t *testing.T) *rest.Config {
	t.Helper()
	assets := os.Getenv("KUBEBUILDER_ASSETS")
	if assets == "" {
		t.Skip("KUBEBUILDER_ASSETS is not set; skipping envtest integration")
	}
	if _, err := os.Stat(filepath.Join(assets, "kube-apiserver")); err != nil {
		t.Skipf("envtest binaries not found in KUBEBUILDER_ASSETS: %v", err)
	}
	env := &envtest.Environment{
		CRDDirectoryPaths:     []string{filepath.Join("..", "..", "config", "crd", "bases")},
		ErrorIfCRDPathMissing: true,
		BinaryAssetsDirectory: assets,
	}
	cfg, err := env.Start()
	if err != nil {
		t.Fatalf("start envtest: %v", err)
	}
	t.Cleanup(func() {
		if err := env.Stop(); err != nil {
			t.Errorf("stop envtest: %v", err)
		}
	})
	return cfg
}

func crdObject(kind string, spec map[string]any) *unstructured.Unstructured {
	return &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "mcpruntime.org/v1alpha1",
		"kind":       kind,
		"metadata":   map[string]any{},
		"spec":       spec,
	}}
}

// The CRDs carry only structural, enum, pattern and range validation (no CEL),
// so these cases exercise the API server's schema enforcement of the shipped
// CRD YAML, including the exact field paths reported to the client.
func TestCRDSchemaValidationRejectsInvalidObjects(t *testing.T) {
	cfg := startCRDEnv(t)
	c, err := client.New(cfg, client.Options{Scheme: crdTestScheme()})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	ns := &metav1.ObjectMeta{Name: "crd-validation"}
	if err := c.Create(ctx, nsObject(ns.Name)); err != nil {
		t.Fatal(err)
	}

	validServer := func() map[string]any {
		return map[string]any{"image": "registry.example.com/demo", "ingressHost": "demo.example.com"}
	}
	validGrant := func() map[string]any {
		return map[string]any{
			"serverRef": map[string]any{"name": "demo"},
			"subject":   map[string]any{"humanID": "alice"},
		}
	}
	with := func(base map[string]any, key string, v any) map[string]any {
		base[key] = v
		return base
	}

	cases := []struct {
		name      string
		kind      string
		spec      map[string]any
		wantField string
		wantMsg   string
	}{
		{"server missing image", "MCPServer", map[string]any{"ingressHost": "x.example.com"}, "spec.image", "Required value"},
		{"server bad rollout strategy enum", "MCPServer", with(validServer(), "rollout", map[string]any{"strategy": "BlueGreen"}), "spec.rollout.strategy", "Unsupported value"},
		{"server bad policy mode enum", "MCPServer", with(validServer(), "policy", map[string]any{"mode": "audit"}), "spec.policy.mode", "Unsupported value"},
		{"server bad default decision enum", "MCPServer", with(validServer(), "policy", map[string]any{"defaultDecision": "maybe"}), "spec.policy.defaultDecision", "Unsupported value"},
		{"server bad auth mode enum", "MCPServer", with(validServer(), "auth", map[string]any{"mode": "basic"}), "spec.auth.mode", "Unsupported value"},
		{"server tool missing sideEffect", "MCPServer", with(validServer(), "tools", []any{map[string]any{"name": "t"}}), "spec.tools[0].sideEffect", "Required value"},
		{"server tool bad sideEffect enum", "MCPServer", with(validServer(), "tools", []any{map[string]any{"name": "t", "sideEffect": "explode"}}), "spec.tools[0].sideEffect", "Unsupported value"},
		{"server tool bad requiredTrust enum", "MCPServer", with(validServer(), "tools", []any{map[string]any{"name": "t", "sideEffect": "read", "requiredTrust": "absolute"}}), "spec.tools[0].requiredTrust", "Unsupported value"},
		{"server port beyond int32", "MCPServer", with(validServer(), "port", int64(1)<<40), "spec.port", ""},
		{"server port not an integer", "MCPServer", with(validServer(), "port", "eighty"), "spec.port", "Invalid value"},
		{"server bad credential binding format", "MCPServer", with(validServer(), "credentialBindings", []any{"Not_A_Valid_Name"}), "spec.credentialBindings[0]", "should match"},
		{"server credentialGateway missing validationPath", "MCPServer", with(validServer(), "auth", map[string]any{"mode": "header", "headers": []any{"X-Key"}, "credentialGateway": map[string]any{}}), "spec.auth.credentialGateway.validationPath", "Required value"},
		{"server credentialGateway bad validationPath format", "MCPServer", with(validServer(), "auth", map[string]any{"mode": "header", "headers": []any{"X-Key"}, "credentialGateway": map[string]any{"validationPath": "no-leading-slash"}}), "spec.auth.credentialGateway.validationPath", "should match"},
		{"grant missing serverRef", "MCPAccessGrant", map[string]any{"subject": map[string]any{"humanID": "alice"}}, "spec.serverRef", "Required value"},
		{"grant missing subject", "MCPAccessGrant", map[string]any{"serverRef": map[string]any{"name": "demo"}}, "spec.subject", "Required value"},
		{"grant serverRef missing name", "MCPAccessGrant", map[string]any{"serverRef": map[string]any{}, "subject": map[string]any{"humanID": "alice"}}, "spec.serverRef.name", "Required value"},
		{"grant bad mode enum", "MCPAccessGrant", with(validGrant(), "mode", "audit"), "spec.mode", "Unsupported value"},
		{"grant bad maxTrust enum", "MCPAccessGrant", with(validGrant(), "maxTrust", "root"), "spec.maxTrust", "Unsupported value"},
		{"grant bad side effect enum", "MCPAccessGrant", with(validGrant(), "allowedSideEffects", []any{"explode"}), "spec.allowedSideEffects[0]", "Unsupported value"},
		{"grant bad expiresAt format", "MCPAccessGrant", with(validGrant(), "expiresAt", "tomorrow"), "spec.expiresAt", "Invalid value"},
		{"grant tool rule bad decision", "MCPAccessGrant", with(validGrant(), "toolRules", []any{map[string]any{"name": "t", "decision": "perhaps"}}), "spec.toolRules[0].decision", "Unsupported value"},
		{"grant primitive rule bad kind", "MCPAccessGrant", with(validGrant(), "primitiveRules", []any{map[string]any{"kind": "tool", "pattern": "x", "decision": "allow"}}), "spec.primitiveRules[0].kind", "Unsupported value"},
	}
	for i, tc := range cases {
		tc := tc
		i := i
		t.Run(tc.name, func(t *testing.T) {
			obj := crdObject(tc.kind, tc.spec)
			obj.SetNamespace(ns.Name)
			obj.SetName("invalid-" + strings.ToLower(tc.kind) + "-" + itoa(i))
			err := c.Create(ctx, obj)
			if err == nil {
				t.Fatalf("API server accepted invalid %s: %v", tc.kind, tc.spec)
			}
			if !apierrors.IsInvalid(err) && !apierrors.IsBadRequest(err) {
				t.Fatalf("expected Invalid/BadRequest rejection, got %v", err)
			}
			if !strings.Contains(err.Error(), tc.wantField) {
				t.Fatalf("rejection %q does not name field %q", err.Error(), tc.wantField)
			}
			if tc.wantMsg != "" && !strings.Contains(err.Error(), tc.wantMsg) {
				t.Fatalf("rejection %q lacks %q", err.Error(), tc.wantMsg)
			}
		})
	}
}

// The CRDs declare no schema defaults: minimal valid objects are accepted and
// stored exactly as submitted, leaving defaulting to the operator at
// reconcile time (see ReconcileUsesDefaultsWithoutPersistingSpec).
func TestCRDSchemaAcceptsValidObjectsWithoutServerSideDefaults(t *testing.T) {
	cfg := startCRDEnv(t)
	c, err := client.New(cfg, client.Options{Scheme: crdTestScheme()})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := c.Create(ctx, nsObject("crd-valid")); err != nil {
		t.Fatal(err)
	}

	server := &mcpv1alpha1.MCPServer{
		ObjectMeta: metav1.ObjectMeta{Name: "minimal", Namespace: "crd-valid"},
		Spec:       mcpv1alpha1.MCPServerSpec{Image: "registry.example.com/demo", IngressHost: "demo.example.com"},
	}
	grant := &mcpv1alpha1.MCPAccessGrant{
		ObjectMeta: metav1.ObjectMeta{Name: "minimal", Namespace: "crd-valid"},
		Spec: mcpv1alpha1.MCPAccessGrantSpec{
			ServerRef: mcpv1alpha1.ServerReference{Name: "minimal"},
			Subject:   mcpv1alpha1.SubjectRef{HumanID: "alice"},
		},
	}
	for _, o := range []client.Object{server, grant} {
		if err := c.Create(ctx, o); err != nil {
			t.Fatalf("valid %T rejected: %v", o, err)
		}
	}
	var gotServer mcpv1alpha1.MCPServer
	if err := c.Get(ctx, client.ObjectKeyFromObject(server), &gotServer); err != nil {
		t.Fatal(err)
	}
	if gotServer.Spec.Port != 0 || gotServer.Spec.ServicePort != 0 || gotServer.Spec.Replicas != nil || gotServer.Spec.ImageTag != "" || gotServer.Spec.Gateway != nil || gotServer.Spec.Policy != nil {
		t.Fatalf("API server injected spec defaults the CRD does not declare: %+v", gotServer.Spec)
	}
	var gotGrant mcpv1alpha1.MCPAccessGrant
	if err := c.Get(ctx, client.ObjectKeyFromObject(grant), &gotGrant); err != nil {
		t.Fatal(err)
	}
	if gotGrant.Spec.Mode != "" || gotGrant.Spec.MaxTrust != "" || gotGrant.Spec.Disabled {
		t.Fatalf("API server injected grant defaults the CRD does not declare: %+v", gotGrant.Spec)
	}

	// Every enum value that production code uses is accepted.
	full := &mcpv1alpha1.MCPAccessGrant{
		ObjectMeta: metav1.ObjectMeta{Name: "full", Namespace: "crd-valid"},
		Spec: mcpv1alpha1.MCPAccessGrantSpec{
			ServerRef: mcpv1alpha1.ServerReference{Name: "minimal", Namespace: "crd-valid"},
			Subject:   mcpv1alpha1.SubjectRef{TeamID: "team-a"},
			Mode:      mcpv1alpha1.GrantModeMonitor,
			MaxTrust:  "high",
			ToolRules: []mcpv1alpha1.ToolRule{{Name: "t", Decision: "deny", RequiredTrust: "low"}},
		},
	}
	if err := c.Create(ctx, full); err != nil {
		t.Fatalf("valid fully specified grant rejected: %v", err)
	}
}

func crdTestScheme() *runtime.Scheme {
	s := runtime.NewScheme()
	_ = mcpv1alpha1.AddToScheme(s)
	_ = corev1.AddToScheme(s)
	return s
}

func nsObject(name string) *corev1.Namespace {
	return &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: name}}
}

func itoa(i int) string { return strconv.Itoa(i) }
