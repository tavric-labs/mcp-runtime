import { render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { AgentsPanel } from "./AgentsPanel";
import { AppProviders } from "../../providers/AppProviders";

function setup(options: { role?: "admin" | "user"; teamRole?: "owner" | "member"; accessNamespace?: string; grants?: unknown[]; initialTeam?: string; secondTeam?: boolean; noTeams?: boolean; inactive?: boolean; teamsFail?: boolean } = {}) {
  let status = options.inactive ? "inactive" : "active";
  const agent = () => ({ id: "agt_01arz3ndektsv4rrffq69g5fav", team_id: "team-acme", team_slug: "acme", name: "Ops Agent", status });
  const fetchMock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
    const url = String(input);
    if (url.includes("/user/analytics/usage")) return { ok: true, status: 200, json: async () => ({ filters: { agent_id: "agt_01arz3ndektsv4rrffq69g5fav" }, totals: { events: 0, allowed: 0, denied: 0 }, recent: [], requests: [] }) } as unknown as Response;
    if (url.endsWith("/runtime/teams") && options.teamsFail) return new Response(JSON.stringify({ message: "teams backend offline" }), { status: 500 });
    if (url.endsWith("/runtime/teams") && options.noTeams) return { ok: true, status: 200, json: async () => ({ teams: [] }) } as unknown as Response;
    if (url.endsWith("/runtime/teams")) {
      return { ok: true, status: 200, json: async () => ({ teams: [{ id: "team-acme", slug: "acme", name: "Acme", namespace: "mcp-team-acme", role: options.teamRole || "owner" }, ...(options.secondTeam ? [{ id: "team-beta", slug: "beta", name: "Beta", namespace: "mcp-team-beta", role: "owner" }] : [])] }) } as unknown as Response;
    }
    if (url.endsWith("/runtime/agents/agt_01arz3ndektsv4rrffq69g5fav") && (!init?.method || init.method === "GET")) {
      const namespace = options.accessNamespace;
      return { ok: true, status: 200, json: async () => ({ agent: agent(), grants: options.grants ? options.grants : namespace ? [{ name: "agent-grant", namespace, disabled: false }] : [], sessions: namespace ? [{ name: "agent-session", namespace, revoked: false }] : [], can_manage: options.role !== "user" || options.teamRole === "owner" }) } as unknown as Response;
    }
    if (url.includes("/runtime/namespaces")) return { ok: true, status: 200, json: async () => ({ namespaces: [] }) } as unknown as Response;
    if (url.includes("/runtime/servers")) return { ok: true, status: 200, json: async () => ({ servers: [] }) } as unknown as Response;
    if (url.includes("/runtime/tools")) return { ok: true, status: 200, json: async () => ({ tools: [] }) } as unknown as Response;
    if (url.includes("/runtime/teams/acme/agents") && (!init?.method || init.method === "GET")) {
      return { ok: true, status: 200, json: async () => ({ agents: [agent()] }) } as unknown as Response;
    }
    if (url.includes("/runtime/teams/beta/agents")) {
      return { ok: true, status: init?.method === "POST" ? 201 : 200, json: async () => init?.method === "POST" ? ({ agent: { ...agent(), team_id: "team-beta", team_slug: "beta" } }) : ({ agents: [] }) } as unknown as Response;
    }
    if (url.endsWith("/runtime/teams/acme/agents") && init?.method === "POST") {
      return { ok: true, status: 201, json: async () => ({ agent: agent() }) } as unknown as Response;
    }
    if (url.endsWith("/runtime/agents/agt_01arz3ndektsv4rrffq69g5fav/deactivate")) {
      status = "inactive";
      return { ok: true, status: 200, json: async () => ({ agent: agent() }) } as unknown as Response;
    }
    throw new Error(`unexpected request: ${url} ${init?.method ?? "GET"}`);
  });
  vi.stubGlobal("fetch", fetchMock);
  const auth = { authenticated: true, principal: { role: options.role || "admin", subject: "user-one" } } as const;
  const view = render(<AppProviders><AgentsPanel auth={auth} initialTeam={options.initialTeam} onSignIn={() => {}} /></AppProviders>);
  return { fetchMock, rerender: (initialTeam?: string) => view.rerender(<AppProviders><AgentsPanel auth={auth} initialTeam={initialTeam} onSignIn={() => {}} /></AppProviders>) };
}

beforeEach(() => { delete window.MCP_API_BASE; });
afterEach(() => { vi.unstubAllGlobals(); vi.restoreAllMocks(); });

