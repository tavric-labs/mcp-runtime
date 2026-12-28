import { APIRequestError, fetchJSON, withQuery } from "./client";
import type {
  AdminOperations,
  AgentPage,
  AgentDetail,
  AgentRecord,
  AuditLogEntry,
  ComponentStatus,
  GatewayEvent,
  GrantSummary,
  ImageActivity,
  SessionSummary,
  TeamRecord,
  UserActivity,
  UsageResponse,
  UsageFilterParams,
} from "./types";

// Reads and writes go through the same-origin session proxy. The proxy owns the
// upstream credential and requires its in-memory CSRF token for every write.

function asArray<T>(value: unknown, key: string): T[] {
  if (!value || typeof value !== "object") {
    return [];
  }
  const items = (value as Record<string, unknown>)[key];
  return Array.isArray(items) ? (items as T[]) : [];
}

function asRecord(value: unknown): Record<string, unknown> {
  return value && typeof value === "object" ? value as Record<string, unknown> : {};
}

export async function listGrants(namespace?: string): Promise<GrantSummary[]> {
  return asArray<GrantSummary>(
    await fetchJSON(withQuery("/runtime/grants", { namespace })),
    "grants"
  );
}

export async function listSessions(namespace?: string): Promise<SessionSummary[]> {
  return asArray<SessionSummary>(
    await fetchJSON(withQuery("/runtime/sessions", { namespace })),
    "sessions"
  );
}

export async function listTeams(): Promise<TeamRecord[]> {
  return asArray<TeamRecord>(await fetchJSON("/runtime/teams"), "teams");
}

export async function listComponents(): Promise<ComponentStatus[]> {
  return asArray<ComponentStatus>(await fetchJSON("/runtime/components"), "components");
}

function segment(value: string): string {
  return encodeURIComponent(value);
}

function jsonBody(value: unknown): RequestInit {
  return {
    method: "POST",
    headers: { "content-type": "application/json" },
    body: JSON.stringify(value),
  };
}

export async function setGrantDisabled(
  namespace: string,
  name: string,
  disabled: boolean
): Promise<void> {
  await fetchJSON(`/runtime/grants/${segment(namespace)}/${segment(name)}`, {
    method: "PATCH",
    headers: { "content-type": "application/json" },
    body: JSON.stringify({ disabled }),
  });
}

export async function setSessionRevoked(
  namespace: string,
  name: string,
  revoked: boolean
): Promise<void> {
  await fetchJSON(`/runtime/sessions/${segment(namespace)}/${segment(name)}`, {
    method: "PATCH",
    headers: { "content-type": "application/json" },
    body: JSON.stringify({ revoked }),
  });
}

export async function createGrant(input: {
  mode?: "enforce" | "monitor";
  name: string;
  namespace: string;
  server_ref: { name: string; namespace?: string };
  subject: { human_id?: string; agent_id?: string; team_id?: string };
  max_trust: string;
  allowed_side_effects: string[];
  expires_at?: string;
}): Promise<void> {
  await fetchJSON("/runtime/grants", jsonBody({ ...input, policy_version: "", tool_rules: [] }));
}

export async function setGrantMode(namespace: string, name: string, mode: "enforce" | "monitor"): Promise<void> {
  await fetchJSON(`/runtime/grants/${segment(namespace)}/${segment(name)}`, {
    method: "PATCH",
    headers: { "content-type": "application/json" },
    body: JSON.stringify({ mode }),
  });
}

export async function createSession(input: {
  name: string;
  namespace: string;
  server_ref: { name: string; namespace?: string };
  subject: { human_id?: string; agent_id?: string; team_id?: string };
  consented_trust: string;
  expires_at?: string;
}): Promise<void> {
  await fetchJSON("/runtime/sessions", jsonBody({ ...input, policy_version: "" }));
}

// The runtime API forwards a rejected create as the upstream status alone
// ("create team: status 400"), which is what it answers for a slug in use.
// It carries no reason, so read the team list to name the cause.
export async function createTeam(slug: string, name: string): Promise<void> {
  try {
    await fetchJSON("/runtime/teams", jsonBody({ slug, name }));
  } catch (cause) {
    if (!(cause instanceof APIRequestError) || cause.status !== 400 || !/^create team: status \d+$/.test(cause.message.trim())) {
      throw cause;
    }
    const taken = await listTeams().then(teams => teams.some(team => team.slug === slug), () => false);
    throw new APIRequestError(
      taken
        ? `A team with the slug "${slug}" already exists. Choose a different slug.`
        : `The team could not be created and the server gave no reason. The slug "${slug}" may be reserved or already in use.`,
      cause.status,
      cause.code
    );
  }
}

export async function deleteTeam(slug: string): Promise<void> {
  await fetchJSON(`/runtime/teams/${segment(slug)}`, { method: "DELETE" });
}

export async function listTeamMembers(slug: string): Promise<import("./types").TeamMembership[]> {
  return asArray<import("./types").TeamMembership>(
    await fetchJSON(`/runtime/teams/${segment(slug)}/members`),
    "members"
  );
}

