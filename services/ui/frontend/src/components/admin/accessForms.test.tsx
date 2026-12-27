import { useState } from "react";
import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { axe } from "vitest-axe";

import { GrantForm, SessionForm, type GrantDraft, type SessionDraft } from "./accessForms";
import { AppProviders } from "../../providers/AppProviders";

const TEAMS = {
  teams: [
    { id: "team-acme", slug: "acme", name: "Acme", namespace: "mcp-team-acme" },
    { id: "team-globex", slug: "globex", name: "Globex", namespace: "mcp-team-globex" },
  ],
};

const MEMBERS: Record<string, unknown> = {
  acme: { members: [{ user_id: "user-alice", email: "alice@example.com", role: "owner" }] },
  globex: { members: [{ user_id: "user-bob", email: "bob@example.com", role: "member" }] },
};

const AXE_OPTIONS = { rules: { "color-contrast": { enabled: false } } };

const OPS_AGENT = "agt_01arz3ndektsv4rrffq69g5fav";
const GLOBEX_AGENT = "agt_01arz3ndektsv4rrffq69g5fax";

const GRANTS = [
  { name: "ops-agent", namespace: "mcp-servers-org", server_ref: { name: "demo" }, subject: { agent_id: OPS_AGENT, team_id: "team-acme" }, disabled: false },
  { name: "alice-ops", namespace: "mcp-servers-org", server_ref: { name: "demo" }, subject: { human_id: "user-alice", agent_id: OPS_AGENT, team_id: "team-acme" }, disabled: false },
  { name: "globex-team", namespace: "mcp-servers-org", server_ref: { name: "demo" }, subject: { team_id: "team-globex" }, disabled: false },
  { name: "other-server", namespace: "mcp-servers-org", server_ref: { name: "billing" }, subject: { team_id: "team-acme" }, disabled: false },
  { name: "switched-off", namespace: "mcp-servers-org", server_ref: { name: "demo" }, subject: { team_id: "team-acme" }, disabled: true },
];

const SERVERS = [
  { name: "demo", namespace: "mcp-servers-org", team_id: "team-acme", ready: "1/1", status: "Ready" },
  { name: "billing", namespace: "mcp-servers-org", team_id: "team-acme", ready: "1/1", status: "Ready" },
];

const EMPTY_DRAFT: GrantDraft = {
  name: "picker-test",
  namespace: "mcp-servers-org",
  server: "demo",
  humanID: "",
  agentID: "",
  teamID: "",
  maxTrust: "low",
  allowedSideEffects: ["read"],
  expiresAt: "",
};

const EMPTY_SESSION: SessionDraft = {
  name: "picker-session",
  namespace: "mcp-servers-org",
  server: "demo",
  humanID: "",
  agentID: "",
  teamID: "",
  consentedTrust: "low",
  expiresAt: "",
};

function stubIdentityApi(options: {
  teams?: unknown;
  members?: Record<string, unknown>;
  agents?: Record<string, unknown>;
  failTeams?: boolean;
  failMembers?: boolean;
  holdTeams?: boolean;
  holdMembers?: boolean;
  holdAgents?: boolean;
  failAgents?: boolean;
  grants?: unknown[];
  failGrants?: boolean;
} = {}) {
  let releaseTeams: (() => void) | undefined;
  const teamsGate = new Promise<void>((resolve) => {
    releaseTeams = resolve;
  });
  let releaseMembers: (() => void) | undefined;
  const membersGate = new Promise<void>((resolve) => {
    releaseMembers = resolve;
  });
  let releaseAgents: (() => void) | undefined;
  const agentsGate = new Promise<void>((resolve) => {
    releaseAgents = resolve;
  });
  const fetchMock = vi.fn(async (input: RequestInfo | URL) => {
    const url = String(input);
    if (url.includes("/runtime/grants")) {
      const failed = options.failGrants;
      return { ok: !failed, status: failed ? 500 : 200, json: async () => failed ? { error: "grant_lookup_failed" } : { grants: options.grants ?? GRANTS }, text: async () => JSON.stringify({ error: "grant_lookup_failed" }) } as unknown as Response;
    }
    const agentMatch = url.match(/\/runtime\/teams\/([^/]+)\/agents/);
    if (agentMatch) {
      if (options.holdAgents) await agentsGate;
      if (options.failAgents) {
        return { ok: false, status: 500, json: async () => ({ error: "agent_lookup_failed" }), text: async () => JSON.stringify({ error: "agent_lookup_failed" }) } as unknown as Response;
      }
      const slug = decodeURIComponent(agentMatch[1]);
      const defaults = {
        acme: { agents: [
          { id: OPS_AGENT, team_id: "team-acme", team_slug: "acme", name: "Ops Agent", status: "active" },
          { id: "agt_01arz3ndektsv4rrffq69g5faw", team_id: "team-acme", team_slug: "acme", name: "Retired Agent", status: "inactive" },
        ] },
        globex: { agents: [
          { id: GLOBEX_AGENT, team_id: "team-globex", team_slug: "globex", name: "Build Agent", status: "active" },
        ] },
      };
      return { ok: true, status: 200, json: async () => (options.agents ?? defaults)[slug] ?? { agents: [] }, text: async () => "" } as unknown as Response;
    }
    const memberMatch = url.match(/\/runtime\/teams\/([^/]+)\/members/);
    if (memberMatch) {
      const slug = decodeURIComponent(memberMatch[1]);
      if (options.holdMembers) await membersGate;
      const failed = options.failMembers;
      return {
        ok: !failed,
        status: failed ? 500 : 200,
        json: async () => failed ? { error: "member_lookup_failed" } : (options.members ?? MEMBERS)[slug] ?? { members: [] },
        text: async () => JSON.stringify({ error: "member_lookup_failed" }),
      } as unknown as Response;
    }
    if (options.holdTeams && url.endsWith("/runtime/teams")) await teamsGate;
    const failed = options.failTeams && url.includes("/runtime/teams");
    return {
      ok: !failed,
      status: failed ? 500 : 200,
      json: async () => failed ? { error: "team_lookup_failed" } : (options.teams ?? TEAMS),
      text: async () => JSON.stringify({ error: "team_lookup_failed" }),
    } as unknown as Response;
  });
  vi.stubGlobal("fetch", fetchMock);
  return {
    fetchMock,
    releaseTeams: () => releaseTeams?.(),
    releaseMembers: () => releaseMembers?.(),
    releaseAgents: () => releaseAgents?.(),
  };
}

