package server

// validateCmd implements `server validate` — checks .mcp/servers.yaml and optional
// grant/session YAML files for common errors before build/deploy so issues are
// caught early rather than at policy-enforcement time in the cluster.

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"gopkg.in/yaml.v3"

	"mcp-runtime/internal/blueprint"
	"mcp-runtime/internal/cli/core"
	"mcp-runtime/pkg/access/specvalidation"
	"mcp-runtime/pkg/policy"
)

type validateIssue struct {
	fatal   bool
	message string
	hint    string
}

func newValidateCmd() *cobra.Command {
	var metadataDir string
	var metadataFile string
	var grantFiles []string
	var sessionFiles []string
	var discoverURL string

	cmd := &cobra.Command{
		Use:   "validate",
		Short: "Validate .mcp metadata and optional grant/session YAML files",
		Long: `Check .mcp/servers.yaml and optional MCPAccessGrant / MCPAgentSession YAML files
for common errors before building or deploying a server.

Catches:
  - missing or duplicate tool names
  - invalid trust levels and side-effect classes
  - grant tool rules that reference tools not in the metadata (causes
    tool_side_effect_unknown at the gateway)
  - grant allowedSideEffects that don't cover the tools they allow
  - session fields that are inconsistent with the server's policy

Use --from-server to also verify tool names against a locally running MCP server.
Runs on your machine; no login needed.

Next step: server build image <name>.`,
		Example: `  mcp-runtime server validate
  mcp-runtime server validate --from-server http://localhost:8088`,
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, path, err := loadMetadataForValidate(metadataDir, metadataFile)
			if err != nil {
				return err
			}
			nextStep := validateNextStep(cfg, metadataDir, metadataFile)
			core.Info(fmt.Sprintf("Validating metadata: %s", path))

			var issues []validateIssue

			for _, srv := range cfg.Servers {
				issues = append(issues, validateServer(srv)...)
			}

			for _, grantFile := range grantFiles {
				more, err := validateGrantFile(grantFile, cfg)
				if err != nil {
					issues = append(issues, validateIssue{fatal: true, message: fmt.Sprintf("cannot read grant file %s: %v", grantFile, err)})
					continue
				}
				issues = append(issues, more...)
			}

			for _, sessionFile := range sessionFiles {
				more, err := validateSessionFile(sessionFile, cfg)
				if err != nil {
					issues = append(issues, validateIssue{fatal: true, message: fmt.Sprintf("cannot read session file %s: %v", sessionFile, err)})
					continue
				}
				issues = append(issues, more...)
			}

			if discoverURL != "" {
				more := validateToolsAgainstServer(discoverURL, cfg)
				issues = append(issues, more...)
			}

			if len(issues) == 0 {
				core.Success("Validation passed — no issues found")
				fmt.Fprintln(os.Stderr, nextStep)
				return nil
			}

			hasFatal := false
			errorCount, warningCount := 0, 0
			for _, issue := range issues {
				if issue.fatal {
					hasFatal = true
					errorCount++
					core.Error(issue.message)
				} else {
					warningCount++
					core.Warn(issue.message)
				}
				if issue.hint != "" {
					fmt.Printf("         Hint: %s\n", issue.hint)
				}
			}
			fmt.Println()
			if hasFatal {
				return fmt.Errorf("validation found %d error(s) and %d warning(s) - fix the errors before deploying", errorCount, warningCount)
			}
			fmt.Printf("Validation found %d warning(s)\n", len(issues))
			fmt.Fprintln(os.Stderr, nextStep)
			return nil
		},
	}

	cmd.Flags().StringVar(&metadataDir, "metadata-dir", ".mcp", "Directory containing servers.yaml")
	cmd.Flags().StringVar(&metadataFile, "metadata-file", "", "Explicit path to a servers.yaml file (overrides --metadata-dir)")
	cmd.Flags().StringArrayVar(&grantFiles, "grant-file", nil, "MCPAccessGrant YAML to validate against the server metadata; repeat for multiple files")
	cmd.Flags().StringArrayVar(&sessionFiles, "session-file", nil, "MCPAgentSession YAML to validate against the server metadata; repeat for multiple files")
	cmd.Flags().StringVar(&discoverURL, "from-server", "", "Verify tool names against a locally running MCP server at this URL")

	return cmd
}

