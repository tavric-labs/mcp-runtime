package access

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"mcp-runtime/internal/cli/core"
	kubeapply "mcp-runtime/internal/cli/kube"
	"mcp-runtime/internal/cli/kubeerr"
	"mcp-runtime/internal/cli/platformapi"
	"mcp-runtime/pkg/policy"
)

type explainOptions struct {
	Server     string
	Namespace  string
	HumanID    string
	AgentID    string
	TeamID     string
	SessionID  string
	Tool       string
	RPCMethod  string
	PolicyFile string
	TokenFile  string
	TokenEnv   string
	JSON       bool
}

// explainOutput is the stable, scriptable result of access explain. Its field
// names intentionally follow the gateway audit payload vocabulary.
type explainOutput struct {
	Decision                string       `json:"decision"`
	Status                  int          `json:"status"`
	Reason                  string       `json:"reason"`
	Server                  string       `json:"server"`
	Namespace               string       `json:"namespace"`
	RPCMethod               string       `json:"rpc_method"`
	Extension               string       `json:"extension,omitempty"`
	ToolName                string       `json:"tool_name,omitempty"`
	HumanID                 string       `json:"human_id,omitempty"`
	AgentID                 string       `json:"agent_id,omitempty"`
	TeamID                  string       `json:"subject_team_id,omitempty"`
	SessionID               string       `json:"session_id,omitempty"`
	PolicyVersion           string       `json:"policy_version,omitempty"`
	PolicyRevision          string       `json:"policy_revision,omitempty"`
	MatchedGrant            string       `json:"matched_grant,omitempty"`
	MatchedGrantNamespace   string       `json:"matched_grant_namespace,omitempty"`
	MatchedRule             *explainRule `json:"matched_rule,omitempty"`
	MatchedSession          string       `json:"matched_session,omitempty"`
	MatchedSessionNamespace string       `json:"matched_session_namespace,omitempty"`
	RequiredTrust           string       `json:"required_trust,omitempty"`
	RequiredSideEffect      string       `json:"required_side_effect,omitempty"`
	RiskLevel               string       `json:"risk_level,omitempty"`
	AdminTrust              string       `json:"admin_trust,omitempty"`
	ConsentedTrust          string       `json:"consented_trust,omitempty"`
	EffectiveTrust          string       `json:"effective_trust,omitempty"`
	IdentitySource          string       `json:"identity_source,omitempty"`
	Note                    string       `json:"note"`
}

type explainRule struct {
	Name          string `json:"name"`
	Decision      string `json:"decision,omitempty"`
	RequiredTrust string `json:"required_trust,omitempty"`
}

