package certmanager

import (
	"bytes"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"go.uber.org/zap"

	"mcp-runtime/internal/cli/core"
)

func TestCheckCertManagerInstalledWithKubectl(t *testing.T) {
	mock := &core.MockExecutor{}
	kubectl := core.NewTestKubectlClient(mock)

	if err := checkCertManagerInstalledWithKubectl(kubectl); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	assertRan(t, mock, "get", "crd", core.CertManagerCRDName)
}

func TestCheckCertManagerInstalledWithKubectlError(t *testing.T) {
	mock := &core.MockExecutor{DefaultRunErr: errors.New("missing")}
	kubectl := core.NewTestKubectlClient(mock)

	if err := checkCertManagerInstalledWithKubectl(kubectl); !errors.Is(err, core.ErrCertManagerNotInstalled) {
		t.Fatalf("expected core.ErrCertManagerNotInstalled, got %v", err)
	}
}

func TestCheckCASecretWithKubectl(t *testing.T) {
	mock := &core.MockExecutor{}
	kubectl := core.NewTestKubectlClient(mock)

	if err := checkCASecretWithKubectl(kubectl); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	assertRan(t, mock, "get", "secret", certCASecretName, "-n", certManagerNamespace)
}

func TestCheckCASecretWithKubectlError(t *testing.T) {
	mock := &core.MockExecutor{DefaultRunErr: errors.New("missing")}
	kubectl := core.NewTestKubectlClient(mock)

	if err := checkCASecretWithKubectl(kubectl); !errors.Is(err, core.ErrCASecretNotFound) {
		t.Fatalf("expected core.ErrCASecretNotFound, got %v", err)
	}
}

func TestEnsureCASecretWithKubectlUsesExistingSecret(t *testing.T) {
	mock := &core.MockExecutor{}
	kubectl := core.NewTestKubectlClient(mock)

	created, err := ensureCASecretWithKubectl(kubectl)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if created {
		t.Fatal("expected existing secret to be reused")
	}
	assertRan(t, mock, "get", "secret", certCASecretName, "-n", certManagerNamespace)
	if ranCommand(mock, "apply") {
		t.Fatalf("existing CA secret must not be re-applied: %v", mock.Commands)
	}
}

func TestEnsureCASecretWithKubectlCreatesMissingSecret(t *testing.T) {
	var applyCmd *core.MockCommand
	mock := &core.MockExecutor{
		CommandFunc: func(spec core.ExecSpec) *core.MockCommand {
			cmd := &core.MockCommand{Args: spec.Args}
			if commandHasArgs(spec, "get", "secret", certCASecretName, "-n", certManagerNamespace) {
				cmd.RunErr = errors.New("missing secret")
			}
			if commandHasArgs(spec, "apply", "-f", "-") {
				applyCmd = cmd
			}
			return cmd
		},
	}
	kubectl := core.NewTestKubectlClient(mock)

	created, err := ensureCASecretWithKubectl(kubectl)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !created {
		t.Fatal("expected missing secret to be generated")
	}
	if applyCmd == nil {
		t.Fatal("expected generated secret apply command")
	}
	captured, err := io.ReadAll(applyCmd.StdinR)
	if err != nil {
		t.Fatalf("read apply stdin: %v", err)
	}
	var secret struct {
		Kind       string            `json:"kind"`
		Type       string            `json:"type"`
		Metadata   map[string]string `json:"metadata"`
		StringData map[string]string `json:"stringData"`
	}
	if err := json.Unmarshal(captured, &secret); err != nil {
		t.Fatalf("unmarshal generated secret: %v\n%s", err, string(captured))
	}
	if secret.Kind != "Secret" || secret.Type != "kubernetes.io/tls" {
		t.Fatalf("unexpected generated secret shape: %#v", secret)
	}
	if secret.Metadata["name"] != certCASecretName || secret.Metadata["namespace"] != certManagerNamespace {
		t.Fatalf("unexpected generated secret metadata: %#v", secret.Metadata)
	}
	certBlock, _ := pem.Decode([]byte(secret.StringData["tls.crt"]))
	if certBlock == nil {
		t.Fatalf("generated tls.crt is not PEM encoded: %q", secret.StringData["tls.crt"])
	}
	cert, err := x509.ParseCertificate(certBlock.Bytes)
	if err != nil {
		t.Fatalf("parse generated CA certificate: %v", err)
	}
	if !cert.IsCA {
		t.Fatal("generated certificate must be a CA")
	}
	keyBlock, _ := pem.Decode([]byte(secret.StringData["tls.key"]))
	if keyBlock == nil {
		t.Fatal("generated tls.key is not PEM encoded")
	}
	if _, err := x509.ParsePKCS8PrivateKey(keyBlock.Bytes); err != nil {
		t.Fatalf("parse generated CA private key: %v", err)
	}
}

