package operator

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	mcpv1alpha1 "mcp-runtime/api/v1alpha1"
	"mcp-runtime/pkg/policy"
)

func TestRenderGatewayPolicyStampsAndValidates(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = mcpv1alpha1.AddToScheme(scheme)

	mcpServer := &mcpv1alpha1.MCPServer{
		ObjectMeta: metav1.ObjectMeta{Name: "payments", Namespace: "servers"},
		Spec: mcpv1alpha1.MCPServerSpec{
			Tools: []mcpv1alpha1.ToolConfig{
				{Name: "refund_invoice", SideEffect: mcpv1alpha1.ToolSideEffectWrite},
			},
		},
	}
	client := fake.NewClientBuilder().WithScheme(scheme).WithIndex(&mcpv1alpha1.MCPAccessGrant{}, grantTargetServerIndex, grantTargetServerKeys).WithObjects(mcpServer).Build()
	r := MCPServerReconciler{
		GatewayProxyImage: "example.com/mcp-gateway:test", Client: client, Scheme: scheme}

	doc, err := r.renderGatewayPolicy(context.Background(), mcpServer)
	if err != nil {
		t.Fatalf("renderGatewayPolicy() error = %v", err)
	}
	if doc.SchemaVersion != policy.SchemaVersion {
		t.Fatalf("SchemaVersion = %q, want %q", doc.SchemaVersion, policy.SchemaVersion)
	}
	if doc.Revision == "" || !strings.HasPrefix(doc.Revision, "sha256:") {
		t.Fatalf("Revision = %q, want sha256: digest", doc.Revision)
	}
	if doc.GeneratedAt != "" {
		t.Fatalf("GeneratedAt = %q, want empty (set at write time)", doc.GeneratedAt)
	}
	want, err := policy.ComputeRevision(doc)
	if err != nil {
		t.Fatalf("ComputeRevision() error = %v", err)
	}
	if doc.Revision != want {
		t.Fatalf("Revision = %q, want recomputed %q", doc.Revision, want)
	}
	if err := policy.Validate(doc); err != nil {
		t.Fatalf("rendered policy failed validation: %v", err)
	}
}

func TestRenderGatewayPolicyIncludesAdapterTrustWithoutOAuth(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = mcpv1alpha1.AddToScheme(scheme)
	mcpServer := &mcpv1alpha1.MCPServer{
		ObjectMeta: metav1.ObjectMeta{Name: "payments", Namespace: "servers"},
		Spec: mcpv1alpha1.MCPServerSpec{
			Gateway: &mcpv1alpha1.GatewayConfig{Enabled: mcpv1alpha1.BoolPtr(true)},
		},
	}
	client := fake.NewClientBuilder().WithScheme(scheme).WithIndex(&mcpv1alpha1.MCPAccessGrant{}, grantTargetServerIndex, grantTargetServerKeys).WithObjects(mcpServer).Build()
	r := MCPServerReconciler{
		GatewayProxyImage:          "example.com/mcp-gateway:test",
		Client:                     client,
		Scheme:                     scheme,
		AdapterCertificatesEnabled: true,
		AdapterTrustDomain:         "example.org",
		MTLSClusterIssuer:          "mcp-runtime-ca",
	}
	doc, err := r.renderGatewayPolicy(context.Background(), mcpServer)
	if err != nil {
		t.Fatalf("renderGatewayPolicy() error = %v", err)
	}
	if doc.Auth == nil || doc.Auth.TrustDomain != "example.org" {
		t.Fatalf("Auth = %#v, want adapter trust domain", doc.Auth)
	}
	if policy.PolicyUsesOAuth(doc) {
		t.Fatal("adapter trust-only policy must not enable OAuth")
	}
}

