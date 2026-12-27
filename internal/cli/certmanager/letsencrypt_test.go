package certmanager

import (
	"errors"
	"io"
	"strings"
	"testing"

	"go.uber.org/zap"

	"mcp-runtime/internal/cli/core"
)

func TestValidateIngressManifestForACME(t *testing.T) {
	t.Parallel()
	if err := validateIngressManifestForACME("config/ingress/overlays/http"); err == nil {
		t.Fatal("expected error for dev http overlay")
	}
	if err := validateIngressManifestForACME("config/ingress/overlays/prod"); err != nil {
		t.Fatalf("prod overlay should be allowed: %v", err)
	}
	if err := validateIngressManifestForACME(""); err != nil {
		t.Fatalf("empty: %v", err)
	}
}

// TestACMETLSDNSNamesExcludesPlatformHost asserts that the registry-cert SANs
// do NOT include the platform host. The platform Ingress in mcp-platform uses
// cert-manager's ingress-shim to mint its own cert; including the platform
// host in the registry-cert would cause a redundant ACME order on every
// renewal (and the secret in the registry namespace cannot be referenced from
// a different namespace by Kubernetes Ingress anyway).
func TestACMETLSDNSNamesExcludesPlatformHost(t *testing.T) {
	prev := core.DefaultCLIConfig
	t.Cleanup(func() { core.DefaultCLIConfig = prev })
	core.DefaultCLIConfig = &core.CLIConfig{
		RegistryIngressHost: "registry.example.com",
		McpIngressHost:      "mcp.example.com",
		PlatformIngressHost: "platform.example.com",
	}
	names := acmeTLSDNSNames()
	want := map[string]bool{
		"registry.example.com": true,
		"mcp.example.com":      true,
	}
	if len(names) != len(want) {
		t.Fatalf("expected %d hostnames, got %d (%v)", len(want), len(names), names)
	}
	for _, n := range names {
		if !want[n] {
			t.Fatalf("unexpected hostname %q in registry SANs (platform host should be excluded)", n)
		}
	}
}

func TestRenderCertificateUsesRequestedNamespace(t *testing.T) {
	manifest := RenderCertificate("mcp-auth-server-cert", "mcp-auth-server-tls", "mcp-platform", []string{"auth.example.com"}, nil, "letsencrypt-prod")
	for _, want := range []string{
		"name: mcp-auth-server-cert",
		"namespace: mcp-platform",
		"secretName: mcp-auth-server-tls",
		`- "auth.example.com"`,
		"name: letsencrypt-prod",
	} {
		if !strings.Contains(manifest, want) {
			t.Fatalf("certificate manifest missing %q:\n%s", want, manifest)
		}
	}
}

func withACMEHosts(t *testing.T, registry, mcp string) {
	t.Helper()
	prev := core.DefaultCLIConfig
	t.Cleanup(func() { core.DefaultCLIConfig = prev })
	core.DefaultCLIConfig = &core.CLIConfig{RegistryIngressHost: registry, McpIngressHost: mcp}
}

func TestValidateACMEHostnameForPublicCA(t *testing.T) {
	cases := []struct {
		name     string
		registry string
		mcp      string
		want     error
	}{
		{"no hosts configured", "", "", core.ErrCertACMEPublicDNSNameRequired},
		{"whitespace only hosts", "  ", " ", core.ErrCertACMEPublicDNSNameRequired},
		{"registry is localhost", "localhost", "mcp.example.com", core.ErrCertACMEPublicDNSNameInvalid},
		{"mcp host is a bare IP", "registry.example.com", "10.0.0.5", core.ErrCertACMEPublicDNSNameInvalid},
		{"registry host is a .local name", "registry.local", "", core.ErrCertACMEPublicDNSNameInvalid},
		{"cluster-internal service name", "registry.registry.svc.cluster.local", "", core.ErrCertACMEPublicDNSNameInvalid},
		{"public names", "registry.example.com", "mcp.example.com", nil},
		{"only one public name", "registry.example.com", "", nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			withACMEHosts(t, tc.registry, tc.mcp)
			err := ValidateACMEHostnameForPublicCA()
			if tc.want == nil {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				return
			}
			if !errors.Is(err, tc.want) {
				t.Fatalf("want %v, got %v", tc.want, err)
			}
		})
	}
}