func newExplainCmd(mgr *AccessManager) *cobra.Command {
	opts := explainOptions{RPCMethod: "tools/call"}
	cmd := &cobra.Command{
		Use:   "explain",
		Short: "Check whether a tool call would be allowed",
		Long: `Check whether a tool call would be allowed or denied, and why, without sending
any traffic. The request is evaluated against the rendered gateway policy. Use
it to debug a grant before or after you apply it.

Sign in first: mcp-runtime auth login --api-url <platform-url>
A server that requires agent sessions denies a request without one, so also
pass --session and the --agent-id it was issued to.
In the console: Access control.

Policy source
  The default is the live rendered policy for --server. Use --policy-file to
  evaluate a local rendered policy document instead.

Identity
  For tools/call, name at least one of --human, --agent or --team (the same
  values that access grant init takes as --human-id, --agent-id and
  --team-id), or use --token-file or --token-env to take the human identity
  from a token's sub claim. The signature is not verified and nothing else from the token is
  printed. Explain evaluates the identity you supply, while the gateway
  evaluates the sub claim of the token the client presents.

Sessions
  A server that requires agent sessions denies a request without one, so also
  pass --session and the --agent it was issued to. The session is read from the
  platform API, and the human, agent or team you do not name is taken from it,
  as the gateway does. session_not_found for a session that access session list
  shows means that an identity you named differs from the session's subject.

Exit status
  An allowed decision exits with status 0. A denied decision is printed and
  exits with status 1.`,
		Example: `  mcp-runtime access explain --server workspace-demo --namespace mcp-team-acme \
    --human-id alice@example.com --tool write-file
  mcp-runtime access explain --server workspace-demo --namespace mcp-team-acme \
    --human-id alice@example.com --tool write-file --policy-file candidate-policy.json --json
  mcp-runtime access explain --server workspace-demo --namespace mcp-team-acme \
    --agent-id agt_01arz3ndektsv4rrffq69g5fav --session <session-id> --tool write-file`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return mgr.ExplainAccess(opts, cmd.OutOrStdout())
		},
	}
	cmd.Flags().StringVar(&opts.Server, "server", "", "Server name (required)")
	cmd.Flags().StringVar(&opts.Namespace, "namespace", core.DefaultServerNamespace, "Namespace of the server; team servers use mcp-team-<team-slug>")
	cmd.Flags().StringVar(&opts.HumanID, "human-id", "", "Human ID: platform user ID or the sub claim from your identity provider")
	cmd.Flags().StringVar(&opts.AgentID, "agent-id", "", "Agent ID (agt_...; see mcp-runtime agent list <team-slug>)")
	cmd.Flags().StringVar(&opts.TeamID, "team-id", "", "Team ID, not the slug (see mcp-runtime agent get <agent-id>)")
	cmd.Flags().StringVar(&opts.SessionID, "session", "", "Agent session ID to evaluate")
	cmd.Flags().StringVar(&opts.Tool, "tool", "", "Tool name to evaluate")
	cmd.Flags().StringVar(&opts.RPCMethod, "rpc-method", opts.RPCMethod, "MCP JSON-RPC method to evaluate")
	cmd.Flags().StringVar(&opts.TokenFile, "token-file", "", "File containing a JWT; its sub claim is used as the human identity")
	cmd.Flags().StringVar(&opts.TokenEnv, "token-env", "", "Environment variable containing a JWT; its sub claim is used as the human identity")
	cmd.Flags().StringVar(&opts.PolicyFile, "policy-file", "", "Local rendered policy JSON file (skips live policy lookup)")
	cmd.Flags().BoolVar(&opts.JSON, "json", false, "Print a JSON decision for scripting")
	_ = cmd.MarkFlagRequired("server")
	core.AliasFlags(cmd.Flags(), core.IdentityFlagAliases)
	return cmd
}