func TestApplyClusterIssuerWithKubectl(t *testing.T) {
	mock := &core.MockExecutor{}
	kubectl := core.NewTestKubectlClient(mock)

	if err := applyClusterIssuerWithKubectl(kubectl); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	assertRan(t, mock, "apply", "-f", clusterIssuerManifestPath)
}

func TestApplyRegistryCertificateWithKubectl(t *testing.T) {
	orig := core.DefaultCLIConfig
	t.Cleanup(func() { core.DefaultCLIConfig = orig })
	core.DefaultCLIConfig = &core.CLIConfig{RegistryEndpoint: "10.43.39.164:5000", RegistryIngressHost: "registry.prod.example.com"}

	root := repoRootForTest(t)
	origDir, err := os.Getwd()
	if err != nil {
		t.Fatalf("get working dir: %v", err)
	}
	if err := os.Chdir(root); err != nil {
		t.Fatalf("chdir to repo root: %v", err)
	}
	t.Cleanup(func() {
		_ = os.Chdir(origDir)
	})

	var applyCmd *core.MockCommand
	mock := &core.MockExecutor{
		CommandFunc: func(spec core.ExecSpec) *core.MockCommand {
			cmd := &core.MockCommand{Args: spec.Args}
			if commandHasArgs(spec, "apply", "-f", "-") {
				applyCmd = cmd
			}
			return cmd
		},
	}
	kubectl := core.NewTestKubectlClient(mock)

	if err := applyRegistryCertificateWithKubectl(kubectl); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if applyCmd == nil {
		t.Fatal("expected apply command")
	}
	captured, err := io.ReadAll(applyCmd.StdinR)
	if err != nil {
		t.Fatalf("read apply stdin: %v", err)
	}
	if !strings.Contains(string(captured), "registry.prod.example.com") {
		t.Fatalf("expected rewritten registry host, got: %s", string(captured))
	}
}

func TestWaitForCertificateReadyWithKubectl(t *testing.T) {
	mock := &core.MockExecutor{}
	kubectl := core.NewTestKubectlClient(mock)

	timeout := 15 * time.Second
	if err := waitForCertificateReadyWithKubectl(kubectl, registryCertificateName, core.NamespaceRegistry, timeout); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	assertRan(t, mock, "wait", "--for=condition=Ready", "certificate/"+registryCertificateName, "-n", core.NamespaceRegistry, "--timeout=15s")
}

func TestCertManagerStatus(t *testing.T) {
	mock := &core.MockExecutor{}
	kubectl := core.NewTestKubectlClient(mock)
	manager := NewCertManager(kubectl, zap.NewNop())

	if err := manager.Status(); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	assertRan(t, mock, "get", "crd", core.CertManagerCRDName)
	assertRan(t, mock, "get", "secret", certCASecretName, "-n", certManagerNamespace)
	assertRan(t, mock, "get", "clusterissuer", certClusterIssuerName)
	assertRan(t, mock, "get", "certificate", registryCertificateName, "-n", core.NamespaceRegistry)
}

func TestCertManagerStatusReportsFirstMissingResource(t *testing.T) {
	cases := []struct {
		name string
		miss []string // kubectl args that fail
		want error
	}{
		{"cert-manager CRD missing", []string{"get", "crd", core.CertManagerCRDName}, core.ErrCertManagerNotInstalled},
		{"CA secret missing", []string{"get", "secret", certCASecretName}, core.ErrCASecretNotFound},
		{"ClusterIssuer missing", []string{"get", "clusterissuer", certClusterIssuerName}, core.ErrClusterIssuerNotFound},
		{"registry Certificate missing", []string{"get", "certificate", registryCertificateName}, core.ErrRegistryCertificateNotFound},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			mock := &core.MockExecutor{
				CommandFunc: func(spec core.ExecSpec) *core.MockCommand {
					cmd := &core.MockCommand{Args: spec.Args}
					if commandHasArgs(spec, tc.miss...) {
						cmd.RunErr = errors.New("not found")
					}
					return cmd
				},
			}
			err := NewCertManager(core.NewTestKubectlClient(mock), zap.NewNop()).Status()
			if !errors.Is(err, tc.want) {
				t.Fatalf("want %v, got %v", tc.want, err)
			}
		})
	}
}

