package credential

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

var (
	fixtureKeyOnce sync.Once
	fixtureKeyPEM  string
)

// rsaPKCS1PEM returns one shared RSA key as PEM; generating a key per test
// would dominate the package's runtime.
func rsaPKCS1PEM(t testing.TB) string {
	t.Helper()
	fixtureKeyOnce.Do(func() {
		key := newKey(t)
		fixtureKeyPEM = string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)}))
	})
	return fixtureKeyPEM
}

// cfgFixture is a valid raw configuration plus the secret files it names.
type cfgFixture struct {
	t   testing.TB
	dir string
	raw map[string]any
}

func (f *cfgFixture) write(name, content string) string {
	f.t.Helper()
	p := filepath.Join(f.dir, name)
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		f.t.Fatal(err)
	}
	return p
}

func (f *cfgFixture) service() map[string]any {
	return f.raw["services"].([]any)[0].(map[string]any)
}

func (f *cfgFixture) as() map[string]any { return f.raw["authorization_server"].(map[string]any) }

func (f *cfgFixture) json() []byte {
	data, err := json.Marshal(f.raw)
	if err != nil {
		f.t.Fatal(err)
	}
	return data
}

func newCfgFixture(t testing.TB) *cfgFixture {
	t.Helper()
	f := &cfgFixture{t: t, dir: t.TempDir()}
	f.raw = map[string]any{
		"authorization_server":     map[string]any{"issuer": "https://as.example.test"},
		"session_binding_key_file": f.write("session.key", strings.Repeat("k", 40)),
		"services": []any{map[string]any{
			"id": "demo", "resource_url": tResource,
			"upstream_url":    "https://up.example.test/mcp",
			"validation_url":  "https://up.example.test/auth/check",
			"required_scopes": []string{"tools:read"},
			"resource_client": map[string]any{"client_id": "gateway-demo", "key_id": "gw-1", "private_key_file": f.write("client.pem", rsaPKCS1PEM(t))},
			"form_fields": []any{
				map[string]any{"name": "username", "label": "Username"},
				map[string]any{"name": "password", "label": "Password", "secret": true},
			},
			"headers": []any{
				map[string]any{"name": "X-Demo-Username", "type": "direct", "field": "username"},
				map[string]any{"name": "X-Demo-Password", "type": "direct", "field": "password"},
			},
		}},
	}
	return f
}

func TestParseConfigAcceptsMinimalConfigurationWithDefaults(t *testing.T) {
	f := newCfgFixture(t)
	cfg, err := ParseConfig(f.json())
	if err != nil {
		t.Fatalf("valid minimal config rejected: %v", err)
	}
	if cfg.Issuer != "https://as.example.test" || cfg.TokenEndpoint != "https://as.example.test/token" ||
		cfg.JWKSURI != "https://as.example.test/.well-known/jwks.json" {
		t.Errorf("authorization server defaults: %q %q %q", cfg.Issuer, cfg.TokenEndpoint, cfg.JWKSURI)
	}
	if cfg.Listen != "0.0.0.0:8090" || cfg.ASTimeout != 5*time.Second || cfg.FormTTL != time.Hour ||
		cfg.FormMaxEntries != 1024 || cfg.MaxRequestBytes != 4<<20 ||
		cfg.ConnectTimeout != 5*time.Second || cfg.ResponseHeaderTimeout != time.Minute {
		t.Errorf("defaults: %+v", cfg)
	}
	if len(cfg.Services) != 1 || cfg.Services[0].ResourceURL != tResource || cfg.Services[0].ResourcePath != "/demo/mcp" ||
		cfg.Services[0].Client.PrivateKey == nil {
		t.Errorf("service: %+v", cfg.Services)
	}
}

func TestParseConfigAcceptsPKCS8AndPKCS1Keys(t *testing.T) {
	f := newCfgFixture(t)
	key := newKey(t)
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	f.service()["resource_client"].(map[string]any)["private_key_file"] =
		f.write("pkcs8.pem", string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})))
	cfg, err := ParseConfig(f.json())
	if err != nil {
		t.Fatalf("PKCS#8 RSA key rejected: %v", err)
	}
	if !cfg.Services[0].Client.PrivateKey.Equal(key) {
		t.Error("the parsed key is not the configured key")
	}
}

