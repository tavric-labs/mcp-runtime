package access_test

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"mcp-runtime/pkg/access"
)

func TestValidateResourceName(t *testing.T) {
	cases := []struct {
		name    string
		input   string
		wantErr string
	}{
		{"empty", "", "field is required"},
		{"254 chars", strings.Repeat("a", 254), "exceeds 253 characters"},
		{"exactly 253 chars", strings.Repeat("a", 253), ""},
		{"uppercase", "Abc", "must be a valid DNS-1123 name"},
		{"leading hyphen", "-abc", "must be a valid DNS-1123 name"},
		{"trailing dot", "abc.", "must be a valid DNS-1123 name"},
		{"underscore", "a_b", "must be a valid DNS-1123 name"},
		{"space", "a b", "must be a valid DNS-1123 name"},
		{"single char", "a", ""},
		{"dots and hyphens", "a-b.c-d", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := access.ValidateResourceName("field", tc.input)
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) || !strings.HasPrefix(err.Error(), "field") {
				t.Fatalf("err=%v want it to mention %q", err, tc.wantErr)
			}
		})
	}
}

func TestValidateOptionalResourceName(t *testing.T) {
	if err := access.ValidateOptionalResourceName("serverRef.namespace", ""); err != nil {
		t.Fatalf("empty must be accepted: %v", err)
	}
	if err := access.ValidateOptionalResourceName("serverRef.namespace", "ok-ns"); err != nil {
		t.Fatalf("valid rejected: %v", err)
	}
	err := access.ValidateOptionalResourceName("serverRef.namespace", "Bad_NS")
	if err == nil || !strings.HasPrefix(err.Error(), "serverRef.namespace") {
		t.Fatalf("invalid accepted or wrong field: %v", err)
	}
}

func TestResolveServerRefNamespace(t *testing.T) {
	cases := []struct {
		name string
		ns   access.Namespace
		want access.Namespace
	}{
		{"empty defaults", "", access.Namespace(access.DefaultMCPResourceNamespace)},
		{"whitespace defaults", "  \t", access.Namespace(access.DefaultMCPResourceNamespace)},
		{"explicit kept", "team-a", "team-a"},
		{"explicit trimmed", " team-a ", "team-a"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := access.ResolveServerRefNamespace(access.ServerReference{Name: "s", Namespace: tc.ns}); got != tc.want {
				t.Fatalf("namespace=%q want %q", got, tc.want)
			}
		})
	}
}

func TestMCPServerNotFoundError(t *testing.T) {
	notFound := &access.ErrMCPServerNotFound{Name: "srv", Namespace: "ns"}
	if got, want := notFound.Error(), `unknown serverRef: MCPServer "srv" not found in namespace "ns"`; got != want {
		t.Fatalf("Error()=%q want %q", got, want)
	}
	var nilErr *access.ErrMCPServerNotFound
	if got := nilErr.Error(); got != "" {
		t.Fatalf("nil receiver Error()=%q want empty", got)
	}
	cases := []struct {
		name string
		err  error
		want bool
	}{
		{"direct", notFound, true},
		{"wrapped", fmt.Errorf("lookup: %w", notFound), true},
		{"nil", nil, false},
		{"unrelated", errors.New("boom"), false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := access.IsMCPServerNotFoundForRef(tc.err); got != tc.want {
				t.Fatalf("got %v want %v", got, tc.want)
			}
		})
	}
}