func TestCertManagerApplyMissingCASecret(t *testing.T) {
	mock := &core.MockExecutor{
		CommandFunc: func(spec core.ExecSpec) *core.MockCommand {
			cmd := &core.MockCommand{Args: spec.Args}
			if commandHasArgs(spec, "get", "secret", certCASecretName, "-n", certManagerNamespace) {
				cmd.RunErr = errors.New("missing secret")
			}
			return cmd
		},
	}
	kubectl := core.NewTestKubectlClient(mock)
	manager := NewCertManager(kubectl, zap.NewNop())

	if err := manager.Apply(false); err == nil {
		t.Fatal("expected error")
	}
}

func TestCertManagerApplyClusterIssuerError(t *testing.T) {
	mock := &core.MockExecutor{
		CommandFunc: func(spec core.ExecSpec) *core.MockCommand {
			cmd := &core.MockCommand{Args: spec.Args}
			if commandHasArgs(spec, "apply", "-f", clusterIssuerManifestPath) {
				cmd.RunErr = errors.New("apply issuer failed")
			}
			return cmd
		},
	}
	kubectl := core.NewTestKubectlClient(mock)
	manager := NewCertManager(kubectl, zap.NewNop())

	if err := manager.Apply(false); err == nil {
		t.Fatal("expected error")
	}
}

func TestCertManagerApplyEnsureNamespaceError(t *testing.T) {
	mock := &core.MockExecutor{
		CommandFunc: func(spec core.ExecSpec) *core.MockCommand {
			cmd := &core.MockCommand{Args: spec.Args}
			if commandHasArgs(spec, "apply", "-f", "-") {
				cmd.RunErr = errors.New("apply namespace failed")
			}
			return cmd
		},
	}
	kubectl := core.NewTestKubectlClient(mock)
	manager := NewCertManager(kubectl, zap.NewNop())

	if err := manager.Apply(false); err == nil {
		t.Fatal("expected error")
	}
}

func TestCertManagerApplyRegistryCertificateError(t *testing.T) {
	// The registry certificate is applied via `kubectl apply -f - -n registry` with the
	// manifest content piped over stdin, so match on those args rather than on the
	// on-disk manifest path.
	mock := &core.MockExecutor{
		CommandFunc: func(spec core.ExecSpec) *core.MockCommand {
			cmd := &core.MockCommand{Args: spec.Args}
			if commandHasArgs(spec, "apply", "-f", "-", "-n", core.NamespaceRegistry) {
				cmd.RunErr = errors.New("apply cert failed")
			}
			return cmd
		},
	}
	kubectl := core.NewTestKubectlClient(mock)
	manager := NewCertManager(kubectl, zap.NewNop())

	if err := manager.Apply(false); err == nil {
		t.Fatal("expected error")
	}
}

func TestCertManagerWaitFailure(t *testing.T) {
	mock := &core.MockExecutor{
		CommandFunc: func(spec core.ExecSpec) *core.MockCommand {
			cmd := &core.MockCommand{Args: spec.Args}
			if commandHasArgs(spec, "wait", "--for=condition=Ready", "certificate/"+registryCertificateName, "-n", core.NamespaceRegistry) {
				cmd.RunErr = errors.New("wait failed")
			}
			return cmd
		},
	}
	kubectl := core.NewTestKubectlClient(mock)
	manager := NewCertManager(kubectl, zap.NewNop())

	if err := manager.Wait(time.Second); err == nil {
		t.Fatal("expected error")
	}
}

func TestCertManagerStatusMissingCertManager(t *testing.T) {
	mock := &core.MockExecutor{
		CommandFunc: func(spec core.ExecSpec) *core.MockCommand {
			cmd := &core.MockCommand{Args: spec.Args}
			if commandHasArgs(spec, "get", "crd", core.CertManagerCRDName) {
				cmd.RunErr = errors.New("not found")
			}
			return cmd
		},
	}
	kubectl := core.NewTestKubectlClient(mock)
	manager := NewCertManager(kubectl, zap.NewNop())

	var buf bytes.Buffer
	setDefaultPrinterWriter(t, &buf)

	if err := manager.Status(); err == nil {
		t.Fatal("expected error when cert-manager not installed")
	}
}

