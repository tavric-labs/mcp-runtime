import { useEffect, useMemo, useRef, useState, type FormEvent } from "react";
import { useQuery } from "@tanstack/react-query";

import { createTeamAgent, listTeamAgents, renameAgent } from "../../api/admin";
import { isAdmin, type AgentRecord, type AuthStatus } from "../../api/types";
import { ADMIN_QUERY_KEY, useAdminReload, useTeamAgents, useTeams } from "../../hooks/useAdminData";
import { AgentDetailPanel } from "./AgentDetailPanel";
import { AsyncSection } from "./AsyncSection";
import { StatusBadge } from "../../ui/Badge";
import { Button } from "../../ui/Button";
import { AgentLifecycleDialog } from "./AgentLifecycleDialog";
import { AgentCliHelp } from "./AgentCliHelp";
import { readableError } from "../../lib/format";
import { CopyButton } from "../../ui/CopyButton";
import { DataTable, buildColumns } from "../../ui/DataTable";
import { SelectField, TextField } from "../../ui/Field";
import { PageHeader } from "../../ui/PageHeader";
import { EmptyState, ErrorState, LoadingState } from "../../ui/States";

type AgentsPanelProps = { onSignIn: () => void; auth: AuthStatus; initialTeam?: string; initialAgent?: string; onTeamChange?: (team: string) => void; onAgentChange?: (agent: string) => void; initialView?: string; onViewChange?: (view: string) => void };

function activeFirst(a: AgentRecord, b: AgentRecord) {
  return Number(b.status === "active") - Number(a.status === "active");
}

