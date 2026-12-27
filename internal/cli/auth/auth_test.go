package auth

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"go.uber.org/zap"
	"mcp-runtime/internal/cli/authfile"
	"mcp-runtime/internal/cli/core"
)

func TestVerifyPlatformAPIToken(t *testing.T) {
	prevHook := httpDoHook
	httpDoHook = func(r *http.Request) (*http.Response, error) {
		if r.URL.Path != "/api/v1/auth/me" {
			t.Errorf("path: %q", r.URL.Path)
			return &http.Response{StatusCode: http.StatusInternalServerError, Body: io.NopCloser(bytes.NewReader(nil))}, nil
		}
		if r.Header.Get("x-api-key") != "k" {
			t.Errorf("x-api-key header")
			return &http.Response{StatusCode: http.StatusInternalServerError, Body: io.NopCloser(bytes.NewReader(nil))}, nil
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(bytes.NewReader([]byte("[]")))}, nil
	}
	defer func() { httpDoHook = prevHook }()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := verifyPlatformAPIToken(ctx, "https://platform.example.com", "k"); err != nil {
		t.Fatal(err)
	}
}

func TestVerifyPlatformAPITokenUnauthorized(t *testing.T) {
	prevHook := httpDoHook
	httpDoHook = func(_ *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusUnauthorized, Body: io.NopCloser(bytes.NewReader(nil))}, nil
	}
	defer func() { httpDoHook = prevHook }()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := verifyPlatformAPIToken(ctx, "https://platform.example.com", "k"); err == nil {
		t.Fatal("expected error")
	}
}

func TestAuthLoginSavesAndVerifies(t *testing.T) {
	d := t.TempDir()
	t.Setenv("MCP_RUNTIME_CONFIG_DIR", d)

	prevHTTPHook := httpDoHook
	httpDoHook = func(r *http.Request) (*http.Response, error) {
		if r.URL.Path != "/api/v1/auth/me" {
			t.Errorf("path: %q", r.URL.Path)
		}
		if r.Header.Get("x-api-key") != "good" {
			t.Errorf("x-api-key")
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(bytes.NewReader([]byte("[]")))}, nil
	}
	defer func() { httpDoHook = prevHTTPHook }()

	cmd := New(core.NewRuntime(zap.NewNop()))
	var out, errb bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&errb)
	cmd.SetArgs([]string{"login", "--api-url", "https://platform.example.com", "--token", "good"})

	if err := cmd.Execute(); err != nil {
		t.Fatalf("execute: %v stderr=%s", err, errb.String())
	}
	b, rerr := os.ReadFile(filepath.Join(d, "config.json"))
	if rerr != nil {
		t.Fatal(rerr)
	}
	var creds authfile.Credentials
	if err := json.Unmarshal(b, &creds); err != nil {
		t.Fatalf("unmarshal credentials: %v", err)
	}
	if creds.Token != "good" {
		t.Fatalf("token = %q, want good", creds.Token)
	}
	if creds.APIBaseURL != "https://platform.example.com" {
		t.Fatalf("api_url = %q, want https://platform.example.com", creds.APIBaseURL)
	}
	if creds.RegistryHost != "registry.example.com" {
		t.Fatalf("registry_host = %q, want registry.example.com", creds.RegistryHost)
	}
	if creds.Current != "default" {
		t.Fatalf("current = %q, want default", creds.Current)
	}
}

