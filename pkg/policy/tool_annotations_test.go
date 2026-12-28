package policy

import (
	"encoding/json"
	"testing"
)

func hint(v bool) *bool { return &v }

func TestSuggestFromAnnotationsMapsSideEffect(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name string
		in   *ToolAnnotations
		want string
	}{
		{"no annotations", nil, ""},
		{"empty annotations", &ToolAnnotations{}, ""},
		{"read only", &ToolAnnotations{ReadOnlyHint: hint(true)}, SideEffectRead},
		{"read only wins over destructive hint", &ToolAnnotations{ReadOnlyHint: hint(true), DestructiveHint: hint(true)}, SideEffectRead},
		{"not read only, not destructive", &ToolAnnotations{ReadOnlyHint: hint(false), DestructiveHint: hint(false)}, SideEffectWrite},
		{"not read only, destructive", &ToolAnnotations{ReadOnlyHint: hint(false), DestructiveHint: hint(true)}, SideEffectDestructive},
		// The MCP schema defaults destructiveHint to true and readOnlyHint to
		// false, so a half-declared tool takes the more severe reading.
		{"not read only, destructive unset", &ToolAnnotations{ReadOnlyHint: hint(false)}, SideEffectDestructive},
		{"read only unset, not destructive", &ToolAnnotations{DestructiveHint: hint(false)}, SideEffectWrite},
		{"read only unset, destructive", &ToolAnnotations{DestructiveHint: hint(true)}, SideEffectDestructive},
		{"only idempotent and open world", &ToolAnnotations{IdempotentHint: hint(true), OpenWorldHint: hint(false)}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := SuggestFromAnnotations(tc.in).SideEffect; got != tc.want {
				t.Fatalf("side effect = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestSuggestFromAnnotationsKeepsIdempotencyAndOpenWorldSeparate(t *testing.T) {
	t.Parallel()

	got := SuggestFromAnnotations(&ToolAnnotations{ReadOnlyHint: hint(true), IdempotentHint: hint(true), OpenWorldHint: hint(false)})
	if got.SideEffect != SideEffectRead || got.Idempotent == nil || !*got.Idempotent || got.OpenWorld == nil || *got.OpenWorld {
		t.Fatalf("suggestion = %+v", got)
	}

	unset := SuggestFromAnnotations(&ToolAnnotations{ReadOnlyHint: hint(true)})
	if unset.Idempotent != nil || unset.OpenWorld != nil {
		t.Fatalf("missing hints must stay missing, got %+v", unset)
	}
}

func TestToolAnnotationsDecodePreservesMissingVersusExplicit(t *testing.T) {
	t.Parallel()

	var got ToolAnnotations
	if err := json.Unmarshal([]byte(`{"readOnlyHint":false,"openWorldHint":true,"title":"ignored"}`), &got); err != nil {
		t.Fatal(err)
	}
	if got.ReadOnlyHint == nil || *got.ReadOnlyHint {
		t.Fatalf("explicit false readOnlyHint lost: %+v", got)
	}
	if got.DestructiveHint != nil || got.IdempotentHint != nil {
		t.Fatalf("missing hints became explicit: %+v", got)
	}
	if got.OpenWorldHint == nil || !*got.OpenWorldHint {
		t.Fatalf("openWorldHint lost: %+v", got)
	}
	if !got.Declared() || (&ToolAnnotations{}).Declared() || (*ToolAnnotations)(nil).Declared() {
		t.Fatal("Declared() must be true only when at least one hint is supplied")
	}
}

func TestReviewSideEffectHint(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name               string
		managed, suggested string
		want               HintReview
	}{
		{"no hint", SideEffectWrite, "", HintReviewNone},
		{"no hint and no managed value", "", "", HintReviewNone},
		{"agrees", SideEffectWrite, SideEffectWrite, HintReviewMatch},
		{"unclassified tool gets a suggestion", "", SideEffectRead, HintReviewSuggest},
		{"server advertises more severe", SideEffectRead, SideEffectDestructive, HintReviewRaise},
		{"server advertises write over read", SideEffectRead, SideEffectWrite, HintReviewRaise},
		{"hint would lower destructive to read", SideEffectDestructive, SideEffectRead, HintReviewDowngradeBlocked},
		{"hint would lower write to read", SideEffectWrite, SideEffectRead, HintReviewDowngradeBlocked},
		{"managed value is normalised", " Destructive ", SideEffectWrite, HintReviewDowngradeBlocked},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := ReviewSideEffectHint(tc.managed, tc.suggested); got != tc.want {
				t.Fatalf("review = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestApproveSideEffectHintNeverLowersManagedPolicy(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name               string
		managed, suggested string
		want               string
		wantErr            bool
	}{
		{"classifies an unclassified tool", "", SideEffectWrite, SideEffectWrite, false},
		{"raises", SideEffectRead, SideEffectDestructive, SideEffectDestructive, false},
		{"keeps an agreeing value", SideEffectWrite, SideEffectWrite, SideEffectWrite, false},
		{"refuses to lower", SideEffectDestructive, SideEffectRead, SideEffectDestructive, true},
		{"refuses to lower write", SideEffectWrite, SideEffectRead, SideEffectWrite, true},
		{"nothing to approve", SideEffectRead, "", SideEffectRead, true},
		{"unknown suggestion", SideEffectRead, "admin", SideEffectRead, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := ApproveSideEffectHint(tc.managed, tc.suggested)
			if (err != nil) != tc.wantErr || got != tc.want {
				t.Fatalf("ApproveSideEffectHint(%q, %q) = %q, %v; want %q, err=%v", tc.managed, tc.suggested, got, err, tc.want, tc.wantErr)
			}
		})
	}
}

func TestToolAnnotationsDecodeIgnoresValuesThatAreNotBooleans(t *testing.T) {
	var tool struct {
		Name        string           `json:"name"`
		Annotations *ToolAnnotations `json:"annotations"`
	}
	raw := `{"name":"t","annotations":{"readOnlyHint":"yes","destructiveHint":false,"idempotentHint":null,"title":"T"}}`
	if err := json.Unmarshal([]byte(raw), &tool); err != nil {
		t.Fatalf("a malformed hint must not reject the tool: %v", err)
	}
	if tool.Annotations.ReadOnlyHint != nil || tool.Annotations.IdempotentHint != nil {
		t.Fatalf("non-boolean hints must read as not supplied: %+v", tool.Annotations)
	}
	if tool.Annotations.DestructiveHint == nil || *tool.Annotations.DestructiveHint {
		t.Fatalf("destructiveHint false was lost: %+v", tool.Annotations)
	}
	if err := json.Unmarshal([]byte(`{"name":"t","annotations":"oops"}`), &tool); err != nil {
		t.Fatalf("a non-object annotations value must not reject the tool: %v", err)
	}
}