export function AgentsPanel({ onSignIn, auth, initialTeam, initialAgent, onTeamChange, onAgentChange, initialView, onViewChange }: AgentsPanelProps) {
  const platformAdmin = isAdmin(auth);
  const reload = useAdminReload();
  const teamsQuery = useTeams(true);
  const teams = useMemo(() => teamsQuery.data ?? [], [teamsQuery.data]);
  const [teamSlug, setTeamSlug] = useState(initialTeam || (platformAdmin ? "*" : ""));
  const [selectedAgent, setSelectedAgent] = useState(initialAgent || "");
  const [status, setStatus] = useState("");
  const [search, setSearch] = useState("");
  const [cursors, setCursors] = useState<string[]>([]);
  const [allPage, setAllPage] = useState(0);
  const createButtonRef = useRef<HTMLButtonElement>(null);
  const createNameRef = useRef<HTMLInputElement>(null);
  const [createdAgent, setCreatedAgent] = useState<AgentRecord | null>(null);
  const [creating, setCreating] = useState(false);
  const [createTeam, setCreateTeam] = useState("");
  const [createName, setCreateName] = useState("");
  const [editing, setEditing] = useState<{ id: string; name: string } | null>(null);
  const [lifecycle, setLifecycle] = useState<AgentRecord | null>(null);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [notice, setNotice] = useState("");

  useEffect(() => {
    if (teamsQuery.isPending) return;
    if (platformAdmin && teamSlug === "*") return;
    if (teamSlug && teams.some((team) => team.slug === teamSlug)) return;
    setTeamSlug(platformAdmin ? "*" : teams[0]?.slug ?? "");
    setCursors([]);
  }, [teams, teamSlug, platformAdmin, teamsQuery.isPending]);

  useEffect(() => {
    setTeamSlug(initialTeam || (platformAdmin ? "*" : ""));
    setCursors([]);
    setAllPage(0);
  }, [initialTeam, platformAdmin]);

  useEffect(() => { setSelectedAgent(initialAgent || ""); }, [initialAgent]);

  const cursor = cursors[cursors.length - 1] ?? "";
  const agentsQuery = useTeamAgents(teamSlug !== "*", teamSlug, { status: status || undefined, q: search.trim() || undefined, cursor: cursor || undefined });
  const allAgentsQuery = useQuery({
    queryKey: [ADMIN_QUERY_KEY, "all-agents", teams.map((team) => team.slug).join(","), status, search.trim()],
    enabled: platformAdmin && teamSlug === "*" && teamsQuery.isSuccess,
    queryFn: async () => {
      const pages = await Promise.all(teams.map(async (team) => {
        const items: AgentRecord[] = [];
        let next = "";
        for (let i = 0; i < 100; i++) {
          const page = await listTeamAgents(team.slug, { status: status || undefined, q: search.trim() || undefined, cursor: next || undefined, limit: "200" });
          items.push(...page.agents);
          if (!page.next_cursor) return items;
          next = page.next_cursor;
        }
        throw new Error(`Agent directory for ${team.slug} exceeds the supported page window.`);
      }));
      // Active agents first, then newest first, so a long tail of inactive
      // identities never pushes the usable ones off the first page.
      return pages.flat().sort((a, b) => activeFirst(a, b) || (b.created_at || "").localeCompare(a.created_at || "") || b.id.localeCompare(a.id));
    },
  });
  const allAgents = allAgentsQuery.data ?? [];
  const teamPage = agentsQuery.data?.agents;
  // A team page is ordered by the API; keep that order within each status.
  const teamAgents = useMemo(() => [...(teamPage ?? [])].sort(activeFirst), [teamPage]);
  const agents = teamSlug === "*" ? allAgents.slice(allPage * 100, (allPage + 1) * 100) : teamAgents;
  const selectedTeam = teams.find((team) => team.slug === teamSlug);
  const manageableTeams = teams.filter(team => platformAdmin || team.role === "owner");

  async function runAction(message: string, action: () => Promise<unknown>) {
    setBusy(true);
    setError("");
    setNotice("");
    setCreatedAgent(null);
    try {
      await action();
      setNotice(message);
      setEditing(null);
      setCreateName("");
      setCreating(false);
      await reload();
    } catch (cause) {
      setError(readableError(cause, "The change could not be applied. Try again."));
    } finally {
      setBusy(false);
    }
  }

  function openCreate() {
    if (creating) {
      createNameRef.current?.focus();
      return;
    }
    setCreatedAgent(null);
    setNotice("");
    setCreateTeam(selectedTeam && manageableTeams.some(team => team.slug === selectedTeam.slug) ? selectedTeam.slug : "");
    setCreating(true);
    setError("");
  }

  function cancelCreate() {
    setCreating(false);
    setCreateName("");
    setError("");
    createButtonRef.current?.focus();
  }

  function submitCreate(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    const name = createName.trim();
    const identityTeam = manageableTeams.find(team => team.slug === createTeam);
    if (!identityTeam || !name || name.length > 64 || busy) {
      setError("Choose a team and enter an agent name from 1 to 64 characters.");
      return;
    }
    void runAction(`Agent “${name}” created.`, async () => {
      const agent = await createTeamAgent(identityTeam.slug, name);
      setCreatedAgent(agent);
      // Keep the new agent visible: a list scoped to another team would not contain it.
      if (teamSlug !== "*" && teamSlug !== identityTeam.slug) {
        setTeamSlug(identityTeam.slug);
        onTeamChange?.(identityTeam.slug);
        setCursors([]);
        setAllPage(0);
      }
    });
  }

  function submitRename(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (!editing || busy) return;
    const name = editing.name.trim();
    if (!name || name.length > 64) {
      setError("Agent names must contain 1 to 64 characters.");
      return;
    }
    void runAction(`Agent renamed to “${name}”.`, () => renameAgent(editing.id, name));
  }

  const columns = buildColumns<AgentRecord>([
    {
      id: "name",
      header: "Agent",
      rowHeader: true,
      sortValue: (agent) => agent.name.toLocaleLowerCase(),
      cell: (agent) => editing?.id === agent.id ? (
        <form className="inline-actions agent-rename-form" onSubmit={submitRename} onKeyDown={(event) => { if (event.key === "Escape" && !busy) { event.stopPropagation(); setEditing(null); setError(""); } }}>
          <TextField label="New agent name" value={editing.name} autoFocus maxLength={64} hint="1–64 characters. The agent ID does not change." data-testid="agent-rename-input" onChange={(event) => setEditing({ ...editing, name: event.target.value })} />
          <Button type="submit" size="sm" busy={busy} data-testid="agent-rename-save">Save</Button>
          <Button type="button" variant="ghost" size="sm" disabled={busy} onClick={() => { setEditing(null); setError(""); }}>Cancel</Button>
        </form>
      ) : <><button type="button" className={agent.status === "active" ? "link-button" : "link-button agent-row-quiet"} data-testid="agent-open" onClick={() => { setSelectedAgent(agent.id); onAgentChange?.(agent.id); }}>{agent.name}</button><span className="cell-detail">{agent.team_slug}</span></>,
    },
    {
      id: "id",
      header: "Agent ID",
      cell: (agent) => <span className="copy-row"><span className="copy-value" title={agent.id}>{agent.id}</span><CopyButton value={agent.id} label={`Copy agent ID ${agent.id}`} /></span>,
    },
    {
      id: "status",
      header: "Status",
      cell: (agent) => <StatusBadge tone={agent.status === "active" ? "ready" : "neutral"}>{agent.status === "active" ? "Active" : "Inactive"}</StatusBadge>,
    },
    {
      id: "actions",
      header: "Actions",
      cell: (agent) => (platformAdmin || teams.find((team) => team.slug === agent.team_slug)?.role === "owner") ? (
        <div className="cell-actions">
          <Button variant="ghost" size="sm" disabled={busy} data-testid="agent-rename" onClick={() => setEditing({ id: agent.id, name: agent.name })}>Rename</Button>
          <Button
            variant="ghost"
            size="sm"
            disabled={busy}
            data-testid={agent.status === "active" ? "agent-deactivate" : "agent-reactivate"}
            onClick={() => setLifecycle(agent)}
          >{agent.status === "active" ? "Deactivate" : "Reactivate"}</Button>
        </div>
      ) : null,
    },
  ]);

  const hasNext = teamSlug === "*" ? (allPage + 1) * 100 < allAgents.length : Boolean(agentsQuery.data?.next_cursor);

  const hasPrevious = teamSlug === "*" ? allPage > 0 : cursors.length > 0;
  const filtered = Boolean(search.trim() || status || hasPrevious);
  const canCreateHere = teamSlug === "*" ? manageableTeams.length > 0 : manageableTeams.some((team) => team.slug === teamSlug);
  const emptyMessage = filtered ? "No agents match this team and filter." : canCreateHere
    ? "No agents yet. An agent is a team-owned identity your MCP client uses. Choose Create agent identity, then grant it access to a server."
    : "No agents yet. Ask a team owner or administrator to create one.";

  // The all-teams directory is loaded whole, so its counts are complete. A team
  // list is read one page at a time, so its counts describe that page only.
  const counted = teamSlug === "*" ? allAgents : agents;
  const activeCount = counted.filter((agent) => agent.status === "active").length;
  const inactiveCount = counted.length - activeCount;
  const pageScoped = teamSlug !== "*" && (hasNext || hasPrevious);
  function filterStatus(next: string) { setStatus(next); setCursors([]); setAllPage(0); }

  const createDisabledReason = teamsQuery.isPending ? "Loading teams…" : teamsQuery.error ? "Teams could not be loaded." : manageableTeams.length === 0 ? "Create a team first." : "";
  if (selectedAgent) return <AgentDetailPanel key={selectedAgent} initialView={initialView} onViewChange={onViewChange} id={selectedAgent} platformAdmin={platformAdmin} onBack={() => { setSelectedAgent(""); onAgentChange?.(""); }} />;

  return (
    <>
      <PageHeader title="Agents" description="An agent is a team-owned identity your MCP client uses. Open one to grant access and connect it."
        actions={platformAdmin || manageableTeams.length > 0 ? (
          <Button ref={createButtonRef} variant="primary" icon="plus"
            disabled={teamsQuery.isPending || Boolean(teamsQuery.error) || manageableTeams.length === 0 || busy}
            aria-expanded={creating} aria-controls={creating ? "agent-create-form" : undefined}
            onClick={openCreate}>Create agent identity</Button>
        ) : undefined} />
      {platformAdmin || manageableTeams.length > 0 ? (createDisabledReason ? <p className="section-note" data-testid="agent-create-disabled-reason">Create agent identity is unavailable: {createDisabledReason}</p> : null) : teamsQuery.isSuccess ? <p className="section-note" data-testid="agent-manage-note">Only team owners and platform administrators can create or change agents.</p> : null}
      {notice ? <p className="notice notice-success agent-creation-notice" role="status" data-testid="agent-action-notice">{notice}{createdAgent ? <> <a href={`#/agents?team=${encodeURIComponent(createdAgent.team_slug)}&agent=${encodeURIComponent(createdAgent.id)}`}>Open agent details and connection steps</a></> : null}</p> : null}
      {error ? <p className="notice notice-danger" role="alert" data-testid="agent-action-error">{error}</p> : null}

      {creating ? <section className="section agent-create-panel" aria-labelledby="agent-create-title" id="agent-create-form">
        <h2 id="agent-create-title">Create agent identity</h2>
        <p className="section-note">Choose the team that owns this identity. After creation, open the agent to grant access and connect a client.</p>
        <form onSubmit={submitCreate}>
          <div className="form-grid">
            <SelectField label="Owning team" hint="The team that owns this agent identity. Its owners can manage the agent." value={createTeam} required disabled={busy} options={[{ value: "", label: "Choose a team" }, ...manageableTeams.map(team => ({ value: team.slug, label: `${team.name || team.slug} (${team.slug})` }))]} onChange={event => setCreateTeam(event.target.value)} />
            <TextField ref={createNameRef} label="New agent name" value={createName} required autoFocus maxLength={64} disabled={busy} data-testid="agent-create-name" hint="1–64 characters. The platform creates a permanent agent ID." onChange={event => setCreateName(event.target.value)} />
          </div>
          <div className="inline-actions">
            <Button type="submit" variant="primary" busy={busy} data-testid="agent-create-submit">Create agent</Button>
            <Button variant="ghost" disabled={busy} onClick={cancelCreate}>Cancel</Button>
          </div>
        </form>
      </section> : platformAdmin && teamsQuery.isSuccess && teams.length === 0 ? <p className="notice notice-info">Create a team in <a href="#/admin/teams">Teams</a> before creating an agent identity.</p> : null}

      <section className="section">
        <div className="form-grid">
          <SelectField
            label="Team"
            value={teamSlug}
            data-testid="agent-team-select"
            options={[...(platformAdmin ? [{ value: "*", label: "All teams" }] : []), ...teams.map((team) => ({ value: team.slug, label: `${team.name || team.slug} (${team.slug})` }))]}
            onChange={(event) => { setTeamSlug(event.target.value); onTeamChange?.(event.target.value); setCursors([]); setAllPage(0); setEditing(null); }}
          />
          <SelectField
            label="Status"
            value={status}
            data-testid="agent-status-filter"
            options={[{ value: "", label: "Active and inactive" }, { value: "active", label: "Active" }, { value: "inactive", label: "Inactive" }]}
            onChange={(event) => filterStatus(event.target.value)}
          />
          <TextField label="Search agents" type="search" value={search} data-testid="agent-search" hint="Matches the agent name." onChange={(event) => { setSearch(event.target.value); setCursors([]); setAllPage(0); }} />
        </div>
        <p className="section-note" data-testid="agent-id-help">An agent ID (<code translate="no">agt_…</code>) never changes, even when the agent is renamed. Copy it to name the agent in access grants and in CLI commands such as <code translate="no">mcp-runtime adapter proxy --agent &lt;agent-id&gt;</code>.</p>
      </section>

      <section className="section" aria-label="Agents">
        {teamsQuery.isPending ? <LoadingState label="Loading teams…" testId="agents-teams-loading" /> : teamsQuery.error ? <ErrorState title="Teams could not be loaded." detail={readableError(teamsQuery.error, "Retry the request before viewing agents.")} onRetry={() => void teamsQuery.refetch()} testId="agents-teams-error" /> : !teamSlug ? <EmptyState title="No teams are available." detail={platformAdmin ? <>Agents belong to teams. Create a team under Administration &gt; <a href="#/admin/teams">Teams</a>, then create an agent for it.</> : "Agents belong to teams. Ask a team owner or platform administrator to add you to a team."} testId="agents-no-team" /> : (
          <AsyncSection query={teamSlug === "*" ? allAgentsQuery : agentsQuery} loadingLabel="Loading agents…" errorTitle="Agents could not be loaded." onRetry={() => void (teamSlug === "*" ? allAgentsQuery.refetch() : agentsQuery.refetch())} onSignIn={onSignIn} testId="agents">
            {counted.length > 0 ? <p className="agents-summary" data-testid="agents-summary">
              <span role="status">{status === "active" ? `Showing active agents only: ${activeCount.toLocaleString()}${pageScoped ? " on this page" : ""}.`
                : status === "inactive" ? `Showing inactive agents only: ${inactiveCount.toLocaleString()}${pageScoped ? " on this page" : ""}.`
                : `${counted.length.toLocaleString()} ${counted.length === 1 ? "agent" : "agents"}${pageScoped ? " on this page" : ""}: ${activeCount.toLocaleString()} active, ${inactiveCount.toLocaleString()} inactive.${inactiveCount > 0 ? " Active agents are listed first." : ""}`}</span>
              {status === "" && inactiveCount > 0 ? <Button variant="ghost" size="sm" data-testid="agents-hide-inactive" onClick={() => filterStatus("active")}>Hide inactive agents</Button> : null}
              {status === "active" ? <Button variant="ghost" size="sm" data-testid="agents-show-inactive" onClick={() => filterStatus("")}>Show inactive agents too</Button> : null}
            </p> : null}
            <DataTable columns={columns} rows={agents} rowKey={(agent) => agent.id} caption="Team agents with their agent ID, status and actions." regionLabel="Team agents" testId="agents-table" emptyMessage={emptyMessage} />
            {hasPrevious || hasNext ? <div className="inline-actions agents-pagination" aria-label="Agent directory pagination">
              <Button variant="secondary" disabled={!hasPrevious} data-testid="agents-previous" onClick={() => teamSlug === "*" ? setAllPage((current) => current - 1) : setCursors((current) => current.slice(0, -1))}>Previous</Button>
              <Button variant="secondary" disabled={!hasNext} data-testid="agents-next" onClick={() => teamSlug === "*" ? setAllPage((current) => current + 1) : setCursors((current) => [...current, agentsQuery.data?.next_cursor ?? ""])}>Next</Button>
            </div> : null}
          </AsyncSection>
        )}
        <AgentCliHelp teamSlug={selectedTeam?.slug} />
      </section>

      {lifecycle ? <AgentLifecycleDialog agent={lifecycle} onClose={() => setLifecycle(null)} onChanged={reload} /> : null}
    </>
  );
}
