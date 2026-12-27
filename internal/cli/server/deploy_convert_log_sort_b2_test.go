package server

import (
	"reflect"
	"testing"

	mcpv1alpha1 "mcp-runtime/api/v1alpha1"
	"mcp-runtime/internal/blueprint"
	"mcp-runtime/internal/cli/platformapi"
)

func TestDeployConversionsB2(t *testing.T) {
	t.Run("inventory_empty_is_nil", func(t *testing.T) {
		if got := convertDeployInventory(nil); got != nil {
			t.Fatalf("got %+v, want nil", got)
		}
	})
	t.Run("inventory_copies_fields_and_drops_empty_labels", func(t *testing.T) {
		got := convertDeployInventory([]blueprint.InventoryItem{
			{Name: "a", Description: "da", Labels: map[string]string{"k": "v"}},
			{Name: "b", Labels: map[string]string{}},
		})
		want := []mcpv1alpha1.InventoryItem{{Name: "a", Description: "da", Labels: map[string]string{"k": "v"}}, {Name: "b"}}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("got %+v, want %+v", got, want)
		}
	})
	t.Run("inventory_labels_are_copied_not_aliased", func(t *testing.T) {
		src := map[string]string{"k": "v"}
		got := convertDeployInventory([]blueprint.InventoryItem{{Name: "a", Labels: src}})
		src["k"] = "changed"
		if got[0].Labels["k"] != "v" {
			t.Fatalf("labels aliased the source map: %v", got[0].Labels)
		}
	})
	t.Run("resources_nil_is_zero", func(t *testing.T) {
		if got := convertDeployResources(nil); got.Limits != nil || got.Requests != nil {
			t.Fatalf("got %+v, want zero value", got)
		}
	})
	t.Run("resources_limits_only", func(t *testing.T) {
		got := convertDeployResources(&blueprint.ResourceRequirements{Limits: &blueprint.ResourceList{CPU: "500m", Memory: "1Gi"}})
		if got.Requests != nil || got.Limits == nil || got.Limits.CPU != "500m" || got.Limits.Memory != "1Gi" {
			t.Fatalf("got %+v", got)
		}
	})
	t.Run("resources_requests_only", func(t *testing.T) {
		got := convertDeployResources(&blueprint.ResourceRequirements{Requests: &blueprint.ResourceList{CPU: "100m", Memory: "64Mi"}})
		if got.Limits != nil || got.Requests == nil || got.Requests.CPU != "100m" || got.Requests.Memory != "64Mi" {
			t.Fatalf("got %+v", got)
		}
	})
	t.Run("secret_env_empty_is_nil", func(t *testing.T) {
		if got := convertDeploySecretEnvVars(nil); got != nil {
			t.Fatalf("got %+v, want nil", got)
		}
	})
	t.Run("secret_env_maps_refs_and_keeps_nil_ref", func(t *testing.T) {
		got := convertDeploySecretEnvVars([]blueprint.SecretEnvVar{
			{Name: "TOKEN", SecretKeyRef: &blueprint.SecretKeyRef{Name: "creds", Key: "token"}},
			{Name: "BARE"},
		})
		want := []mcpv1alpha1.SecretEnvVar{
			{Name: "TOKEN", SecretKeyRef: &mcpv1alpha1.SecretKeyRef{Name: "creds", Key: "token"}},
			{Name: "BARE"},
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("got %+v, want %+v", got, want)
		}
	})
}

func TestSortRuntimeLogEntriesB2(t *testing.T) {
	e := func(ts, pod, container, line string) platformapi.RuntimeLogEntry {
		return platformapi.RuntimeLogEntry{Timestamp: ts, Pod: pod, Container: container, Line: line}
	}
	cases := []struct {
		name string
		in   []platformapi.RuntimeLogEntry
		want []string // lines in expected order
	}{
		{name: "numeric_timestamps_compare_numerically", in: []platformapi.RuntimeLogEntry{e("100", "p", "c", "third"), e("9", "p", "c", "first"), e("20", "p", "c", "second")}, want: []string{"first", "second", "third"}},
		{name: "rfc3339_timestamps_compare_as_strings", in: []platformapi.RuntimeLogEntry{e("2026-01-02T00:00:00Z", "p", "c", "second"), e("2026-01-01T00:00:00Z", "p", "c", "first")}, want: []string{"first", "second"}},
		{name: "equal_timestamps_order_by_pod_then_container_then_line", in: []platformapi.RuntimeLogEntry{e("1", "b", "c", "d"), e("1", "a", "z", "c"), e("1", "a", "y", "b"), e("1", "a", "y", "a")}, want: []string{"a", "b", "c", "d"}},
		{name: "mixed_numeric_and_text_falls_back_to_string_order", in: []platformapi.RuntimeLogEntry{e("abc", "p", "c", "text"), e("10", "p", "c", "num")}, want: []string{"num", "text"}},
		{name: "whitespace_around_numbers_is_ignored", in: []platformapi.RuntimeLogEntry{e(" 10 ", "p", "c", "second"), e("9", "p", "c", "first")}, want: []string{"first", "second"}},
		{name: "empty_input", in: nil, want: nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sortRuntimeLogEntries(tc.in)
			var got []string
			for _, entry := range tc.in {
				got = append(got, entry.Line)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("order = %v, want %v", got, tc.want)
			}
		})
	}
}