export async function listTeamAgents(
  slug: string,
  filters: { status?: string; q?: string; cursor?: string; limit?: string } = {}
): Promise<AgentPage> {
  const payload = await fetchJSON(withQuery(`/runtime/teams/${segment(slug)}/agents`, filters));
  const record = asRecord(payload);
  return {
    agents: asArray<AgentRecord>(record, "agents"),
    next_cursor: typeof record.next_cursor === "string" ? record.next_cursor : undefined,
  };
}

export async function getAgent(id: string): Promise<AgentDetail> {
  return await fetchJSON(`/runtime/agents/${segment(id)}`) as AgentDetail;
}

export type DelegationRecipients = {
  team: { id: string; slug: string; name: string };
  agents: AgentRecord[];
  members: { user_id: string }[];
  agent_next_cursor?: string;
  member_next_cursor?: string;
};

export async function delegationRecipients(namespace: string, team: string, agentCursor = "", memberCursor = ""): Promise<DelegationRecipients> {
  return await fetchJSON(withQuery("/runtime/delegation-recipients", { namespace, team, limit: "100", agent_cursor: agentCursor, member_cursor: memberCursor })) as DelegationRecipients;
}

export async function createTeamAgent(slug: string, name: string): Promise<AgentRecord> {
  const payload = asRecord(await fetchJSON(`/runtime/teams/${segment(slug)}/agents`, jsonBody({ name })));
  return asRecord(payload.agent) as unknown as AgentRecord;
}

export async function renameAgent(id: string, name: string): Promise<AgentRecord> {
  const payload = asRecord(await fetchJSON(`/runtime/agents/${segment(id)}`, {
    method: "PATCH",
    headers: { "content-type": "application/json" },
    body: JSON.stringify({ name }),
  }));
  return asRecord(payload.agent) as unknown as AgentRecord;
}

export async function setAgentActive(id: string, active: boolean): Promise<AgentRecord> {
  const action = active ? "reactivate" : "deactivate";
  const payload = asRecord(await fetchJSON(`/runtime/agents/${segment(id)}/${action}`, { method: "POST" }));
  return asRecord(payload.agent) as unknown as AgentRecord;
}

export async function revokeGrantSessions(namespace: string, name: string): Promise<number> {
  const payload = asRecord(await fetchJSON(`/runtime/grants/${segment(namespace)}/${segment(name)}/revoke-sessions`, {
    method: "POST",
  }));
  return Number(payload.revoked_sessions || 0);
}

export async function createTeamUser(
  slug: string,
  email: string,
  password: string,
  role: string
): Promise<void> {
  await fetchJSON(`/runtime/teams/${segment(slug)}/users`, jsonBody({ email, password, role }));
}

export async function setTeamMemberRole(slug: string, userID: string, role: string): Promise<void> {
  await fetchJSON(`/runtime/teams/${segment(slug)}/members/${segment(userID)}`, {
    method: "PUT",
    headers: { "content-type": "application/json" },
    body: JSON.stringify({ role }),
  });
}

export async function removeTeamMember(slug: string, userID: string): Promise<void> {
  await fetchJSON(`/runtime/teams/${segment(slug)}/members/${segment(userID)}`, {
    method: "DELETE",
  });
}

export async function restartComponent(component?: string): Promise<void> {
  await fetchJSON("/runtime/actions/restart", jsonBody(component ? { component } : { all: true }));
}

export async function readOperations(filters: {
  user?: string;
  trace_id?: string;
  since?: string;
  until?: string;
  limit?: string;
}): Promise<AdminOperations> {
  const payload = await fetchJSON(withQuery("/admin/operations", filters));
  return {
    users: asArray<UserActivity>(payload, "users"),
    audit_logs: asArray<AuditLogEntry>(payload, "audit_logs"),
    images: asArray<ImageActivity>(payload, "images"),
  };
}

// Gateway decision events power the grant/session drill-downs. This is the
// analytics path, which is unavailable on the contributor cluster.
export async function listEvents(params: {
  limit?: string;
  session_id?: string;
  matched_grant?: string;
  matched_grant_namespace?: string;
  matched_session?: string;
  matched_session_namespace?: string;
  trace_id?: string;
  since?: string;
  until?: string;
}): Promise<GatewayEvent[]> {
  return asArray<GatewayEvent>(await fetchJSON(withQuery("/events", params)), "events");
}

export async function listUsage(limit = "10", filters: UsageFilterParams = {}): Promise<UsageResponse> {
  const value = await fetchJSON(withQuery("/analytics/usage", { limit, ...filters }));
  const payload = value as Partial<UsageResponse>;
  return {
    totals: payload.totals || { events: 0, allowed: 0, denied: 0, unique_servers: 0, unique_humans: 0, unique_agents: 0 },
    servers: payload.servers || [],
    actors: payload.actors || [],
    tools: payload.tools || [],
    decisions: payload.decisions || [],
    series: payload.series || [],
    recent: payload.recent || [],
    filters: payload.filters || {},
    requests: payload.requests || [],
    facets: payload.facets,
    bucket_seconds: payload.bucket_seconds,
    window_start: payload.window_start,
    window_end: payload.window_end,
    window_days: payload.window_days,
  };
}