func TestRenderPolicyConfigMapDataPreservesUnchangedRevision(t *testing.T) {
	doc := &policy.Document{Server: policy.Server{Name: "demo"}}
	if err := policy.Stamp(doc, ""); err != nil {
		t.Fatalf("Stamp() error = %v", err)
	}

	// First write: no existing data, generated_at is stamped.
	first, err := renderPolicyConfigMapData("", doc)
	if err != nil {
		t.Fatalf("renderPolicyConfigMapData() error = %v", err)
	}
	var firstDoc policy.Document
	if err := json.Unmarshal([]byte(first), &firstDoc); err != nil {
		t.Fatalf("Unmarshal() error = %v", err)
	}
	if firstDoc.GeneratedAt == "" {
		t.Fatal("expected generated_at to be set on fresh write")
	}

	// Re-render with the same content: payload must be preserved verbatim so an
	// unchanged policy does not churn the ConfigMap.
	second := &policy.Document{Server: policy.Server{Name: "demo"}}
	if err := policy.Stamp(second, ""); err != nil {
		t.Fatalf("Stamp() error = %v", err)
	}
	out, err := renderPolicyConfigMapData(first, second)
	if err != nil {
		t.Fatalf("renderPolicyConfigMapData() error = %v", err)
	}
	if out != first {
		t.Fatalf("unchanged revision rewrote payload:\n old=%s\n new=%s", first, out)
	}
}

func TestRenderPolicyConfigMapDataDropsLegacyHeaderIdentityFields(t *testing.T) {
	doc := &policy.Document{
		Server: policy.Server{Name: "demo"},
		Auth: &policy.Auth{
			TrustDomain: "example.org",
			IssuerURL:   "https://issuer.example.com",
			Audience:    "https://mcp.example.com/demo/mcp",
			TokenHeader: "Authorization",
		},
	}
	if err := policy.Stamp(doc, ""); err != nil {
		t.Fatalf("Stamp() error = %v", err)
	}
	canonical, err := renderPolicyConfigMapData("", doc)
	if err != nil {
		t.Fatalf("renderPolicyConfigMapData() error = %v", err)
	}

	// Simulate a ConfigMap still carrying removed governance-header identity
	// fields from an older operator. Revision matches, but the bytes must not
	// be preserved verbatim.
	var stored map[string]any
	if err := json.Unmarshal([]byte(canonical), &stored); err != nil {
		t.Fatalf("Unmarshal() error = %v", err)
	}
	auth, _ := stored["auth"].(map[string]any)
	auth["mode"] = "header"
	auth["human_id_header"] = "X-MCP-Human-ID"
	auth["agent_id_header"] = "X-MCP-Agent-ID"
	auth["team_id_header"] = "X-MCP-Team-ID"
	auth["session_id_header"] = "X-MCP-Agent-Session"
	stored["auth"] = auth
	legacy, err := json.MarshalIndent(stored, "", "  ")
	if err != nil {
		t.Fatalf("MarshalIndent() error = %v", err)
	}

	next := &policy.Document{
		Server: policy.Server{Name: "demo"},
		Auth: &policy.Auth{
			TrustDomain: "example.org",
			IssuerURL:   "https://issuer.example.com",
			Audience:    "https://mcp.example.com/demo/mcp",
			TokenHeader: "Authorization",
		},
	}
	if err := policy.Stamp(next, ""); err != nil {
		t.Fatalf("Stamp() error = %v", err)
	}
	out, err := renderPolicyConfigMapData(string(legacy), next)
	if err != nil {
		t.Fatalf("renderPolicyConfigMapData() error = %v", err)
	}
	if strings.Contains(out, "human_id_header") || strings.Contains(out, `"mode"`) {
		t.Fatalf("legacy header identity fields were preserved:\n%s", out)
	}
	var cleaned policy.Document
	if err := json.Unmarshal([]byte(out), &cleaned); err != nil {
		t.Fatalf("Unmarshal(cleaned) error = %v", err)
	}
	if cleaned.Auth == nil || cleaned.Auth.TrustDomain != "example.org" {
		t.Fatalf("cleaned Auth = %#v", cleaned.Auth)
	}
	if cleaned.GeneratedAt == "" {
		t.Fatal("expected generated_at to stay set after schema cleanup")
	}
}

