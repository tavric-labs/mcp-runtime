import { CopyButton } from "../../ui/CopyButton";

export function AgentCliHelp({ teamSlug, agentID }: { teamSlug?: string; agentID?: string }) {
  const team = teamSlug || "<team-slug>";
  const commands = [
    { label: "List agents", value: `mcp-runtime agent list ${team}` },
    { label: "Create an agent", value: `mcp-runtime agent create ${team} --name <name>` },
    ...(agentID ? [
      { label: "View this agent", value: `mcp-runtime agent get ${agentID}` },
      { label: "Rename this agent", value: `mcp-runtime agent rename ${agentID} --name <name>` },
      { label: "Deactivate this agent (revokes its sessions)", value: `mcp-runtime agent deactivate ${agentID} --yes` },
      { label: "Reactivate this agent", value: `mcp-runtime agent reactivate ${agentID}` },
    ] : [
      { label: "View an agent", value: "mcp-runtime agent get <agent-id>" },
      { label: "Deactivate an agent (revokes its sessions)", value: "mcp-runtime agent deactivate <agent-id> --yes" },
      { label: "Reactivate an agent", value: "mcp-runtime agent reactivate <agent-id>" },
    ]),
  ];
  const placeholderNote = <>
    {teamSlug ? null : <p>Replace <code translate="no">&lt;team-slug&gt;</code> with a team slug from the Team list.</p>}
    {agentID ? null : <p>Replace <code translate="no">&lt;agent-id&gt;</code> with an ID from the Agent ID column (it starts with <code translate="no">agt_</code>).</p>}
  </>;
  return <details className="agent-help" data-testid="agent-cli-help">
    <summary>Same from the CLI</summary>
    {placeholderNote}
    {commands.map((command) => <div key={command.label}>
      <p>{command.label}</p>
      <div className="agent-command"><pre><code translate="no">{command.value}</code></pre><CopyButton value={command.value} label={`Copy command: ${command.label}`} /></div>
    </div>)}
  </details>;
}
