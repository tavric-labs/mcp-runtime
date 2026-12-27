package plan_test

import (
	"reflect"
	"testing"

	"mcp-runtime/internal/cli/setup/plan"
)

func TestBuildMTLSIssuerResolution(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name       string
		testMode   bool
		issuerIn   string
		wantIssuer string
	}{
		{
			name:       "test mode defaults the bundled CA",
			testMode:   true,
			issuerIn:   "",
			wantIssuer: plan.DefaultTestMTLSClusterIssuer,
		},
		{
			name:       "external issuer is preserved",
			issuerIn:   "corp-spiffe-issuer",
			wantIssuer: "corp-spiffe-issuer",
		},
		{
			name:       "explicit bundled name is preserved (prod managed)",
			issuerIn:   plan.DefaultTestMTLSClusterIssuer,
			wantIssuer: plan.DefaultTestMTLSClusterIssuer,
		},
		{
			name:       "no test mode, no issuer leaves mtls off",
			issuerIn:   "",
			wantIssuer: "",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			p := plan.Build(plan.Input{
				TestMode:          tc.testMode,
				MTLSClusterIssuer: tc.issuerIn,
			})
			if p.MTLSClusterIssuer != tc.wantIssuer {
				t.Fatalf("MTLSClusterIssuer = %q, want %q", p.MTLSClusterIssuer, tc.wantIssuer)
			}
		})
	}
}

func TestBuildDefaultsMCPAuthTLSSecret(t *testing.T) {
	got := plan.Build(plan.Input{DeployMCPAuthServer: true})
	if got.MCPAuthTLSSecret != plan.DefaultMCPAuthTLSSecret {
		t.Fatalf("MCPAuthTLSSecret = %q, want %q", got.MCPAuthTLSSecret, plan.DefaultMCPAuthTLSSecret)
	}

	custom := plan.Build(plan.Input{DeployMCPAuthServer: true, MCPAuthTLSSecret: "corp-auth-tls"})
	if custom.MCPAuthTLSSecret != "corp-auth-tls" {
		t.Fatalf("custom MCPAuthTLSSecret = %q, want corp-auth-tls", custom.MCPAuthTLSSecret)
	}
}

func TestBuildMCPAuthTLSSecretStaysEmptyWhenNotDeploying(t *testing.T) {
	t.Parallel()
	got := plan.Build(plan.Input{DeployMCPAuthServer: false, MCPAuthTLSSecret: "  "})
	if got.MCPAuthTLSSecret != "  " {
		t.Fatalf("MCPAuthTLSSecret = %q, want input passed through untouched", got.MCPAuthTLSSecret)
	}
	empty := plan.Build(plan.Input{})
	if empty.MCPAuthTLSSecret != "" {
		t.Fatalf("MCPAuthTLSSecret = %q, want empty when auth server is not deployed", empty.MCPAuthTLSSecret)
	}
}

func TestBuildRegistryManifestMatrix(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name     string
		mode     string
		storage  string
		tls      bool
		wantPath string
	}{
		{"auto dynamic no TLS", "auto", "dynamic", false, "config/registry"},
		{"auto dynamic TLS", "auto", "dynamic", true, "config/registry/overlays/tls"},
		{"auto hostpath no TLS", "auto", "hostpath", false, "config/registry/overlays/hostpath"},
		{"auto hostpath TLS", "auto", "hostpath", true, "config/registry/overlays/hostpath-tls"},
		{"default mode and storage", "", "", false, "config/registry"},
		{"bundled-https dynamic", "bundled-https", "dynamic", false, "config/registry/overlays/internal-tls"},
		{"bundled-https dynamic ignores TLS flag", "bundled-https", "dynamic", true, "config/registry/overlays/internal-tls"},
		{"bundled-https hostpath", "bundled-https", "hostpath", false, "config/registry/overlays/hostpath-internal-tls"},
		{"bundled-https hostpath ignores TLS flag", "bundled-https", "hostpath", true, "config/registry/overlays/hostpath-internal-tls"},
		{"bundled-http dynamic no TLS", "bundled-http", "dynamic", false, "config/registry"},
		{"bundled-http dynamic TLS", "bundled-http", "dynamic", true, "config/registry/overlays/tls"},
		{"bundled-http hostpath no TLS", "bundled-http", "hostpath", false, "config/registry/overlays/hostpath"},
		{"bundled-http hostpath TLS", "bundled-http", "hostpath", true, "config/registry/overlays/hostpath-tls"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := plan.Build(plan.Input{RegistryMode: tc.mode, StorageMode: tc.storage, TLSEnabled: tc.tls})
			if got.RegistryManifest != tc.wantPath {
				t.Fatalf("RegistryManifest = %q, want %q", got.RegistryManifest, tc.wantPath)
			}
		})
	}
}

