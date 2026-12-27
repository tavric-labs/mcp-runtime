package platformstore

import (
	"strings"
	"testing"
)

func TestRegistryCredentialUsernameMatches(t *testing.T) {
	p := Principal{
		Subject:           "user-id",
		Email:             "admin@example.com",
		Namespace:         "mcp-team-core",
		AllowedNamespaces: []string{"mcp-team-core"},
	}

	for _, username := range []string{"mcp-team-core", "admin@example.com", "user-id"} {
		if !registryCredentialUsernameMatches(p, username) {
			t.Fatalf("expected username %q to match principal", username)
		}
	}

	for _, username := range []string{"", "user-1", "user-2", "other@example.com"} {
		if registryCredentialUsernameMatches(p, username) {
			t.Fatalf("expected username %q not to match principal", username)
		}
	}
}

func TestAPIKeyHashAndPrefixFormats(t *testing.T) {
	// SHA-256("abc") is the published FIPS 180 test vector; stored key hashes
	// must stay hex SHA-256 so existing credential rows keep matching.
	if got, want := hashAPIKey("abc"), "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad"; got != want {
		t.Fatalf("hashAPIKey(abc)=%s want %s", got, want)
	}
	for _, tc := range []struct{ name, raw, want string }{
		{"longer than 8", "mcpu_abcdef", "mcpu_abc"},
		{"exactly 8", "12345678", "12345678"},
		{"shorter than 8", "short", "short"},
		{"empty", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := keyPrefix(tc.raw); got != tc.want {
				t.Fatalf("keyPrefix(%q)=%q want %q", tc.raw, got, tc.want)
			}
		})
	}
}

func TestGeneratedAPIKeysCarryUserPrefixAndDiffer(t *testing.T) {
	first, err := generateAPIKeyValue()
	if err != nil {
		t.Fatal(err)
	}
	second, err := generateAPIKeyValue()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(first, "mcpu_") || len(first) != len("mcpu_")+43 || first == second {
		t.Fatalf("keys %q and %q do not look like distinct 256-bit mcpu_ tokens", first, second)
	}
}