func TestCertManagerStatusMissingCASecret(t *testing.T) {
	mock := &core.MockExecutor{
		CommandFunc: func(spec core.ExecSpec) *core.MockCommand {
			cmd := &core.MockCommand{Args: spec.Args}
			if commandHasArgs(spec, "get", "secret", certCASecretName, "-n", certManagerNamespace) {
				cmd.RunErr = errors.New("not found")
			}
			return cmd
		},
	}
	kubectl := core.NewTestKubectlClient(mock)
	manager := NewCertManager(kubectl, zap.NewNop())

	var buf bytes.Buffer
	setDefaultPrinterWriter(t, &buf)

	if err := manager.Status(); err == nil {
		t.Fatal("expected error when CA secret not found")
	}
}

func TestCertManagerStatusMissingClusterIssuer(t *testing.T) {
	mock := &core.MockExecutor{
		CommandFunc: func(spec core.ExecSpec) *core.MockCommand {
			cmd := &core.MockCommand{Args: spec.Args}
			if commandHasArgs(spec, "get", "clusterissuer", certClusterIssuerName) {
				cmd.RunErr = errors.New("not found")
			}
			return cmd
		},
	}
	kubectl := core.NewTestKubectlClient(mock)
	manager := NewCertManager(kubectl, zap.NewNop())

	var buf bytes.Buffer
	setDefaultPrinterWriter(t, &buf)

	if err := manager.Status(); err == nil {
		t.Fatal("expected error when ClusterIssuer not found")
	}
}

func TestCertManagerApplyMissingCertManager(t *testing.T) {
	mock := &core.MockExecutor{
		CommandFunc: func(spec core.ExecSpec) *core.MockCommand {
			cmd := &core.MockCommand{Args: spec.Args}
			if commandHasArgs(spec, "get", "crd", core.CertManagerCRDName) {
				cmd.RunErr = errors.New("not found")
			}
			return cmd
		},
	}
	kubectl := core.NewTestKubectlClient(mock)
	manager := NewCertManager(kubectl, zap.NewNop())

	var buf bytes.Buffer
	setDefaultPrinterWriter(t, &buf)

	if err := manager.Apply(false); err == nil {
		t.Fatal("expected error when cert-manager not installed")
	}
}

func TestCheckClusterIssuerWithKubectlSuccess(t *testing.T) {
	mock := &core.MockExecutor{}
	kubectl := core.NewTestKubectlClient(mock)

	if err := checkClusterIssuerWithKubectl(kubectl); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	assertRan(t, mock, "get", "clusterissuer", certClusterIssuerName)
}

func TestCheckClusterIssuerWithKubectlError(t *testing.T) {
	mock := &core.MockExecutor{DefaultRunErr: errors.New("not found")}
	kubectl := core.NewTestKubectlClient(mock)

	if err := checkClusterIssuerWithKubectl(kubectl); err == nil {
		t.Fatal("expected error when cluster issuer not found")
	}
}

func TestCheckNamedClusterIssuerWithKubectl(t *testing.T) {
	mock := &core.MockExecutor{}
	kubectl := core.NewTestKubectlClient(mock)
	if err := checkNamedClusterIssuerWithKubectl(kubectl, " company-ca "); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	assertRan(t, mock, "get", "clusterissuer", "company-ca")
}

func TestCheckNamedClusterIssuerWithKubectlError(t *testing.T) {
	mock := &core.MockExecutor{DefaultRunErr: errors.New("not found")}
	kubectl := core.NewTestKubectlClient(mock)
	if err := checkNamedClusterIssuerWithKubectl(kubectl, "missing"); err == nil {
		t.Fatal("expected error")
	}
}

func TestCheckNamedClusterIssuerWithKubectlEmptyName(t *testing.T) {
	kubectl := core.NewTestKubectlClient(&core.MockExecutor{})
	err := checkNamedClusterIssuerWithKubectl(kubectl, "  ")
	if err == nil {
		t.Fatal("expected error for empty name")
	}
	if !errors.Is(err, core.ErrClusterIssuerNotFound) {
		t.Fatalf("expected core.ErrClusterIssuerNotFound, got %v", err)
	}
}

