// Hash routing. The Go static server (services/ui/main.go) serves exactly the
// files embedded under static/ and returns 404 for anything else, so path
// routes would need an SPA fallback that also swallows unknown API and asset
// URLs. A hash keeps every deep link working against the unmodified server and
// keeps browser back/forward honest.

export type WorkspaceId = "workspace" | "servers" | "agents" | "access" | "activity" | "keys" | "admin" | "signin";

export type Route = {
  workspace: WorkspaceId;
  section: string;
  params: Record<string, string>;
};

const WORKSPACES: WorkspaceId[] = ["workspace", "servers", "agents", "access", "activity", "keys", "admin", "signin"];

export const HOME: Route = { workspace: "servers", section: "", params: {} };

export function parseRoute(hash: string): Route {
  const raw = hash.replace(/^#\/?/, "");
  if (!raw) {
    return HOME;
  }
  const [pathPart, queryPart = ""] = raw.split("?");
  let workspace: string;
  let section: string;
  try {
    [workspace, section = ""] = pathPart.split("/").map((part) => decodeURIComponent(part));
  } catch {
    // A malformed escape (a hand-edited link) is an unknown page, not a crash.
    return HOME;
  }
  if (!WORKSPACES.includes(workspace as WorkspaceId)) {
    return HOME;
  }
  const params: Record<string, string> = {};
  for (const [key, value] of new URLSearchParams(queryPart)) {
    if (value) {
      params[key] = value;
    }
  }
  return { workspace: workspace as WorkspaceId, section, params };
}

// parseRoute shows Servers for any address it does not recognise. This tells
// the two cases apart so the shell can say that the address matched no page.
export function isKnownRouteHash(hash: string): boolean {
  const raw = hash.replace(/^#\/?/, "");
  if (!raw) {
    return true;
  }
  try {
    const workspace = decodeURIComponent(raw.split("?")[0].split("/")[0]);
    return WORKSPACES.includes(workspace as WorkspaceId);
  } catch {
    return false;
  }
}

export function formatRoute(route: Route): string {
  const search = new URLSearchParams();
  for (const [key, value] of Object.entries(route.params)) {
    if (value) {
      search.set(key, value);
    }
  }
  const query = search.toString();
  const path = route.section
    ? `${route.workspace}/${encodeURIComponent(route.section)}`
    : route.workspace;
  return `#/${path}${query ? `?${query}` : ""}`;
}

export function sameRoute(a: Route, b: Route): boolean {
  return formatRoute(a) === formatRoute(b);
}
