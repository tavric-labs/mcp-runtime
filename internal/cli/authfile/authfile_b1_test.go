package authfile

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func b1afAccount(host, token string) CredentialAccount {
	return CredentialAccount{APIBaseURL: "https://" + host, Token: token, RegistryHost: "registry." + host}
}

func TestNormalizeProfileNameCases(t *testing.T) {
	for _, tc := range []struct{ name, in, want string }{
		{"lowercases and trims", "  Acme  ", "acme"},
		{"spaces collapse to one dash", "my  team", "my-team"},
		{"email-like names survive", "Dev@Example.com", "dev@example.com"},
		{"path separators cannot survive", "../etc/passwd", "etc-passwd"},
		{"edge punctuation is trimmed", "-._x_.-", "x"},
		{"only invalid characters is empty", "///", ""},
		{"empty", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := NormalizeProfileName(tc.in); got != tc.want {
				t.Fatalf("got %q want %q", got, tc.want)
			}
		})
	}
}

func TestSaveProfileValidationAndSelection(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	for _, bad := range []CredentialAccount{{APIBaseURL: "https://a"}, {Token: "t"}, {APIBaseURL: "  ", Token: "  "}} {
		if err := SaveProfile(path, "p", bad); err == nil || !strings.Contains(err.Error(), "api_url and token are required") {
			t.Fatalf("SaveProfile(%+v) error = %v", bad, err)
		}
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("invalid save created a file: %v", err)
	}

	if err := SaveProfile(path, "A", b1afAccount("a.example", " tok-a ")); err != nil {
		t.Fatal(err)
	}
	if err := SaveProfile(path, "B", b1afAccount("b.example", "tok-b")); err != nil {
		t.Fatal(err)
	}
	c, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if c.Current != "b" || c.Accounts["a"].Token != "tok-a" {
		t.Fatalf("current=%q accounts=%+v", c.Current, c.Accounts)
	}

	if err := SelectProfile(path, "A"); err != nil {
		t.Fatal(err)
	}
	c, _ = Load(path)
	if c.Current != "a" || c.Token != "tok-a" || c.APIBaseURL != "https://a.example" {
		t.Fatalf("select did not switch active identity: current=%q token=%q", c.Current, c.Token)
	}

	err = SelectProfile(path, "ghost")
	if err == nil || !strings.Contains(err.Error(), `profile "ghost" not found; saved profiles: a, b`) {
		t.Fatalf("unknown profile error = %v", err)
	}
	if c, _ = Load(path); c.Current != "a" {
		t.Fatalf("failed select changed current to %q", c.Current)
	}
	if err := SelectProfile(filepath.Join(t.TempDir(), "none.json"), "a"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing file error = %v", err)
	}
}