func TestValidateACMEHostnamesForPublicCA(t *testing.T) {
	cases := []struct {
		name    string
		hosts   []string
		invalid bool
	}{
		{"none", nil, false},
		{"public", []string{"auth.example.com", "platform.example.com"}, false},
		{"one dev host among public", []string{"auth.example.com", "localhost"}, true},
		{"empty string is not public", []string{""}, true},
		{"http scheme is dev", []string{"http://auth.example.com"}, true},
		{"IPv6 literal with port", []string{"[::1]:8443"}, true},
		{"host with port and path is public", []string{"https://auth.example.com:8443/x"}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateACMEHostnamesForPublicCA(tc.hosts...)
			if tc.invalid != errors.Is(err, core.ErrCertACMEPublicDNSNameInvalid) {
				t.Fatalf("invalid=%v want %v (err=%v)", errors.Is(err, core.ErrCertACMEPublicDNSNameInvalid), tc.invalid, err)
			}
			if !tc.invalid && err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
		})
	}
}

func TestApplyLetsEncryptClusterIssuer(t *testing.T) {
	cases := []struct {
		name       string
		email      string
		staging    bool
		wantIssuer string
		wantServer string
	}{
		{"production", "ops@example.com", false, "name: letsencrypt-prod\n", `server: "https://acme-v02.api.letsencrypt.org/directory"`},
		{"staging", "ops@example.com", true, "name: letsencrypt-staging\n", `server: "https://acme-staging-v02.api.letsencrypt.org/directory"`},
		{"email is trimmed", "  ops@example.com  ", false, "name: letsencrypt-prod\n", `email: "ops@example.com"`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var applyCmd *core.MockCommand
			mock := &core.MockExecutor{CommandFunc: func(spec core.ExecSpec) *core.MockCommand {
				applyCmd = &core.MockCommand{Args: spec.Args}
				return applyCmd
			}}
			if err := ApplyLetsEncryptClusterIssuer(core.NewTestKubectlClient(mock), tc.email, tc.staging, zap.NewNop()); err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			assertRan(t, mock, "apply", "-f", "-")
			body, err := io.ReadAll(applyCmd.StdinR)
			if err != nil {
				t.Fatal(err)
			}
			for _, want := range []string{tc.wantIssuer, tc.wantServer} {
				if !strings.Contains(string(body), want) {
					t.Fatalf("manifest missing %q:\n%s", want, body)
				}
			}
		})
	}
}

func TestApplyLetsEncryptClusterIssuerFailsClosed(t *testing.T) {
	t.Run("blank email never reaches kubectl", func(t *testing.T) {
		mock := &core.MockExecutor{}
		err := ApplyLetsEncryptClusterIssuer(core.NewTestKubectlClient(mock), "   ", false, zap.NewNop())
		if !errors.Is(err, core.ErrCertACMEEmailRequired) {
			t.Fatalf("want ErrCertACMEEmailRequired, got %v", err)
		}
		if len(mock.Commands) != 0 {
			t.Fatalf("kubectl ran despite missing email: %v", mock.Commands)
		}
	})
	t.Run("kubectl apply failure is wrapped", func(t *testing.T) {
		mock := &core.MockExecutor{DefaultRunErr: errors.New("forbidden")}
		err := ApplyLetsEncryptClusterIssuer(core.NewTestKubectlClient(mock), "ops@example.com", true, nil)
		if !errors.Is(err, core.ErrClusterIssuerApplyFailed) {
			t.Fatalf("want ErrClusterIssuerApplyFailed, got %v", err)
		}
	})
}

func TestRenderCertificateDeduplicatesAndTrimsNames(t *testing.T) {
	out := RenderRegistryCertificate("c", "s", []string{"a.example.com", " a.example.com ", "", "b.example.com"}, []string{"10.0.0.1", "10.0.0.1"}, "letsencrypt-prod")
	if got := strings.Count(out, `"a.example.com"`); got != 1 {
		t.Fatalf("a.example.com listed %d times:\n%s", got, out)
	}
	if strings.Count(out, `"10.0.0.1"`) != 1 || strings.Contains(out, `- ""`) {
		t.Fatalf("ipAddresses not deduplicated or blank entry kept:\n%s", out)
	}
	if !strings.Contains(out, "kind: ClusterIssuer") || !strings.Contains(out, "namespace: registry") {
		t.Fatalf("registry certificate must reference a ClusterIssuer in the registry namespace:\n%s", out)
	}
}
