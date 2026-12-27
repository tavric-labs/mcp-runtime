import { useQuery, useQueryClient } from "@tanstack/react-query";
import { useCallback } from "react";

import {
  listComponents,
  listTeamAgents,
  listEvents,
  listGrants,
  listSessions,
  listTeamMembers,
  listTeams,
  listUsage,
  readOperations,
} from "../api/admin";
import { UnauthorizedError } from "../api/client";
import type { AgentRecord, UsageFilterParams } from "../api/types";
import { readableError } from "../lib/format";

export const ADMIN_QUERY_KEY = "admin";

export type AdminStatus = "loading" | "ready" | "error" | "unauthorized";

export function adminStatusOf(query: {
  isPending: boolean;
  error: unknown;
}): AdminStatus {
  if (query.error instanceof UnauthorizedError) {
    return "unauthorized";
  }
  if (query.error) {
    return "error";
  }
  return query.isPending ? "loading" : "ready";
}

export function adminErrorMessage(error: unknown): string {
  // Non-errors stay "" so callers can omit the detail line.
  return error instanceof Error ? readableError(error, "Could not load this. Try again.") : "";
}

// `enabled` is driven by the server-returned principal. A non-admin session
// never issues these requests at all, so the guard fails closed in the network
// layer as well as in the rendered tree.
export function useGrants(enabled: boolean, namespace: string) {
  return useQuery({
    queryKey: [ADMIN_QUERY_KEY, "grants", namespace],
    queryFn: () => listGrants(namespace),
    enabled,
  });
}

export function useSessions(enabled: boolean, namespace: string) {
  return useQuery({
    queryKey: [ADMIN_QUERY_KEY, "sessions", namespace],
    queryFn: () => listSessions(namespace),
    enabled,
  });
}

export function useTeams(enabled: boolean) {
  return useQuery({
    queryKey: [ADMIN_QUERY_KEY, "teams"],
    queryFn: listTeams,
    enabled,
  });
}

// Keyed by slug, so switching teams never shows the previous team's members:
// the new key has no data yet and the panel renders its own loading state.
export function useTeamMembers(enabled: boolean, slug: string) {
  return useQuery({
    queryKey: [ADMIN_QUERY_KEY, "team-members", slug],
    queryFn: () => listTeamMembers(slug),
    enabled: enabled && Boolean(slug),
  });
}

export function useTeamAgents(
  enabled: boolean,
  slug: string,
  filters: { status?: string; q?: string; cursor?: string } = {}
) {
  return useQuery({
    queryKey: [ADMIN_QUERY_KEY, "team-agents", slug, filters.status ?? "all", filters.q ?? "", filters.cursor ?? ""],
    queryFn: () => listTeamAgents(slug, { ...filters, limit: "100" }),
    enabled: enabled && Boolean(slug),
  });
}

// Every active agent in the listed teams, for pickers that start from the agent
// instead of the team. An agent belongs to exactly one team, so each record
// carries the team a grant has to name alongside it.
export function useActiveAgents(enabled: boolean, teamSlugs: string[]) {
  return useQuery({
    queryKey: [ADMIN_QUERY_KEY, "active-agents", teamSlugs.join(",")],
    enabled: enabled && teamSlugs.length > 0,
    queryFn: async () => {
      const pages = await Promise.all(teamSlugs.map(async (slug) => {
        const items: AgentRecord[] = [];
        let next = "";
        for (let i = 0; i < 100; i++) {
          const page = await listTeamAgents(slug, { status: "active", cursor: next || undefined, limit: "200" });
          items.push(...page.agents);
          if (!page.next_cursor) return items;
          next = page.next_cursor;
        }
        throw new Error(`Agent directory for ${slug} exceeds the supported page window.`);
      }));
      return pages.flat()
        .filter((agent) => agent.status === "active")
        .sort((a, b) => a.team_slug.localeCompare(b.team_slug) || a.name.localeCompare(b.name) || a.id.localeCompare(b.id));
    },
  });
}

export function useComponents(enabled: boolean) {
  return useQuery({
    queryKey: [ADMIN_QUERY_KEY, "components"],
    queryFn: listComponents,
    enabled,
  });
}

export const OPERATIONS_LIMIT = "100";

export type OperationsFilters = { user: string; since: string; until: string };

// The API returns at most OPERATIONS_LIMIT rows per collection, so anything the
// panel paginates is a loaded window, not the complete history.
export function useOperations(enabled: boolean, filters: OperationsFilters) {
  return useQuery({
    queryKey: [ADMIN_QUERY_KEY, "operations", filters.user, filters.since, filters.until],
    queryFn: () =>
      readOperations({
        user: filters.user,
        since: filters.since,
        until: filters.until,
        limit: OPERATIONS_LIMIT,
      }),
    enabled,
  });
}

/** How often the usage analytics poll the service. The panel copy derives from this. */
export const USAGE_REFRESH_MS = 15_000;

export function useUsage(enabled: boolean, limit: string, filters: UsageFilterParams = {}) {
  return useQuery({
    queryKey: [ADMIN_QUERY_KEY, "usage", limit, filters],
    queryFn: () => listUsage(limit, filters),
    enabled,
    refetchInterval: USAGE_REFRESH_MS,
  });
}

export function useAccessActivity(
  enabled: boolean,
  kind: "grant" | "session",
  name: string,
  namespace: string
) {
  return useQuery({
    queryKey: [ADMIN_QUERY_KEY, "events", kind, namespace, name],
    queryFn: () => {
      const until = new Date();
      return listEvents({ limit: "1000", since: new Date(until.getTime() - 7 * 86400000).toISOString(), until: until.toISOString(),
        ...(kind === "session" ? { matched_session: name, matched_session_namespace: namespace } : { matched_grant: name, matched_grant_namespace: namespace }) });
    },
    enabled: enabled && Boolean(name),
  });
}

export function useAdminReload() {
  const queryClient = useQueryClient();
  return useCallback(() => {
    void queryClient.invalidateQueries({ queryKey: [ADMIN_QUERY_KEY] });
  }, [queryClient]);
}
