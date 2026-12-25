import type { IconName } from "../ui/Icon";
import type { WorkspaceId } from "../routing/route";
import type { AuthStatus } from "../api/types";
import { hasUserIdentity, isAdmin, isTenantUser } from "../api/types";

export type { WorkspaceId };

export type WorkspaceTab = {
  id: Exclude<WorkspaceId, "signin">;
  label: string;
  description: string;
  icon: IconName;
  // Optional visibility gate, evaluated against the authenticated principal.
  visible?: (auth: AuthStatus) => boolean;
};

export const WORKSPACE_TABS: WorkspaceTab[] = [
  {
    id: "workspace",
    label: "My workspace",
    description: "Your teams and servers",
    icon: "user",
    visible: (auth) => auth.authenticated,
  },
  {
    id: "servers",
    label: "Servers",
    description: "MCP servers and their tools",
    icon: "server",
  },
  {
    id: "agents",
    label: "Agents",
    description: "Team-owned agent identities and how to connect them",
    icon: "users",
    visible: (auth) => auth.authenticated,
  },
  {
    id: "access",
    label: "Access control",
    description: "Grants and sessions: who can call which tools",
    icon: "shield",
    // Any authenticated principal, not only admins: the backend registers
    // /runtime/grants and /runtime/sessions with rr.auth, not rr.adminOnly.
    visible: (auth) => auth.authenticated,
  },
  {
    id: "activity",
    label: "Activity",
    description: "Tool calls and usage",
    icon: "activity",
    visible: isTenantUser,
  },
  {
    id: "keys",
    label: "API keys",
    description: "API keys for the CLI, agents and CI",
    icon: "key",
    visible: hasUserIdentity,
  },
  {
    id: "admin",
    label: "Administration",
    description: "Platform overview, teams, operations and requests",
    icon: "gauge",
    visible: isAdmin,
  },
];

// Navigation fails closed: a tab is offered only when its server-backed
// principal is allowed to read it. Hiding a tab is presentation, not
// authorization - every panel behind one re-checks the principal and the
// backend enforces it again.
export function visibleWorkspaceTabs(auth: AuthStatus): WorkspaceTab[] {
  return WORKSPACE_TABS.filter((tab) => !tab.visible || tab.visible(auth));
}
