package policy

import (
	"encoding/json"
	"errors"
	"fmt"
)

// ToolAnnotations are the behaviour hints an MCP server advertises for a tool
// in tools/list. A nil field means the server did not supply that hint, which
// is different from supplying false.
//
// These are claims made by the server, not guarantees. They are used only to
// suggest a classification for an owner to review. They never grant access,
// never lower a classification that is already managed, and never enable
// retries on their own.
type ToolAnnotations struct {
	ReadOnlyHint    *bool `json:"readOnlyHint,omitempty"`
	DestructiveHint *bool `json:"destructiveHint,omitempty"`
	IdempotentHint  *bool `json:"idempotentHint,omitempty"`
	OpenWorldHint   *bool `json:"openWorldHint,omitempty"`
}

// UnmarshalJSON reads the four hints from a tools/list annotations object. A
// hint that is absent, null or not a boolean reads as not supplied, and a
// value that is not an object reads as no hints, so a malformed annotation
// never rejects the tool that carries it.
func (a *ToolAnnotations) UnmarshalJSON(data []byte) error {
	*a = ToolAnnotations{}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return nil
	}
	for key, target := range map[string]**bool{
		"readOnlyHint": &a.ReadOnlyHint, "destructiveHint": &a.DestructiveHint,
		"idempotentHint": &a.IdempotentHint, "openWorldHint": &a.OpenWorldHint,
	} {
		var value *bool
		if err := json.Unmarshal(fields[key], &value); err == nil {
			*target = value
		}
	}
	return nil
}

// Declared reports whether the server supplied at least one hint.
func (a *ToolAnnotations) Declared() bool {
	return a != nil && (a.ReadOnlyHint != nil || a.DestructiveHint != nil || a.IdempotentHint != nil || a.OpenWorldHint != nil)
}

// ToolHintSuggestion is what the hints suggest for managed tool policy.
// SideEffect is empty when the hints say nothing about side effects.
// Idempotent and OpenWorld are metadata kept apart from the side-effect
// classification; nil means the server did not say.
type ToolHintSuggestion struct {
	SideEffect string `json:"side_effect,omitempty"`
	Idempotent *bool  `json:"idempotent,omitempty"`
	OpenWorld  *bool  `json:"open_world,omitempty"`
}

// SuggestFromAnnotations maps server hints to a suggested classification:
//
//	readOnlyHint true                         -> read
//	readOnlyHint false, destructiveHint false -> write
//	readOnlyHint false, destructiveHint true  -> destructive
//
// When only one of the two side-effect hints is supplied, the other takes its
// MCP schema default (readOnlyHint false, destructiveHint true), which is the
// more severe reading. With neither supplied there is no side-effect
// suggestion.
func SuggestFromAnnotations(annotations *ToolAnnotations) ToolHintSuggestion {
	if annotations == nil {
		return ToolHintSuggestion{}
	}
	suggestion := ToolHintSuggestion{Idempotent: annotations.IdempotentHint, OpenWorld: annotations.OpenWorldHint}
	if annotations.ReadOnlyHint == nil && annotations.DestructiveHint == nil {
		return suggestion
	}
	readOnly := annotations.ReadOnlyHint != nil && *annotations.ReadOnlyHint
	destructive := annotations.DestructiveHint == nil || *annotations.DestructiveHint
	switch {
	case readOnly:
		suggestion.SideEffect = SideEffectRead
	case destructive:
		suggestion.SideEffect = SideEffectDestructive
	default:
		suggestion.SideEffect = SideEffectWrite
	}
	return suggestion
}

// HintReview is how a suggested side effect compares with managed policy.
type HintReview string

const (
	// HintReviewNone: the server supplied no side-effect hint.
	HintReviewNone HintReview = "none"
	// HintReviewMatch: the hint agrees with managed policy.
	HintReviewMatch HintReview = "match"
	// HintReviewSuggest: the tool has no managed side effect yet; the hint is
	// a starting point for the owner.
	HintReviewSuggest HintReview = "suggest"
	// HintReviewRaise: the server advertises a more severe side effect than
	// managed policy records. Approving it narrows access.
	HintReviewRaise HintReview = "raise"
	// HintReviewDowngradeBlocked: the hint is less severe than managed
	// policy. It is reported as a conflict and can never be applied.
	HintReviewDowngradeBlocked HintReview = "downgrade_blocked"
)

// ReviewSideEffectHint compares a suggested side effect with the managed one.
func ReviewSideEffectHint(managed, suggested string) HintReview {
	suggestedRank := sideEffectRank(suggested)
	if suggestedRank == 0 {
		return HintReviewNone
	}
	managedRank := sideEffectRank(managed)
	switch {
	case managedRank == 0:
		return HintReviewSuggest
	case suggestedRank == managedRank:
		return HintReviewMatch
	case suggestedRank > managedRank:
		return HintReviewRaise
	default:
		return HintReviewDowngradeBlocked
	}
}

// ErrHintWouldLowerPolicy is returned when approving a hint would make a
// tool's managed side effect less severe.
var ErrHintWouldLowerPolicy = errors.New("tool hint would lower the managed side effect")

// ApproveSideEffectHint returns the managed side effect after an owner
// approves the suggestion. It refuses a suggestion that is missing, unknown or
// less severe than the managed value, and returns the managed value unchanged
// in that case.
func ApproveSideEffectHint(managed, suggested string) (string, error) {
	current := NormalizeSideEffect(managed)
	next := NormalizeSideEffect(suggested)
	if next == "" {
		return current, fmt.Errorf("no valid side-effect suggestion to approve: %q", suggested)
	}
	if ReviewSideEffectHint(current, next) == HintReviewDowngradeBlocked {
		return current, fmt.Errorf("%w: %s -> %s", ErrHintWouldLowerPolicy, current, next)
	}
	return next, nil
}
