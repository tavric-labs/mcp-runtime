import { CopyButton } from "../../ui/CopyButton";

export function AgentCliHelp({ teamSlug, agentID }: { teamSlug?: string; agentID?: string }) {
  const team = teamSlug || "<team-slug>";
  const commands = [
    { label: "List agents", value: `mcp-runtime agent list ${team}` },
    { label: "Create an agent", value: `mcp-runtime agent create ${team} --name <name>` },
    ...(agentID ? [
      { label: "View this agent", value: `mcp-runtime agent get ${agentID}` },
      { label: "Deactivate this agent", value: `mcp-runtime agent deactivate ${agentID} --yes` },
    ] : [
      { label: "View an agent", value: "mcp-runtime agent get <agent-id>" },
      { label: "Deactivate an agent", value: "mcp-runtime agent deactivate <agent-id> --yes" },
    ]),
  ];
  const placeholderNote = teamSlug ? null : <p>Replace <code translate="no">&lt;team-slug&gt;</code> with a team slug from the Team list.</p>;
  return <details className="agent-help" data-testid="agent-cli-help">
    <summary>Same from the CLI</summary>
    {placeholderNote}
    {commands.map((command) => <div key={command.label}>
      <p>{command.label}</p>
      <div className="agent-command"><pre><code translate="no">{command.value}</code></pre><CopyButton value={command.value} label={`Copy command: ${command.label}`} /></div>
    </div>)}
  </details>;
}