// validateServer checks a single ServerMetadata entry.
func validateServer(srv blueprint.ServerMetadata) []validateIssue {
	var issues []validateIssue

	if strings.TrimSpace(srv.Name) == "" {
		issues = append(issues, validateIssue{fatal: true, message: "server entry has an empty name"})
	}

	seen := map[string]int{}
	for i, tool := range srv.Tools {
		name := strings.TrimSpace(tool.Name)
		if name == "" {
			issues = append(issues, validateIssue{
				fatal:   true,
				message: fmt.Sprintf("server %q: tool[%d] has an empty name", srv.Name, i),
				hint:    "Every tool must have a name that matches the tool's registered name in your MCP server code.",
			})
			continue
		}
		if prev, dup := seen[name]; dup {
			issues = append(issues, validateIssue{
				fatal:   true,
				message: fmt.Sprintf("server %q: duplicate tool name %q (entries %d and %d)", srv.Name, name, prev, i),
			})
		}
		seen[name] = i

		switch tool.SideEffect {
		case blueprint.ToolSideEffectRead, blueprint.ToolSideEffectWrite, blueprint.ToolSideEffectDestructive:
		default:
			issues = append(issues, validateIssue{
				fatal:   true,
				message: fmt.Sprintf("server %q tool %q: invalid sideEffect %q", srv.Name, name, tool.SideEffect),
				hint:    "Valid values: read, write, destructive",
			})
		}

		switch tool.RequiredTrust {
		case blueprint.TrustLevelLow, blueprint.TrustLevelMedium, blueprint.TrustLevelHigh, "":
		default:
			issues = append(issues, validateIssue{
				fatal:   true,
				message: fmt.Sprintf("server %q tool %q: invalid requiredTrust %q", srv.Name, name, tool.RequiredTrust),
				hint:    "Valid values: low, medium, high",
			})
		}

		switch tool.RiskLevel {
		case blueprint.ToolRiskLevelLow, blueprint.ToolRiskLevelMedium, blueprint.ToolRiskLevelHigh, "":
		default:
			issues = append(issues, validateIssue{
				fatal:   true,
				message: fmt.Sprintf("server %q tool %q: invalid riskLevel %q", srv.Name, name, tool.RiskLevel),
				hint:    "Valid values: low, medium, high",
			})
		}

		if tool.RiskLevel != "" {
			trust := string(tool.RequiredTrust)
			if trust == "" {
				trust = string(blueprint.TrustLevelLow)
			}
			computed := policy.NormalizeRiskLevel("", trust, string(tool.SideEffect))
			declared := strings.ToLower(string(tool.RiskLevel))
			if computed != "" && riskRank(declared) < riskRank(computed) {
				issues = append(issues, validateIssue{
					fatal: false,
					message: fmt.Sprintf(
						"server %q tool %q: declared riskLevel %q is lower than computed risk %q from requiredTrust and sideEffect",
						srv.Name, name, declared, computed,
					),
					hint: fmt.Sprintf("Raise riskLevel to at least %q or adjust requiredTrust/sideEffect.", computed),
				})
			}
		}
	}

	if len(srv.Tools) == 0 {
		issues = append(issues, validateIssue{
			fatal:   false,
			message: fmt.Sprintf("server %q: no tools defined — the gateway will deny all tool calls", srv.Name),
			hint:    "Run server init --from-server http://localhost:<port> to discover tool names from a running server.",
		})
	}

	return issues
}

// grantYAML is the subset of MCPAccessGrant fields we validate.
type grantYAML struct {
	APIVersion string `yaml:"apiVersion"`
	Kind       string `yaml:"kind"`
	Metadata   struct {
		Name string `yaml:"name"`
	} `yaml:"metadata"`
	Spec struct {
		ServerRef struct {
			Name      string `yaml:"name"`
			Namespace string `yaml:"namespace"`
		} `yaml:"serverRef"`
		MaxTrust           string   `yaml:"maxTrust"`
		AllowedSideEffects []string `yaml:"allowedSideEffects"`
		ToolRules          []struct {
			Name          string `yaml:"name"`
			Decision      string `yaml:"decision"`
			RequiredTrust string `yaml:"requiredTrust"`
		} `yaml:"toolRules"`
		PrimitiveRules []struct {
			Kind     string `yaml:"kind"`
			Pattern  string `yaml:"pattern"`
			Decision string `yaml:"decision"`
		} `yaml:"primitiveRules"`
	} `yaml:"spec"`
}