func TestRenderPolicyConfigMapDataRewritesOnChange(t *testing.T) {
	doc := &policy.Document{Server: policy.Server{Name: "demo"}}
	_ = policy.Stamp(doc, "")
	existing, err := renderPolicyConfigMapData("", doc)
	if err != nil {
		t.Fatalf("renderPolicyConfigMapData() error = %v", err)
	}

	changed := &policy.Document{
		Server: policy.Server{Name: "demo"},
		Tools:  []policy.Tool{{Name: "echo", RequiredTrust: "low", SideEffect: "read"}},
	}
	_ = policy.Stamp(changed, "")
	out, err := renderPolicyConfigMapData(existing, changed)
	if err != nil {
		t.Fatalf("renderPolicyConfigMapData() error = %v", err)
	}
	if out == existing {
		t.Fatal("changed revision did not rewrite payload")
	}
	var outDoc policy.Document
	if err := json.Unmarshal([]byte(out), &outDoc); err != nil {
		t.Fatalf("Unmarshal() error = %v", err)
	}
	if outDoc.Revision != changed.Revision {
		t.Fatalf("written revision = %q, want %q", outDoc.Revision, changed.Revision)
	}
}

func TestRenderPolicyConfigMapDataRewritesWhenRevisionMetadataTampered(t *testing.T) {
	doc := &policy.Document{Server: policy.Server{Name: "demo"}}
	if err := policy.Stamp(doc, ""); err != nil {
		t.Fatalf("Stamp() error = %v", err)
	}
	existing, err := renderPolicyConfigMapData("", doc)
	if err != nil {
		t.Fatalf("renderPolicyConfigMapData() error = %v", err)
	}

	var tampered policy.Document
	if err := json.Unmarshal([]byte(existing), &tampered); err != nil {
		t.Fatalf("Unmarshal() error = %v", err)
	}
	tampered.Tools = []policy.Tool{{Name: "echo", RequiredTrust: "low", SideEffect: "read"}}
	tamperedData, err := json.MarshalIndent(&tampered, "", "  ")
	if err != nil {
		t.Fatalf("Marshal() error = %v", err)
	}

	unchanged := &policy.Document{Server: policy.Server{Name: "demo"}}
	if err := policy.Stamp(unchanged, ""); err != nil {
		t.Fatalf("Stamp() error = %v", err)
	}
	out, err := renderPolicyConfigMapData(string(tamperedData), unchanged)
	if err != nil {
		t.Fatalf("renderPolicyConfigMapData() error = %v", err)
	}
	if out == string(tamperedData) {
		t.Fatal("tampered payload with matching revision metadata was preserved")
	}
	var outDoc policy.Document
	if err := json.Unmarshal([]byte(out), &outDoc); err != nil {
		t.Fatalf("Unmarshal() error = %v", err)
	}
	if outDoc.Revision != unchanged.Revision {
		t.Fatalf("written revision = %q, want %q", outDoc.Revision, unchanged.Revision)
	}
}

