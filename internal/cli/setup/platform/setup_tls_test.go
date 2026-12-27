package platform

import (
	"errors"
	"fmt"
	"go.uber.org/zap"
	"io"
	"mcp-runtime/internal/cli/core"
	setupplan "mcp-runtime/internal/cli/setup/plan"
	"strings"
	"testing"
)

func TestSetupTLSWithKubectl(t *testing.T) {
	chdirRepoRootForTest(t)

	mock := &core.MockExecutor{
		CommandFunc: func(spec core.ExecSpec) *core.MockCommand {
			cmd := &core.MockCommand{Args: spec.Args}
			if commandHasArgs(spec, "get", "certificates", "-n", core.NamespaceRegistry, "-o", "json") {
				cmd.RunFunc = func() error {
					if cmd.StdoutW != nil {
						_, _ = cmd.StdoutW.Write([]byte(`{"items":[]}`))
					}
					return nil
				}
			}
			return cmd
		},
	}
	kubectl := core.NewTestKubectlClient(mock)
	swapDefaultKubectlClientForTest(t, kubectl)

	if err := setupTLSPrivateCA(kubectl, zap.NewNop(), setupplan.Plan{}); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	timeoutArg := fmt.Sprintf("--timeout=%s", core.GetCertTimeout())
	var (
		hasCRD       bool
		hasSecret    bool
		hasIssuer    bool
		hasNamespace bool
		hasCert      bool
		hasWait      bool
	)
	for _, cmd := range mock.Commands {
		if commandHasArgs(cmd, "get", "crd", core.CertManagerCRDName) {
			hasCRD = true
		}
		if commandHasArgs(cmd, "get", "secret", "mcp-runtime-ca", "-n", "cert-manager") {
			hasSecret = true
		}
		if commandHasArgs(cmd, "apply", "-f", "config/cert-manager/cluster-issuer.yaml") {
			hasIssuer = true
		}
		if commandHasArgs(cmd, "apply", "-f", "-") {
			hasNamespace = true
		}
		// Registry Certificate is applied via `kubectl apply -f - -n registry` with the
		// manifest piped over stdin, not via `apply -f <path>`.
		if commandHasArgs(cmd, "apply", "-f", "-", "-n", core.NamespaceRegistry) {
			hasCert = true
		}
		if commandHasArgs(cmd, "wait", "--for=condition=Ready", "certificate/registry-cert", "-n", core.NamespaceRegistry, timeoutArg) {
			hasWait = true
		}
	}
	if !hasCRD || !hasSecret || !hasIssuer || !hasNamespace || !hasCert || !hasWait {
		t.Fatalf("missing expected kubectl commands: crd=%t secret=%t issuer=%t namespace=%t cert=%t wait=%t", hasCRD, hasSecret, hasIssuer, hasNamespace, hasCert, hasWait)
	}
}

func TestSetupBundledRegistryInternalTLSCreatesMissingCASecret(t *testing.T) {
	chdirRepoRootForTest(t)

	var created []*core.MockCommand
	mock := &core.MockExecutor{
		CommandFunc: func(spec core.ExecSpec) *core.MockCommand {
			cmd := &core.MockCommand{Args: spec.Args}
			created = append(created, cmd)
			if commandHasArgs(spec, "get", "secret", "mcp-runtime-ca", "-n", "cert-manager") {
				cmd.RunErr = errors.New("missing secret")
			}
			return cmd
		},
	}
	kubectl := core.NewTestKubectlClient(mock)

	err := setupBundledRegistryInternalTLSStep(kubectl, zap.NewNop(), setupplan.Plan{
		RegistryMode: setupplan.RegistryModeBundledHTTPS,
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	var (
		hasSecretApply bool
		hasIssuerApply bool
		hasCertApply   bool
		hasWait        bool
	)
	for _, cmd := range created {
		spec := core.ExecSpec{Args: cmd.Args}
		if commandHasArgs(spec, "apply", "-f", "config/cert-manager/cluster-issuer.yaml") {
			hasIssuerApply = true
		}
		if commandHasArgs(spec, "wait", "--for=condition=Ready", "certificate/registry-internal-cert", "-n", core.NamespaceRegistry, "--timeout=2m0s") {
			hasWait = true
		}
		if !commandHasArgs(spec, "apply", "-f", "-") || cmd.StdinR == nil {
			continue
		}
		data, err := io.ReadAll(cmd.StdinR)
		if err != nil {
			t.Fatalf("read apply stdin: %v", err)
		}
		body := string(data)
		if strings.Contains(body, `"kind":"Secret"`) && strings.Contains(body, `"name":"mcp-runtime-ca"`) {
			hasSecretApply = true
		}
		if strings.Contains(body, "name: registry-internal-cert") && strings.Contains(body, "secretName: registry-internal-tls") {
			hasCertApply = true
		}
	}
	if !hasSecretApply || !hasIssuerApply || !hasCertApply || !hasWait {
		t.Fatalf("missing expected commands: secret=%t issuer=%t cert=%t wait=%t", hasSecretApply, hasIssuerApply, hasCertApply, hasWait)
	}
}

func TestSetupTLSWithKubectlMissingCRD(t *testing.T) {
	mock := &core.MockExecutor{
		CommandFunc: func(spec core.ExecSpec) *core.MockCommand {
			cmd := &core.MockCommand{Args: spec.Args}
			if commandHasArgs(spec, "get", "crd", core.CertManagerCRDName) {
				cmd.RunErr = errors.New("missing crd")
			}
			return cmd
		},
	}
	kubectl := core.NewTestKubectlClient(mock)

	if err := setupTLSPrivateCA(kubectl, zap.NewNop(), setupplan.Plan{}); err == nil {
		t.Fatal("expected error")
	}
}

func TestSetupTLSWithKubectlMissingSecret(t *testing.T) {
	mock := &core.MockExecutor{
		CommandFunc: func(spec core.ExecSpec) *core.MockCommand {
			cmd := &core.MockCommand{Args: spec.Args}
			if commandHasArgs(spec, "get", "secret", "mcp-runtime-ca", "-n", "cert-manager") {
				cmd.RunErr = errors.New("missing secret")
			}
			return cmd
		},
	}
	kubectl := core.NewTestKubectlClient(mock)

	if err := setupTLSPrivateCA(kubectl, zap.NewNop(), setupplan.Plan{}); err == nil {
		t.Fatal("expected error")
	}
}

func TestSetupTLSWithKubectlWaitError(t *testing.T) {

	mock := &core.MockExecutor{
		CommandFunc: func(spec core.ExecSpec) *core.MockCommand {
			cmd := &core.MockCommand{Args: spec.Args}
			if commandHasArgs(spec, "get", "certificates", "-n", core.NamespaceRegistry, "-o", "json") {
				cmd.RunFunc = func() error {
					if cmd.StdoutW != nil {
						_, _ = cmd.StdoutW.Write([]byte(`{"items":[]}`))
					}
					return nil
				}
			}
			if commandHasArgs(spec, "wait", "--for=condition=Ready", "certificate/registry-cert", "-n", core.NamespaceRegistry) {
				cmd.RunErr = errors.New("wait failed")
			}
			return cmd
		},
	}
	kubectl := core.NewTestKubectlClient(mock)
	swapDefaultKubectlClientForTest(t, kubectl)

	if err := setupTLSPrivateCA(kubectl, zap.NewNop(), setupplan.Plan{}); err == nil {
		t.Fatal("expected error")
	}
}
