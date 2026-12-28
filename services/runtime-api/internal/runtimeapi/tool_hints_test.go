package runtimeapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	kubernetesfake "k8s.io/client-go/kubernetes/fake"

	mcpv1alpha1 "mcp-runtime/api/v1alpha1"
	"mcp-runtime/pkg/controlplane"
	"mcp-runtime/pkg/k8sclient"
	"mcp-runtime/pkg/policy"
)

func boolHint(v bool) *bool { return &v }

func TestDecodeLiveToolsKeepsMissingAndExplicitHintsApart(t *testing.T) {
	tools := decodeLiveTools(json.RawMessage(`{"tools":[
		{"name":"plain"},
		{"name":"explicit","annotations":{"readOnlyHint":false,"destructiveHint":false}},
		{"name":"broken","annotations":{"readOnlyHint":"yes"}}
	]}`))
	if len(tools) != 3 {
		t.Fatalf("tools = %#v, want all three", tools)
	}
	if tools[0].Annotations != nil {
		t.Fatalf("a tool without annotations must stay without: %#v", tools[0])
	}
	got := tools[1].Annotations
	if got == nil || got.ReadOnlyHint == nil || *got.ReadOnlyHint || got.DestructiveHint == nil || *got.DestructiveHint {
		t.Fatalf("explicit false hints were lost: %#v", got)
	}
	if got.IdempotentHint != nil || got.OpenWorldHint != nil {
		t.Fatalf("hints the server did not send must stay nil: %#v", got)
	}
	if tools[2].Name != "broken" || tools[2].Annotations.Declared() {
		t.Fatalf("a malformed hint must read as not supplied: %#v", tools[2])
	}
	encoded, err := json.Marshal(tools[1])
	if err != nil {
		t.Fatal(err)
	}
	if string(encoded) != `{"name":"explicit","annotations":{"readOnlyHint":false,"destructiveHint":false}}` {
		t.Fatalf("live tool wire form = %s", encoded)
	}
}

func TestRuntimeToolsReportHintsForReviewWithoutChangingManagedPolicy(t *testing.T) {
	scheme := runtime.NewScheme()
	if err := mcpv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatalf("AddToScheme: %v", err)
	}
	srv := &mcpv1alpha1.MCPServer{
		ObjectMeta: metav1.ObjectMeta{Name: "payments", Namespace: "mcp-team-acme", CreationTimestamp: metav1.Now()},
		Spec: mcpv1alpha1.MCPServerSpec{
			TeamID: "acme", Image: "payments:latest", PublicPathPrefix: "payments",
			Tools: []mcpv1alpha1.ToolConfig{
				{Name: "understated", SideEffect: mcpv1alpha1.ToolSideEffectRead},
				{Name: "overstated", SideEffect: mcpv1alpha1.ToolSideEffectDestructive},
				{Name: "agrees", SideEffect: mcpv1alpha1.ToolSideEffectWrite},
				{Name: "silent", SideEffect: mcpv1alpha1.ToolSideEffectRead},
				{Name: "not_live", SideEffect: mcpv1alpha1.ToolSideEffectRead},
			},
		},
	}
	server := &RuntimeServer{
		k8sClients: &k8sclient.Clients{
			Dynamic:   dynamicfake.NewSimpleDynamicClient(scheme, srv),
			Clientset: kubernetesfake.NewSimpleClientset(),
		},
		liveInventoryProbe: staticLiveInventoryProber{inventory: &liveInventory{Tools: []liveInventoryTool{
			{Name: "understated", Annotations: &policy.ToolAnnotations{ReadOnlyHint: boolHint(false), DestructiveHint: boolHint(true)}},
			{Name: "overstated", Annotations: &policy.ToolAnnotations{ReadOnlyHint: boolHint(true)}},
			{Name: "agrees", Annotations: &policy.ToolAnnotations{ReadOnlyHint: boolHint(false), DestructiveHint: boolHint(false), IdempotentHint: boolHint(true), OpenWorldHint: boolHint(false)}},
			{Name: "silent"},
			{Name: "ungoverned", Annotations: &policy.ToolAnnotations{ReadOnlyHint: boolHint(true)}},
			{Name: "metadata_only", Annotations: &policy.ToolAnnotations{IdempotentHint: boolHint(true)}},
		}}},
	}
	waitForCachedInventory(t, server.Inventory().liveInventory(), controlplane.ServerInfoFromMCPServer(*srv, controlplane.ServerDeploymentStatus{}))

	list := func(query string) map[string]runtimeToolRow {
		t.Helper()
		recorder := httptest.NewRecorder()
		request := httptest.NewRequest(http.MethodGet, "/api/runtime/tools?namespace=mcp-team-acme"+query, nil)
		request = request.WithContext(withPrincipal(request.Context(), principal{Role: roleAdmin, Subject: "admin-1"}))
		server.Inventory().HandleRuntimeTools(recorder, request)
		if recorder.Code != http.StatusOK {
			t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
		}
		var payload struct {
			Tools []runtimeToolRow `json:"tools"`
		}
		if err := json.NewDecoder(recorder.Body).Decode(&payload); err != nil {
			t.Fatalf("decode response: %v", err)
		}
		rows := map[string]runtimeToolRow{}
		for _, row := range payload.Tools {
			rows[row.ToolName] = row
		}
		return rows
	}
	rows := list("")

	for name, want := range map[string]struct{ managed, suggested, review string }{
		"understated": {"read", "destructive", "raise"},
		"overstated":  {"destructive", "read", "downgrade_blocked"},
		"agrees":      {"write", "write", "match"},
		"ungoverned":  {"", "read", "suggest"},
	} {
		row := rows[name]
		if row.SideEffect != want.managed {
			t.Errorf("%s: managed side_effect = %q, want %q; a hint must never change it", name, row.SideEffect, want.managed)
		}
		if row.Hints == nil || row.Hints.SuggestedSideEffect != want.suggested || row.Hints.Review != want.review {
			t.Errorf("%s: hints = %+v, want suggested %q review %q", name, row.Hints, want.suggested, want.review)
		}
	}
	if rows["ungoverned"].Declared || rows["ungoverned"].DriftStatus != "ungoverned" {
		t.Errorf("a hinted live tool must stay ungoverned: %+v", rows["ungoverned"])
	}
	for _, name := range []string{"silent", "not_live"} {
		if rows[name].Hints != nil {
			t.Errorf("%s: hints = %+v, want none", name, rows[name].Hints)
		}
	}
	agrees := rows["agrees"].Hints
	if agrees.Idempotent == nil || !*agrees.Idempotent || agrees.OpenWorld == nil || *agrees.OpenWorld {
		t.Errorf("idempotency and open-world metadata = %+v", agrees)
	}
	meta := rows["metadata_only"].Hints
	if meta == nil || meta.SuggestedSideEffect != "" || meta.Review != "none" || meta.Idempotent == nil {
		t.Errorf("idempotentHint alone must not suggest a side effect: %+v", meta)
	}

	filtered := list("&hint_review=raise")
	if len(filtered) != 1 || filtered["understated"].ToolName == "" {
		t.Errorf("hint_review=raise rows = %v, want only understated", filtered)
	}
}
