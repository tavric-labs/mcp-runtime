package agentadapter

import (
	"crypto/tls"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func b3MustURL(t *testing.T, raw string) *url.URL {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	return u
}

func TestB3ParseAdapterBool(t *testing.T) {
	t.Parallel()
	for _, raw := range []string{"1", "t", "TRUE", " yes ", "Y", "on"} {
		if got, err := parseAdapterBool(raw); err != nil || !got {
			t.Errorf("parseAdapterBool(%q) = %v, %v; want true", raw, got, err)
		}
	}
	for _, raw := range []string{"0", "f", "False", " no ", "N", "OFF"} {
		if got, err := parseAdapterBool(raw); err != nil || got {
			t.Errorf("parseAdapterBool(%q) = %v, %v; want false", raw, got, err)
		}
	}
	for _, raw := range []string{"", "maybe", "2", "truee"} {
		if _, err := parseAdapterBool(raw); err == nil || !strings.Contains(err.Error(), "expected true or false") {
			t.Errorf("parseAdapterBool(%q) error = %v, want rejection", raw, err)
		}
	}
}

func TestB3LoadProxyConfigEnvErrors(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	notPEM := filepath.Join(dir, "ca.pem")
	if err := os.WriteFile(notPEM, []byte("not a certificate"), 0o600); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name    string
		env     map[string]string
		wantErr string
	}{
		{name: "runtime url does not parse", env: map[string]string{EnvRuntimeURL: "http://[::1"}, wantErr: EnvRuntimeURL + " is invalid"},
		{name: "runtime url is relative", env: map[string]string{EnvRuntimeURL: "/mcp"}, wantErr: EnvRuntimeURL + " must be an absolute HTTP URL"},
		{name: "request timeout unparsable", env: map[string]string{EnvRequestTimeout: "soon"}, wantErr: EnvRequestTimeout + " is invalid"},
		{name: "request timeout negative", env: map[string]string{EnvRequestTimeout: "-1s"}, wantErr: EnvRequestTimeout + " must be greater than zero"},
		{name: "insecure skip verify invalid bool", env: map[string]string{EnvTLSInsecureSkipVerify: "sometimes"}, wantErr: EnvTLSInsecureSkipVerify + " is invalid"},
		{name: "max inbound bytes not a number", env: map[string]string{EnvMaxInboundBytes: "lots"}, wantErr: EnvMaxInboundBytes + " is invalid"},
		{name: "max inbound bytes negative", env: map[string]string{EnvMaxInboundBytes: "-5"}, wantErr: EnvMaxInboundBytes + " is invalid"},
		{name: "client cert without key", env: map[string]string{EnvTLSClientCert: "/tmp/cert.pem"}, wantErr: EnvTLSClientCert + " and " + EnvTLSClientKey + " must both be set"},
		{name: "client key without cert", env: map[string]string{EnvTLSClientKey: "/tmp/key.pem"}, wantErr: EnvTLSClientCert + " and " + EnvTLSClientKey + " must both be set"},
		{name: "client key pair files missing", env: map[string]string{EnvTLSClientCert: filepath.Join(dir, "no-cert"), EnvTLSClientKey: filepath.Join(dir, "no-key")}, wantErr: "loading TLS client cert/key"},
		{name: "ca bundle missing", env: map[string]string{EnvTLSCABundle: filepath.Join(dir, "missing.pem")}, wantErr: "reading CA bundle"},
		{name: "ca bundle without certificates", env: map[string]string{EnvTLSCABundle: notPEM}, wantErr: EnvTLSCABundle + " contains no valid PEM certificates"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			env := map[string]string{EnvRuntimeURL: "https://runtime.example.com/demo/mcp"}
			for k, v := range tc.env {
				env[k] = v
			}
			_, err := loadProxyConfig(func(key string) string { return env[key] })
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("loadProxyConfig() error = %v, want containing %q", err, tc.wantErr)
			}
		})
	}
}

func TestB3LoadProxyConfigInsecureSkipVerifyBuildsTransport(t *testing.T) {
	t.Parallel()
	env := map[string]string{EnvRuntimeURL: "https://runtime.example.com/mcp", EnvTLSInsecureSkipVerify: "true"}
	cfg, err := loadProxyConfig(func(key string) string { return env[key] })
	if err != nil {
		t.Fatalf("loadProxyConfig() error = %v", err)
	}
	if cfg.Transport == nil {
		t.Fatal("transport = nil, want TLS transport for insecure skip verify")
	}
	base, ok := cfg.Transport.Base.(*http.Transport)
	if !ok || base.TLSClientConfig == nil || !base.TLSClientConfig.InsecureSkipVerify {
		t.Fatalf("transport base = %#v, want TLS config with InsecureSkipVerify", cfg.Transport.Base)
	}
	if cfg.CertificateIdentity {
		t.Fatal("insecure skip verify must not imply certificate identity")
	}
}

func TestB3BuildTLSConfigOptions(t *testing.T) {
	t.Parallel()
	cfg, err := BuildTLSConfigOptions("", "", "", true)
	if err != nil || !cfg.InsecureSkipVerify {
		t.Fatalf("BuildTLSConfigOptions(insecure) = %+v, %v; want InsecureSkipVerify", cfg, err)
	}
	cfg, err = BuildTLSConfigOptions("", "", "", false)
	if err != nil || cfg.InsecureSkipVerify || len(cfg.Certificates) != 0 || cfg.RootCAs != nil {
		t.Fatalf("BuildTLSConfigOptions(default) = %+v, %v; want verified empty config", cfg, err)
	}
}