function FormHarness({ onSubmit = vi.fn(), initial = EMPTY_DRAFT }: { onSubmit?: (draft: GrantDraft) => void; initial?: GrantDraft }) {
  const [draft, setDraft] = useState(initial);
  return (
    <AppProviders>
      <GrantForm
        draft={draft}
        servers={[{ name: "demo", namespace: "mcp-servers-org", team_id: "team-acme", ready: "1/1", status: "Ready" }]}
        namespaces={["mcp-servers-org"]}
        busy={false}
        submitError=""
        onChange={setDraft}
        onCancel={() => {}}
        onSubmit={() => onSubmit(draft)}
      />
    </AppProviders>
  );
}

function SessionFormHarness({ onSubmit = vi.fn(), initial = EMPTY_SESSION }: { onSubmit?: (draft: SessionDraft) => void; initial?: SessionDraft }) {
  const [draft, setDraft] = useState(initial);
  return (
    <AppProviders>
      <SessionForm
        draft={draft}
        servers={SERVERS}
        namespaces={["mcp-servers-org"]}
        busy={false}
        submitError=""
        onChange={setDraft}
        onCancel={() => {}}
        onSubmit={() => onSubmit(draft)}
      />
    </AppProviders>
  );
}

beforeEach(() => {
  delete window.MCP_API_BASE;
});

