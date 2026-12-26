// Package ops owns routing for the ops top-level command.
package ops

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"mcp-runtime/internal/cli/core"
)

// New returns the ops command.
func New(runtime *core.Runtime) *cobra.Command {
	return NewWithManager(DefaultManager(runtime))
}

// NewWithManager returns the ops command using the provided manager.
func NewWithManager(mgr *Manager) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "ops",
		Short: "Operate the bundled platform services (admin)",
		Long: `Inspect and operate the bundled platform services: APIs, console, gateway,
data stores and observability.

These commands need admin access to the Kubernetes cluster with kubectl and act
on the current kube context. Platform users can use 'mcp-runtime status' and the
console instead.

Start with 'mcp-runtime ops status', then 'ops logs <component>' or 'ops events'.`,
	}

	statusCmd := &cobra.Command{
		Use:     "status",
		Short:   "Show platform service status",
		Long:    "Shows the status of each bundled platform workload. It changes nothing.\n\nNext: 'mcp-runtime ops logs <component>' for one that is not ready.",
		Example: "  mcp-runtime ops status",
		RunE: func(cmd *cobra.Command, args []string) error {
			return mgr.ShowStatus()
		},
	}

	var follow bool
	var previous bool
	var tail int
	var since string
	logsCmd := &cobra.Command{
		Use:   "logs <component>",
		Short: "View logs for a platform component",
		Long:  "Shows recent logs for one platform component. It changes nothing.\n\n" + componentHelp(),
		Example: `  mcp-runtime ops logs platform-api
  mcp-runtime ops logs gateway --since 10m --follow`,
		Args:      cobra.ExactArgs(1),
		ValidArgs: ComponentKeys(),
		RunE: func(cmd *cobra.Command, args []string) error {
			return mgr.ViewLogs(args[0], follow, previous, tail, since)
		},
	}
	logsCmd.Flags().BoolVar(&follow, "follow", false, "Follow log output")
	logsCmd.Flags().BoolVar(&previous, "previous", false, "Show logs from the previous container instance")
	logsCmd.Flags().IntVar(&tail, "tail", 200, "Number of recent log lines to show (-1 for all)")
	logsCmd.Flags().StringVar(&since, "since", "", "Only return logs newer than a relative duration like 5m or 1h")

	eventsCmd := &cobra.Command{
		Use:     "events",
		Short:   "Show recent Kubernetes events for the platform namespaces",
		Long:    "Lists Kubernetes events in the platform namespaces, oldest first. Use it when a workload will not start. It changes nothing.",
		Example: "  mcp-runtime ops events",
		RunE: func(cmd *cobra.Command, args []string) error {
			return mgr.ShowEvents()
		},
	}

	var localPort int
	var address string
	portForwardCmd := &cobra.Command{
		Use:   "port-forward <target>",
		Short: "Open a platform service on your machine",
		Long:  "Forwards a local port to one platform service until you press Ctrl+C. It changes nothing in the cluster.\n\n" + portTargetHelp(),
		Example: `  mcp-runtime ops port-forward grafana
  mcp-runtime ops port-forward ui --port 9000`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return mgr.PortForwardTarget(args[0], localPort, address)
		},
	}
	portForwardCmd.Flags().IntVar(&localPort, "port", 0, "Local port to bind (defaults to the target service port)")
	portForwardCmd.Flags().StringVar(&address, "address", "127.0.0.1", "Addresses to listen on")

	var restartAll bool
	restartCmd := &cobra.Command{
		Use:   "restart [component]",
		Short: "Restart one or all platform workloads",
		Long: `Restarts platform workloads on the current cluster. It acts immediately and does
not ask for confirmation, so check 'kubectl config current-context' first.

--all restarts every component listed below, including the gateway and data
stores such as ClickHouse and Kafka. Expect interruption, and do not run it
while the platform is serving live traffic. Postgres, the operator, the registry
and the ingress controller are not restarted.

` + componentHelp(),
		Example: `  mcp-runtime ops restart ui
  mcp-runtime ops restart --all`,
		Args: func(cmd *cobra.Command, args []string) error {
			if restartAll && len(args) == 0 {
				return nil
			}
			return cobra.ExactArgs(1)(cmd, args)
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			component := ""
			if len(args) > 0 {
				component = args[0]
			}
			return mgr.Restart(component, restartAll)
		},
	}
	restartCmd.Flags().BoolVar(&restartAll, "all", false, "Restart every platform workload")

	grafanaCmd := &cobra.Command{
		Use:   "grafana",
		Short: "Check or reset the bundled Grafana admin password",
		Long:  "Diagnose and recover the bundled Grafana admin account. The platform ingress gate and Grafana's own login are separate layers: these commands probe from inside the Grafana pod, so they report only the Grafana login layer.\n\nRun 'check' first. Run 'reset-admin-password --yes' only if it reports drift.",
	}
	grafanaCheckCmd := &cobra.Command{
		Use:     "check",
		Short:   "Check that Grafana accepts the configured admin credentials (read-only)",
		Args:    cobra.NoArgs,
		Example: "  mcp-runtime ops grafana check",
		RunE: func(cmd *cobra.Command, args []string) error {
			return mgr.ShowGrafanaCheck()
		},
	}
	var resetYes bool
	grafanaResetCmd := &cobra.Command{
		Use:     "reset-admin-password",
		Short:   "Back up Grafana and reset the persisted admin password to the configured value",
		Long:    "Reset the persisted Grafana admin password to the value in mcp-grafana-credentials. Runs only when drift is detected, backs up the Grafana database first, passes the password to the Grafana CLI over stdin inside the pod, and verifies authenticated API access afterwards. Dashboards and datasources are preserved.",
		Args:    cobra.NoArgs,
		Example: "  mcp-runtime ops grafana reset-admin-password --yes",
		RunE: func(cmd *cobra.Command, args []string) error {
			return mgr.ResetGrafanaAdminPassword(resetYes)
		},
	}
	grafanaResetCmd.Flags().BoolVar(&resetYes, "yes", false, "Confirm the backup and reset")
	grafanaCmd.AddCommand(grafanaCheckCmd, grafanaResetCmd)

	cmd.AddCommand(statusCmd, logsCmd, eventsCmd, portForwardCmd, restartCmd, grafanaCmd)
	return cmd
}

// componentHelp lists the names accepted by logs and restart.
func componentHelp() string {
	return "Components: " + strings.Join(ComponentKeys(), ", ") + "."
}

// portTargetHelp lists the port-forward targets and their default local ports.
func portTargetHelp() string {
	lines := []string{"Targets (default local port):"}
	for _, key := range ComponentKeys() {
		component, err := findPlatformComponent(key)
		if err != nil || component.PortTarget == nil {
			continue
		}
		lines = append(lines, fmt.Sprintf("  %-14s %d", component.Key, component.PortTarget.LocalPort))
	}
	return strings.Join(lines, "\n")
}