describe("AgentsPanel", () => {
  it("creates an agent and deactivation revokes its active lifecycle", async () => {
    const user = userEvent.setup();
    const { fetchMock } = setup();

    await screen.findByText("Ops Agent");
    await user.click(screen.getByRole("button", { name: "Create agent identity" }));
    await user.selectOptions(screen.getByRole("combobox", { name: /Owning team/ }), "acme");
    await user.type(screen.getByTestId("agent-create-name"), "New Agent");
    await user.click(screen.getByTestId("agent-create-submit"));
    await screen.findByTestId("agent-action-notice");
    expect(screen.getByTestId("agent-team-select")).toHaveValue("*");
    expect(screen.getByRole("link", { name: "Open agent details and connection steps" })).toHaveAttribute("href", "#/agents?team=acme&agent=agt_01arz3ndektsv4rrffq69g5fav");
    expect(fetchMock).toHaveBeenCalledWith(expect.stringContaining("/runtime/teams/acme/agents"), expect.objectContaining({ method: "POST" }));

    await user.click(screen.getByTestId("agent-deactivate"));
    await user.click(screen.getByTestId("agent-confirm-yes"));
    expect(await screen.findByTestId("agent-reactivate")).toBeInTheDocument();
    await waitFor(() => expect(within(screen.getByTestId("agents-table")).getByText("Inactive")).toBeInTheDocument());
  });

  it("shows a member only scoped read actions and no grant controls", async () => {
    const user = userEvent.setup();
    const { fetchMock } = setup({ role: "user", teamRole: "member" });
    await screen.findByTestId("agent-open");
    expect(screen.queryByTestId("agent-create-name")).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Create agent identity" })).not.toBeInTheDocument();
    expect(screen.queryByTestId("agent-deactivate")).not.toBeInTheDocument();
    await user.click(screen.getByTestId("agent-open"));
    expect(await screen.findByTestId("agent-detail")).toBeInTheDocument();
    expect(screen.queryByTestId("agent-grant-access")).not.toBeInTheDocument();
    await user.click(screen.getByRole("tab", { name: "Connect" }));
    expect(screen.getByText("Connect this agent")).toBeInTheDocument();
    expect(fetchMock.mock.calls.some((call) => String(call[0]).includes("/runtime/agents/agt_"))).toBe(true);
  });

  it("preselects the agent and team in the grant form", async () => {
    const user = userEvent.setup();
    setup();
    await user.click(await screen.findByTestId("agent-open"));
    await user.click(await screen.findByTestId("agent-grant-access"));
    expect(await screen.findByTestId("grant-create-form")).toBeInTheDocument();
    expect(screen.getByTestId("grant-fixed-agent")).toHaveTextContent("acme");
    expect(screen.getByTestId("grant-fixed-agent")).toHaveTextContent("agt_01arz3ndektsv4rrffq69g5fav");
  });

  it("limits an owner's access actions to their namespace", async () => {
    const user = userEvent.setup();
    setup({ role: "user", teamRole: "owner", accessNamespace: "mcp-team-other" });
    await user.click(await screen.findByTestId("agent-open"));
    expect(await screen.findByRole("link", { name: "mcp-team-other/agent-grant" })).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Disable" })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Revoke" })).not.toBeInTheDocument();
  });

  it("explains an empty team list by role and what to do next", async () => {
    setup({ role: "user", noTeams: true });
    expect(await screen.findByTestId("agents-no-team")).toHaveTextContent("Ask a team owner or platform administrator to add you to a team.");
    expect(screen.getByTestId("agent-manage-note")).toHaveTextContent("Only team owners and platform administrators can create or change agents.");
  });

  it("points an administrator without teams at Teams and explains the disabled create button", async () => {
    setup({ role: "admin", noTeams: true });
    await waitFor(() => expect(screen.getByTestId("agent-create-disabled-reason")).toHaveTextContent("Create a team first."));
    expect(screen.getByRole("link", { name: "Teams" })).toHaveAttribute("href", "#/admin/teams");
    expect(screen.getByRole("button", { name: "Create agent identity" })).toBeDisabled();
  });

  it("shows why teams could not be loaded and why create is disabled", async () => {
    setup({ teamsFail: true });
    expect(await screen.findByTestId("agents-teams-error")).toHaveTextContent("teams backend offline");
    await waitFor(() => expect(screen.getByTestId("agent-create-disabled-reason")).toHaveTextContent("Teams could not be loaded."));
  });

  it("labels the create-form team as the owning team in the list filter format", async () => {
    const user = userEvent.setup();
    setup();
    await screen.findByText("Ops Agent");
    await user.click(screen.getByRole("button", { name: "Create agent identity" }));
    const select = screen.getByRole("combobox", { name: /Owning team/ });
    expect(within(select).getByRole("option", { name: "Acme (acme)" })).toBeInTheDocument();
    expect(screen.getByText(/owns this agent identity/)).toBeInTheDocument();
  });

  it("gives connect guidance when no grant is usable", async () => {
    const user = userEvent.setup();
    setup();
    await user.click(await screen.findByTestId("agent-open"));
    expect(await screen.findByTestId("agent-grants-empty")).toHaveTextContent("Create a grant to let this agent use a server.");
    expect(screen.getByText("Servers with usable access")).toBeInTheDocument();
    await user.click(screen.getByRole("tab", { name: "Connect" }));
    expect(screen.getByText("No enabled, unexpired grant for this agent yet.")).toBeInTheDocument();
    expect(screen.getByText(/--runtime-url https:\/\/<mcp-host>\/<server>\/mcp --server <server>/)).toBeInTheDocument();
    expect(screen.getByText("http://127.0.0.1:8099/mcp")).toBeInTheDocument();
  });

  it("tells the viewer to reactivate an inactive agent before granting access", async () => {
    const user = userEvent.setup();
    setup({ inactive: true });
    await user.click(await screen.findByTestId("agent-open"));
    expect(await screen.findByTestId("agent-grants-empty")).toHaveTextContent("This agent is inactive. Reactivate it from Agent lifecycle before granting access.");
  });

  it("explains the CLI team placeholder when no single team is selected", async () => {
    setup();
    await screen.findByText("Ops Agent");
    expect(screen.getByTestId("agent-cli-help")).toHaveTextContent("Replace <team-slug> with a team slug from the Team list.");
  });

  it("follows team changes from browser history", async () => {
    const { rerender } = setup({ initialTeam: "acme" });
    await screen.findByTestId("agent-open");
    expect(screen.getByTestId("agent-team-select")).toHaveValue("acme");
    rerender("*");
    await waitFor(() => expect(screen.getByTestId("agent-team-select")).toHaveValue("*"));
  });
  it("switches the list to the team that owns a newly created agent", async () => {
    const user = userEvent.setup();
    setup({ initialTeam: "acme", secondTeam: true });
    await screen.findByText("Ops Agent");
    await user.click(screen.getByRole("button", { name: "Create agent identity" }));
    await user.selectOptions(screen.getByRole("combobox", { name: /Owning team/ }), "beta");
    await user.type(screen.getByTestId("agent-create-name"), "Beta Agent");
    await user.click(screen.getByTestId("agent-create-submit"));
    await screen.findByTestId("agent-action-notice");
    expect(screen.getByTestId("agent-team-select")).toHaveValue("beta");
  });

  it("fills the connect commands from the single usable grant and explains the client step", async () => {
    const user = userEvent.setup();
    setup({ grants: [
      { name: "g1", namespace: "mcp-team-acme", server_ref: { name: "demo" }, disabled: false },
      { name: "old", namespace: "mcp-team-acme", server_ref: { name: "stale" }, disabled: false, expires_at: "2000-01-01T00:00:00Z" },
    ] });
    await user.click(await screen.findByTestId("agent-open"));
    expect(await screen.findByText("Expired")).toBeInTheDocument();
    await user.click(screen.getByRole("tab", { name: "Connect" }));
    expect(screen.getByText(`mcp-runtime auth login --api-url ${window.location.origin}`)).toBeInTheDocument();
    expect(screen.getByText(/--server demo --namespace mcp-team-acme --agent agt_/)).toBeInTheDocument();
    expect(screen.getByRole("heading", { name: "Point your MCP client at the adapter" })).toBeInTheDocument();
    expect(screen.getByText(/401 missing_identity/)).toHaveTextContent("without an adapter identity");
    await user.click(screen.getByRole("tab", { name: "Access & sessions" }));
    await user.click(screen.getAllByRole("button", { name: "Disable" })[0]!);
    expect(screen.getByRole("alertdialog")).toHaveTextContent("loses access to demo unless another grant allows it");
    await user.click(screen.getByRole("button", { name: "Cancel" }));
    await user.click(screen.getAllByRole("button", { name: "Revoke sessions" })[0]!);
    expect(screen.getByRole("alertdialog")).toHaveTextContent(/for every agent this grant covers.*reconnect.*grant stays enabled/);
  });
});