afterEach(() => {
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

type User = ReturnType<typeof userEvent.setup>;

// Opens "Advanced: grant without an agent" and picks one of its two modes.
async function openAdvanced(user: User, mode: "human" | "team") {
  await user.click(await screen.findByTestId("grant-advanced-toggle"));
  await user.click(screen.getByTestId(`grant-advanced-${mode}`));
}

describe("agent-first grant subject", () => {
  it("leads with one agent picker and no subject-type or team control", async () => {
    stubIdentityApi();
    render(<FormHarness />);

    const agentSelect = await screen.findByTestId("grant-agent-select");
    expect(agentSelect).toHaveValue("");
    expect(screen.getByRole("option", { name: `Ops Agent (${OPS_AGENT}) — team acme` })).toBeInTheDocument();
    expect(screen.getByRole("option", { name: `Build Agent (${GLOBEX_AGENT}) — team globex` })).toBeInTheDocument();
    expect(screen.queryByRole("option", { name: /Retired Agent/ })).not.toBeInTheDocument();
    expect(screen.queryByTestId("grant-subject-mode")).not.toBeInTheDocument();
    expect(screen.queryByTestId("grant-team-select")).not.toBeInTheDocument();
    expect(screen.queryByTestId("grant-human-select")).not.toBeInTheDocument();
    expect(screen.getByTestId("grant-limit-member")).not.toBeChecked();
    expect(screen.getByTestId("grant-advanced-toggle")).toHaveAttribute("aria-expanded", "false");
  });

  it("binds the grant to the selected agent and takes the team from that agent", async () => {
    const user = userEvent.setup();
    const onSubmit = vi.fn();
    stubIdentityApi();
    render(<FormHarness onSubmit={onSubmit} />);

    await user.selectOptions(await screen.findByTestId("grant-agent-select"), OPS_AGENT);
    await user.click(screen.getByTestId("grant-create-submit"));
    expect(onSubmit).toHaveBeenCalledWith(expect.objectContaining({ agentID: OPS_AGENT, teamID: "team-acme", humanID: "" }));
  });

  it("refuses to save without an agent instead of saving a grant bound to nothing", async () => {
    const user = userEvent.setup();
    const onSubmit = vi.fn();
    stubIdentityApi();
    render(<FormHarness onSubmit={onSubmit} />);

    await screen.findByTestId("grant-agent-select");
    await user.click(screen.getByTestId("grant-create-submit"));
    expect(onSubmit).not.toHaveBeenCalled();
    expect(screen.getByTestId("grant-subject-error")).toHaveTextContent("Choose an agent");
  });

  it("follows the agent's team when the agent changes and drops the other team's member", async () => {
    const user = userEvent.setup();
    const onSubmit = vi.fn();
    stubIdentityApi();
    render(<FormHarness onSubmit={onSubmit} />);

    await user.selectOptions(await screen.findByTestId("grant-agent-select"), OPS_AGENT);
    await user.click(screen.getByTestId("grant-limit-member"));
    await user.selectOptions(await screen.findByTestId("grant-human-select"), "user-alice");
    await user.selectOptions(screen.getByTestId("grant-agent-select"), GLOBEX_AGENT);

    expect(await screen.findByRole("option", { name: /bob@example.com/ })).toBeInTheDocument();
    expect(screen.getByTestId("grant-human-select")).toHaveValue("");
    await user.selectOptions(screen.getByTestId("grant-human-select"), "user-bob");
    await user.click(screen.getByTestId("grant-create-submit"));
    expect(onSubmit).toHaveBeenCalledWith(expect.objectContaining({ agentID: GLOBEX_AGENT, teamID: "team-globex", humanID: "user-bob" }));
  });

  it("limits the grant to one member of the agent's team only when the checkbox is set", async () => {
    const user = userEvent.setup();
    const onSubmit = vi.fn();
    const { fetchMock } = stubIdentityApi();
    render(<FormHarness onSubmit={onSubmit} />);

    expect(await screen.findByTestId("grant-limit-member")).toBeDisabled();
    await user.selectOptions(await screen.findByTestId("grant-agent-select"), OPS_AGENT);
    await user.click(screen.getByTestId("grant-limit-member"));

    // Checked with no member chosen must not quietly save the wider agent-only grant.
    await screen.findByTestId("grant-human-select");
    await user.click(screen.getByTestId("grant-create-submit"));
    expect(onSubmit).not.toHaveBeenCalled();
    expect(screen.getByTestId("grant-subject-error")).toHaveTextContent("Choose the member this grant is limited to");

    await user.selectOptions(screen.getByTestId("grant-human-select"), "user-alice");
    await user.click(screen.getByTestId("grant-create-submit"));
    expect(onSubmit).toHaveBeenLastCalledWith(expect.objectContaining({ humanID: "user-alice", agentID: OPS_AGENT, teamID: "team-acme" }));
    expect(fetchMock.mock.calls.some(([url]) => String(url).includes("/runtime/teams/acme/members"))).toBe(true);

    await user.click(screen.getByTestId("grant-limit-member"));
    expect(screen.queryByTestId("grant-human-select")).not.toBeInTheDocument();
    await user.click(screen.getByTestId("grant-create-submit"));
    expect(onSubmit).toHaveBeenLastCalledWith(expect.objectContaining({ humanID: "", agentID: OPS_AGENT, teamID: "team-acme" }));
  });

  it("never offers a custom agent ID outside the directory", async () => {
    stubIdentityApi();
    render(<FormHarness />);

    await screen.findByTestId("grant-agent-select");
    expect(screen.queryByRole("button", { name: "Enter a custom agent ID" })).not.toBeInTheDocument();
    expect(screen.queryByTestId("grant-agent-custom")).not.toBeInTheDocument();
  });

  it("shows active-agent loading, empty, and error states", async () => {
    const held = stubIdentityApi({ holdAgents: true });
    const loading = render(<FormHarness />);
    expect(await screen.findByTestId("grant-agents-loading")).toBeInTheDocument();
    held.releaseAgents();
    expect(await screen.findByTestId("grant-agent-select")).toBeInTheDocument();
    loading.unmount();

    stubIdentityApi({ agents: {} });
    const empty = render(<FormHarness />);
    expect(await screen.findByTestId("grant-agents-empty")).toHaveTextContent("No active agents are available");
    empty.unmount();

    stubIdentityApi({ failAgents: true });
    render(<FormHarness />);
    expect(await screen.findByTestId("grant-agents-error", {}, { timeout: 4000 })).toHaveTextContent("Team agents could not be loaded");
  });

  it("marks an agent from another team than the server as cross-team access", async () => {
    const user = userEvent.setup();
    stubIdentityApi();
    render(<FormHarness />);

    await user.selectOptions(await screen.findByTestId("grant-agent-select"), GLOBEX_AGENT);
    expect(await screen.findByTestId("grant-cross-team-banner")).toHaveTextContent("Cross-team access");
    expect(screen.getByTestId("grant-expires-at")).not.toHaveValue("");
    expect(screen.getByTestId("grant-expires-at")).toBeRequired();
  });
});

describe("advanced grant without an agent", () => {
  it("explains both modes and that the member mode is not tied to an agent", async () => {
    const user = userEvent.setup();
    stubIdentityApi();
    render(<FormHarness />);

    await user.click(await screen.findByTestId("grant-advanced-toggle"));
    expect(screen.getByTestId("grant-advanced-toggle")).toHaveAttribute("aria-expanded", "true");
    expect(screen.getByRole("radio", { name: "One member, any agent (direct OAuth clients)" })).toBeChecked();
    expect(screen.getByRole("radio", { name: "Whole team" })).not.toBeChecked();
    expect(screen.getByText(/It is not tied to any agent\./)).toBeInTheDocument();
    expect(screen.getByText("Covers every member and every agent of the team.")).toBeInTheDocument();
    expect(screen.queryByTestId("grant-agent-select")).not.toBeInTheDocument();
  });

  it("drops a selected agent when switching to a grant without an agent, and back", async () => {
    const user = userEvent.setup();
    const onSubmit = vi.fn();
    stubIdentityApi();
    render(<FormHarness onSubmit={onSubmit} />);

    await user.selectOptions(await screen.findByTestId("grant-agent-select"), OPS_AGENT);
    await openAdvanced(user, "team");
    await user.selectOptions(await screen.findByTestId("grant-team-select"), "acme");
    await user.click(screen.getByTestId("grant-create-submit"));
    expect(onSubmit).toHaveBeenLastCalledWith(expect.objectContaining({ teamID: "team-acme", humanID: "", agentID: "" }));

    await user.click(screen.getByTestId("grant-advanced-toggle"));
    expect(await screen.findByTestId("grant-agent-select")).toHaveValue("");
    onSubmit.mockClear();
    await user.click(screen.getByTestId("grant-create-submit"));
    expect(onSubmit).not.toHaveBeenCalled();
  });

  it("defaults to enforce and preserves selected monitor mode in the submitted grant", async () => {
    const user = userEvent.setup();
    const onSubmit = vi.fn();
    stubIdentityApi();
    render(<FormHarness onSubmit={onSubmit} />);
    expect(screen.getByTestId("grant-mode")).toHaveValue("enforce");
    await openAdvanced(user, "team");
    await user.selectOptions(await screen.findByTestId("grant-team-select"), "acme");
    await user.selectOptions(screen.getByTestId("grant-mode"), "monitor");
    await user.click(screen.getByTestId("grant-create-submit"));
    expect(onSubmit).toHaveBeenCalledWith(expect.objectContaining({ mode: "monitor", teamID: "team-acme" }));
  });

  it("submits the stable user ID selected from the chosen team's member list", async () => {
    const user = userEvent.setup();
    const onSubmit = vi.fn();
    const { fetchMock } = stubIdentityApi();
    render(<FormHarness onSubmit={onSubmit} />);

    await openAdvanced(user, "human");
    await user.selectOptions(await screen.findByTestId("grant-team-select"), "acme");
    await user.selectOptions(await screen.findByTestId("grant-human-select"), "user-alice");
    await user.click(screen.getByTestId("grant-create-submit"));

    expect(onSubmit).toHaveBeenCalledWith(expect.objectContaining({ humanID: "user-alice", teamID: "team-acme", agentID: "" }));
    expect(fetchMock.mock.calls.some(([url]) => String(url).includes("/runtime/teams/acme/members"))).toBe(true);
  });

  it("does not save a member grant with no member as a whole-team grant", async () => {
    const user = userEvent.setup();
    const onSubmit = vi.fn();
    stubIdentityApi();
    render(<FormHarness onSubmit={onSubmit} />);

    await openAdvanced(user, "human");
    await user.selectOptions(await screen.findByTestId("grant-team-select"), "acme");
    await screen.findByTestId("grant-human-select");
    await user.click(screen.getByTestId("grant-create-submit"));
    expect(onSubmit).not.toHaveBeenCalled();
    expect(screen.getByTestId("grant-subject-error")).toHaveTextContent("Choose the member this grant covers");
  });

  it("clears the previous member when the team changes", async () => {
    const user = userEvent.setup();
    stubIdentityApi();
    render(<FormHarness />);

    await openAdvanced(user, "human");
    await user.selectOptions(await screen.findByTestId("grant-team-select"), "acme");
    await user.selectOptions(await screen.findByTestId("grant-human-select"), "user-alice");

    await user.selectOptions(screen.getByTestId("grant-team-select"), "globex");
    expect(await screen.findByRole("option", { name: /bob@example.com/ })).toBeInTheDocument();
    expect(screen.getByTestId("grant-human-select")).toHaveValue("");
    expect(screen.queryByRole("option", { name: /alice@example.com/ })).not.toBeInTheDocument();
  });

  it("shows cross-team access and requires a 24-hour-defaulted expiry", async () => {
    const user = userEvent.setup();
    stubIdentityApi();
    render(<FormHarness />);

    await openAdvanced(user, "team");
    await user.selectOptions(await screen.findByTestId("grant-team-select"), "globex");
    expect(await screen.findByTestId("grant-cross-team-banner")).toHaveTextContent("Cross-team access");
    expect(screen.getByTestId("grant-expires-at")).not.toHaveValue("");
    expect(screen.getByTestId("grant-expires-at")).toBeRequired();
  });

  it("shows loading, empty, and API error states and allows a marked custom ID", async () => {
    const user = userEvent.setup();
    const onSubmit = vi.fn();
    const teamsRequest = stubIdentityApi({ holdTeams: true });
    const loading = render(<FormHarness />);
    expect(screen.getByTestId("grant-teams-loading")).toBeInTheDocument();
    teamsRequest.releaseTeams();
    await screen.findByTestId("grant-agent-select");
    loading.unmount();

    stubIdentityApi({ teams: { teams: [] } });
    const { unmount } = render(<FormHarness onSubmit={onSubmit} />);
    expect(await screen.findByTestId("grant-teams-empty")).toHaveTextContent("No teams are available");
    await openAdvanced(user, "team");
    expect(screen.getByTestId("grant-teams-empty")).toHaveTextContent("No teams are available");
    await user.click(screen.getByRole("button", { name: "Enter a custom team ID" }));
    expect(screen.getByTestId("grant-team-not-in-directory")).toHaveTextContent("Not in directory");
    await user.type(screen.getByTestId("grant-team-custom"), "external-team");
    await user.click(screen.getByTestId("grant-create-submit"));
    expect(onSubmit).toHaveBeenCalledWith(expect.objectContaining({ teamID: "external-team" }));
    unmount();

    stubIdentityApi({ failTeams: true });
    render(<FormHarness />);
    expect(await screen.findByTestId("grant-teams-error", {}, { timeout: 4000 })).toHaveTextContent("Teams could not be loaded");
    await openAdvanced(user, "team");
    await user.click(await screen.findByRole("button", { name: "Enter a custom team ID" }, { timeout: 4000 }));
    expect(screen.getByTestId("grant-team-custom")).toBeInTheDocument();
  });

  it("shows loading, empty, and API error states for team members", async () => {
    const user = userEvent.setup();
    const { releaseMembers } = stubIdentityApi({ holdMembers: true });
    const first = render(<FormHarness />);

    await openAdvanced(user, "human");
    await user.selectOptions(await screen.findByTestId("grant-team-select"), "acme");
    expect(await screen.findByTestId("grant-members-loading")).toBeInTheDocument();
    releaseMembers();
    expect(await screen.findByTestId("grant-human-select")).toBeInTheDocument();
    first.unmount();

    stubIdentityApi({ members: { acme: { members: [] } } });
    render(<FormHarness />);
    await openAdvanced(user, "human");
    await user.selectOptions(await screen.findByTestId("grant-team-select"), "acme");
    expect(await screen.findByTestId("grant-members-empty")).toHaveTextContent("This team has no members");
  });

  it("offers a marked custom human ID when needed", async () => {
    const user = userEvent.setup();
    const onSubmit = vi.fn();
    stubIdentityApi();
    render(<FormHarness onSubmit={onSubmit} />);

    await openAdvanced(user, "human");
    await user.selectOptions(await screen.findByTestId("grant-team-select"), "acme");
    await user.click(await screen.findByRole("button", { name: "Enter a custom human ID" }));
    expect(screen.getByTestId("grant-human-not-in-directory")).toHaveTextContent("Not in directory");
    expect(screen.getByText(/Enter the user ID exactly as it appears/)).toBeInTheDocument();
    await user.type(screen.getByTestId("grant-human-custom"), "external-user");
    await user.click(screen.getByTestId("grant-create-submit"));
    expect(screen.getByTestId("grant-human-custom")).toHaveValue("external-user");
    expect(onSubmit).toHaveBeenCalledWith(expect.objectContaining({ humanID: "external-user", teamID: "team-acme" }));
  });

  it("shows a member API error and offers the custom ID path", async () => {
    const user = userEvent.setup();
    stubIdentityApi({ failMembers: true });
    render(<FormHarness />);

    await openAdvanced(user, "human");
    await user.selectOptions(await screen.findByTestId("grant-team-select"), "acme");
    expect(await screen.findByTestId("grant-members-error", {}, { timeout: 4000 })).toHaveTextContent("Team members could not be loaded");
    await user.click(screen.getByRole("button", { name: "Enter a custom human ID" }));
    expect(screen.getByTestId("grant-human-custom")).toBeInTheDocument();
  });

  it("explains custom ID fields, expiry hints and where per-tool rules are set", async () => {
    const user = userEvent.setup();
    stubIdentityApi({ teams: { teams: [] } });
    render(<FormHarness />);
    await openAdvanced(user, "team");
    await user.click(await screen.findByRole("button", { name: "Enter a custom team ID" }));
    expect(screen.getByText(/Enter the team ID exactly as it appears/)).toBeInTheDocument();
    expect(screen.getByText(/Your local time.*Leave empty for no expiry\./)).toBeInTheDocument();
    expect(screen.getByText(/To allow only named tools, use mcp-runtime access grant init --tool <name>/)).toBeInTheDocument();
    expect(screen.queryByText("Per-tool rules are not set from this form.")).not.toBeInTheDocument();
  });
});

// A grant draft that already carries a subject (an existing record) must open
// in the matching mode and come back out with exactly the same subject.
describe("existing grant subjects", () => {
  it.each([
    ["member-only", { humanID: "user-alice", agentID: "", teamID: "team-acme" }, "human"],
    ["team-only", { humanID: "", agentID: "", teamID: "team-acme" }, "team"],
  ] as const)("opens a %s subject in its advanced mode and round-trips it unchanged", async (_label, subject, mode) => {
    const user = userEvent.setup();
    const onSubmit = vi.fn();
    stubIdentityApi();
    render(<FormHarness onSubmit={onSubmit} initial={{ ...EMPTY_DRAFT, ...subject }} />);

    expect(screen.getByTestId(`grant-advanced-${mode}`)).toBeChecked();
    expect(screen.queryByTestId("grant-agent-select")).not.toBeInTheDocument();
    await waitFor(() => expect(screen.getByTestId("grant-team-select")).toHaveValue("acme"));
    if (mode === "human") expect(await screen.findByTestId("grant-human-select")).toHaveValue("user-alice");
    else expect(screen.queryByTestId("grant-human-select")).not.toBeInTheDocument();
    await user.click(screen.getByTestId("grant-create-submit"));

    expect(onSubmit).toHaveBeenCalledTimes(1);
    expect(onSubmit.mock.calls[0][0]).toMatchObject(subject);
  });

  it.each([
    ["agent-only", { humanID: "", agentID: OPS_AGENT, teamID: "team-acme" }],
    ["member and agent", { humanID: "user-alice", agentID: OPS_AGENT, teamID: "team-acme" }],
  ])("opens a %s subject on the agent picker and round-trips it unchanged", async (_label, subject) => {
    const user = userEvent.setup();
    const onSubmit = vi.fn();
    stubIdentityApi();
    render(<FormHarness onSubmit={onSubmit} initial={{ ...EMPTY_DRAFT, ...subject }} />);

    expect(await screen.findByTestId("grant-agent-select")).toHaveValue(OPS_AGENT);
    if (subject.humanID) {
      expect(screen.getByTestId("grant-limit-member")).toBeChecked();
      expect(await screen.findByTestId("grant-human-select")).toHaveValue("user-alice");
    } else {
      expect(screen.getByTestId("grant-limit-member")).not.toBeChecked();
    }
    await user.click(screen.getByTestId("grant-create-submit"));

    expect(onSubmit).toHaveBeenCalledTimes(1);
    expect(onSubmit.mock.calls[0][0]).toMatchObject(subject);
  });

  it("keeps a saved team ID and member ID that the directory no longer lists", async () => {
    const user = userEvent.setup();
    const onSubmit = vi.fn();
    stubIdentityApi();
    const subject = { humanID: "user-gone", agentID: "", teamID: "team-retired" };
    // An unlisted team differs from the server's team, so the record carries an expiry.
    const expiresAt = new Date(Date.now() + 48 * 3_600_000).toISOString().slice(0, 16);
    render(<FormHarness onSubmit={onSubmit} initial={{ ...EMPTY_DRAFT, ...subject, expiresAt }} />);

    expect(await screen.findByTestId("grant-team-custom")).toHaveValue("team-retired");
    expect(screen.getByTestId("grant-human-custom")).toHaveValue("user-gone");
    await user.click(screen.getByTestId("grant-create-submit"));
    expect(onSubmit.mock.calls[0][0]).toMatchObject(subject);
  });
});

describe("session created from a grant", () => {
  it("offers a grant picker instead of free subject fields", async () => {
    stubIdentityApi();
    render(<SessionFormHarness />);

    const grantSelect = await screen.findByTestId("session-grant-select");
    expect(grantSelect).toHaveValue("");
    expect(screen.getByRole("option", { name: /^ops-agent — / })).toBeInTheDocument();
    // Only grants for the selected server are offered, and unusable ones cannot be chosen.
    expect(screen.queryByRole("option", { name: /^other-server — / })).not.toBeInTheDocument();
    expect(screen.getByRole("option", { name: /^switched-off — .*disabled, unavailable/ })).toBeDisabled();
    expect(screen.queryByTestId("session-subject-mode")).not.toBeInTheDocument();
    expect(screen.queryByTestId("session-team-select")).not.toBeInTheDocument();
    expect(screen.queryByTestId("session-human-select")).not.toBeInTheDocument();
  });

  it("takes the subject and server from the chosen grant", async () => {
    const user = userEvent.setup();
    const onSubmit = vi.fn();
    stubIdentityApi();
    render(<SessionFormHarness onSubmit={onSubmit} />);

    await user.selectOptions(await screen.findByTestId("session-grant-select"), "alice-ops");
    const summary = screen.getByTestId("session-grant-subject");
    expect(summary).toHaveTextContent("demo");
    expect(summary).toHaveTextContent(OPS_AGENT);
    expect(summary).toHaveTextContent("user-alice");
    expect(summary).toHaveTextContent("team-acme");
    // The grant already names the member, so there is nothing left to choose.
    expect(screen.queryByTestId("session-human-select")).not.toBeInTheDocument();
    await user.click(screen.getByTestId("session-create-submit"));
    expect(onSubmit).toHaveBeenCalledWith(expect.objectContaining({ server: "demo", humanID: "user-alice", agentID: OPS_AGENT, teamID: "team-acme" }));
  });

  it("sets the server from the grant when no server was chosen first", async () => {
    const user = userEvent.setup();
    const onSubmit = vi.fn();
    stubIdentityApi();
    render(<SessionFormHarness onSubmit={onSubmit} initial={{ ...EMPTY_SESSION, server: "" }} />);

    await user.selectOptions(await screen.findByTestId("session-grant-select"), "other-server");
    await user.click(screen.getByTestId("session-create-submit"));
    expect(onSubmit).toHaveBeenCalledWith(expect.objectContaining({ server: "billing", teamID: "team-acme", humanID: "", agentID: "" }));
  });

  it("refuses to create a session without a grant", async () => {
    const user = userEvent.setup();
    const onSubmit = vi.fn();
    stubIdentityApi();
    render(<SessionFormHarness onSubmit={onSubmit} />);

    await screen.findByTestId("session-grant-select");
    await user.click(screen.getByTestId("session-create-submit"));
    expect(onSubmit).not.toHaveBeenCalled();
    expect(screen.getByTestId("session-grant-error")).toHaveTextContent("Choose the grant this session runs under");
  });

  it("lets a grant without a member name the member from the grant's team, optionally", async () => {
    const user = userEvent.setup();
    const onSubmit = vi.fn();
    stubIdentityApi();
    render(<SessionFormHarness onSubmit={onSubmit} />);

    await user.selectOptions(await screen.findByTestId("session-grant-select"), "ops-agent");
    const member = await screen.findByTestId("session-human-select");
    expect(screen.getByRole("option", { name: /alice@example.com/ })).toBeInTheDocument();
    expect(screen.queryByRole("option", { name: /bob@example.com/ })).not.toBeInTheDocument();

    // The API accepts a session with the grant's own subject, so the member stays optional.
    await user.click(screen.getByTestId("session-create-submit"));
    expect(onSubmit).toHaveBeenLastCalledWith(expect.objectContaining({ humanID: "", agentID: OPS_AGENT, teamID: "team-acme" }));

    await user.selectOptions(member, "user-alice");
    await user.click(screen.getByTestId("session-create-submit"));
    expect(onSubmit).toHaveBeenLastCalledWith(expect.objectContaining({ humanID: "user-alice", agentID: OPS_AGENT, teamID: "team-acme" }));
  });

  it("clears the grant and its subject when the server changes away from it", async () => {
    const user = userEvent.setup();
    const onSubmit = vi.fn();
    stubIdentityApi();
    render(<SessionFormHarness onSubmit={onSubmit} />);

    await user.selectOptions(await screen.findByTestId("session-grant-select"), "ops-agent");
    await user.selectOptions(screen.getByRole("combobox", { name: /Server/ }), "billing");
    expect(screen.getByTestId("session-grant-select")).toHaveValue("");
    expect(screen.queryByTestId("session-grant-subject")).not.toBeInTheDocument();
    expect(screen.getByRole("option", { name: /^other-server — / })).toBeInTheDocument();
    await user.click(screen.getByTestId("session-create-submit"));
    expect(onSubmit).not.toHaveBeenCalled();
  });

  it("shows grant loading failures and an empty namespace without a subject fallback", async () => {
    stubIdentityApi({ grants: [] });
    const empty = render(<SessionFormHarness />);
    expect(await screen.findByTestId("session-grants-empty")).toHaveTextContent("No grants cover this server");
    empty.unmount();

    const user = userEvent.setup();
    const onSubmit = vi.fn();
    stubIdentityApi({ failGrants: true });
    render(<SessionFormHarness onSubmit={onSubmit} />);
    expect(await screen.findByTestId("session-grants-error", {}, { timeout: 4000 })).toHaveTextContent("Grants could not be loaded");
    await user.click(screen.getByTestId("session-create-submit"));
    expect(onSubmit).not.toHaveBeenCalled();
    expect(screen.getByTestId("session-grant-error")).toBeInTheDocument();
  });

  it("requires a 24-hour-defaulted expiry for a cross-team session", async () => {
    const user = userEvent.setup();
    stubIdentityApi();
    render(<SessionFormHarness />);

    await user.selectOptions(await screen.findByTestId("session-grant-select"), "globex-team");
    expect(await screen.findByTestId("session-cross-team-banner")).toHaveTextContent("Cross-team access");
    expect(screen.getByTestId("session-expires")).not.toHaveValue("");
    expect(screen.getByTestId("session-expires")).toBeRequired();
  });

  it("shows the local-time hint on the session expiry field", async () => {
    stubIdentityApi();
    render(<SessionFormHarness />);
    expect(await screen.findByText(/Your local time.*Leave empty for no expiry\./)).toBeInTheDocument();
  });
});

describe("access form accessibility", () => {
  it("has no axe violations in the agent, advanced and grant-backed session states", async () => {
    const user = userEvent.setup();
    stubIdentityApi();
    const grant = render(<FormHarness />);
    await user.selectOptions(await screen.findByTestId("grant-agent-select"), OPS_AGENT);
    await user.click(screen.getByTestId("grant-limit-member"));
    await screen.findByTestId("grant-human-select");
    expect(await axe(grant.container, AXE_OPTIONS)).toHaveNoViolations();
    await openAdvanced(user, "human");
    await screen.findByTestId("grant-team-select");
    expect(await axe(grant.container, AXE_OPTIONS)).toHaveNoViolations();
    grant.unmount();

    const session = render(<SessionFormHarness />);
    await user.selectOptions(await screen.findByTestId("session-grant-select"), "ops-agent");
    await screen.findByTestId("session-human-select");
    expect(await axe(session.container, AXE_OPTIONS)).toHaveNoViolations();
  });
  it("summarises what the grant will permit before it is created", async () => {
    const user = userEvent.setup();
    stubIdentityApi();
    render(<FormHarness />);
    const summary = screen.getByTestId("grant-summary");
    expect(summary).toHaveTextContent("every tool on demo that needs up to low trust");
    expect(summary).toHaveTextContent("Tools may read data.");
    expect(summary).toHaveTextContent("It does not expire.");
    await user.click(screen.getByTestId("grant-effect-destructive"));
    await user.selectOptions(screen.getByTestId("grant-trust"), "high");
    expect(summary).toHaveTextContent("up to high trust");
    expect(summary).toHaveTextContent("delete data or make changes that cannot be undone");
  });

  it("moves focus to the first field that needs fixing when validation fails", async () => {
    const user = userEvent.setup();
    const onSubmit = vi.fn();
    stubIdentityApi();
    render(<FormHarness onSubmit={onSubmit} />);
    await user.clear(screen.getByTestId("grant-name"));
    await user.click(screen.getByTestId("grant-create-submit"));
    expect(onSubmit).not.toHaveBeenCalled();
    await waitFor(() => expect(screen.getByTestId("grant-name")).toHaveFocus());
    await user.type(screen.getByTestId("grant-name"), "ok-name");
    await user.click(screen.getByTestId("grant-create-submit"));
    expect(onSubmit).not.toHaveBeenCalled();
    expect(screen.getByTestId("grant-subject-error")).toHaveTextContent("Choose an agent");
    await waitFor(() => expect(screen.getByTestId("grant-agent-select")).toHaveFocus());
  });

  it("refuses a session expiry that has already passed", async () => {
    const user = userEvent.setup();
    const onSubmit = vi.fn();
    stubIdentityApi();
    render(<SessionFormHarness onSubmit={onSubmit} />);
    await user.selectOptions(await screen.findByTestId("session-grant-select"), "ops-agent");
    await user.type(screen.getByTestId("session-expires"), "2020-01-01T00:00");
    await user.click(screen.getByTestId("session-create-submit"));
    expect(onSubmit).not.toHaveBeenCalled();
    expect(screen.getByText("Choose a future expiry time.")).toBeInTheDocument();
  });

  it("says where to find an ID that has to be typed", async () => {
    const user = userEvent.setup();
    stubIdentityApi();
    render(<FormHarness />);
    await openAdvanced(user, "human");
    await user.selectOptions(await screen.findByTestId("grant-team-select"), "acme");
    await user.click(await screen.findByRole("button", { name: "Enter a custom human ID" }));
    expect(screen.getByText(/mcp-runtime team user list <team-slug>/)).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Enter a custom team ID" }));
    expect(screen.getByText(/mcp-runtime team list --output json/)).toBeInTheDocument();
  });
});