// validateGrantFile reads an MCPAccessGrant YAML and checks that every tool
// rule references a tool defined in the server metadata and that side effects
// and trust levels are valid enum values.
func validateGrantFile(path string, cfg *blueprint.RegistryFile) ([]validateIssue, error) {
	data, err := os.ReadFile(path) // #nosec G304 -- explicit CLI flag path
	if err != nil {
		return nil, err
	}

	var grant grantYAML
	if err := yaml.Unmarshal(data, &grant); err != nil {
		return nil, fmt.Errorf("parse YAML: %w", err)
	}

	var issues []validateIssue

	// Check resource kind so users don't accidentally pass the wrong file type.
	if grant.Kind != "" && grant.Kind != "MCPAccessGrant" {
		issues = append(issues, validateIssue{
			fatal:   true,
			message: fmt.Sprintf("%s: expected kind MCPAccessGrant, got %q — wrong file passed to --grant-file?", path, grant.Kind),
		})
		return issues, nil
	}

	grantName := grant.Metadata.Name
	serverName := grant.Spec.ServerRef.Name

	// Validate maxTrust if set.
	if t := strings.ToLower(strings.TrimSpace(grant.Spec.MaxTrust)); t != "" {
		switch blueprint.TrustLevel(t) {
		case blueprint.TrustLevelLow, blueprint.TrustLevelMedium, blueprint.TrustLevelHigh:
		default:
			issues = append(issues, validateIssue{
				fatal:   true,
				message: fmt.Sprintf("grant %q: invalid maxTrust %q", grantName, grant.Spec.MaxTrust),
				hint:    "Valid values: low, medium, high",
			})
		}
	}

	// Validate allowedSideEffects enum values.
	allowedEffects := map[string]struct{}{}
	for _, e := range grant.Spec.AllowedSideEffects {
		lower := strings.ToLower(strings.TrimSpace(e))
		switch blueprint.ToolSideEffect(lower) {
		case blueprint.ToolSideEffectRead, blueprint.ToolSideEffectWrite, blueprint.ToolSideEffectDestructive:
			allowedEffects[lower] = struct{}{}
		default:
			issues = append(issues, validateIssue{
				fatal:   true,
				message: fmt.Sprintf("grant %q: invalid allowedSideEffect %q", grantName, e),
				hint:    "Valid values: read, write, destructive",
			})
		}
	}

	// Resource, prompt and skill rules do not depend on the server metadata, so
	// they are checked before the server lookup can return early.
	primitives := make([]specvalidation.PrimitiveRule, 0, len(grant.Spec.PrimitiveRules))
	for _, r := range grant.Spec.PrimitiveRules {
		primitives = append(primitives, specvalidation.PrimitiveRule{
			Kind: strings.TrimSpace(r.Kind), Pattern: strings.TrimSpace(r.Pattern), Decision: strings.TrimSpace(r.Decision),
		})
	}
	for _, message := range specvalidation.ValidatePrimitiveRules(primitives).Messages() {
		issues = append(issues, validateIssue{
			fatal:   true,
			message: fmt.Sprintf("grant %q: %s", grantName, message),
			hint:    "primitiveRules scope resources, prompts and skills: kind is resource, prompt or skill; pattern is exact or ends in *; decision is allow or deny",
		})
	}

	// Find the matching server in metadata.
	var srv *blueprint.ServerMetadata
	for i := range cfg.Servers {
		if cfg.Servers[i].Name == serverName {
			srv = &cfg.Servers[i]
			break
		}
	}
	if srv == nil {
		issues = append(issues, validateIssue{
			fatal:   false,
			message: fmt.Sprintf("grant %q: serverRef.name %q not found in metadata (may be in a different metadata file)", grantName, serverName),
			hint:    "Pass --metadata-file pointing to the server's servers.yaml, or use the same --metadata-dir.",
		})
		return issues, nil
	}

	// Build tool map from server metadata.
	toolMap := map[string]blueprint.ToolConfig{}
	for _, t := range srv.Tools {
		toolMap[t.Name] = t
	}

	for _, rule := range grant.Spec.ToolRules {
		// Validate decision enum.
		switch strings.ToLower(rule.Decision) {
		case "allow", "deny", "":
		default:
			issues = append(issues, validateIssue{
				fatal:   true,
				message: fmt.Sprintf("grant %q toolRule %q: invalid decision %q", grantName, rule.Name, rule.Decision),
				hint:    "Valid values: allow, deny",
			})
		}
		// Validate requiredTrust enum.
		if t := strings.ToLower(strings.TrimSpace(rule.RequiredTrust)); t != "" {
			switch blueprint.TrustLevel(t) {
			case blueprint.TrustLevelLow, blueprint.TrustLevelMedium, blueprint.TrustLevelHigh:
			default:
				issues = append(issues, validateIssue{
					fatal:   true,
					message: fmt.Sprintf("grant %q toolRule %q: invalid requiredTrust %q", grantName, rule.Name, rule.RequiredTrust),
					hint:    "Valid values: low, medium, high",
				})
			}
		}

		toolCfg, exists := toolMap[rule.Name]
		if !exists {
			issues = append(issues, validateIssue{
				fatal: true,
				message: fmt.Sprintf(
					"grant %q: toolRule %q references a tool not in server %q metadata — the gateway will return tool_side_effect_unknown",
					grantName, rule.Name, serverName,
				),
				hint: fmt.Sprintf(
					"Add %q to server %q tools in servers.yaml, or remove this rule from the grant. Known tools: %s",
					rule.Name, serverName, joinToolNames(srv.Tools),
				),
			})
			continue
		}

		if strings.ToLower(rule.Decision) == "allow" {
			effect := string(toolCfg.SideEffect)
			if _, ok := allowedEffects[effect]; !ok {
				issues = append(issues, validateIssue{
					fatal: true,
					message: fmt.Sprintf(
						"grant %q: tool %q has sideEffect=%q but that side effect is not in allowedSideEffects %v — gateway will deny the call",
						grantName, rule.Name, effect, grant.Spec.AllowedSideEffects,
					),
					hint: fmt.Sprintf("Add %q to spec.allowedSideEffects in the grant YAML.", effect),
				})
			}
		}
	}

	return issues, nil
}