func TestB3ProxyConfigValidate(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	secretFile := filepath.Join(dir, "token")
	if err := os.WriteFile(secretFile, []byte("s3cret-value\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	insecureBase := func() *RuntimeTransport {
		return &RuntimeTransport{Base: NewHTTPTransportWithTLS(&tls.Config{InsecureSkipVerify: true})} // #nosec G402 -- test fixture
	}
	headerCfg := func(mutate func(*ProxyConfig)) ProxyConfig {
		cfg := ProxyConfig{RuntimeURL: b3MustURL(t, "https://runtime.example.com/mcp"), AuthMode: AuthModeHeader}
		if mutate != nil {
			mutate(&cfg)
		}
		return cfg
	}
	cases := []struct {
		name    string
		cfg     ProxyConfig
		wantErr string // empty means valid
	}{
		{name: "header mode over https", cfg: headerCfg(nil)},
		{name: "header mode host header equal to runtime host", cfg: headerCfg(func(c *ProxyConfig) { c.HostHeader = "RUNTIME.example.com" })},
		{name: "header mode with a file credential source", cfg: headerCfg(func(c *ProxyConfig) {
			c.CredentialHeaders = map[string]CredentialSource{"X-Api-Key": {File: secretFile}}
		})},
		{name: "unknown auth mode", cfg: headerCfg(func(c *ProxyConfig) { c.AuthMode = "basic" }), wantErr: "auth mode must be certificate or header"},
		{name: "header mode over http", cfg: headerCfg(func(c *ProxyConfig) { c.RuntimeURL = b3MustURL(t, "http://runtime.example.com/mcp") }), wantErr: "header mode requires an HTTPS runtime URL"},
		{name: "header mode with url credentials", cfg: headerCfg(func(c *ProxyConfig) { c.RuntimeURL = b3MustURL(t, "https://u:p@runtime.example.com/mcp") }), wantErr: "header mode requires an HTTPS runtime URL"},
		{name: "header mode with query", cfg: headerCfg(func(c *ProxyConfig) { c.RuntimeURL = b3MustURL(t, "https://runtime.example.com/mcp?x=1") }), wantErr: "header mode requires an HTTPS runtime URL"},
		{name: "header mode with certificate identity", cfg: headerCfg(func(c *ProxyConfig) { c.CertificateIdentity = true }), wantErr: "header mode cannot use certificate identity"},
		{name: "header mode host override", cfg: headerCfg(func(c *ProxyConfig) { c.HostHeader = "other.example.com" }), wantErr: "cannot use certificate identity or override the runtime host"},
		{name: "header mode static auth header", cfg: headerCfg(func(c *ProxyConfig) { c.Transport = &RuntimeTransport{AuthHeader: "Bearer x"} }), wantErr: "not a static OAuth auth-header"},
		{name: "header mode insecure skip verify", cfg: headerCfg(func(c *ProxyConfig) { c.Transport = insecureBase() }), wantErr: "header mode requires verified HTTPS without a client certificate"},
		{name: "header mode client certificate in transport", cfg: headerCfg(func(c *ProxyConfig) {
			c.Transport = &RuntimeTransport{Base: NewHTTPTransportWithTLS(&tls.Config{Certificates: []tls.Certificate{{}}})}
		}), wantErr: "header mode requires verified HTTPS without a client certificate"},
		{name: "invalid credential source", cfg: headerCfg(func(c *ProxyConfig) {
			c.CredentialHeaders = map[string]CredentialSource{"X-Api-Key": {Env: "A", File: "b"}}
		}), wantErr: "exactly one of env or file"},
		{name: "credential injection over http", cfg: ProxyConfig{
			RuntimeURL: b3MustURL(t, "http://runtime.example.com/mcp"), CertificateIdentity: true,
			CredentialHeaders: map[string]CredentialSource{"X-Api-Key": {File: secretFile}},
		}, wantErr: "credential injection requires an HTTPS runtime URL"},
		{name: "credential injection host override", cfg: ProxyConfig{
			RuntimeURL: b3MustURL(t, "https://runtime.example.com/mcp"), CertificateIdentity: true, HostHeader: "other.example.com",
			CredentialHeaders: map[string]CredentialSource{"X-Api-Key": {File: secretFile}},
		}, wantErr: "credential injection cannot override the runtime host"},
		{name: "credential injection insecure skip verify", cfg: ProxyConfig{
			RuntimeURL: b3MustURL(t, "https://runtime.example.com/mcp"), CertificateIdentity: true, Transport: insecureBase(),
			CredentialHeaders: map[string]CredentialSource{"X-Api-Key": {File: secretFile}},
		}, wantErr: "credential injection requires verified HTTPS"},
		{name: "authorization source conflicts with static auth header", cfg: ProxyConfig{
			RuntimeURL: b3MustURL(t, "https://runtime.example.com/mcp"), CertificateIdentity: true, Transport: &RuntimeTransport{AuthHeader: "Bearer x"},
			CredentialHeaders: map[string]CredentialSource{"authorization": {File: secretFile}},
		}, wantErr: "authorization credential source conflicts with static auth-header"},
		{name: "unreadable credential file names the header", cfg: ProxyConfig{
			RuntimeURL: b3MustURL(t, "https://runtime.example.com/mcp"), CertificateIdentity: true,
			CredentialHeaders: map[string]CredentialSource{"X-Api-Key": {File: filepath.Join(dir, "missing")}},
		}, wantErr: `credential header "X-Api-Key"`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			err := tc.cfg.Validate()
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("Validate() = %v, want valid", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("Validate() = %v, want error containing %q", err, tc.wantErr)
			}
			if strings.Contains(err.Error(), "s3cret-value") {
				t.Fatalf("Validate() error leaked a credential value: %v", err)
			}
		})
	}
}