describe("agent list with many inactive agents", () => {
  function setupMany() {
    const agents = [
      { id: "agt_audit1", team_id: "team-acme", team_slug: "acme", name: "qa-audit-1", status: "inactive", created_at: "2026-03-03T00:00:00Z" },
      { id: "agt_live", team_id: "team-acme", team_slug: "acme", name: "Ops Agent", status: "active", created_at: "2026-01-01T00:00:00Z" },
      { id: "agt_audit2", team_id: "team-acme", team_slug: "acme", name: "qa-audit-2", status: "inactive", created_at: "2026-03-02T00:00:00Z" },
    ];
    const fetchMock = vi.fn(async (input: RequestInfo | URL) => {
      const url = String(input);
      if (url.endsWith("/runtime/teams")) return { ok: true, status: 200, json: async () => ({ teams: [{ id: "team-acme", slug: "acme", name: "Acme", namespace: "mcp-team-acme", role: "owner" }] }) } as unknown as Response;
      if (url.includes("/runtime/teams/acme/agents")) {
        const status = new URL(url, "http://localhost").searchParams.get("status");
        return { ok: true, status: 200, json: async () => ({ agents: agents.filter((agent) => !status || agent.status === status) }) } as unknown as Response;
      }
      throw new Error(`unexpected request: ${url}`);
    });
    vi.stubGlobal("fetch", fetchMock);
    const auth = { authenticated: true, principal: { role: "user", subject: "user-one" } } as const;
    render(<AppProviders><AgentsPanel auth={auth} initialTeam="acme" onSignIn={() => {}} /></AppProviders>);
    return { fetchMock };
  }

  it("lists active agents first and marks inactive ones as quieter rows", async () => {
    setupMany();
    await screen.findByText("Ops Agent");
    const names = screen.getAllByTestId("agent-open").map((button) => button.textContent);
    expect(names).toEqual(["Ops Agent", "qa-audit-1", "qa-audit-2"]);
    const rows = screen.getAllByTestId("agents-table-row");
    expect(rows[0].querySelector(".agent-row-quiet")).toBeNull();
    expect(rows[1].querySelector(".agent-row-quiet")).not.toBeNull();
    expect(within(rows[1]).getByText("Inactive")).toBeInTheDocument();
  });

  it("counts active and inactive agents and hides inactive ones in one step", async () => {
    const user = userEvent.setup();
    const { fetchMock } = setupMany();
    const summary = await screen.findByTestId("agents-summary");
    expect(summary).toHaveTextContent("1 active, 2 inactive");
    await user.click(within(summary).getByRole("button", { name: "Hide inactive agents" }));
    expect(screen.getByTestId("agent-status-filter")).toHaveValue("active");
    await waitFor(() => expect(screen.getAllByTestId("agent-open")).toHaveLength(1));
    expect(fetchMock).toHaveBeenCalledWith(expect.stringContaining("status=active"), expect.anything());
    await user.click(within(screen.getByTestId("agents-summary")).getByRole("button", { name: "Show inactive agents too" }));
    expect(screen.getByTestId("agent-status-filter")).toHaveValue("");
  });

  it("says what an agent ID is for next to the list", async () => {
    setupMany();
    await screen.findByText("Ops Agent");
    expect(screen.getByTestId("agent-id-help")).toHaveTextContent(/access grants/);
    expect(screen.getByTestId("agent-id-help")).toHaveTextContent("--agent");
  });

  it("cancels an inline rename with Escape", async () => {
    const user = userEvent.setup();
    setupMany();
    await screen.findByText("Ops Agent");
    await user.click(screen.getAllByTestId("agent-rename")[0]);
    const input = screen.getByTestId("agent-rename-input");
    expect(input).toHaveFocus();
    await user.keyboard("{Escape}");
    expect(screen.queryByTestId("agent-rename-input")).not.toBeInTheDocument();
  });
});

describe("agent detail identifiers", () => {
  it("offers the agent ID and team ID to copy and says where each is used", async () => {
    const user = userEvent.setup();
    setup();
    await user.click(await screen.findByTestId("agent-open"));
    const identity = await screen.findByRole("region", { name: "Agent identity" });
    expect(identity).toHaveTextContent("access grants");
    expect(within(identity).getByRole("button", { name: "Copy agent ID" })).toBeInTheDocument();
    expect(within(identity).getByRole("button", { name: "Copy team ID" })).toBeInTheDocument();
    expect(within(identity).getByRole("button", { name: "Copy team slug" })).toBeInTheDocument();
    expect(identity).toHaveTextContent("team-acme");
  });

  it("says deactivation can be undone and lists the reactivate command", async () => {
    const user = userEvent.setup();
    setup();
    await user.click(await screen.findByTestId("agent-open"));
    await screen.findByTestId("agent-detail");
    expect(screen.getByText(/You can reactivate it later/)).toBeInTheDocument();
    expect(screen.getByTestId("agent-cli-help")).toHaveTextContent("mcp-runtime agent reactivate agt_01arz3ndektsv4rrffq69g5fav");
  });
});
