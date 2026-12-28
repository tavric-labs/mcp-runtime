import { render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { TeamsPanel } from "./TeamsPanel";
import { AppProviders } from "../../providers/AppProviders";

const TEAMS = {
  teams: [
    { id: "t-1", slug: "acme", name: "Acme", namespace: "mcp-team-acme" },
    { id: "t-2", slug: "globex", name: "Globex", namespace: "mcp-team-globex" },
  ],
};

const MEMBERS: Record<string, unknown> = {
  acme: { members: [{ user_id: "u-1", email: "alice@example.com", role: "owner" }] },
  globex: { members: [{ user_id: "u-2", email: "bob@example.com", role: "member" }] },
};

// Resolves the members read only when the test releases it, so the panel can be
// observed mid-switch.
function stubTeams(options: { gateSlug?: string } = {}) {
  let release: (() => void) | undefined;
  const gate = new Promise<void>((resolve) => {
    release = resolve;
  });

  const fetchMock = vi.fn(async (input: RequestInfo | URL, _init?: RequestInit) => {
    const url = String(input);
    const agentMatch = url.match(/\/runtime\/teams\/([^/]+)\/agents/);
    if (agentMatch) {
      const slug = decodeURIComponent(agentMatch[1]);
      if (options.gateSlug === slug) await gate;
      return { ok: true, status: 200, json: async () => ({ agents: [{ id: `agt-${slug}`, name: `${slug} agent`, team_id: slug === "acme" ? "t-1" : "t-2", team_slug: slug, status: "active" }] }) } as Response;
    }
    const memberMatch = url.match(/\/runtime\/teams\/([^/]+)\/members/);
    if (memberMatch) {
      const slug = decodeURIComponent(memberMatch[1]);
      if (options.gateSlug === slug) {
        await gate;
      }
      return {
        ok: true,
        status: 200,
        json: async () => MEMBERS[slug] ?? { members: [] },
      } as unknown as Response;
    }
    return { ok: true, status: 200, json: async () => TEAMS } as unknown as Response;
  });

  vi.stubGlobal("fetch", fetchMock);
  return { fetchMock, release: () => release?.() };
}

function renderTeams() {
  return render(
    <AppProviders>
      <TeamsPanel onSignIn={() => {}} />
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

describe("TeamsPanel", () => {
  it("selects the first team and shows only its members", async () => {
    stubTeams();

    renderTeams();

    await screen.findByTestId("teams-table");
    const members = await screen.findByTestId("team-members-table");
    expect(within(members).getByText("alice@example.com")).toBeInTheDocument();
    expect(within(members).queryByText("bob@example.com")).not.toBeInTheDocument();
  });

  it("never shows the previous team's members under a newly selected team", async () => {
    const user = userEvent.setup();
    const { release } = stubTeams({ gateSlug: "globex" });

    renderTeams();
    await screen.findByTestId("team-members-table");

    await user.selectOptions(screen.getByTestId("team-select-input"), "globex");

    // While the new read is in flight the heading has changed, so the old rows
    // must be gone rather than mislabelled.
    expect(await screen.findByTestId("team-members-loading")).toBeInTheDocument();
    expect(screen.queryByText("alice@example.com")).not.toBeInTheDocument();
    expect(screen.getByRole("heading", { name: "Members of Globex" })).toBeInTheDocument();

    release();
    await waitFor(() =>
      expect(within(screen.getByTestId("team-members-table")).getByText("bob@example.com")).toBeInTheDocument()
    );
  });

  it("confirms member removal by name and consequence before writing", async () => {
    const user = userEvent.setup();
    const { fetchMock } = stubTeams();

    renderTeams();
    await screen.findByTestId("team-members-table");

    await user.click(screen.getByTestId("member-remove"));
    const dialog = await screen.findByTestId("teams-confirm");
    expect(dialog).toHaveTextContent("Remove alice@example.com from Acme?");
    expect(dialog).toHaveTextContent("The account itself is not deleted.");
    expect(dialog).toHaveTextContent("API keys and sessions stay active");
    expect(dialog).toHaveTextContent("mcp-runtime user deactivate u-1 --yes");
    expect(dialog).toHaveTextContent("This is the team's only owner");
    expect(dialog).not.toHaveTextContent("namespace .");
    expect(screen.getByTestId("teams-confirm-yes")).toHaveTextContent("Remove only owner");
    expect(fetchMock.mock.calls.filter((call) => (call[1] as RequestInit)?.method === "DELETE")).toHaveLength(0);

    await user.click(screen.getByTestId("teams-confirm-cancel"));
    expect(screen.queryByTestId("teams-confirm")).not.toBeInTheDocument();
    expect(fetchMock.mock.calls.filter((call) => (call[1] as RequestInit)?.method === "DELETE")).toHaveLength(0);
  });

  it("describes account creation as creating an account, not inviting one", async () => {
    const user = userEvent.setup();
    stubTeams();

    renderTeams();
    await screen.findByTestId("team-members-table");

    await user.click(screen.getByTestId("team-user-toggle"));
    const form = await screen.findByTestId("team-user-form");
    expect(form).toHaveTextContent("For an account that already exists, choose Add existing user");
  });
});

describe("team account errors and existing users", () => {
  it("shows the API validation message inside the account form", async () => {
    const user = userEvent.setup();
    const { fetchMock } = stubTeams();
    const read = fetchMock.getMockImplementation()!;
    fetchMock.mockImplementation(async (input, ...args) => {
      const init = args[0] as RequestInit | undefined;
      if (init?.method === "POST") return {
        ok: false, status: 400,
        text: async () => JSON.stringify({ error: "invalid_request_body", message: "valid email required" }),
      } as Response;
      return read(input);
    });
    renderTeams();
    await screen.findByTestId("team-members-table");
    await user.click(screen.getByTestId("team-user-toggle"));
    await user.type(screen.getByTestId("team-user-email"), "invalid-email");
    await user.type(screen.getByTestId("team-user-password"), "password123");
    await user.click(screen.getByTestId("team-user-submit"));
    expect(await screen.findByTestId("team-user-error")).toHaveTextContent("valid email required");
    expect(screen.getByTestId("team-user-form")).not.toHaveTextContent("invalid_request_body");
  });

  it("offers adding the existing user after a conflict without sending a password", async () => {
    const user = userEvent.setup();
    const { fetchMock } = stubTeams();
    const read = fetchMock.getMockImplementation()!;
    const writes: Array<[string, RequestInit]> = [];
    fetchMock.mockImplementation(async (input, ...args) => {
      const init = args[0] as RequestInit | undefined;
      if (init?.method === "POST") {
        writes.push([String(input), init]);
        return { ok: false, status: 409, text: async () => JSON.stringify({ error: "conflict", message: "a user with this email already exists; add them as a member instead" }) } as Response;
      }
      if (init?.method === "PUT") {
        writes.push([String(input), init]);
        return { ok: true, status: 200, json: async () => ({ membership: {} }) } as Response;
      }
      return read(input);
    });
    renderTeams();
    await screen.findByTestId("team-members-table");
    await user.click(screen.getByTestId("team-user-toggle"));
    await user.type(screen.getByTestId("team-user-email"), "alice@example.com");
    await user.type(screen.getByTestId("team-user-password"), "password123");
    await user.click(screen.getByTestId("team-user-submit"));
    await user.click(await screen.findByTestId("team-user-conflict-existing"));
    expect(screen.queryByTestId("team-user-password")).not.toBeInTheDocument();
    await user.type(screen.getByTestId("team-existing-user-id"), "u-9");
    await user.click(screen.getByTestId("team-user-submit"));
    expect(await screen.findByTestId("teams-action-notice")).toHaveTextContent("Existing user added");
    expect(writes[1][0]).toBe("/api/ui/v1/runtime/teams/acme/members/u-9");
    expect(JSON.parse(String(writes[1][1].body))).toEqual({ role: "member" });
  });

  it("rejects a short password locally and explains the minimum", async () => {
    const user = userEvent.setup();
    const { fetchMock } = stubTeams();
    renderTeams();
    await screen.findByTestId("team-members-table");
    await user.click(screen.getByTestId("team-user-toggle"));
    await user.type(screen.getByTestId("team-user-email"), "member@example.com");
    await user.type(screen.getByTestId("team-user-password"), "short");
    await user.click(screen.getByTestId("team-user-submit"));
    expect(screen.getByTestId("team-user-form")).toHaveTextContent("Use at least 8 characters.");
    expect(fetchMock.mock.calls.every(call => !String(call[0]).endsWith("/users"))).toBe(true);
  });
});


describe("team overview", () => {
  it("shows membership totals and associated agents for the selected team", async () => {
    stubTeams();
    renderTeams();
    const overview = await screen.findByTestId("team-overview");
    await screen.findByTestId("team-members-table");
    expect(within(overview).getByText("t-1")).toBeInTheDocument();
    expect(within(overview).getByRole("group", { name: "Selected team membership" })).toHaveTextContent("Members1");
    expect(within(overview).getByRole("group", { name: "Selected team membership" })).toHaveTextContent("Owners1");
    expect(await screen.findByRole("link", { name: "acme agent" })).toHaveAttribute("href", "#/agents?team=acme&agent=agt-acme");
  });

  it("clears old agents, members and an open member form when switching teams", async () => {
    const user = userEvent.setup();
    const { release } = stubTeams({ gateSlug: "globex" });
    renderTeams();
    await screen.findByRole("link", { name: "acme agent" });
    await user.click(screen.getByTestId("team-user-toggle"));
    await user.type(screen.getByTestId("team-user-email"), "not-submitted@example.com");
    await user.selectOptions(screen.getByTestId("team-select-input"), "globex");
    await screen.findByTestId("team-agents-loading");
    expect(screen.queryByRole("link", { name: "acme agent" })).not.toBeInTheDocument();
    expect(screen.queryByTestId("team-user-form")).not.toBeInTheDocument();
    expect(screen.queryByText("alice@example.com")).not.toBeInTheDocument();
    release();
    await screen.findByRole("link", { name: "globex agent" });
    expect(screen.getByTestId("team-members-table")).toHaveTextContent("bob@example.com");
  });
});

describe("team forms and hints", () => {
  it("does not promise a change-password flow and says how to share the password", async () => {
    const user = userEvent.setup();
    stubTeams();
    renderTeams();
    await screen.findByTestId("team-members-table");
    await user.click(screen.getByTestId("team-user-toggle"));
    const form = screen.getByTestId("team-user-form");
    expect(form).not.toHaveTextContent("should change it");
    expect(form).toHaveTextContent("Share it with the member through a private channel.");
    expect(form).toHaveTextContent("mcp-runtime team user create acme --email <email> --role member");
    expect(form).toHaveTextContent("Owners add, remove and promote members.");
  });

  it("uses the plain remove wording for a non-owner when the team has another owner", async () => {
    const user = userEvent.setup();
    stubTeams();
    renderTeams();
    await screen.findByTestId("team-members-table");
    await user.selectOptions(screen.getByTestId("team-select-input"), "globex");
    await screen.findByText("bob@example.com");
    await user.click(screen.getByTestId("member-remove"));
    const dialog = await screen.findByTestId("teams-confirm");
    expect(dialog).not.toHaveTextContent("only owner");
    expect(screen.getByTestId("teams-confirm-yes")).toHaveTextContent("Remove member");
  });

  it("keeps the typed user ID and offers no shortcut when adding an existing user conflicts", async () => {
    const user = userEvent.setup();
    const { fetchMock } = stubTeams();
    const read = fetchMock.getMockImplementation()!;
    fetchMock.mockImplementation(async (input, ...args) => {
      const init = args[0] as RequestInit | undefined;
      if (init?.method === "PUT") return { ok: false, status: 409, text: async () => JSON.stringify({ error: "conflict", message: "conflict" }) } as Response;
      return read(input);
    });
    renderTeams();
    await screen.findByTestId("team-members-table");
    await user.click(screen.getByTestId("team-existing-user-toggle"));
    await user.type(screen.getByTestId("team-existing-user-id"), "u-9");
    await user.click(screen.getByTestId("team-user-submit"));
    expect(await screen.findByTestId("team-user-error")).toBeInTheDocument();
    expect(screen.queryByTestId("team-user-conflict-existing")).not.toBeInTheDocument();
    expect(screen.getByTestId("team-existing-user-id")).toHaveValue("u-9");
  });

  it("explains the user ID and says the role was set when the user is already a member", async () => {
    const user = userEvent.setup();
    const { fetchMock } = stubTeams();
    const read = fetchMock.getMockImplementation()!;
    fetchMock.mockImplementation(async (input, ...args) => {
      const init = args[0] as RequestInit | undefined;
      if (init?.method === "PUT") return { ok: true, status: 200, json: async () => ({ membership: {} }) } as Response;
      return read(input);
    });
    renderTeams();
    await screen.findByTestId("team-members-table");
    await user.click(screen.getByTestId("team-existing-user-toggle"));
    const form = screen.getByTestId("team-user-form");
    expect(form).toHaveTextContent("not an email address");
    expect(form).toHaveTextContent("already on the team updates their role");
    await user.type(screen.getByTestId("team-existing-user-id"), "u-1");
    await user.click(screen.getByTestId("team-user-submit"));
    const notice = await screen.findByTestId("teams-action-notice");
    expect(notice).toHaveTextContent("Role set to member");
    expect(notice).not.toHaveTextContent("added");
  });

  it("gives separate slug errors for empty and malformed input and clears them on edit", async () => {
    const user = userEvent.setup();
    stubTeams();
    renderTeams();
    await screen.findByTestId("team-members-table");
    await user.click(screen.getByTestId("team-create-toggle"));
    await user.click(screen.getByTestId("team-create-submit"));
    const form = screen.getByTestId("team-create-form");
    expect(form).toHaveTextContent("Enter a team slug, for example acme.");
    await user.type(screen.getByTestId("team-slug"), "Bad Slug");
    expect(form).not.toHaveTextContent("Enter a team slug");
    await user.click(screen.getByTestId("team-create-submit"));
    expect(form).toHaveTextContent("starting and ending with a letter or digit");
  });

  it("sets the add-member mode explicitly and hides the team picker for a single team", async () => {
    const user = userEvent.setup();
    stubTeams();
    renderTeams();
    await screen.findByTestId("team-members-table");
    const create = screen.getByTestId("team-user-toggle");
    const existing = screen.getByTestId("team-existing-user-toggle");
    expect(create).toHaveAttribute("aria-pressed", "false");
    await user.click(existing);
    expect(existing).toHaveAttribute("aria-pressed", "true");
    expect(create).toHaveAttribute("aria-pressed", "false");
    await user.click(create);
    expect(create).toHaveAttribute("aria-pressed", "true");
    await user.click(create);
    expect(create).toHaveAttribute("aria-pressed", "true");
  });

  it("hides the team picker when there is only one team", async () => {
    stubTeams();
    const { TeamsPanel: Panel } = await import("./TeamsPanel");
    render(
      <AppProviders>
        <Panel onSignIn={() => {}} managedTeams={[TEAMS.teams[0]]} initialTeam="acme" />
      </AppProviders>
    );
    await screen.findByTestId("team-members-table");
    expect(screen.queryByTestId("team-select-input")).not.toBeInTheDocument();
  });
});

describe("team usability", () => {
  it("explains the difference between creating an account and adding an existing user before either is chosen", async () => {
    stubTeams();
    renderTeams();
    await screen.findByTestId("team-members-table");
    const chooser = screen.getByRole("group", { name: "Add someone to Acme" });
    expect(within(chooser).getByTestId("team-user-toggle")).toHaveAccessibleDescription(/does not have a platform account yet/);
    expect(within(chooser).getByTestId("team-existing-user-toggle")).toHaveAccessibleDescription(/already signs in to this platform/);
    expect(chooser).toHaveTextContent("Their password does not change");
  });

  it("lets the owner reveal the temporary password they must share", async () => {
    const user = userEvent.setup();
    stubTeams();
    renderTeams();
    await screen.findByTestId("team-members-table");
    await user.click(screen.getByTestId("team-user-toggle"));
    expect(screen.getByTestId("team-user-email")).toHaveFocus();
    const password = screen.getByTestId("team-user-password");
    await user.type(password, "s3cret-pass");
    expect(password).toHaveAttribute("type", "password");
    await user.click(screen.getByRole("checkbox", { name: "Show password" }));
    expect(password).toHaveAttribute("type", "text");
    expect(password).toHaveValue("s3cret-pass");
  });

  it("warns before demoting the team's only owner", async () => {
    const user = userEvent.setup();
    const { fetchMock } = stubTeams();
    renderTeams();
    await screen.findByText("alice@example.com");
    await user.click(screen.getByTestId("member-role"));
    const dialog = await screen.findByTestId("teams-confirm");
    expect(dialog).toHaveTextContent("This is the team's only owner");
    expect(dialog).toHaveTextContent("platform administrator");
    expect(fetchMock.mock.calls.filter((call) => (call[1] as RequestInit)?.method === "PUT")).toHaveLength(0);
  });

  it("says what the team ID and slug are used for and lets both be copied", async () => {
    stubTeams();
    renderTeams();
    await screen.findByTestId("team-members-table");
    const overview = screen.getByTestId("team-overview");
    expect(overview).toHaveTextContent("Used in access grants");
    expect(overview).toHaveTextContent("Used in CLI commands");
    expect(within(overview).getByRole("button", { name: "Copy selected team ID" })).toBeInTheDocument();
    expect(within(overview).getByRole("button", { name: "Copy selected team slug" })).toBeInTheDocument();
  });

  it("tells the owner what to do after the account is created", async () => {
    const user = userEvent.setup();
    const { fetchMock } = stubTeams();
    const read = fetchMock.getMockImplementation()!;
    fetchMock.mockImplementation(async (input, ...args) => {
      const init = args[0] as RequestInit | undefined;
      if (init?.method === "POST") return { ok: true, status: 201, json: async () => ({ user: { id: "u-9" }, membership: {} }) } as Response;
      return read(input);
    });
    renderTeams();
    await screen.findByTestId("team-members-table");
    await user.click(screen.getByTestId("team-user-toggle"));
    await user.type(screen.getByTestId("team-user-email"), "carol@example.com");
    await user.type(screen.getByTestId("team-user-password"), "s3cret-pass");
    await user.click(screen.getByTestId("team-user-submit"));
    const notice = await screen.findByTestId("teams-action-notice");
    expect(notice).toHaveTextContent("Account created for carol@example.com and added to Acme as member.");
    expect(notice).toHaveTextContent("Send them the temporary password privately");
  });
});

describe("team deletion", () => {
  // Serves the directory without a team once its DELETE has succeeded.
  function stubDeletableTeams(failure?: { status: number; body: unknown }) {
    const { fetchMock } = stubTeams();
    const read = fetchMock.getMockImplementation()!;
    const deleted = new Set<string>();
    fetchMock.mockImplementation(async (input, ...args) => {
      const init = args[0] as RequestInit | undefined;
      const url = String(input);
      const match = url.match(/\/runtime\/teams\/([^/?]+)$/);
      if (init?.method === "DELETE" && match) {
        if (failure) return { ok: false, status: failure.status, text: async () => JSON.stringify(failure.body) } as Response;
        deleted.add(decodeURIComponent(match[1]));
        return { ok: true, status: 204, text: async () => "", json: async () => ({}) } as Response;
      }
      if (/\/runtime\/teams$/.test(url)) {
        return { ok: true, status: 200, json: async () => ({ teams: TEAMS.teams.filter((team) => !deleted.has(team.slug)) }) } as unknown as Response;
      }
      return read(input);
    });
    const deletes = () => fetchMock.mock.calls.filter((call) => (call[1] as RequestInit)?.method === "DELETE").map((call) => String(call[0]));
    return { fetchMock, deletes };
  }

  it("offers Delete team to a platform administrator with the CLI equivalent", async () => {
    stubDeletableTeams();
    renderTeams();
    await screen.findByTestId("team-members-table");
    expect(screen.getByTestId("team-delete")).toHaveAccessibleName("Delete team Acme");
    expect(screen.getByTestId("team-overview")).toHaveTextContent("Same from the CLI: mcp-runtime team delete acme --yes");
  });

  it("hides Delete team from a team owner managing their own team", async () => {
    stubDeletableTeams();
    render(
      <AppProviders>
        <TeamsPanel onSignIn={() => {}} managedTeams={[TEAMS.teams[0]]} initialTeam="acme" />
      </AppProviders>
    );
    await screen.findByTestId("team-members-table");
    expect(screen.queryByTestId("team-delete")).not.toBeInTheDocument();
    expect(screen.getByTestId("team-overview")).not.toHaveTextContent("team delete");
  });

  it("says what stays behind, then deletes, reports it and refreshes the directory", async () => {
    const user = userEvent.setup();
    const { deletes } = stubDeletableTeams();
    renderTeams();
    await screen.findByTestId("team-members-table");

    await user.click(screen.getByTestId("team-delete"));
    const dialog = await screen.findByTestId("teams-confirm");
    expect(dialog).toHaveTextContent("Delete team Acme?");
    expect(dialog).toHaveTextContent("lose access to the team");
    expect(dialog).toHaveTextContent("Kubernetes namespace mcp-team-acme is not removed");
    expect(dialog).toHaveTextContent("agents are not deactivated");
    expect(screen.getByTestId("teams-confirm-cancel")).toHaveFocus();
    expect(deletes()).toHaveLength(0);

    await user.click(screen.getByTestId("teams-confirm-yes"));
    const notice = await screen.findByTestId("teams-action-notice");
    expect(notice).toHaveTextContent('Team "Acme" deleted.');
    expect(notice).toHaveTextContent("mcp-team-acme");
    expect(deletes()).toHaveLength(1);
    expect(deletes()[0]).toMatch(/\/runtime\/teams\/acme$/);
    expect(screen.queryByTestId("teams-confirm")).not.toBeInTheDocument();
    // The refetched directory no longer lists the team and the selection moves on.
    await waitFor(() => expect(within(screen.getByTestId("teams-table")).queryByText("Acme")).not.toBeInTheDocument());
    await waitFor(() => expect(screen.getByRole("heading", { name: "Members of Globex" })).toBeInTheDocument());
    expect(screen.queryByTestId("teams-action-error")).not.toBeInTheDocument();
  });

  it("issues nothing when the confirmation is cancelled", async () => {
    const user = userEvent.setup();
    const { deletes } = stubDeletableTeams();
    renderTeams();
    await screen.findByTestId("team-members-table");

    await user.click(screen.getByTestId("team-delete"));
    await user.click(await screen.findByTestId("teams-confirm-cancel"));
    expect(screen.queryByTestId("teams-confirm")).not.toBeInTheDocument();
    expect(deletes()).toHaveLength(0);
    expect(screen.queryByTestId("teams-action-notice")).not.toBeInTheDocument();
    expect(within(screen.getByTestId("teams-table")).getByText("Acme")).toBeInTheDocument();
  });

  it("shows the API reason and keeps the team when deletion fails", async () => {
    const user = userEvent.setup();
    const { deletes } = stubDeletableTeams({ status: 500, body: { error: "failed to delete team" } });
    renderTeams();
    await screen.findByTestId("team-members-table");

    await user.click(screen.getByTestId("team-delete"));
    await user.click(await screen.findByTestId("teams-confirm-yes"));
    expect(await screen.findByTestId("teams-action-error")).toHaveTextContent(/failed to delete team/i);
    expect(deletes()).toHaveLength(1);
    expect(screen.queryByTestId("teams-action-notice")).not.toBeInTheDocument();
    expect(screen.queryByTestId("teams-confirm")).not.toBeInTheDocument();
    expect(within(screen.getByTestId("teams-table")).getByText("Acme")).toBeInTheDocument();
    expect(screen.getByRole("heading", { name: "Members of Acme" })).toBeInTheDocument();
  });
});
