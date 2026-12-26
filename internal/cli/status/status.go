// Package status owns the quick platform API readiness check.
package status

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"mcp-runtime/internal/cli/authfile"
	"mcp-runtime/internal/cli/core"
	"mcp-runtime/internal/cli/platformapi"
)

// New returns the status command.
func New(_ *core.Runtime) *cobra.Command {
	return &cobra.Command{
		Use:   "status",
		Short: "Check your sign-in and that the platform API is reachable",
		Long: `Check that the platform API is reachable and accepts your saved sign-in, with a
five-second timeout. Run it after "mcp-runtime auth login", or when another
command fails to reach the platform.

Results:
  READY           the platform API answered and accepted your sign-in
  LOGIN REQUIRED  you are not signed in, or your sign-in was rejected
  NOT CONFIGURED  the platform API URL is missing or cannot be used
  NOT READY       the check failed; see the error for the cause

The result line (Status: ...) goes to stdout and the cause goes to stderr. The exit
code is 1 whenever the result is not READY.

This does not check cluster health. Administrators can use
"mcp-runtime cluster diagnostics" and "mcp-runtime ops status".

Next step: mcp-runtime server list`,
		Example: "  mcp-runtime status",
		Args:    cobra.NoArgs,
		RunE:    showPlatformStatus,
	}
}

func showPlatformStatus(cmd *cobra.Command, _ []string) error {
	_, base, _, err := authfile.ResolveToken()
	if err != nil {
		fmt.Fprintln(cmd.OutOrStdout(), "Status: LOGIN REQUIRED")
		return fmt.Errorf("load platform credentials: %w; run `mcp-runtime auth login --api-url <platform-url>`", err)
	}
	client, err := platformapi.NewPlatformClient()
	if err != nil {
		fmt.Fprintln(cmd.OutOrStdout(), "Status: NOT CONFIGURED")
		return err
	}
	base = platformapi.NormalizeBaseURL(base)
	fmt.Fprintln(cmd.OutOrStdout(), "Platform:", base)
	ctx, cancel := context.WithTimeout(cmd.Context(), 5*time.Second)
	defer cancel()
	if err := client.ValidateCredentials(ctx); err != nil {
		if strings.Contains(err.Error(), "API 401:") || strings.Contains(err.Error(), "HTTP 401") {
			fmt.Fprintln(cmd.OutOrStdout(), "Status: LOGIN REQUIRED")
			return fmt.Errorf("saved platform credentials were rejected; run `mcp-runtime auth login --api-url %s`: %w", base, err)
		}
		fmt.Fprintln(cmd.OutOrStdout(), "Status: NOT READY")
		return fmt.Errorf("platform API check failed (check the platform URL and network): %w", err)
	}
	fmt.Fprintln(cmd.OutOrStdout(), "Status: READY")
	fmt.Fprintln(cmd.ErrOrStderr(), "Next: mcp-runtime server list")
	return nil
}