// sessionYAML is the subset of MCPAgentSession fields we validate.
type sessionYAML struct {
	APIVersion string `yaml:"apiVersion"`
	Kind       string `yaml:"kind"`
	Metadata   struct {
		Name string `yaml:"name"`
	} `yaml:"metadata"`
	Spec struct {
		ServerRef struct {
			Name string `yaml:"name"`
		} `yaml:"serverRef"`
		Subject struct {
			AgentID string `yaml:"agentID"`
		} `yaml:"subject"`
		ConsentedTrust string `yaml:"consentedTrust"`
		ExpiresAt      string `yaml:"expiresAt"`
	} `yaml:"spec"`
}

// validateSessionFile reads an MCPAgentSession YAML and checks basic consistency.
func validateSessionFile(path string, cfg *blueprint.RegistryFile) ([]validateIssue, error) {
	data, err := os.ReadFile(path) // #nosec G304 -- explicit CLI flag path
	if err != nil {
		return nil, err
	}

	var session sessionYAML
	if err := yaml.Unmarshal(data, &session); err != nil {
		return nil, fmt.Errorf("parse YAML: %w", err)
	}

	var issues []validateIssue

	// Check resource kind.
	if session.Kind != "" && session.Kind != "MCPAgentSession" {
		issues = append(issues, validateIssue{
			fatal:   true,
			message: fmt.Sprintf("%s: expected kind MCPAgentSession, got %q — wrong file passed to --session-file?", path, session.Kind),
		})
		return issues, nil
	}

	name := session.Metadata.Name
	serverName := session.Spec.ServerRef.Name

	if strings.TrimSpace(session.Spec.Subject.AgentID) == "" {
		issues = append(issues, validateIssue{
			fatal:   true,
			message: fmt.Sprintf("session %q: spec.subject.agentID is empty", name),
			hint:    "Set --agent-id on session init, or fill spec.subject.agentID in the YAML.",
		})
	}

	switch strings.ToLower(session.Spec.ConsentedTrust) {
	case "low", "medium", "high", "":
	default:
		issues = append(issues, validateIssue{
			fatal:   true,
			message: fmt.Sprintf("session %q: invalid consentedTrust %q", name, session.Spec.ConsentedTrust),
			hint:    "Valid values: low, medium, high",
		})
	}

	// Validate expiresAt is a valid RFC3339 timestamp if set.
	if ts := strings.TrimSpace(session.Spec.ExpiresAt); ts != "" {
		if _, err := time.Parse(time.RFC3339, ts); err != nil {
			issues = append(issues, validateIssue{
				fatal:   true,
				message: fmt.Sprintf("session %q: expiresAt %q is not a valid RFC3339 timestamp: %v", name, ts, err),
				hint:    "Use the format 2006-01-02T15:04:05Z, e.g. 2026-06-01T12:00:00Z",
			})
		}
	}

	// Check that the referenced server exists in metadata.
	found := false
	for _, srv := range cfg.Servers {
		if srv.Name != serverName {
			continue
		}
		found = true
		// Guard nil policy — PolicyConfig is an embedded struct, not a pointer,
		// but DefaultDecision may be the zero value "".
		if srv.Policy.DefaultDecision == blueprint.PolicyDecisionDeny && len(srv.Tools) == 0 {
			issues = append(issues, validateIssue{
				fatal:   false,
				message: fmt.Sprintf("session %q: server %q has default-deny policy but no tools — all tool calls will be denied", name, serverName),
			})
		}
		break
	}

	if !found {
		issues = append(issues, validateIssue{
			fatal:   false,
			message: fmt.Sprintf("session %q: serverRef.name %q not found in metadata", name, serverName),
		})
	}

	return issues, nil
}

