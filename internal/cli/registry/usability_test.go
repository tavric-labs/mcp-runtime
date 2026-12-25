package registry

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"go.uber.org/zap"

	"mcp-runtime/internal/cli/core"
)

func TestRegistryStatusUnreadableClusterError(t *testing.T) {
	cause := errors.New("exit status 1")
	mock := &core.MockExecutor{DefaultErr: cause}
	mgr := NewRegistryManager(core.NewTestKubectlClient(mock), mock, zap.NewNop())
	var buf bytes.Buffer
	setDefaultPrinterWriter(t, &buf)

	err := mgr.CheckRegistryStatus("registry-usability-absent")
	if !errors.Is(err, cause) || !strings.Contains(err.Error(), "could not read the registry") {
		t.Fatalf("error = %v", err)
	}
	if strings.Contains(buf.String(), "deployment not found") {
		t.Fatalf("claims the registry is missing: %s", buf.String())
	}
}

func TestDeployNextStep(t *testing.T) {
	got := deployNextStep("registry.example.com:5000/acme/demo:v1", "tenant")
	want := "Next: mcp-runtime server deploy <name> --scope tenant --image registry.example.com:5000/acme/demo --tag v1"
	if got != want {
		t.Fatalf("next step = %q, want %q", got, want)
	}
}