// A policy change (new session, grant, or revocation) must reach the running
// gateway without waiting for the kubelet's periodic ConfigMap volume resync:
// the operator stamps the new revision on the server's pods, which makes the
// kubelet sync the pod and re-project the policy volume immediately.
func TestReconcilePolicyConfigMapAnnotatesServerPodsOnChange(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = mcpv1alpha1.AddToScheme(scheme)
	_ = corev1.AddToScheme(scheme)

	const namespace = "mcp-team-acme"
	mcpServer := &mcpv1alpha1.MCPServer{
		ObjectMeta: metav1.ObjectMeta{Name: "workspace-demo", Namespace: namespace, UID: "server-uid"},
		Spec: mcpv1alpha1.MCPServerSpec{
			Gateway: &mcpv1alpha1.GatewayConfig{Enabled: mcpv1alpha1.BoolPtr(true)},
			Tools: []mcpv1alpha1.ToolConfig{
				{Name: "echo", SideEffect: mcpv1alpha1.ToolSideEffectRead},
			},
		},
	}
	serverPod := func(name, app, track string) *corev1.Pod {
		return &corev1.Pod{ObjectMeta: metav1.ObjectMeta{
			Name:      name,
			Namespace: namespace,
			Labels: map[string]string{
				"app":                          app,
				"app.kubernetes.io/managed-by": "mcp-runtime",
				"mcpruntime.org/rollout-track": track,
			},
		}}
	}
	stable := serverPod("workspace-demo-stable", "workspace-demo", "stable")
	canary := serverPod("workspace-demo-canary", "workspace-demo", "canary")
	other := serverPod("other-server-pod", "other-server", "stable")
	terminating := serverPod("workspace-demo-old", "workspace-demo", "stable")
	now := metav1.Now()
	terminating.DeletionTimestamp = &now
	terminating.Finalizers = []string{"test/keep"}

	kube := fake.NewClientBuilder().WithScheme(scheme).WithIndex(&mcpv1alpha1.MCPAccessGrant{}, grantTargetServerIndex, grantTargetServerKeys).
		WithObjects(mcpServer, stable, canary, other, terminating).Build()
	r := MCPServerReconciler{
		GatewayProxyImage: "example.com/mcp-gateway:test", Client: kube, Scheme: scheme}
	ctx := context.Background()

	getPod := func(name string) *corev1.Pod {
		t.Helper()
		pod := &corev1.Pod{}
		if err := kube.Get(ctx, types.NamespacedName{Namespace: namespace, Name: name}, pod); err != nil {
			t.Fatalf("get pod %s: %v", name, err)
		}
		return pod
	}

	// Initial create: pods mount this content at start, nothing to nudge.
	if err := r.reconcilePolicyConfigMap(ctx, mcpServer); err != nil {
		t.Fatalf("initial reconcile: %v", err)
	}
	if got := getPod(stable.Name).Annotations[gatewayPolicyRevisionAnnotation]; got != "" {
		t.Fatalf("stable pod annotated on ConfigMap create: %q", got)
	}

	// A grant changes the policy; runtime sessions do not change it.
	grant := &mcpv1alpha1.MCPAccessGrant{
		ObjectMeta: metav1.ObjectMeta{Name: "grant-1", Namespace: namespace},
		Spec: mcpv1alpha1.MCPAccessGrantSpec{
			Subject:   mcpv1alpha1.SubjectRef{HumanID: "user-1", AgentID: "cursor"},
			ServerRef: mcpv1alpha1.ServerReference{Name: "workspace-demo"},
		},
	}
	if err := kube.Create(ctx, grant); err != nil {
		t.Fatalf("create session: %v", err)
	}
	if err := r.reconcilePolicyConfigMap(ctx, mcpServer); err != nil {
		t.Fatalf("reconcile after session: %v", err)
	}
	cm := &corev1.ConfigMap{}
	if err := kube.Get(ctx, types.NamespacedName{Namespace: namespace, Name: gatewayPolicyConfigMapName("workspace-demo")}, cm); err != nil {
		t.Fatalf("get policy ConfigMap: %v", err)
	}
	var doc policy.Document
	if err := json.Unmarshal([]byte(cm.Data[gatewayPolicyFileName]), &doc); err != nil {
		t.Fatalf("decode policy: %v", err)
	}
	if len(doc.Grants) != 1 || doc.Grants[0].Name != grant.Name {
		t.Fatalf("rendered grants = %+v, want %s", doc.Grants, grant.Name)
	}
	for _, name := range []string{stable.Name, canary.Name} {
		if got := getPod(name).Annotations[gatewayPolicyRevisionAnnotation]; got != doc.Revision {
			t.Fatalf("pod %s annotation = %q, want policy revision %q", name, got, doc.Revision)
		}
	}
	if got := getPod(other.Name).Annotations[gatewayPolicyRevisionAnnotation]; got != "" {
		t.Fatalf("another server's pod was annotated: %q", got)
	}
	if got := getPod(terminating.Name).Annotations[gatewayPolicyRevisionAnnotation]; got != "" {
		t.Fatalf("terminating pod was annotated: %q", got)
	}

	// Unchanged policy: no pod writes.
	before := getPod(stable.Name).ResourceVersion
	if err := r.reconcilePolicyConfigMap(ctx, mcpServer); err != nil {
		t.Fatalf("idempotent reconcile: %v", err)
	}
	if after := getPod(stable.Name).ResourceVersion; after != before {
		t.Fatalf("unchanged policy patched pod: resourceVersion %s -> %s", before, after)
	}
}