func TestAuthLoginPromptsForPasswordWhenEmailIsProvided(t *testing.T) {
	d := t.TempDir()
	t.Setenv("MCP_RUNTIME_CONFIG_DIR", d)

	previousPrompt := passwordPrompt
	passwordPrompt = func(stderr io.Writer) (string, error) {
		io.WriteString(stderr, "Enter platform account password: ")
		return "private-test-password", nil
	}
	defer func() { passwordPrompt = previousPrompt }()

	previousHTTPHook := httpDoHook
	httpDoHook = func(r *http.Request) (*http.Response, error) {
		if r.URL.Path != "/api/v1/auth/login" {
			t.Errorf("path = %q, want password login", r.URL.Path)
		}
		var payload map[string]string
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Fatal(err)
		}
		if payload["email"] != "publisher@example.test" || payload["password"] != "private-test-password" {
			t.Errorf("login payload had unexpected credentials")
		}
		body := `{"access_token":"saved-token","user":{"role":"user"}}`
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(bytes.NewBufferString(body))}, nil
	}
	defer func() { httpDoHook = previousHTTPHook }()

	cmd := New(core.NewRuntime(zap.NewNop()))
	var stderr bytes.Buffer
	cmd.SetErr(&stderr)
	cmd.SetArgs([]string{"login", "--api-url", "https://platform.example.com", "--email", "publisher@example.test"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("execute: %v", err)
	}
	if !bytes.Contains(stderr.Bytes(), []byte("Enter platform account password:")) {
		t.Fatalf("stderr missing password prompt: %q", stderr.String())
	}
	if bytes.Contains(stderr.Bytes(), []byte("private-test-password")) {
		t.Fatal("password was echoed to stderr")
	}
	creds, err := authfile.Load(filepath.Join(d, "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	if creds.Token != "saved-token" {
		t.Fatalf("saved token = %q, want saved-token", creds.Token)
	}
}

func TestAuthLoginNormalizesTrailingAPIPath(t *testing.T) {
	d := t.TempDir()
	t.Setenv("MCP_RUNTIME_CONFIG_DIR", d)
	previousHook := apiTestHook
	apiTestHook = func(_ context.Context, apiBaseURL, token string) error {
		if apiBaseURL != "https://platform.example.com" {
			t.Fatalf("apiBaseURL = %q, want https://platform.example.com", apiBaseURL)
		}
		if token != "good" {
			t.Fatalf("token = %q, want good", token)
		}
		return nil
	}
	defer func() { apiTestHook = previousHook }()

	cmd := New(core.NewRuntime(zap.NewNop()))
	cmd.SetArgs([]string{"login", "--api-url", "https://platform.example.com/api/", "--token", "good"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("execute: %v", err)
	}
	b, err := os.ReadFile(filepath.Join(d, "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	var creds authfile.Credentials
	if err := json.Unmarshal(b, &creds); err != nil {
		t.Fatalf("unmarshal credentials: %v", err)
	}
	if creds.APIBaseURL != "https://platform.example.com" {
		t.Fatalf("api_url = %q, want https://platform.example.com", creds.APIBaseURL)
	}
	if creds.Token != "good" {
		t.Fatalf("token = %q, want good", creds.Token)
	}
	if creds.RegistryHost != "registry.example.com" {
		t.Fatalf("registry_host = %q, want registry.example.com", creds.RegistryHost)
	}
}

func TestAuthLoginStoresMultipleProfilesAndUseSwitchesCurrent(t *testing.T) {
	d := t.TempDir()
	t.Setenv("MCP_RUNTIME_CONFIG_DIR", d)

	previousHook := apiTestHook
	apiTestHook = func(_ context.Context, _ string, _ string) error { return nil }
	defer func() { apiTestHook = previousHook }()

	cmd := New(core.NewRuntime(zap.NewNop()))
	cmd.SetArgs([]string{"login", "--api-url", "https://platform.example.com", "--token", "admin-token", "--profile", "admin"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("admin login: %v", err)
	}

	cmd = New(core.NewRuntime(zap.NewNop()))
	cmd.SetArgs([]string{"login", "--api-url", "https://platform.example.com", "--token", "acme-token", "--profile", "acme"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("acme login: %v", err)
	}

	creds, err := authfile.Load(filepath.Join(d, "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	if names := creds.ProfileNames(); len(names) != 2 || names[0] != "acme" || names[1] != "admin" {
		t.Fatalf("profiles = %#v", names)
	}
	if creds.Current != "acme" || creds.Token != "acme-token" {
		t.Fatalf("current=%q token=%q, want acme/acme-token", creds.Current, creds.Token)
	}

	cmd = New(core.NewRuntime(zap.NewNop()))
	cmd.SetArgs([]string{"use", "admin"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("use admin: %v", err)
	}
	creds, err = authfile.Load(filepath.Join(d, "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	if creds.Current != "admin" || creds.Token != "admin-token" {
		t.Fatalf("current=%q token=%q, want admin/admin-token", creds.Current, creds.Token)
	}
}

func TestLoginStatusMessage(t *testing.T) {
	cases := map[int]string{
		401: "email or password was not accepted",
		403: "HTTP 403",
		429: "retry later",
		503: "platform is unavailable",
		418: "HTTP 418",
	}
	for status, want := range cases {
		if got := loginStatusMessage(status); !strings.Contains(got, want) {
			t.Errorf("loginStatusMessage(%d) = %q, want it to contain %q", status, got, want)
		}
	}
}

func TestPasswordLoginRejectedIsActionableAndKeepsBase(t *testing.T) {
	prev := httpDoHook
	httpDoHook = func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusUnauthorized, Body: io.NopCloser(bytes.NewReader(nil))}, nil
	}
	defer func() { httpDoHook = prev }()
	_, _, err := loginPlatformPassword(context.Background(), "https://platform.example.com", "a@b.c", "pw")
	if err == nil || !errors.Is(err, core.ErrAuthLoginHTTPStatus) || !strings.Contains(err.Error(), "email or password was not accepted") {
		t.Fatalf("err = %v", err)
	}
}

func TestAuthLogoutWithoutFileSaysNothingToRemove(t *testing.T) {
	t.Setenv("MCP_RUNTIME_CONFIG_DIR", t.TempDir())
	t.Setenv(authfile.EnvAPIToken, "")
	cmd := (&manager{}).NewLogoutCmd()
	var out bytes.Buffer
	cmd.SetOut(&out)
	if err := cmd.RunE(cmd, nil); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "No saved credentials at ") || !strings.Contains(out.String(), "; nothing to remove.") {
		t.Fatalf("output = %q", out.String())
	}
}

func TestAuthStatusShowsAccount(t *testing.T) {
	t.Setenv("MCP_RUNTIME_CONFIG_DIR", t.TempDir())
	t.Setenv(authfile.EnvAPIToken, "")
	t.Setenv(authfile.EnvAPIURL, "")
	t.Setenv(authfile.EnvAPIProfile, "")
	path, err := authfile.FilePath()
	if err != nil {
		t.Fatal(err)
	}
	if err := authfile.SaveProfile(path, "me", authfile.CredentialAccount{APIBaseURL: "https://p.example.com", Token: "abcd1234", Username: "me@example.com"}); err != nil {
		t.Fatal(err)
	}
	cmd := (&manager{}).NewStatusCmd()
	var out bytes.Buffer
	cmd.SetOut(&out)
	if err := cmd.RunE(cmd, nil); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "account: me@example.com") {
		t.Fatalf("output = %q", out.String())
	}
}

func saveTestProfiles(t *testing.T, names ...string) string {
	t.Helper()
	t.Setenv("MCP_RUNTIME_CONFIG_DIR", t.TempDir())
	t.Setenv(authfile.EnvAPIToken, "")
	t.Setenv(authfile.EnvAPIURL, "")
	t.Setenv(authfile.EnvAPIProfile, "")
	path, err := authfile.FilePath()
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range names {
		if err := authfile.SaveProfile(path, n, authfile.CredentialAccount{APIBaseURL: "https://p.example.com", Token: "tok-" + n}); err != nil {
			t.Fatal(err)
		}
	}
	return path
}

func TestAuthRemoveDeletesOneProfile(t *testing.T) {
	path := saveTestProfiles(t, "stale", "good")
	cmd := (&manager{}).NewRemoveCmd()
	var out bytes.Buffer
	cmd.SetOut(&out)
	if err := cmd.RunE(cmd, []string{"stale"}); err != nil {
		t.Fatal(err)
	}
	c, err := authfile.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if names := c.ProfileNames(); len(names) != 1 || names[0] != "good" {
		t.Fatalf("profiles = %v", names)
	}
	if !strings.Contains(out.String(), "stale") {
		t.Fatalf("output = %q", out.String())
	}
}

func TestAuthRemoveCurrentProfileIsRefused(t *testing.T) {
	saveTestProfiles(t, "a", "b")
	cmd := (&manager{}).NewRemoveCmd()
	if err := cmd.RunE(cmd, []string{"b"}); err == nil {
		t.Fatal("expected refusal when removing the current profile")
	}
}

func TestAuthUseCheckVerifiesAgainstPlatform(t *testing.T) {
	path := saveTestProfiles(t, "stale", "good") // good is current
	prev := httpDoHook
	defer func() { httpDoHook = prev }()
	httpDoHook = func(r *http.Request) (*http.Response, error) {
		code := http.StatusOK
		if r.Header.Get("x-api-key") == "tok-stale" {
			code = http.StatusUnauthorized
		}
		return &http.Response{StatusCode: code, Body: io.NopCloser(bytes.NewReader(nil))}, nil
	}

	cmd := (&manager{}).NewUseCmd()
	cmd.SetOut(io.Discard)
	_ = cmd.Flags().Set("check", "true")
	if err := cmd.RunE(cmd, []string{"stale"}); err == nil {
		t.Fatal("--check should fail for a rejected key")
	}
	if c, _ := authfile.Load(path); c.Current != "good" {
		t.Fatalf("current = %q; a failed check must not switch profiles", c.Current)
	}

	cmd = (&manager{}).NewUseCmd()
	cmd.SetOut(io.Discard)
	if err := cmd.RunE(cmd, []string{"stale"}); err != nil {
		t.Fatalf("without --check use stays offline: %v", err)
	}
	if c, _ := authfile.Load(path); c.Current != "stale" {
		t.Fatalf("current = %q, want stale", c.Current)
	}
}

func TestAuthCheckReportsEachProfileAndFailsOnRejectedKey(t *testing.T) {
	saveTestProfiles(t, "stale", "good", "offline") // offline is current
	prev := httpDoHook
	defer func() { httpDoHook = prev }()
	httpDoHook = func(r *http.Request) (*http.Response, error) {
		switch r.Header.Get("x-api-key") {
		case "tok-stale":
			return &http.Response{StatusCode: http.StatusUnauthorized, Body: io.NopCloser(bytes.NewReader(nil))}, nil
		case "tok-offline":
			return nil, errors.New("dial tcp: connection refused")
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(bytes.NewReader(nil))}, nil
	}
	cmd := (&manager{}).NewCheckCmd()
	var out bytes.Buffer
	cmd.SetOut(&out)
	err := cmd.RunE(cmd, nil)
	if err == nil {
		t.Fatal("a rejected key must make the command fail")
	}
	got := out.String()
	for _, want := range []string{"good", "ok", "stale", "rejected", "offline", "unreachable", "* offline"} {
		if !strings.Contains(got, want) {
			t.Errorf("output missing %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "tok-") {
		t.Errorf("output leaked a token:\n%s", got)
	}

	// Only unreachable profiles: reported, but not an error.
	httpDoHook = func(*http.Request) (*http.Response, error) { return nil, errors.New("refused") }
	cmd = (&manager{}).NewCheckCmd()
	cmd.SetOut(io.Discard)
	if err := cmd.RunE(cmd, nil); err != nil {
		t.Fatalf("unreachable-only should not fail: %v", err)
	}

	// Named profile limits the check.
	cmd = (&manager{}).NewCheckCmd()
	out.Reset()
	cmd.SetOut(&out)
	httpDoHook = func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(bytes.NewReader(nil))}, nil
	}
	if err := cmd.RunE(cmd, []string{"good"}); err != nil || strings.Contains(out.String(), "stale") {
		t.Fatalf("err=%v out=%s", err, out.String())
	}
}