func TestCheckCertificateWithKubectlError(t *testing.T) {
	mock := &core.MockExecutor{DefaultRunErr: errors.New("not found")}
	kubectl := core.NewTestKubectlClient(mock)

	if err := checkCertificateWithKubectl(kubectl, "test-cert", "test-ns"); err == nil {
		t.Fatal("expected error when certificate not found")
	}
}

func TestRemoveRegistryIngressShimAnnotationWithKubectl(t *testing.T) {
	t.Run("skips when registry ingress is absent", func(t *testing.T) {
		mock := &core.MockExecutor{
			CommandFunc: func(spec core.ExecSpec) *core.MockCommand {
				cmd := &core.MockCommand{Args: spec.Args}
				if commandHasArgs(spec, "get", "ingress", core.RegistryServiceName, "-n", core.NamespaceRegistry) {
					cmd.RunErr = errors.New("not found")
				}
				return cmd
			},
		}
		kubectl := core.NewTestKubectlClient(mock)

		if err := removeRegistryIngressShimAnnotationWithKubectl(kubectl); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if ranCommand(mock, "patch") {
			t.Fatalf("missing ingress must not be patched: %v", mock.Commands)
		}
	})

	t.Run("removes annotation when registry ingress exists", func(t *testing.T) {
		mock := &core.MockExecutor{}
		kubectl := core.NewTestKubectlClient(mock)

		if err := removeRegistryIngressShimAnnotationWithKubectl(kubectl); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		assertRan(t, mock, "patch", "ingress", core.RegistryServiceName, "-n", core.NamespaceRegistry, "--type=merge", "-p", `{"metadata":{"annotations":{"cert-manager.io/cluster-issuer":null}}}`)
	})

	t.Run("returns lookup error when ingress probe fails for reasons other than not found", func(t *testing.T) {
		mock := &core.MockExecutor{
			CommandFunc: func(spec core.ExecSpec) *core.MockCommand {
				cmd := &core.MockCommand{Args: spec.Args}
				if commandHasArgs(spec, "get", "ingress", core.RegistryServiceName, "-n", core.NamespaceRegistry) {
					cmd.RunErr = errors.New("forbidden")
				}
				return cmd
			},
		}
		kubectl := core.NewTestKubectlClient(mock)

		err := removeRegistryIngressShimAnnotationWithKubectl(kubectl)
		if err == nil {
			t.Fatal("expected ingress lookup error")
		}
		if !strings.Contains(err.Error(), "failed to look up registry ingress") {
			t.Fatalf("expected lookup error, got: %v", err)
		}
	})
}

func TestCheckRegistryCertificateOwnershipWithKubectl(t *testing.T) {
	t.Run("allows registry-cert owner", func(t *testing.T) {
		mock := certificateListMock(`{"items":[{"metadata":{"name":"registry-cert"},"spec":{"secretName":"registry-tls"}}]}`)
		kubectl := core.NewTestKubectlClient(mock)

		if err := checkRegistryCertificateOwnershipWithKubectl(kubectl); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
	})

	t.Run("rejects ingress-shim owner", func(t *testing.T) {
		mock := certificateListMock(`{"items":[{"metadata":{"name":"registry-tls"},"spec":{"secretName":"registry-tls"}}]}`)
		kubectl := core.NewTestKubectlClient(mock)

		err := checkRegistryCertificateOwnershipWithKubectl(kubectl)
		if err == nil {
			t.Fatal("expected conflict")
		}
		if !strings.Contains(err.Error(), "registry-tls") || !strings.Contains(err.Error(), "registry-cert") {
			t.Fatalf("expected actionable ownership error, got: %v", err)
		}
	})

	t.Run("rejects duplicate owners", func(t *testing.T) {
		mock := certificateListMock(`{"items":[{"metadata":{"name":"registry-cert"},"spec":{"secretName":"registry-tls"}},{"metadata":{"name":"registry-tls"},"spec":{"secretName":"registry-tls"}}]}`)
		kubectl := core.NewTestKubectlClient(mock)

		err := checkRegistryCertificateOwnershipWithKubectl(kubectl)
		if err == nil {
			t.Fatal("expected conflict")
		}
		if !strings.Contains(err.Error(), "registry-cert, registry-tls") {
			t.Fatalf("expected sorted certificate names, got: %v", err)
		}
	})
}