func TestRenderGatewayPolicyObserveWhenPolicyOmitted(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = mcpv1alpha1.AddToScheme(scheme)
	server := &mcpv1alpha1.MCPServer{
		ObjectMeta: metav1.ObjectMeta{Name: "demo", Namespace: "mcp-servers-org"},
		Spec: mcpv1alpha1.MCPServerSpec{
			Gateway: &mcpv1alpha1.GatewayConfig{Enabled: mcpv1alpha1.BoolPtr(true)},
		},
	}
	client := fake.NewClientBuilder().WithScheme(scheme).WithIndex(&mcpv1alpha1.MCPAccessGrant{}, grantTargetServerIndex, grantTargetServerKeys).WithObjects(server).Build()
	r := &MCPServerReconciler{Client: client, Scheme: scheme, ClusterName: "kind"}
	doc, err := r.renderGatewayPolicy(context.Background(), server)
	if err != nil {
		t.Fatalf("renderGatewayPolicy: %v", err)
	}
	if doc.Policy == nil || doc.Policy.Mode != policy.ObservabilityMode {
		t.Fatalf("policy = %#v, want observe-mode default", doc.Policy)
	}
}

func TestRenderGatewayPolicyHeaderModeEnforcesWithoutIdentity(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = mcpv1alpha1.AddToScheme(scheme)
	server := &mcpv1alpha1.MCPServer{
		ObjectMeta: metav1.ObjectMeta{Name: "pilot", Namespace: "mcp-servers-org"},
		Spec: mcpv1alpha1.MCPServerSpec{
			Auth: &mcpv1alpha1.AuthConfig{Mode: "header", Headers: []string{"X-Example-Credential", "Private-Token"}},
			Policy: &mcpv1alpha1.PolicyConfig{
				Mode:            mcpv1alpha1.PolicyModeAllowList,
				DefaultDecision: mcpv1alpha1.PolicyDecisionDeny,
				DelegatedToolRules: []mcpv1alpha1.DelegatedToolRule{{
					Name: "list_projects", Decision: mcpv1alpha1.PolicyDecisionAllow,
				}},
			},
			Tools: []mcpv1alpha1.ToolConfig{{Name: "list_projects", SideEffect: mcpv1alpha1.ToolSideEffectRead}},
		},
	}
	client := fake.NewClientBuilder().WithScheme(scheme).WithIndex(&mcpv1alpha1.MCPAccessGrant{}, grantTargetServerIndex, grantTargetServerKeys).WithObjects(server).Build()
	r := &MCPServerReconciler{
		Client: client, Scheme: scheme, ClusterName: "kind",
		AdapterCertificatesEnabled: true, AdapterTrustDomain: "example.org", MTLSClusterIssuer: "mcp-runtime-ca",
	}
	doc, err := r.renderGatewayPolicy(context.Background(), server)
	if err != nil {
		t.Fatal(err)
	}
	if doc.SchemaVersion != policy.SchemaVersionDelegatedHeaders {
		t.Fatalf("schema = %q", doc.SchemaVersion)
	}
	if doc.Auth == nil || doc.Auth.TrustDomain != "" || len(doc.Auth.Headers) != 2 {
		t.Fatalf("auth = %#v", doc.Auth)
	}
	if err := policy.Validate(doc); err != nil {
		t.Fatal(err)
	}
	if r.usesAdapterCertificates(server) {
		t.Fatal("header mode must not require adapter certificates")
	}
}