func TestBuildIngressManifestDefaults(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name         string
		manifest     string
		changed      bool
		tls          bool
		force        bool
		wantManifest string
	}{
		{"unchanged without TLS picks http overlay", "ignored", false, false, false, "config/ingress/overlays/http"},
		{"unchanged with TLS picks prod overlay", "ignored", false, true, false, "config/ingress/overlays/prod"},
		{"changed preserves custom path without TLS", "custom/ingress", true, false, false, "custom/ingress"},
		{"changed preserves custom path with TLS", "custom/ingress", true, true, false, "custom/ingress"},
		{"force flag is copied", "", false, false, true, "config/ingress/overlays/http"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := plan.Build(plan.Input{
				IngressMode:            "traefik",
				IngressManifest:        tc.manifest,
				IngressManifestChanged: tc.changed,
				TLSEnabled:             tc.tls,
				ForceIngressInstall:    tc.force,
			})
			if got.Ingress.Manifest != tc.wantManifest {
				t.Fatalf("Ingress.Manifest = %q, want %q", got.Ingress.Manifest, tc.wantManifest)
			}
			if got.Ingress.Force != tc.force {
				t.Fatalf("Ingress.Force = %v, want %v", got.Ingress.Force, tc.force)
			}
			if got.Ingress.Mode != "traefik" {
				t.Fatalf("Ingress.Mode = %q, want traefik", got.Ingress.Mode)
			}
		})
	}
}

func TestNormalizeRegistryMode(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name   string
		in     string
		want   string
		wantOK bool
	}{
		{"empty defaults to auto", "", "auto", true},
		{"whitespace defaults to auto", "   ", "auto", true},
		{"auto", "auto", "auto", true},
		{"case and space insensitive", " Bundled-HTTPS ", "bundled-https", true},
		{"bundled-http", "bundled-http", "bundled-http", true},
		{"external", "EXTERNAL", "external", true},
		{"unknown is rejected", "bogus", "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, ok := plan.NormalizeRegistryMode(tc.in)
			if got != tc.want || ok != tc.wantOK {
				t.Fatalf("NormalizeRegistryMode(%q) = (%q, %v), want (%q, %v)", tc.in, got, ok, tc.want, tc.wantOK)
			}
		})
	}
}

func TestNormalizePlatformMode(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name   string
		in     string
		want   string
		wantOK bool
	}{
		{"empty is org", "", "org", true},
		{"org", "org", "org", true},
		{"public with case and space", " PUBLIC ", "public", true},
		{"unknown is rejected", "tenant", "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, ok := plan.NormalizePlatformMode(tc.in)
			if got != tc.want || ok != tc.wantOK {
				t.Fatalf("NormalizePlatformMode(%q) = (%q, %v), want (%q, %v)", tc.in, got, ok, tc.want, tc.wantOK)
			}
		})
	}
}

