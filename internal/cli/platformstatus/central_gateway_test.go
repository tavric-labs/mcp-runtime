package platformstatus_test

import (
	"testing"

	"mcp-runtime/internal/cli/platformstatus"
)

func TestStatusListsCentralGateway(t *testing.T) {
	for _, workload := range platformstatus.DefaultPlatformStatusWorkloads {
		if workload.Kind == "deployment" && workload.Name == "mcp-central-gateway" && workload.Namespace == "mcp-platform" {
			return
		}
	}
	t.Fatal("platform status does not list the central MCP gateway")
}