func TestRenderGatewayPolicyCarriesPublicPathsAtSchemaV7(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = mcpv1alpha1.AddToScheme(scheme)
	mcpServer := &mcpv1alpha1.MCPServer{
		ObjectMeta: metav1.ObjectMeta{Name: "uploader", Namespace: "servers"},
		Spec: mcpv1alpha1.MCPServerSpec{
			Auth: &mcpv1alpha1.AuthConfig{
				IssuerURL: "https://issuer.example.com", Audience: "https://mcp.example.com/uploader/mcp",
				PublicPaths: []mcpv1alpha1.PublicPathConfig{{PathPrefix: "/mcp/media/u/", MaxBodyBytes: 2 << 30, MaxDurationSeconds: 1800}},
			},
			Tools: []mcpv1alpha1.ToolConfig{{Name: "echo", SideEffect: mcpv1alpha1.ToolSideEffectRead}},
		},
	}
	client := fake.NewClientBuilder().WithScheme(scheme).WithIndex(&mcpv1alpha1.MCPAccessGrant{}, grantTargetServerIndex, grantTargetServerKeys).WithObjects(mcpServer).Build()
	r := MCPServerReconciler{GatewayProxyImage: "example.com/mcp-gateway:test", Client: client, Scheme: scheme}

	doc, err := r.renderGatewayPolicy(context.Background(), mcpServer)
	if err != nil {
		t.Fatalf("renderGatewayPolicy() error = %v", err)
	}
	if doc.SchemaVersion != policy.SchemaVersionPublicPaths {
		t.Fatalf("SchemaVersion = %q, want %q so older gateways reject it", doc.SchemaVersion, policy.SchemaVersionPublicPaths)
	}
	if doc.Auth == nil || len(doc.Auth.PublicPaths) != 1 || doc.Auth.PublicPaths[0].PathPrefix != "/mcp/media/u/" || doc.Auth.PublicPaths[0].MaxDurationSeconds != 1800 {
		t.Fatalf("rendered auth = %+v", doc.Auth)
	}
	if err := policy.Validate(doc); err != nil {
		t.Fatalf("rendered policy failed validation: %v", err)
	}
}