// ExplainAccess evaluates a hypothetical request against a local or live
// rendered policy document and writes a human or JSON explanation to out.
func (m *AccessManager) ExplainAccess(opts explainOptions, out io.Writer) error {
	server, namespace, err := core.ValidateK8sNameAndNamespace("server name", core.ErrInvalidServerName, opts.Server, opts.Namespace)
	if err != nil {
		return err
	}

	tokenSubject, err := resolveTokenSubject(opts.TokenFile, opts.TokenEnv)
	if err != nil {
		return err
	}
	humanID := strings.TrimSpace(opts.HumanID)
	identitySource := ""
	if tokenSubject != "" {
		if humanID != "" {
			return core.NewWithBase(nil, "--human-id cannot be combined with --token-file or --token-env; the token's sub is the human identity")
		}
		humanID = tokenSubject
		identitySource = "token"
	}
	identity := policy.Identity{
		HumanID:   policy.HumanID(humanID),
		AgentID:   policy.AgentID(strings.TrimSpace(opts.AgentID)),
		TeamID:    policy.TeamID(strings.TrimSpace(opts.TeamID)),
		SessionID: policy.SessionID(strings.TrimSpace(opts.SessionID)),
	}
	rpcMethod, err := core.ValidateManifestField("rpc method", opts.RPCMethod)
	if err != nil {
		return err
	}
	toolName := strings.TrimSpace(opts.Tool)
	if rpcMethod == "tools/call" {
		if identity.HumanID == "" && identity.AgentID == "" && identity.TeamID == "" {
			return core.NewWithBase(nil, "one of --human-id, --agent-id, or --team-id is required for tools/call")
		}
		if toolName == "" {
			return core.NewWithBase(nil, "--tool is required when --rpc-method is tools/call")
		}
		if _, err := core.ValidateManifestField("tool", toolName); err != nil {
			return err
		}
	}

	doc, err := m.loadExplainPolicy(context.Background(), server, namespace, opts.PolicyFile)
	if err != nil {
		return err
	}
	if string(doc.Server.Name) != server || string(doc.Server.Namespace) != namespace {
		return core.NewWithBase(nil, fmt.Sprintf("policy server is %s/%s, want %s/%s", doc.Server.Namespace, doc.Server.Name, namespace, server))
	}
	var binding *policy.Binding
	if doc.Session != nil && doc.Session.Store == "platform" && identity.SessionID != "" {
		if m.useKube {
			return fmt.Errorf("platform sessions require the platform API; omit --use-kube")
		}
		client, err := platformapi.NewPlatformClient()
		if err != nil {
			return err
		}
		session, err := client.GetSession(context.Background(), namespace, string(identity.SessionID))
		if err != nil {
			return err
		}
		if string(session.ServerRef.Name) != server || (session.ServerRef.Namespace != "" && string(session.ServerRef.Namespace) != namespace) || session.ServerUID != doc.Server.UID {
			return fmt.Errorf("session does not belong to the policy's server deployment")
		}
		// The gateway takes the caller's human, agent and team from the session
		// it accepted (authenticateAdapterCertificate), so do the same for the
		// subject fields that were not named. A named field that differs still
		// fails the session match below.
		if identity.HumanID == "" {
			identity.HumanID = policy.HumanID(session.Subject.HumanID)
		}
		if identity.AgentID == "" {
			identity.AgentID = policy.AgentID(session.Subject.AgentID)
		}
		if identity.TeamID == "" {
			identity.TeamID = policy.TeamID(session.Subject.TeamID)
		}
		binding = &policy.Binding{Name: policy.SessionID(session.Name), Namespace: policy.Namespace(session.Namespace), HumanID: policy.HumanID(session.Subject.HumanID), AgentID: policy.AgentID(session.Subject.AgentID), TeamID: policy.TeamID(session.Subject.TeamID), ConsentedTrust: string(session.ConsentedTrust), Revoked: session.Revoked, PolicyVersion: session.PolicyVersion}
		if session.ExpiresAt != nil {
			binding.ExpiresAt = session.ExpiresAt.UTC().Format(time.RFC3339)
		}
	}
	decision := policy.Authorize(doc, policy.Request{
		Identity:  identity,
		RPCMethod: rpcMethod,
		ToolName:  policy.ToolName(toolName),
		Session:   binding,
	}, time.Now())
	result := newExplainOutput(doc, decision, server, namespace, rpcMethod, toolName, identity)
	result.IdentitySource = identitySource
	if err := writeExplainOutput(out, result, opts.JSON); err != nil {
		return err
	}
	if !decision.Allowed {
		message := fmt.Sprintf("policy denied: %s (status %d)", decision.Reason, decision.Status)
		if binding != nil && decision.Reason == "session_not_found" {
			// The session was read from the platform, so only its subject can differ.
			message += fmt.Sprintf(": session %s/%s exists, but it was issued to a different subject than the --human-id, --agent-id or --team-id given. Compare with: mcp-runtime access session get %s --namespace %s", binding.Namespace, binding.Name, binding.Name, binding.Namespace)
		}
		return core.NewWithBase(nil, message)
	}
	return nil
}

func (m *AccessManager) loadExplainPolicy(ctx context.Context, server, namespace, file string) (*policy.Document, error) {
	var (
		data []byte
		err  error
	)
	if strings.TrimSpace(file) != "" {
		path, pathErr := kubeapply.ResolveRegularFilePath(file)
		if pathErr != nil {
			return nil, pathErr
		}
		data, err = kubeapply.ReadFileAtPath(path)
	} else {
		plat, useKube, resolveErr := platformapi.ResolvePlatformOrKube(m.useKube)
		if resolveErr != nil {
			return nil, resolveErr
		}
		if !useKube {
			data, err = plat.GetRuntimePolicy(ctx, namespace, server)
		} else {
			configMapName := policy.ConfigMapName(server)
			args := []string{"get", "configmap", configMapName, "-n", namespace, "-o", `go-template={{index .data "policy.json"}}`}
			data, err = m.kubectl.Output(args)
			if err != nil {
				err = fmt.Errorf("%s: %w", kubeerr.DirectModeFailureMessage(fmt.Sprintf("failed to inspect rendered policy for server %q in namespace %q", server, namespace), err.Error()), err)
			}
		}
	}
	if err != nil {
		return nil, fmt.Errorf("read policy: %w", err)
	}

	var doc policy.Document
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil, fmt.Errorf("decode policy JSON: %w", err)
	}
	if err := policy.Validate(&doc); err != nil {
		return nil, wrapSchemaVersionError(fmt.Errorf("invalid rendered policy: %w", err))
	}
	return &doc, nil
}

