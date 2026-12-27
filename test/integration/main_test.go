package integration

import (
	"os"
	"testing"

	"mcp-runtime/test/integration/harness"
)

// TestMain starts one envtest control plane and one manager for the package.
func TestMain(m *testing.M) {
	os.Exit(harness.Start(m))
}