// Grant rules render explicit decisions and trust levels verbatim, and apply
// the documented defaults only when a field is empty.
func TestRenderGatewayPolicyGrantRuleDefaults(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = mcpv1alpha1.AddToScheme(scheme)
	server := &mcpv1alpha1.MCPServer{
		ObjectMeta: metav1.ObjectMeta{Name: "docs", Namespace: "servers"},
		Spec:       mcpv1alpha1.MCPServerSpec{Tools: []mcpv1alpha1.ToolConfig{{Name: "search", SideEffect: mcpv1alpha1.ToolSideEffectRead}}},
	}
	grant := func(name string, maxTrust mcpv1alpha1.TrustLevel, tools []mcpv1alpha1.ToolRule, prims []mcpv1alpha1.PrimitiveRule) *mcpv1alpha1.MCPAccessGrant {
		return &mcpv1alpha1.MCPAccessGrant{
			ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "servers"},
			Spec: mcpv1alpha1.MCPAccessGrantSpec{
				ServerRef:      mcpv1alpha1.ServerReference{Name: "docs", Namespace: "servers"},
				Subject:        mcpv1alpha1.SubjectRef{AgentID: "agent-" + name},
				MaxTrust:       maxTrust,
				ToolRules:      tools,
				PrimitiveRules: prims,
			},
		}
	}
	tests := []struct {
		name         string
		grant        *mcpv1alpha1.MCPAccessGrant
		wantMaxTrust string
		wantTools    []policy.ToolAccess
		wantPrims    []policy.PrimitiveRule
	}{
		{
			name: "empty decision renders allow and empty trust renders low",
			grant: grant("empty", "", []mcpv1alpha1.ToolRule{
				{Name: "search", Decision: ""},
			}, []mcpv1alpha1.PrimitiveRule{
				{Kind: "prompt", Pattern: "deploy", Decision: ""},
			}),
			wantMaxTrust: "low",
			wantTools:    []policy.ToolAccess{{Name: "search", Decision: "allow", RequiredTrust: "low"}},
			wantPrims:    []policy.PrimitiveRule{{Kind: "prompt", Pattern: "deploy", Decision: "allow"}},
		},
		{
			name: "explicit deny stays deny and explicit trust is kept",
			grant: grant("explicit", mcpv1alpha1.TrustLevelHigh, []mcpv1alpha1.ToolRule{
				{Name: "search", Decision: mcpv1alpha1.PolicyDecisionDeny, RequiredTrust: mcpv1alpha1.TrustLevelMedium},
			}, []mcpv1alpha1.PrimitiveRule{
				{Kind: "resource", Pattern: "file:///secret/*", Decision: mcpv1alpha1.PolicyDecisionDeny},
			}),
			wantMaxTrust: "high",
			wantTools:    []policy.ToolAccess{{Name: "search", Decision: "deny", RequiredTrust: "medium"}},
			wantPrims:    []policy.PrimitiveRule{{Kind: "resource", Pattern: "file:///secret/*", Decision: "deny"}},
		},
		{
			name: "explicit allow stays allow",
			grant: grant("allow", mcpv1alpha1.TrustLevelMedium, []mcpv1alpha1.ToolRule{
				{Name: "search", Decision: mcpv1alpha1.PolicyDecisionAllow},
			}, nil),
			wantMaxTrust: "medium",
			wantTools:    []policy.ToolAccess{{Name: "search", Decision: "allow", RequiredTrust: "low"}},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			c := fake.NewClientBuilder().WithScheme(scheme).WithIndex(&mcpv1alpha1.MCPAccessGrant{}, grantTargetServerIndex, grantTargetServerKeys).WithObjects(server, tc.grant).Build()
			r := MCPServerReconciler{GatewayProxyImage: "example.com/mcp-gateway:test", Client: c, Scheme: scheme}
			doc, err := r.renderGatewayPolicy(context.Background(), server)
			if err != nil {
				t.Fatal(err)
			}
			if len(doc.Grants) != 1 {
				t.Fatalf("rendered %d grants, want 1", len(doc.Grants))
			}
			got := doc.Grants[0]
			if got.MaxTrust != tc.wantMaxTrust {
				t.Fatalf("max trust = %q, want %q", got.MaxTrust, tc.wantMaxTrust)
			}
			if !slices.Equal(got.ToolRules, tc.wantTools) {
				t.Fatalf("tool rules = %+v, want %+v", got.ToolRules, tc.wantTools)
			}
			if !slices.Equal(got.PrimitiveRules, tc.wantPrims) {
				t.Fatalf("primitive rules = %+v, want %+v", got.PrimitiveRules, tc.wantPrims)
			}
		})
	}
}

