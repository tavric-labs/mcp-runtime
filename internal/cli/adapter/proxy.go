package adapter

import (
	"fmt"
	"net"
	"os"
	"os/signal"
	"syscall"

	"github.com/spf13/cobra"

	"mcp-runtime/internal/agentadapter"
	"mcp-runtime/internal/cli/core"
)

func newProxyCmd(_ *core.Runtime) *cobra.Command {
	var flags identityFlags
	var sessionFlags platformSessionFlags
	var headerFlags headerConfigFlags
	var listenAddr string

	cmd := &cobra.Command{
		Use:   "proxy",
		Short: "Run a local proxy that connects an MCP client to a server",
		Long: `Start a local proxy and point your MCP client at it. It accepts Streamable HTTP
MCP traffic and forwards each request to the server URL in --runtime-url:
https://<mcp-host>/<server>/mcp, shown in the server details in the console.
By default it presents a session's client certificate. It runs until you stop it.
Sign in first, unless you pass certificate files or use header mode.

Use certificate files or provide --server and --agent-id to enroll a certificate at startup.
When the target server enables OAuth, the local MCP client must send Authorization
or --auth-header must provide it. The gateway then binds the verified certificate
identity to the OAuth subject.

Use --auth-mode header for an upstream server that owns credential authentication.
This mode requires verified HTTPS and does not enroll a certificate or create a
platform session. The client can send application credentials directly, or use
--credential-header-env Header-Name=ENV_NAME (repeatable) or --config to inject
local credential sources. Header values are never configured in server metadata.`,
		Example: `  mcp-runtime adapter proxy --runtime-url https://mcp.example.com/workspace-demo/mcp \
    --server workspace-demo --namespace mcp-team-acme \
    --agent-id agt_01arz3ndektsv4rrffq69g5fav --auto-refresh --listen 127.0.0.1:8099`,
		RunE: func(cmd *cobra.Command, _ []string) error {
			resolvedFlags, sources, err := resolveHeaderConfig(cmd, flags, headerFlags)
			if err != nil {
				return err
			}
			cfg, err := resolvedFlags.toProxyConfig(listenAddr)
			if err != nil {
				return err
			}
			cfg.CredentialHeaders = sources
			if cfg.AuthMode != agentadapter.AuthModeHeader && cfg.AuthMode != "" && cfg.AuthMode != agentadapter.AuthModeCertificate {
				return fmt.Errorf("--auth-mode must be certificate or header")
			}
			if cfg.RuntimeURL == nil || cfg.RuntimeURL.Scheme != "https" {
				if cfg.AuthMode == agentadapter.AuthModeHeader {
					return fmt.Errorf("header mode requires an https --runtime-url (or $%s)", agentadapter.EnvRuntimeURL)
				}
				return fmt.Errorf("certificate identity requires an https --runtime-url (or $%s). Use the server URL https://<mcp-host>/<server>/mcp, shown in the server details in the console", agentadapter.EnvRuntimeURL)
			}

			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
			defer stop()

			if cfg.AuthMode == agentadapter.AuthModeHeader {
				if resolvedFlags.tlsClientCert != "" || resolvedFlags.tlsClientKey != "" || sessionFlags.enabled() || sessionFlags.agent != "" || sessionFlags.autoRefresh {
					return fmt.Errorf("header mode cannot use certificate enrollment, client certificates, --agent-id, or --auto-refresh")
				}
			} else {
				transport, stopAuth, err := resolveAuth(ctx, resolvedFlags, &sessionFlags, cfg.Transport, cmd.ErrOrStderr())
				if err != nil {
					return err
				}
				defer stopAuth()
				cfg.Transport = transport
				cfg.CertificateIdentity = true
			}
			if err := cfg.Validate(); err != nil {
				return err
			}

			fmt.Fprintf(cmd.ErrOrStderr(), "mcp-runtime adapter proxy listening on %s -> %s\n",
				cfg.ListenAddr, cfg.RuntimeURL.String())
			fmt.Fprintf(cmd.ErrOrStderr(), "Point your MCP client at %s. Press Ctrl+C to stop.\n", clientURL(cfg.ListenAddr))
			return agentadapter.RunHTTPProxy(ctx, cfg)
		},
	}

	bindIdentityFlags(cmd, &flags)
	bindHeaderConfigFlags(cmd, &flags, &headerFlags)
	bindProxyFlags(cmd, &flags)
	bindPlatformSessionFlags(cmd, &sessionFlags)
	cmd.Flags().StringVar(&listenAddr, "listen", os.Getenv(agentadapter.EnvListenAddr),
		"Local listen address (default: $"+agentadapter.EnvListenAddr+" or "+agentadapter.DefaultListenAddr+")")
	return cmd
}

// clientURL is the address a local MCP client connects to. The proxy forwards
// every MCP path to the server URL; a wildcard listen host is reached on loopback.
func clientURL(listen string) string {
	host, port, err := net.SplitHostPort(listen)
	if err != nil {
		return "http://" + listen + "/mcp"
	}
	if ip := net.ParseIP(host); host == "" || (ip != nil && ip.IsUnspecified()) {
		host = "127.0.0.1"
	}
	return "http://" + net.JoinHostPort(host, port) + "/mcp"
}
