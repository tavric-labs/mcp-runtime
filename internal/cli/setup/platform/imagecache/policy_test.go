package imagecache

import (
	"reflect"
	"testing"
)

func TestPushRefAllowed(t *testing.T) {
	cases := []struct {
		ref  string
		want bool
	}{
		{"refs/heads/main", true},
		{"refs/pull/1/merge", false},
		{"refs/heads/feature", false},
		{"refs/heads/main-evil", false},
		{"refs/tags/v1", false},
		{"", false},
	}
	for _, tc := range cases {
		t.Run(tc.ref, func(t *testing.T) {
			t.Setenv(envGithubRef, tc.ref)
			if got := PushRefAllowed(); got != tc.want {
				t.Fatalf("PushRefAllowed(%q)=%v want %v", tc.ref, got, tc.want)
			}
		})
	}
}

func TestValidateScope(t *testing.T) {
	for _, ok := range []string{"pr-123", "a", "0abc", "a-b-c"} {
		if err := ValidateScope(ok); err != nil {
			t.Errorf("ValidateScope(%q) rejected: %v", ok, err)
		}
	}
	long := "a"
	for len(long) < 65 {
		long += "a"
	}
	for _, bad := range []string{"", "-pr", "PR-1", "pr_1", "pr/1", "pr 1", "pr:1", "..", "pr-1\n", long} {
		if err := ValidateScope(bad); err == nil {
			t.Errorf("ValidateScope(%q) accepted", bad)
		}
	}
}

func TestOptionsFromEnvPolicy(t *testing.T) {
	t.Setenv(envImageCacheRegistry, "ghcr.io/acme/mcp-runtime")
	t.Setenv(envReadRegistries, " ghcr.io/a/x/ , ,ghcr.io/b/y,ghcr.io/a/x")
	t.Setenv(envImageCacheScope, "pr-9")
	t.Setenv(envRequireLabel, "1")
	t.Setenv(envPushRefGuard, "1")
	t.Setenv(envGithubRef, "refs/pull/9/merge")
	opts := OptionsFromEnv()
	if want := []string{"ghcr.io/a/x", "ghcr.io/b/y"}; !reflect.DeepEqual(opts.ReadRegistries, want) {
		t.Fatalf("ReadRegistries=%v want %v", opts.ReadRegistries, want)
	}
	if opts.Scope != "pr-9" || !opts.RequireLabel {
		t.Fatalf("scope=%q require=%v", opts.Scope, opts.RequireLabel)
	}
	if opts.PushAllowed == nil || opts.PushAllowed() {
		t.Fatal("guard on with PR ref must forbid push")
	}
	if opts.InspectLabel == nil || opts.StampLabel == nil {
		t.Fatal("production options must wire label inspection and stamping")
	}

	t.Setenv(envReadRegistries, "")
	t.Setenv(envImageCacheScope, "")
	t.Setenv(envRequireLabel, "")
	t.Setenv(envPushRefGuard, "")
	opts = OptionsFromEnv()
	if len(opts.ReadRegistries) != 0 || opts.Scope != "" || opts.RequireLabel {
		t.Fatalf("defaults changed: %+v", opts)
	}
	if opts.PushAllowed != nil && !opts.PushAllowed() {
		t.Fatal("guard off must allow push")
	}
}

// TestDigestVerificationOpenRequirement records security review fix 2 as an
// open requirement. It must be implemented (and this skip removed) before any
// consumer sets E2E_IMAGE_CACHE_REQUIRE_LABEL=1 as a trust control.
func TestDigestVerificationOpenRequirement(t *testing.T) {
	t.Skip("OPEN: digest recording at push and verification after pull is not implemented; " +
		"the content-hash label is not authenticity. Required before any consumer sets " +
		"E2E_IMAGE_CACHE_REQUIRE_LABEL=1 (see TODO at top of ensure.go).")
}
