// Package credential owns metadata-only secret broker management. It never
// resolves or prints provider secret values.
package credential

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"

	"github.com/spf13/cobra"
	"mcp-runtime/internal/cli/platformapi"
	cb "mcp-runtime/pkg/credentialbroker"
)

func New() *cobra.Command {
	cmd := &cobra.Command{Use: "credential", Short: "Manage credential sources and bindings for servers", Long: `Let a server tool use an upstream credential without showing it to the caller.

A source points to a secret kept by its provider (today: a Kubernetes Secret).
A binding lets named tools of one server use a source for one person and agent.
These commands handle metadata only; secret values are never entered or printed.

Order: source apply, source authorize-kubernetes, then binding apply.
Sign in first: mcp-runtime auth login --api-url <platform-url>`}
	for _, kind := range []string{"sources", "bindings"} {
		group := &cobra.Command{Use: kind[:len(kind)-1], Short: "Manage credential " + kind}
		group.AddCommand(applyCommand(kind), readCommand(kind, false), readCommand(kind, true), deleteCommand(kind))
		if kind == "sources" {
			group.AddCommand(authorizeKubernetesCommand())
		}
		cmd.AddCommand(group)
	}
	cmd.AddCommand(configureCommand())
	return cmd
}

func applyCommand(kind string) *cobra.Command {
	var file string
	long, example := applyHelp(kind)
	cmd := &cobra.Command{Use: "apply", Short: "Create or update metadata from a JSON file", Long: long, Example: example, Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		if file == "" {
			return errors.New("--file is required")
		}
		var r io.Reader = cmd.InOrStdin()
		var f *os.File
		var err error
		if file != "-" {
			f, err = os.Open(file) // #nosec G304 -- explicitly selected local metadata file; raw values and unknown fields are rejected.
			if err != nil {
				return errors.New("credential metadata file unavailable")
			}
			defer f.Close()
			r = f
		}
		raw, err := io.ReadAll(io.LimitReader(r, 64<<10+1))
		if err != nil || len(raw) > 64<<10 {
			return errors.New("credential metadata exceeds 64 KiB")
		}
		var ns, name string
		decoder := json.NewDecoder(bytes.NewReader(raw))
		decoder.DisallowUnknownFields()
		if kind == "sources" {
			var source cb.Source
			if decoder.Decode(&source) != nil {
				return errors.New("invalid source metadata. See `mcp-runtime credential source apply --help` for the expected fields")
			}
			if err = source.Validate(); err != nil {
				return err
			}
			ns, name = source.Namespace, source.Name
		} else {
			var binding cb.Binding
			if decoder.Decode(&binding) != nil {
				return errors.New("invalid binding metadata. See `mcp-runtime credential binding apply --help` for the expected fields")
			}
			if err = binding.Validate(); err != nil {
				return err
			}
			ns, name = binding.Namespace, binding.Name
		}
		if decoder.Decode(&struct{}{}) != io.EOF {
			return errors.New("exactly one metadata object required")
		}
		client, err := platformapi.NewPlatformClient()
		if err != nil {
			return err
		}
		result, err := client.CredentialMetadata(cmd.Context(), http.MethodPut, ns, kind, name, raw, 0)
		if err != nil {
			return err
		}
		return printMetadata(cmd, result)
	}}
	cmd.Flags().StringVar(&file, "file", "", "JSON file, or - for stdin; never secret values (required)")
	return cmd
}

// applyHelp returns the apply help for sources or bindings, with a file example
// that matches docs/credential-broker.md and holds no secret values.
func applyHelp(kind string) (string, string) {
	const revisions = "Create with revision 0; update with the revision returned by get.\nUnknown fields and raw credential values are rejected."
	if kind == "sources" {
		return "Create or update a credential source: a pointer to a secret held by a provider.\nOnly a platform administrator can do this. Set exactly one of team_id or user_id.\n" + revisions + `

Example source.json:
  {
    "namespace": "mcp-team-example",
    "name": "upstream-provider",
    "provider": "kubernetes",
    "resource": "upstream-api-token",
    "key": "token",
    "team_id": "<TEAM_UUID>",
    "revision": 0
  }

Next step: mcp-runtime credential source authorize-kubernetes <name>`,
			"  mcp-runtime credential source apply --file source.json"
	}
	return "Create or update a binding: which server tools may use a credential source,\nfor which person and agent. You must own the namespace and may use the source.\n" + revisions + `

Example binding.json:
  {
    "namespace": "mcp-team-example",
    "name": "upstream-token",
    "source": "upstream-provider",
    "server": "example",
    "server_uid": "<LIVE_SERVER_UID>",
    "tools": ["search"],
    "human_id": "<HUMAN_UUID>",
    "agent_id": "<MANAGED_AGENT_ID>",
    "team_id": "<TEAM_UUID>",
    "header": "X-Mcp-Credential-Token",
    "revision": 0
  }

Get server_uid with: mcp-runtime server get <server> --namespace <namespace>`,
		"  mcp-runtime credential binding apply --file binding.json"
}

func readCommand(kind string, item bool) *cobra.Command {
	var ns string
	use, short := "list", "List metadata visible in a namespace"
	args := cobra.NoArgs
	if item {
		use, short = "get <name>", "Get redacted metadata by name"
		args = cobra.ExactArgs(1)
	}
	cmd := &cobra.Command{Use: use, Short: short, Args: args, RunE: func(cmd *cobra.Command, args []string) error {
		name := ""
		if item {
			name = args[0]
		}
		client, err := platformapi.NewPlatformClient()
		if err != nil {
			return err
		}
		result, err := client.CredentialMetadata(cmd.Context(), http.MethodGet, ns, kind, name, nil, 0)
		if err != nil {
			return err
		}
		if body := string(bytes.TrimSpace(result)); !item && (body == "[]" || body == "null") {
			_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "No credential %s in namespace %s yet. Create one: mcp-runtime credential %s apply --help\n", kind, ns, kind[:len(kind)-1])
		}
		return printMetadata(cmd, result)
	}}
	cmd.Flags().StringVar(&ns, "namespace", "", "Managed namespace (required)")
	_ = cmd.MarkFlagRequired("namespace")
	return cmd
}

func deleteCommand(kind string) *cobra.Command {
	var ns string
	var revision int64
	var yes bool
	cmd := &cobra.Command{Use: "delete <name>", Short: "Delete metadata at its current revision", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		if !yes || revision < 1 {
			return errors.New("--yes and --revision are required; remove bindings before deleting their source")
		}
		client, err := platformapi.NewPlatformClient()
		if err != nil {
			return err
		}
		result, err := client.CredentialMetadata(cmd.Context(), http.MethodDelete, ns, kind, args[0], nil, revision)
		if err != nil {
			return err
		}
		return printMetadata(cmd, result)
	}}
	cmd.Flags().StringVar(&ns, "namespace", "", "Managed namespace (required)")
	_ = cmd.MarkFlagRequired("namespace")
	cmd.Flags().Int64Var(&revision, "revision", 0, "Exact revision returned by get")
	cmd.Flags().BoolVar(&yes, "yes", false, "Confirm metadata deletion")
	return cmd
}

func printMetadata(cmd *cobra.Command, raw json.RawMessage) error {
	var out bytes.Buffer
	if err := json.Indent(&out, raw, "", "  "); err != nil {
		return errors.New("invalid credential metadata response")
	}
	_, err := fmt.Fprintln(cmd.OutOrStdout(), out.String())
	return err
}