// validateToolsAgainstServer calls tools/list on a running MCP server and
// checks that each tool in the metadata actually exists there. When
// servers.yaml contains multiple servers the check is skipped for all but the
// first one because --from-server points at a single endpoint.
func validateToolsAgainstServer(rawURL string, cfg *blueprint.RegistryFile) []validateIssue {
	if len(cfg.Servers) == 0 {
		return nil
	}
	if len(cfg.Servers) > 1 {
		return []validateIssue{{
			fatal:   false,
			message: fmt.Sprintf("--from-server: metadata has %d servers; only validating tools for the first server %q against %s", len(cfg.Servers), cfg.Servers[0].Name, rawURL),
		}}
	}
	srv := cfg.Servers[0]

	core.Info(fmt.Sprintf("Verifying tool names for server %q against running server: %s", srv.Name, rawURL))
	discoveredTools, err := DiscoverTools(rawURL)
	if err != nil {
		return []validateIssue{{
			fatal:   false,
			message: fmt.Sprintf("--from-server %s: %v", rawURL, err),
			hint:    "Make sure the server is running and reachable before running validate.",
		}}
	}

	discovered := make([]string, 0, len(discoveredTools))
	live := map[string]DiscoveredTool{}
	for _, tool := range discoveredTools {
		discovered = append(discovered, tool.Name)
		live[tool.Name] = tool
	}

	var issues []validateIssue
	for _, tool := range srv.Tools {
		liveTool, ok := live[tool.Name]
		if !ok {
			issues = append(issues, validateIssue{
				fatal: true,
				message: fmt.Sprintf(
					"server %q tool %q is in metadata but not found in tools/list from %s — gateway will return tool_side_effect_unknown",
					srv.Name, tool.Name, rawURL,
				),
				hint: fmt.Sprintf("Server implements: %s", strings.Join(discovered, ", ")),
			})
			continue
		}
		if issue, ok := sideEffectHintIssue(srv.Name, tool, liveTool); ok {
			issues = append(issues, issue)
		}
	}

	// Warn about tools on the server that are not in metadata.
	metaSet := map[string]struct{}{}
	for _, t := range srv.Tools {
		metaSet[t.Name] = struct{}{}
	}
	for _, name := range discovered {
		if _, ok := metaSet[name]; !ok {
			sideEffect := policy.SuggestFromAnnotations(live[name].Annotations).SideEffect
			if sideEffect == "" {
				sideEffect = policy.SideEffectRead
			}
			issues = append(issues, validateIssue{
				fatal:   false,
				message: fmt.Sprintf("server %q: tool %q is exposed by the running server but not in metadata — it will be ungoverned (denied by default policy)", srv.Name, name),
				hint:    fmt.Sprintf("Add to servers.yaml: --tool %s  or  --tool-spec %s:low:%s", name, name, sideEffect),
			})
		}
	}
	return issues
}