func TestParseConfigRejectsInvalidConfiguration(t *testing.T) {
	ecKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	ecDER, err := x509.MarshalPKCS8PrivateKey(ecKey)
	if err != nil {
		t.Fatal(err)
	}
	pemOf := func(typ string, der []byte) string {
		return string(pem.EncodeToMemory(&pem.Block{Type: typ, Bytes: der}))
	}
	client := func(f *cfgFixture) map[string]any { return f.service()["resource_client"].(map[string]any) }

	tests := []struct {
		name    string
		mutate  func(f *cfgFixture)
		wantErr string // the field or phrase the error must name
	}{
		// URLs (checkURL).
		{"issuer not https", func(f *cfgFixture) { f.as()["issuer"] = "http://as.example.test" }, "authorization_server.issuer must use https"},
		{"issuer with userinfo", func(f *cfgFixture) { f.as()["issuer"] = "https://user:pw@as.example.test" }, "authorization_server.issuer"},
		{"issuer with fragment", func(f *cfgFixture) { f.as()["issuer"] = "https://as.example.test/#frag" }, "authorization_server.issuer"},
		{"issuer with query", func(f *cfgFixture) { f.as()["issuer"] = "https://as.example.test/?a=b" }, "authorization_server.issuer"},
		{"issuer empty", func(f *cfgFixture) { f.as()["issuer"] = "" }, "authorization_server.issuer"},
		{"issuer without host", func(f *cfgFixture) { f.as()["issuer"] = "https:///path" }, "authorization_server.issuer"},
		{"token endpoint plain http", func(f *cfgFixture) { f.as()["token_endpoint"] = "http://as.example.test/token" }, "authorization_server.token_endpoint"},
		{"jwks uri plain http", func(f *cfgFixture) { f.as()["jwks_uri"] = "http://as.example.test/jwks" }, "authorization_server.jwks_uri"},
		{"resource url plain http", func(f *cfgFixture) { f.service()["resource_url"] = "http://mcp.example.test/demo/mcp" }, "services[0].resource_url"},
		{"upstream url with userinfo", func(f *cfgFixture) { f.service()["upstream_url"] = "https://u:p@up.example.test/mcp" }, "services[0].upstream_url"},
		{"validation url empty", func(f *cfgFixture) { f.service()["validation_url"] = "" }, "services[0].validation_url"},
		{"validation url on another origin", func(f *cfgFixture) { f.service()["validation_url"] = "https://other.example.test/check" }, "validation_url must have the same origin"},

		// Durations and limits (seconds and range checks).
		{"as timeout negative", func(f *cfgFixture) { f.as()["timeout_seconds"] = -1 }, "authorization_server.timeout_seconds"},
		{"as timeout above maximum", func(f *cfgFixture) { f.as()["timeout_seconds"] = 61 }, "authorization_server.timeout_seconds"},
		{"as timeout not numeric", func(f *cfgFixture) { f.as()["timeout_seconds"] = "soon" }, "not valid JSON"},
		{"form ttl below minimum", func(f *cfgFixture) { f.raw["form_credentials"] = map[string]any{"ttl_seconds": 59} }, "form_credentials.ttl_seconds"},
		{"form max entries negative", func(f *cfgFixture) { f.raw["form_credentials"] = map[string]any{"max_entries": -1} }, "form_credentials.max_entries"},
		{"form max entries above maximum", func(f *cfgFixture) { f.raw["form_credentials"] = map[string]any{"max_entries": 100001} }, "form_credentials.max_entries"},
		{"max request bytes too small", func(f *cfgFixture) { f.raw["limits"] = map[string]any{"max_request_bytes": 1023} }, "limits.max_request_bytes"},
		{"max request bytes too large", func(f *cfgFixture) { f.raw["limits"] = map[string]any{"max_request_bytes": 64<<20 + 1} }, "limits.max_request_bytes"},
		{"connect timeout negative", func(f *cfgFixture) { f.raw["limits"] = map[string]any{"upstream_connect_timeout_seconds": -2} }, "limits.upstream_connect_timeout_seconds"},
		{"header timeout above maximum", func(f *cfgFixture) { f.raw["limits"] = map[string]any{"upstream_response_header_timeout_seconds": 601} }, "limits.upstream_response_header_timeout_seconds"},
		{"listen port out of range", func(f *cfgFixture) { f.raw["listen"] = map[string]any{"port": 70000} }, "listen.port"},
		{"listen port negative", func(f *cfgFixture) { f.raw["listen"] = map[string]any{"port": -1} }, "listen.port"},
		{"unknown field", func(f *cfgFixture) { f.raw["surprise"] = true }, "not valid JSON"},
		{"public prefix without slash", func(f *cfgFixture) { f.raw["public_path_prefix"] = "mcp" }, "public_path_prefix"},
		{"public prefix with trailing slash", func(f *cfgFixture) { f.raw["public_path_prefix"] = "/mcp/" }, "public_path_prefix"},

		// Secret files (readSecretFile).
		{"session key file missing", func(f *cfgFixture) { f.raw["session_binding_key_file"] = filepath.Join(f.dir, "absent") }, "session binding key file"},
		{"session key file empty", func(f *cfgFixture) { f.raw["session_binding_key_file"] = f.write("empty.key", " \n") }, "session binding key file"},
		{"session key file not set", func(f *cfgFixture) { delete(f.raw, "session_binding_key_file") }, "session binding key file"},
		{"session key too short", func(f *cfgFixture) { f.raw["session_binding_key_file"] = f.write("short.key", strings.Repeat("k", 31)) }, "at least 32 characters"},
		{"client key file missing", func(f *cfgFixture) { client(f)["private_key_file"] = filepath.Join(f.dir, "absent.pem") }, "resource client key file"},
		{"client key file empty", func(f *cfgFixture) { client(f)["private_key_file"] = f.write("empty.pem", "") }, "resource client key file"},

		// Private keys (parseRSAKey).
		{"client key not PEM", func(f *cfgFixture) { client(f)["private_key_file"] = f.write("garbage.pem", "not a pem file") }, "services[0].resource_client: private key is not PEM"},
		{"client key wrong block contents", func(f *cfgFixture) {
			client(f)["private_key_file"] = f.write("cert.pem", pemOf("CERTIFICATE", []byte("not der")))
		}, "private key is not a valid RSA key"},
		{"client key not RSA", func(f *cfgFixture) { client(f)["private_key_file"] = f.write("ec.pem", pemOf("PRIVATE KEY", ecDER)) }, "private key must be RSA"},
		{"client id missing", func(f *cfgFixture) { client(f)["client_id"] = "" }, "services[0].resource_client requires client_id and key_id"},
		{"client key id missing", func(f *cfgFixture) { client(f)["key_id"] = "" }, "services[0].resource_client requires client_id and key_id"},

		// Services.
		{"no services", func(f *cfgFixture) { f.raw["services"] = []any{} }, "services must list 1 to 64 entries"},
		{"service id uppercase", func(f *cfgFixture) { f.service()["id"] = "Demo" }, "services[0].id"},
		{"service id too long", func(f *cfgFixture) { f.service()["id"] = strings.Repeat("a", 28) }, "services[0].id"},
		{"source not form", func(f *cfgFixture) { f.service()["source"] = "header" }, "services[0].source"},
		{"scope with space", func(f *cfgFixture) { f.service()["required_scopes"] = []string{"a b"} }, "services[0].required_scopes"},
		{"scope empty", func(f *cfgFixture) { f.service()["required_scopes"] = []string{""} }, "services[0].required_scopes"},
		{"resource on health route", func(f *cfgFixture) { f.service()["resource_url"] = "https://mcp.example.test/healthz" }, "cannot use health or discovery routes"},
		{"resource on discovery route", func(f *cfgFixture) { f.service()["resource_url"] = "https://mcp.example.test/.well-known/x" }, "cannot use health or discovery routes"},

		// Headers (parseHeaders).
		{"no headers", func(f *cfgFixture) { f.service()["headers"] = []any{} }, "services[0].headers must list 1 to 16 headers"},
		{"header type not direct", func(f *cfgFixture) { f.service()["headers"].([]any)[0].(map[string]any)["type"] = "template" }, "services[0].headers[0]"},
		{"header name empty", func(f *cfgFixture) { f.service()["headers"].([]any)[0].(map[string]any)["name"] = "" }, "services[0].headers[0]"},
		{"header name with CRLF", func(f *cfgFixture) {
			f.service()["headers"].([]any)[0].(map[string]any)["name"] = "X-Demo\r\nInjected"
		}, "services[0].headers[0]"},
		{"header name reserved", func(f *cfgFixture) { f.service()["headers"].([]any)[0].(map[string]any)["name"] = "Host" }, "services[0].headers[0]"},
		{"header name gateway owned", func(f *cfgFixture) { f.service()["headers"].([]any)[0].(map[string]any)["name"] = "Via" }, "services[0].headers[0]"},
		{"header name forwarded prefix", func(f *cfgFixture) {
			f.service()["headers"].([]any)[0].(map[string]any)["name"] = "X-Forwarded-For"
		}, "services[0].headers[0]"},
		{"header field invalid", func(f *cfgFixture) { f.service()["headers"].([]any)[0].(map[string]any)["field"] = "has space" }, "services[0].headers[0]"},
		{"header names duplicate ignoring case", func(f *cfgFixture) {
			f.service()["headers"].([]any)[1].(map[string]any)["name"] = "x-demo-username"
		}, "duplicate header"},

		// Form fields (parseFormFields).
		{"no form fields", func(f *cfgFixture) { f.service()["form_fields"] = []any{} }, "services[0].form_fields must list 1 to 16 inputs"},
		{"form field no header reads it", func(f *cfgFixture) {
			f.service()["form_fields"].([]any)[0].(map[string]any)["name"] = "extra"
		}, "services[0].form_fields[0]"},
		{"form field duplicated", func(f *cfgFixture) {
			f.service()["form_fields"].([]any)[1].(map[string]any)["name"] = "username"
		}, "services[0].form_fields[1]"},
		{"form field label with newline", func(f *cfgFixture) {
			f.service()["form_fields"].([]any)[0].(map[string]any)["label"] = "a\nb"
		}, "services[0].form_fields[0]"},
		{"form field label too long", func(f *cfgFixture) {
			f.service()["form_fields"].([]any)[0].(map[string]any)["label"] = strings.Repeat("x", 81)
		}, "services[0].form_fields[0]"},
		{"form fields miss a field a header reads", func(f *cfgFixture) {
			f.service()["form_fields"] = f.service()["form_fields"].([]any)[:1]
		}, "must cover every credential field"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			f := newCfgFixture(t)
			tc.mutate(f)
			cfg, err := ParseConfig(f.json())
			if err == nil {
				t.Fatalf("invalid configuration accepted: %+v", cfg)
			}
			if !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("error %q does not mention %q", err, tc.wantErr)
			}
		})
	}
}