func TestCatalogNamespacesForPlatformMode(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name        string
		mode        string
		wantPrimary string
		wantAll     []string
	}{
		{"org", "org", "mcp-servers-org", []string{"mcp-servers-org"}},
		{"public", "public", "mcp-servers-org", []string{"mcp-servers-org"}},
		{"empty is org", "", "mcp-servers-org", []string{"mcp-servers-org"}},
		{"unknown has no catalog", "bogus", "", nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := plan.CatalogNamespaceForPlatformMode(tc.mode); got != tc.wantPrimary {
				t.Fatalf("CatalogNamespaceForPlatformMode(%q) = %q, want %q", tc.mode, got, tc.wantPrimary)
			}
			got := plan.CatalogNamespacesForPlatformMode(tc.mode)
			if !reflect.DeepEqual(got, tc.wantAll) {
				t.Fatalf("CatalogNamespacesForPlatformMode(%q) = %#v, want %#v", tc.mode, got, tc.wantAll)
			}
		})
	}
}

func TestBuildNormalizesModes(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name         string
		registryIn   string
		platformIn   string
		wantRegistry string
		wantPlatform string
	}{
		{"valid values are normalized", " Bundled-HTTP ", " Public ", "bundled-http", "public"},
		{"empty values resolve to defaults", "", "", "auto", "org"},
		// Documents current lenient behavior: Build does not reject unknown
		// modes (callers validate through Normalize*). See behaviorQuestions.
		{"unknown values fall back to defaults", "bogus", "bogus", "auto", "org"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := plan.Build(plan.Input{RegistryMode: tc.registryIn, PlatformMode: tc.platformIn})
			if got.RegistryMode != tc.wantRegistry {
				t.Fatalf("RegistryMode = %q, want %q", got.RegistryMode, tc.wantRegistry)
			}
			if got.PlatformMode != tc.wantPlatform {
				t.Fatalf("PlatformMode = %q, want %q", got.PlatformMode, tc.wantPlatform)
			}
		})
	}
}

func TestBuildTestMTLSIssuerBlankAndWhitespace(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name       string
		testMode   bool
		issuerIn   string
		wantIssuer string
	}{
		{"test mode whitespace issuer gets bundled CA", true, "   ", "mcp-runtime-ca"},
		{"test mode explicit issuer is kept", true, "corp-issuer", "corp-issuer"},
		{"production whitespace issuer is not defaulted", false, "   ", "   "},
		{"production blank issuer stays blank", false, "", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := plan.Build(plan.Input{TestMode: tc.testMode, MTLSClusterIssuer: tc.issuerIn})
			if got.MTLSClusterIssuer != tc.wantIssuer {
				t.Fatalf("MTLSClusterIssuer = %q, want %q", got.MTLSClusterIssuer, tc.wantIssuer)
			}
		})
	}
}

func TestBuildTestMultiReplicaRequiresTestMode(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name      string
		testMode  bool
		multi     bool
		wantMulti bool
	}{
		{"test mode with multi replica", true, true, true},
		{"test mode without multi replica", true, false, false},
		{"multi replica ignored outside test mode", false, true, false},
		{"neither", false, false, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := plan.Build(plan.Input{TestMode: tc.testMode, TestMultiReplica: tc.multi})
			if got.TestMultiReplica != tc.wantMulti {
				t.Fatalf("TestMultiReplica = %v, want %v", got.TestMultiReplica, tc.wantMulti)
			}
		})
	}
}

func TestBuildTrimsInputsAndDefaultsStorage(t *testing.T) {
	t.Parallel()
	got := plan.Build(plan.Input{
		ExternalRegistryURL: "  registry.example.test:5000 \n",
		ExpectClusterID:     "\t cluster-a ",
	})
	if got.ExternalRegistryURL != "registry.example.test:5000" {
		t.Fatalf("ExternalRegistryURL = %q, want trimmed", got.ExternalRegistryURL)
	}
	if got.ExpectClusterID != "cluster-a" {
		t.Fatalf("ExpectClusterID = %q, want trimmed", got.ExpectClusterID)
	}
	if got.StorageMode != "dynamic" {
		t.Fatalf("StorageMode = %q, want dynamic default", got.StorageMode)
	}
	kept := plan.Build(plan.Input{StorageMode: "hostpath"})
	if kept.StorageMode != "hostpath" {
		t.Fatalf("StorageMode = %q, want hostpath preserved", kept.StorageMode)
	}
}