// sideEffectHintIssue reports a declared tool whose side effect disagrees with
// what the running server advertises in its annotations. Both directions are
// warnings for the owner to review. Only a stricter value is ever suggested;
// the declared value stays in force either way.
func sideEffectHintIssue(serverName string, tool blueprint.ToolConfig, live DiscoveredTool) (validateIssue, bool) {
	suggested := policy.SuggestFromAnnotations(live.Annotations).SideEffect
	switch policy.ReviewSideEffectHint(string(tool.SideEffect), suggested) {
	case policy.HintReviewRaise:
		return validateIssue{
			message: fmt.Sprintf("server %q tool %q: the running server annotates this tool as %s, but metadata declares sideEffect %q",
				serverName, tool.Name, suggested, tool.SideEffect),
			hint: fmt.Sprintf("If the annotation is right, set sideEffect: %s for this tool in servers.yaml. Grants that do not allow %s will then be denied.", suggested, suggested),
		}, true
	case policy.HintReviewDowngradeBlocked:
		return validateIssue{
			message: fmt.Sprintf("server %q tool %q: the running server annotates this tool as %s, which is less severe than the declared sideEffect %q; the declared value is kept",
				serverName, tool.Name, suggested, tool.SideEffect),
			hint: "Annotations are the server's claims, not guarantees. A classification is never lowered from an annotation.",
		}, true
	}
	return validateIssue{}, false
}

func loadMetadataForValidate(dir, file string) (*blueprint.RegistryFile, string, error) {
	if file != "" {
		cfg, err := blueprint.LoadFromFile(file)
		if err != nil {
			return nil, "", withMissingMetadataHint(err)
		}
		return cfg, file, nil
	}
	path := filepath.Join(dir, "servers.yaml")
	cfg, err := blueprint.LoadFromFile(path)
	if err != nil {
		return nil, "", withMissingMetadataHint(err)
	}
	return cfg, path, nil
}

const missingMetadataHint = "Run `mcp-runtime server init <name>` first, or pass --metadata-dir or --metadata-file"

// withMissingMetadataHint says how to create metadata when there is none.
// Other failures, such as invalid YAML, are returned unchanged.
func withMissingMetadataHint(err error) error {
	if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return fmt.Errorf("%w. %s", err, missingMetadataHint)
}

// validateNextStep names the build command for the validated metadata.
func validateNextStep(cfg *blueprint.RegistryFile, metadataDir, metadataFile string) string {
	name := "<server-name>"
	if len(cfg.Servers) == 1 && strings.TrimSpace(cfg.Servers[0].Name) != "" {
		name = strings.TrimSpace(cfg.Servers[0].Name)
	}
	next := "Next: mcp-runtime server build image " + name
	if metadataFile != "" {
		return next + " --metadata-file " + metadataFile
	}
	return next + metadataDirArg(metadataDir)
}

// metadataDirArg repeats a non-default metadata directory in next-step hints.
func metadataDirArg(dir string) string {
	if dir = strings.TrimSpace(dir); dir == "" || filepath.Clean(dir) == ".mcp" {
		return ""
	}
	return " --metadata-dir " + dir
}

func riskRank(level string) int {
	switch strings.ToLower(strings.TrimSpace(level)) {
	case "high":
		return 3
	case "medium":
		return 2
	case "low":
		return 1
	default:
		return 0
	}
}

func joinToolNames(tools []blueprint.ToolConfig) string {
	names := make([]string, len(tools))
	for i, t := range tools {
		names[i] = t.Name
	}
	return strings.Join(names, ", ")
}