func TestParseConfigRejectsDuplicateServices(t *testing.T) {
	second := func(f *cfgFixture, mutate func(s map[string]any)) {
		first := f.service()
		copied := map[string]any{}
		for k, v := range first {
			copied[k] = v
		}
		copied["id"], copied["resource_url"] = "other", "https://mcp.example.test/other/mcp"
		copied["resource_client"] = map[string]any{"client_id": "gateway-other", "key_id": "gw-2",
			"private_key_file": first["resource_client"].(map[string]any)["private_key_file"]}
		mutate(copied)
		f.raw["services"] = []any{first, copied}
	}
	tests := []struct {
		name   string
		mutate func(s map[string]any)
	}{
		{"same id", func(s map[string]any) { s["id"] = "demo" }},
		{"same resource url", func(s map[string]any) { s["resource_url"] = tResource + "/" }},
		{"same client id", func(s map[string]any) { s["resource_client"].(map[string]any)["client_id"] = "gateway-demo" }},
		{"same resource path", func(s map[string]any) { s["resource_url"] = "https://other.example.test/demo/mcp" }},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			f := newCfgFixture(t)
			second(f, tc.mutate)
			if _, err := ParseConfig(f.json()); err == nil {
				t.Fatal("duplicate service accepted")
			}
		})
	}
	t.Run("distinct services accepted", func(t *testing.T) {
		f := newCfgFixture(t)
		second(f, func(map[string]any) {})
		cfg, err := ParseConfig(f.json())
		if err != nil || len(cfg.Services) != 2 {
			t.Fatalf("two distinct services: %v", err)
		}
	})
}