func newExplainOutput(doc *policy.Document, decision policy.Decision, server, namespace, rpcMethod, toolName string, identity policy.Identity) explainOutput {
	result := explainOutput{
		Decision:                policy.DefaultDecision,
		Status:                  decision.Status,
		Reason:                  decision.Reason,
		Server:                  server,
		Namespace:               namespace,
		RPCMethod:               rpcMethod,
		Extension:               policy.ExtensionForMethod(rpcMethod),
		ToolName:                toolName,
		HumanID:                 string(identity.HumanID),
		AgentID:                 string(identity.AgentID),
		TeamID:                  string(identity.TeamID),
		SessionID:               string(identity.SessionID),
		PolicyVersion:           decision.PolicyVersion,
		PolicyRevision:          doc.Revision,
		MatchedGrant:            decision.MatchedGrant,
		MatchedGrantNamespace:   decision.MatchedGrantNamespace,
		MatchedSession:          decision.MatchedSession,
		MatchedSessionNamespace: decision.MatchedSessionNamespace,
		RequiredTrust:           decision.RequiredTrust,
		RequiredSideEffect:      decision.RequiredSideEffect,
		RiskLevel:               decision.RiskLevel,
		AdminTrust:              decision.AdminTrust,
		ConsentedTrust:          decision.ConsentedTrust,
		EffectiveTrust:          decision.EffectiveTrust,
		Note:                    explainIdentityNote,
	}
	if decision.Allowed {
		result.Decision = "allow"
	}
	result.MatchedRule = matchedExplainRule(doc, decision, toolName)
	return result
}

func matchedExplainRule(doc *policy.Document, decision policy.Decision, toolName string) *explainRule {
	if doc == nil || decision.MatchedGrant == "" || toolName == "" {
		return nil
	}
	for _, grant := range doc.Grants {
		if grant.Name != decision.MatchedGrant || string(grant.Namespace) != decision.MatchedGrantNamespace {
			continue
		}
		for _, rule := range grant.ToolRules {
			if string(rule.Name) == toolName {
				return &explainRule{Name: string(rule.Name), Decision: rule.Decision, RequiredTrust: rule.RequiredTrust}
			}
		}
	}
	return nil
}

func writeExplainOutput(out io.Writer, result explainOutput, asJSON bool) error {
	if out == nil {
		out = os.Stdout
	}
	if asJSON {
		data, err := json.MarshalIndent(result, "", "  ")
		if err != nil {
			return fmt.Errorf("encode explanation: %w", err)
		}
		_, err = fmt.Fprintln(out, string(data))
		return err
	}
	_, err := fmt.Fprintf(out, "decision: %s (%d)\nreason: %s\nserver: %s/%s\nrpc method: %s\n", result.Decision, result.Status, result.Reason, result.Namespace, result.Server, result.RPCMethod)
	if err != nil {
		return err
	}
	if result.Extension != "" {
		if _, err := fmt.Fprintf(out, "extension: %s\n", result.Extension); err != nil {
			return err
		}
	}
	if result.IdentitySource == "token" {
		if _, err := fmt.Fprintf(out, "human: %s (sub claim from token)\n", result.HumanID); err != nil {
			return err
		}
	}
	if result.ToolName != "" {
		if _, err := fmt.Fprintf(out, "tool: %s\n", result.ToolName); err != nil {
			return err
		}
	}
	if result.MatchedGrant != "" {
		if _, err := fmt.Fprintf(out, "matched grant: %s/%s\n", result.MatchedGrantNamespace, result.MatchedGrant); err != nil {
			return err
		}
	}
	if result.MatchedRule != nil {
		if _, err := fmt.Fprintf(out, "matched rule: %s -> %s\n", result.MatchedRule.Name, result.MatchedRule.Decision); err != nil {
			return err
		}
	}
	if result.MatchedSession != "" {
		if _, err := fmt.Fprintf(out, "matched session: %s/%s\n", result.MatchedSessionNamespace, result.MatchedSession); err != nil {
			return err
		}
	}
	if result.AdminTrust != "" || result.ConsentedTrust != "" || result.EffectiveTrust != "" {
		if _, err := fmt.Fprintf(out, "trust: admin=%s consented=%s effective=%s\n", result.AdminTrust, result.ConsentedTrust, result.EffectiveTrust); err != nil {
			return err
		}
	}
	if result.PolicyVersion != "" {
		if _, err := fmt.Fprintf(out, "policy version: %s\n", result.PolicyVersion); err != nil {
			return err
		}
	}
	if _, err = fmt.Fprintf(out, "policy revision: %s\n", result.PolicyRevision); err != nil {
		return err
	}
	_, err = fmt.Fprintf(out, "note: %s\n", result.Note)
	return err
}