func TestSaveProfileKeepsLegacyFlatLogin(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte(`{"api_url":"https://old.example","token":"old-token"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := SaveProfile(path, "new", b1afAccount("new.example", "new-token")); err != nil {
		t.Fatal(err)
	}
	c, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if c.Accounts["default"].Token != "old-token" || c.Accounts["new"].Token != "new-token" || c.Current != "new" {
		t.Fatalf("accounts=%+v current=%q", c.Accounts, c.Current)
	}
}

func TestSaveTightensModeAndRejectsInvalid(t *testing.T) {
	if err := Save(filepath.Join(t.TempDir(), "x.json"), nil); err == nil {
		t.Fatal("nil credentials accepted")
	}
	if err := Save(filepath.Join(t.TempDir(), "x.json"), &Credentials{Token: "t"}); err == nil || !strings.Contains(err.Error(), "api_url and token are required") {
		t.Fatalf("missing api_url error = %v", err)
	}

	dir := filepath.Join(t.TempDir(), "nested", "cfg")
	path := filepath.Join(dir, "config.json")
	if err := Save(path, &Credentials{APIBaseURL: "https://a", Token: "t"}); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := Save(path, &Credentials{APIBaseURL: "https://a", Token: "t2"}); err != nil {
		t.Fatal(err)
	}
	st, _ := os.Stat(path)
	if st.Mode().Perm() != 0o600 {
		t.Fatalf("file mode = %o", st.Mode().Perm())
	}
	dst, _ := os.Stat(dir)
	if dst.Mode().Perm()&0o077 != 0 {
		t.Fatalf("dir mode = %o, want no group/world access", dst.Mode().Perm())
	}
	leftovers, _ := filepath.Glob(filepath.Join(dir, "credentials-*.tmp"))
	if len(leftovers) != 0 {
		t.Fatalf("temp files left behind: %v", leftovers)
	}
}

func TestRemove(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	if err := Remove(path); err != nil {
		t.Fatalf("removing a missing file must succeed: %v", err)
	}
	if err := os.WriteFile(path, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := Remove(path); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("file still present: %v", err)
	}
	nonEmptyDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(nonEmptyDir, "f"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := Remove(nonEmptyDir); err == nil {
		t.Fatal("real removal errors must be returned")
	}
}

func TestResolveTokenFileProfileSelection(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("MCP_RUNTIME_CONFIG_DIR", dir)
	t.Setenv(EnvAPIToken, "")
	t.Setenv(EnvAPIURL, "")
	path, err := FilePath()
	if err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := ResolveToken(); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no file: error = %v", err)
	}
	if got := CurrentRegistryHost(); got != "" {
		t.Fatalf("registry host without login = %q", got)
	}
	if err := SaveProfile(path, "a", b1afAccount("a.example", "tok-a")); err != nil {
		t.Fatal(err)
	}
	if err := SaveProfile(path, "b", b1afAccount("b.example", "tok-b")); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name, profileEnv, wantTok, wantSource, wantRegistry string
		wantErr                                             bool
	}{
		{name: "current profile by default", wantTok: "tok-b", wantSource: "credentials file profile b", wantRegistry: "registry.b.example"},
		{name: "env profile overrides current", profileEnv: "A", wantTok: "tok-a", wantSource: "credentials file profile a", wantRegistry: "registry.a.example"},
		{name: "unknown env profile fails closed", profileEnv: "ghost", wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(EnvAPIProfile, tc.profileEnv)
			tok, api, src, err := ResolveToken()
			if tc.wantErr {
				if err == nil || tok != "" || api != "" {
					t.Fatalf("tok=%q api=%q err=%v", tok, api, err)
				}
				if got := CurrentRegistryHost(); got != "" {
					t.Fatalf("registry host for unknown profile = %q", got)
				}
				return
			}
			if err != nil || tok != tc.wantTok || src != tc.wantSource {
				t.Fatalf("tok=%q src=%q err=%v", tok, src, err)
			}
			if got := CurrentRegistryHost(); got != tc.wantRegistry {
				t.Fatalf("registry host = %q, want %q", got, tc.wantRegistry)
			}
		})
	}
}

func TestSelectedAccountWithoutCurrentProfile(t *testing.T) {
	two := &Credentials{Accounts: map[string]CredentialAccount{"a": b1afAccount("a", "t"), "b": b1afAccount("b", "t")}}
	if _, _, err := two.SelectedAccount(""); err == nil || !strings.Contains(err.Error(), "no current profile is selected; saved profiles: a, b") {
		t.Fatalf("ambiguous error = %v", err)
	}
	one := &Credentials{Accounts: map[string]CredentialAccount{"only": b1afAccount("a", "t")}}
	if _, name, err := one.SelectedAccount(""); err != nil || name != "only" {
		t.Fatalf("single profile: name=%q err=%v", name, err)
	}
	incomplete := &Credentials{Current: "x", Accounts: map[string]CredentialAccount{"x": {APIBaseURL: "https://a"}}}
	if _, _, err := incomplete.SelectedAccount(""); err == nil {
		t.Fatal("account without a token accepted")
	}
}