func TestRegistryTLSCertificateOwnersWrapsListError(t *testing.T) {
	cause := errors.New("kubectl get certificates failed")
	mock := &core.MockExecutor{
		CommandFunc: func(spec core.ExecSpec) *core.MockCommand {
			cmd := &core.MockCommand{Args: spec.Args}
			if commandHasArgs(spec, "get", "certificates", "-n", core.NamespaceRegistry, "-o", "json") {
				cmd.RunFunc = func() error {
					if cmd.StderrW != nil {
						_, _ = cmd.StderrW.Write([]byte("forbidden"))
					}
					return cause
				}
			}
			return cmd
		},
	}
	kubectl := core.NewTestKubectlClient(mock)

	_, err := registryTLSCertificateOwners(kubectl)
	if !errors.Is(err, cause) {
		t.Fatalf("registryTLSCertificateOwners() error = %v, want errors.Is(..., cause)", err)
	}
}

func TestRegistryTLSCertificateOwnersWrapsParseError(t *testing.T) {
	mock := certificateListMock(`{"items":[`)
	kubectl := core.NewTestKubectlClient(mock)

	_, err := registryTLSCertificateOwners(kubectl)
	var cause *json.SyntaxError
	if !errors.As(err, &cause) {
		t.Fatalf("registryTLSCertificateOwners() error = %v, want json syntax error in chain", err)
	}
}

func TestApplyClusterIssuerWithKubectlError(t *testing.T) {
	mock := &core.MockExecutor{DefaultRunErr: errors.New("apply failed")}
	kubectl := core.NewTestKubectlClient(mock)

	if err := applyClusterIssuerWithKubectl(kubectl); err == nil {
		t.Fatal("expected error when apply fails")
	}
}

func TestApplyRegistryCertificateWithKubectlError(t *testing.T) {
	mock := &core.MockExecutor{DefaultRunErr: errors.New("apply failed")}
	kubectl := core.NewTestKubectlClient(mock)

	if err := applyRegistryCertificateWithKubectl(kubectl); err == nil {
		t.Fatal("expected error when apply fails")
	}
}

func TestWaitForCertificateReadyWithKubectlError(t *testing.T) {
	mock := &core.MockExecutor{DefaultRunErr: errors.New("timeout")}
	kubectl := core.NewTestKubectlClient(mock)

	if err := waitForCertificateReadyWithKubectl(kubectl, "test-cert", "test-ns", time.Second); err == nil {
		t.Fatal("expected error when wait times out")
	}
}

// ranCommand reports whether any recorded kubectl command contains args as a
// contiguous run, independent of how many other commands ran or their order.
func ranCommand(mock *core.MockExecutor, args ...string) bool {
	for _, cmd := range mock.Commands {
		if commandHasArgs(cmd, args...) {
			return true
		}
	}
	return false
}

func assertRan(t *testing.T, mock *core.MockExecutor, args ...string) {
	t.Helper()
	if !ranCommand(mock, args...) {
		t.Fatalf("no kubectl command with args %v; ran %v", args, mock.Commands)
	}
}

func commandHasArgs(cmd core.ExecSpec, args ...string) bool {
	if len(args) == 0 {
		return true
	}
	for i := 0; i <= len(cmd.Args)-len(args); i++ {
		matches := true
		for j, arg := range args {
			if cmd.Args[i+j] != arg {
				matches = false
				break
			}
		}
		if matches {
			return true
		}
	}
	return false
}

func certificateListMock(output string) *core.MockExecutor {
	return &core.MockExecutor{
		CommandFunc: func(spec core.ExecSpec) *core.MockCommand {
			cmd := &core.MockCommand{Args: spec.Args}
			if commandHasArgs(spec, "get", "certificates", "-n", core.NamespaceRegistry, "-o", "json") {
				cmd.RunFunc = func() error {
					if cmd.StdoutW != nil {
						_, _ = cmd.StdoutW.Write([]byte(output))
					}
					return nil
				}
			}
			return cmd
		},
	}
}

func repoRootForTest(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatalf("get working dir: %v", err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("repo root not found")
		}
		dir = parent
	}
}

func setDefaultPrinterWriter(t *testing.T, w *bytes.Buffer) {
	t.Helper()
	prevWriter := core.DefaultPrinter.Writer
	prevQuiet := core.DefaultPrinter.Quiet
	core.DefaultPrinter.Writer = w
	core.DefaultPrinter.Quiet = false
	t.Cleanup(func() {
		core.DefaultPrinter.Writer = prevWriter
		core.DefaultPrinter.Quiet = prevQuiet
	})
}
