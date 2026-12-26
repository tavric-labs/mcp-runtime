package platform

import (
	"strings"
	"testing"

	"mcp-runtime/internal/cli/core"
)

func TestSetupNextStepsOrderAndPlatformURL(t *testing.T) {
	previous := core.DefaultCLIConfig
	core.DefaultCLIConfig = &core.CLIConfig{PlatformIngressHost: "platform.example.com"}
	t.Cleanup(func() { core.DefaultCLIConfig = previous })

	out := strings.Join(setupNextSteps(true), "\n")
	last := -1
	for _, want := range []string{
		"Next steps:",
		"mcp-runtime auth login --api-url https://platform.example.com",
		"mcp-runtime status",
		"mcp-runtime cluster diagnostics",
		"mcp-runtime team create first-team",
		"--scope org",
	} {
		at := strings.Index(out, want)
		if at <= last {
			t.Fatalf("next steps missing or out of order at %q:\n%s", want, out)
		}
		last = at
	}
}

func TestSetupNextStepsWithoutConfiguredHost(t *testing.T) {
	previous := core.DefaultCLIConfig
	core.DefaultCLIConfig = &core.CLIConfig{}
	t.Cleanup(func() { core.DefaultCLIConfig = previous })

	out := strings.Join(setupNextSteps(false), "\n")
	if !strings.Contains(out, "--api-url <platform-url>") {
		t.Fatalf("expected placeholder URL:\n%s", out)
	}
}
