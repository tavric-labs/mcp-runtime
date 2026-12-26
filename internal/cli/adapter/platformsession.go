package adapter

import (
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"mcp-runtime/internal/cli/core"
)

const (
	// EnvPlatformURL overrides the platform API base URL used for certificate enrollment.
	EnvPlatformURL = "MCP_PLATFORM_API_URL"
	// EnvAdapterServer / Namespace / Agent identify the enrollment target.
	EnvAdapterServer         = "MCP_RUNTIME_ADAPTER_SERVER"
	EnvAdapterNamespace      = "MCP_RUNTIME_ADAPTER_NAMESPACE"
	EnvAdapterAgent          = "MCP_RUNTIME_ADAPTER_AGENT"
	EnvAdapterAutoRefresh    = "MCP_RUNTIME_ADAPTER_AUTO_REFRESH"
	EnvAdapterRequestedTrust = "MCP_RUNTIME_ADAPTER_REQUESTED_TRUST"
	// EnvMTLSTrustDomain optionally overrides the platform-wide SPIFFE trust domain.
	EnvMTLSTrustDomain = "MCP_TRUST_DOMAIN"
	// adapterRefreshLead is how far in advance of expiry the refresher fires.
	// Keep this above the platform refresh buffer so certificate renewal starts early.
	adapterRefreshLead = 5 * time.Minute
	// adapterRefreshFloor caps retry frequency for short-lived certificates.
	adapterRefreshFloor = 30 * time.Second
)

// platformSessionFlags carries the platform certificate enrollment settings.
type platformSessionFlags struct {
	server         string
	namespace      string
	agent          string
	platformURL    string
	autoRefresh    bool
	requestedTrust string
}

func (f *platformSessionFlags) enabled() bool {
	return f != nil && strings.TrimSpace(f.server) != ""
}

func bindPlatformSessionFlags(cmd *cobra.Command, f *platformSessionFlags) {
	cmd.Flags().StringVar(&f.server, "server", os.Getenv(EnvAdapterServer),
		"Server name; creates a session and client certificate for it (default: $"+EnvAdapterServer+")")
	cmd.Flags().StringVar(&f.namespace, "namespace", os.Getenv(EnvAdapterNamespace),
		"Namespace of the server; defaults to your primary namespace (default: $"+EnvAdapterNamespace+")")
	cmd.Flags().StringVar(&f.agent, "agent-id", os.Getenv(EnvAdapterAgent),
		"Agent ID (agt_...; see mcp-runtime agent list <team-slug>) (default: $"+EnvAdapterAgent+")")
	cmd.Flags().StringVar(&f.platformURL, "platform-url", os.Getenv(EnvPlatformURL),
		"Platform API base URL; overrides the URL stored by mcp-runtime auth login (default: $"+EnvPlatformURL+")")
	cmd.Flags().StringVar(&f.requestedTrust, "requested-trust", os.Getenv(EnvAdapterRequestedTrust),
		"Explicit session trust request: low, medium, or high; capped by the grant (default: low or $"+EnvAdapterRequestedTrust+")")
	cmd.Flags().BoolVar(&f.autoRefresh, "auto-refresh", parseEnvBoolSimple(EnvAdapterAutoRefresh),
		"Renew the in-memory adapter certificate a few minutes before expiry (default: $"+EnvAdapterAutoRefresh+")")
	core.AliasFlags(cmd.Flags(), map[string]string{"agent": "agent-id"})
}

func parseEnvBoolSimple(name string) bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(name))) {
	case "1", "t", "true", "y", "yes", "on":
		return true
	default:
		return false
	}
}