func TestReconcilePolicyConfigMapFailsClosedOnUnpublishablePolicy(t *testing.T) {
	const lastKnownGood = `{"last":"known-good"}`
	tests := []struct {
		name    string
		mutate  func(*mcpv1alpha1.MCPServer)
		grant   bool
		wantErr string
	}{
		{
			name: "header auth with a grant cannot render",
			mutate: func(s *mcpv1alpha1.MCPServer) {
				s.Spec.Auth = &mcpv1alpha1.AuthConfig{Mode: "header", Headers: []string{"X-Key"}}
			},
			grant:   true,
			wantErr: "cannot use grants, sessions, or session identity",
		},
		{
			name:    "credential bindings without an enforced policy fail validation",
			mutate:  func(s *mcpv1alpha1.MCPServer) { s.Spec.CredentialBindings = []string{"binding-a"} },
			wantErr: "is invalid",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			scheme := runtime.NewScheme()
			_ = mcpv1alpha1.AddToScheme(scheme)
			_ = corev1.AddToScheme(scheme)
			server := &mcpv1alpha1.MCPServer{
				ObjectMeta: metav1.ObjectMeta{Name: "pilot", Namespace: "servers", UID: "server-uid"},
				Spec:       mcpv1alpha1.MCPServerSpec{Tools: []mcpv1alpha1.ToolConfig{{Name: "echo", SideEffect: mcpv1alpha1.ToolSideEffectRead}}},
			}
			tc.mutate(server)
			existing := &corev1.ConfigMap{
				ObjectMeta: metav1.ObjectMeta{Name: gatewayPolicyConfigMapName("pilot"), Namespace: "servers"},
				Data:       map[string]string{gatewayPolicyFileName: lastKnownGood},
			}
			objs := []client.Object{server, existing}
			if tc.grant {
				objs = append(objs, &mcpv1alpha1.MCPAccessGrant{
					ObjectMeta: metav1.ObjectMeta{Name: "g", Namespace: "servers"},
					Spec: mcpv1alpha1.MCPAccessGrantSpec{
						ServerRef: mcpv1alpha1.ServerReference{Name: "pilot", Namespace: "servers"},
						Subject:   mcpv1alpha1.SubjectRef{AgentID: "agent-a"},
					},
				})
			}
			c := fake.NewClientBuilder().WithScheme(scheme).WithIndex(&mcpv1alpha1.MCPAccessGrant{}, grantTargetServerIndex, grantTargetServerKeys).WithObjects(objs...).Build()
			r := MCPServerReconciler{GatewayProxyImage: "example.com/mcp-gateway:test", Client: c, Scheme: scheme}

			err := r.reconcilePolicyConfigMap(context.Background(), server)
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("err = %v, want it to contain %q", err, tc.wantErr)
			}
			var got corev1.ConfigMap
			if err := c.Get(context.Background(), client.ObjectKeyFromObject(existing), &got); err != nil {
				t.Fatal(err)
			}
			if got.Data[gatewayPolicyFileName] != lastKnownGood {
				t.Fatalf("last-known-good policy was overwritten: %q", got.Data[gatewayPolicyFileName])
			}
		})
	}
}

func TestReconcilePolicyConfigMapRemovedWhenGatewayDisabled(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = mcpv1alpha1.AddToScheme(scheme)
	_ = corev1.AddToScheme(scheme)
	server := &mcpv1alpha1.MCPServer{
		ObjectMeta: metav1.ObjectMeta{Name: "pilot", Namespace: "servers"},
		Spec:       mcpv1alpha1.MCPServerSpec{Gateway: &mcpv1alpha1.GatewayConfig{Enabled: mcpv1alpha1.BoolPtr(false)}},
	}
	configMap := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: gatewayPolicyConfigMapName("pilot"), Namespace: "servers"}}
	other := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: gatewayPolicyConfigMapName("other"), Namespace: "servers"}}
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(server, configMap, other).Build()
	r := MCPServerReconciler{Client: c, Scheme: scheme}

	for i := 0; i < 2; i++ { // the second pass finds nothing to delete and must not fail
		if err := r.reconcilePolicyConfigMap(context.Background(), server); err != nil {
			t.Fatalf("reconcile %d: %v", i, err)
		}
	}
	if err := c.Get(context.Background(), client.ObjectKeyFromObject(configMap), &corev1.ConfigMap{}); !apierrors.IsNotFound(err) {
		t.Fatalf("policy ConfigMap of a gateway-less server must be deleted, got %v", err)
	}
	if err := c.Get(context.Background(), client.ObjectKeyFromObject(other), &corev1.ConfigMap{}); err != nil {
		t.Fatalf("another server's policy ConfigMap must be kept: %v", err)
	}
}