func TestParseConfigAcceptsPlainHTTPOnlyWhenAllowed(t *testing.T) {
	f := newCfgFixture(t)
	f.as()["issuer"] = "http://as.example.test"
	if _, err := ParseConfig(f.json()); err == nil {
		t.Fatal("http issuer accepted without allow_insecure_http")
	}
	f.raw["allow_insecure_http"] = true
	if _, err := ParseConfig(f.json()); err != nil {
		t.Fatalf("http issuer rejected with allow_insecure_http: %v", err)
	}
}

func TestLoadConfigReadsTheFileAndNamesAMissingOne(t *testing.T) {
	f := newCfgFixture(t)
	path := f.write("gateway.json", string(f.json()))
	cfg, err := LoadConfig(path)
	if err != nil || len(cfg.Services) != 1 {
		t.Fatalf("LoadConfig(valid file): %v", err)
	}
	missing := filepath.Join(f.dir, "absent.json")
	if _, err := LoadConfig(missing); err == nil || !strings.Contains(err.Error(), missing) {
		t.Fatalf("LoadConfig(missing file) error = %v, want one naming %q", err, missing)
	}
	bad := f.write("bad.json", "{")
	if _, err := LoadConfig(bad); err == nil {
		t.Fatal("LoadConfig accepted malformed JSON")
	}
}

func TestParseConfigRejectsUnreadableSecretFile(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("file permissions do not restrict root")
	}
	f := newCfgFixture(t)
	locked := f.write("locked.key", strings.Repeat("k", 40))
	if err := os.Chmod(locked, 0); err != nil {
		t.Fatal(err)
	}
	f.raw["session_binding_key_file"] = locked
	if _, err := ParseConfig(f.json()); err == nil || !strings.Contains(err.Error(), "session binding key file") {
		t.Fatalf("unreadable secret file: %v", err)
	}
}
