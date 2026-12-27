import { render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { axe } from "vitest-axe";

import { AccessWorkspace } from "./AccessWorkspace";
import { AppProviders } from "../../providers/AppProviders";
import type { AuthStatus } from "../../api/types";

// Access control is served to any authenticated principal (the backend
// registers /runtime/grants and /runtime/sessions with auth(), not
// adminOnly()), so this suite covers a tenant session as thoroughly as an
// admin one.

const AXE_OPTIONS = { rules: { "color-contrast": { enabled: false } } };

const ADMIN: AuthStatus = {
  authenticated: true,
  principal: { role: "admin", email: "admin@mcpruntime.org" },
};
const TENANT: AuthStatus = {
  authenticated: true,
  principal: { role: "user", subject: "user-1", email: "dev@example.com" },
};
const SIGNED_OUT: AuthStatus = { authenticated: false };

const NAMESPACES = {
  namespaces: [{ namespace: "mcp-team-acme" }, { namespace: "mcp-shared" }],
};

const GRANTS = {
  grants: [
    {
      name: "acme-readonly",
      namespace: "mcp-servers-org",
      server_ref: { name: "workspace-assistant" },
      subject: { human_id: "alice@example.com", team_id: "acme" },
      max_trust: "low",
      allowed_side_effects: ["read"],
      disabled: false,
    },
    {
      name: "acme-retired",
      namespace: "mcp-servers-org",
      server_ref: { name: "workspace-assistant" },
      subject: { human_id: "bob@example.com" },
      max_trust: "high",
      allowed_side_effects: ["read", "write"],
      disabled: true,
    },
  ],
};

const SESSIONS = {
  sessions: [
    {
      name: "sess-1",
      namespace: "mcp-servers-org",
      server_ref: { name: "workspace-assistant" },
      subject: { human_id: "alice@example.com", agent_id: "agent-7" },
      consented_trust: "low",
      revoked: false,
      expires_at: "2099-10-01T00:00:00Z",
    },
  ],
};

const EVENTS = {
  events: [
    {
      timestamp: new Date().toISOString(),
      namespace: "mcp-servers-org",
      tool_name: "add",
      decision: "allow",
      payload: { matched_grant: "acme-readonly", matched_grant_namespace: "mcp-servers-org" },
    },
  ],
};

function stubAccessApi(overrides: Record<string, { status?: number; body?: unknown }> = {}) {
  const fetchMock = vi.fn(async (input: RequestInfo | URL) => {
    const url = String(input);
    const route = Object.keys(overrides).find((key) => url.includes(key));
    if (route) {
      const { status = 200, body = {} } = overrides[route];
      return {
        ok: status < 400,
        status,
        json: async () => body,
        text: async () => JSON.stringify(body),
      } as unknown as Response;
    }
    const body = url.includes("/runtime/namespaces")
      ? NAMESPACES
      : url.includes("/runtime/grants")
        ? GRANTS
        : url.includes("/runtime/sessions")
          ? SESSIONS
          : url.includes("/events")
            ? EVENTS
            : url.includes("/runtime/servers")
              ? { servers: [] }
              : url.includes("/runtime/tools")
                ? { tools: [] }
                : {};
    return { ok: true, status: 200, json: async () => body } as unknown as Response;
  });
  vi.stubGlobal("fetch", fetchMock);
  return fetchMock;
}

function renderAccess(auth: AuthStatus) {
  return render(
    <AppProviders>
      <AccessWorkspace auth={auth} onSignIn={() => {}} />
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

describe("AccessWorkspace gating", () => {
  it("prompts a signed-out visitor and issues no request", () => {
    const fetchMock = stubAccessApi();

    renderAccess(SIGNED_OUT);

    expect(screen.getByTestId("access-signed-out")).toBeInTheDocument();
    expect(fetchMock).not.toHaveBeenCalled();
  });

  it("gives a tenant user the same read access an admin gets", async () => {
    stubAccessApi();

    renderAccess(TENANT);

    expect(await screen.findByTestId("grants-table")).toBeInTheDocument();
    expect(screen.getByTestId("sessions-table")).toBeInTheDocument();
  });

  it("also gives an admin full access", async () => {
    stubAccessApi();

    renderAccess(ADMIN);

    expect(await screen.findByTestId("grants-table")).toBeInTheDocument();
  });

  it("defaults a tenant session to their first visible namespace", async () => {
    const fetchMock = stubAccessApi();

    renderAccess(TENANT);
    await screen.findByTestId("grants-table");

    // An empty namespace 403s for a non-admin, so the first grants read must
    // already carry a concrete scope.
    const grantReads = fetchMock.mock.calls
      .map((call) => String(call[0]))
      .filter((url) => url.includes("/runtime/grants"));
    expect(grantReads.length).toBeGreaterThan(0);
    for (const url of grantReads) {
      expect(url).toContain("namespace=mcp-team-acme");
    }
  });

  it("shows a normal user read-only access records", async () => {
    const fetchMock = stubAccessApi();
    renderAccess(TENANT);
    await screen.findByTestId("grants-table");
    expect(screen.queryByTestId("grant-create-toggle")).not.toBeInTheDocument();
    expect(screen.queryByTestId("session-create-toggle")).not.toBeInTheDocument();
    expect(screen.queryByTestId("grant-toggle")).not.toBeInTheDocument();
    expect(screen.queryByTestId("grant-mode-toggle")).not.toBeInTheDocument();
    expect(screen.queryByTestId("session-toggle")).not.toBeInTheDocument();
    expect(fetchMock.mock.calls.filter((call) => (call[1] as RequestInit)?.method)).toHaveLength(0);
  });

  it("leaves an admin scoped to every namespace by default", async () => {
    const fetchMock = stubAccessApi();

    renderAccess(ADMIN);
    await screen.findByTestId("grants-table");

    const grantReads = fetchMock.mock.calls
      .map((call) => String(call[0]))
      .filter((url) => url.includes("/runtime/grants"));
    expect(grantReads.some((url) => !url.includes("namespace="))).toBe(true);
  });
});

describe("AccessWorkspace reads", () => {
  it("reads through the session proxy without credential headers", async () => {
    const fetchMock = stubAccessApi();

    renderAccess(ADMIN);
    await screen.findByTestId("grants-table");

    const urls = fetchMock.mock.calls.map((call) => String(call[0]));
    expect(urls.some((url) => url.startsWith("/api/ui/v1/runtime/grants"))).toBe(true);
    expect(urls.some((url) => url.startsWith("/api/ui/v1/runtime/sessions"))).toBe(true);
    for (const call of fetchMock.mock.calls) {
      const init = call[1] as RequestInit;
      expect(init?.credentials).toBe("same-origin");
      const headers = new Headers(init?.headers);
      expect(headers.get("authorization")).toBeNull();
      expect(headers.get("x-api-key")).toBeNull();
    }
  });

  it("renders grant and session rows with status and subject", async () => {
    stubAccessApi();

    renderAccess(ADMIN);
    const table = await screen.findByTestId("grants-table");

    expect(within(table).getByText("alice@example.com")).toBeInTheDocument();
    expect(within(table).getByText("acme", { exact: true })).toBeInTheDocument();
    expect(within(table).getByText("Disabled")).toBeInTheDocument();
    expect(screen.getByTestId("access-stats")).toHaveTextContent("1");
    expect(
      within(screen.getByTestId("sessions-table")).getByText("agent-7", { exact: false })
    ).toBeInTheDocument();
  });

  it("filters grants and sessions by term", async () => {
    const user = userEvent.setup();
    stubAccessApi();

    renderAccess(ADMIN);
    await screen.findByTestId("grants-table");

    await user.type(screen.getByTestId("access-filter"), "retired");
    expect(screen.getAllByTestId("grants-table-row")).toHaveLength(1);

    await user.clear(screen.getByTestId("access-filter"));
    await user.type(screen.getByTestId("access-filter"), "zzz-no-match");
    expect(screen.getByTestId("grants-table-empty")).toHaveTextContent(
      "No grants match these filters. Clear filters to see all."
    );
  });

  it("shows an empty state when no grants exist", async () => {
    stubAccessApi({
      "/runtime/grants": { body: { grants: [] } },
      "/runtime/sessions": { body: { sessions: [] } },
    });

    renderAccess(ADMIN);

    expect(await screen.findByTestId("grants-empty")).toHaveTextContent(
      "No access grants yet"
    );
  });

  it("shows an error state when the grant read fails", async () => {
    stubAccessApi({ "/runtime/grants": { status: 500, body: { error: "boom" } } });

    renderAccess(ADMIN);

    const error = await screen.findByTestId("grants-error", {}, { timeout: 5000 });
    expect(error).toHaveTextContent("Access grants could not be loaded.");
    expect(error).toHaveAttribute("role", "alert");
  });

  it("shows a session-expired state on 401", async () => {
    stubAccessApi({ "/runtime/grants": { status: 401, body: { error: "unauthorized" } } });

    renderAccess(ADMIN);

    expect(await screen.findByTestId("grants-unauthorized")).toHaveTextContent(
      "Your session expired."
    );
  });
});

describe("AccessWorkspace mutations", () => {
  it("switches mode through a narrow patch without replacing grant rules", async () => {
    const user = userEvent.setup();
    const fetchMock = stubAccessApi();
    renderAccess(ADMIN);
    await screen.findByTestId("grants-table");
    await user.click(screen.getByLabelText("Actions for grant acme-readonly"));
    await user.click(screen.getAllByTestId("grant-mode-toggle")[0]);
    expect(await screen.findByTestId("access-confirm")).toHaveTextContent('Switch grant "acme-readonly" to monitor mode?');
    expect(fetchMock.mock.calls.filter((call) => (call[1] as RequestInit)?.method)).toHaveLength(0);
    await user.click(screen.getByTestId("access-confirm-yes"));
    await waitFor(() => {
      const write = fetchMock.mock.calls.find((call) => (call[1] as RequestInit)?.method === "PATCH");
      expect(write?.[0]).toContain("/runtime/grants/mcp-servers-org/acme-readonly");
      expect(JSON.parse((write?.[1] as RequestInit).body as string)).toEqual({ mode: "monitor" });
    });
  });

  it("writes only after an explicit confirmation", async () => {
    const user = userEvent.setup();
    const fetchMock = stubAccessApi();

    renderAccess(ADMIN);
    await screen.findByTestId("grants-table");

    await user.click(screen.getByLabelText("Actions for grant acme-readonly"));
    await user.click(screen.getAllByTestId("grant-toggle")[0]);
    const dialog = await screen.findByTestId("access-confirm");
    expect(dialog).toHaveTextContent('Disable grant "acme-readonly"?');
    expect(fetchMock.mock.calls.filter((call) => (call[1] as RequestInit)?.method)).toHaveLength(0);

    await user.click(screen.getByTestId("access-confirm-yes"));

    await waitFor(() => {
      const writes = fetchMock.mock.calls.filter((call) => (call[1] as RequestInit)?.method);
      expect(writes.map((call) => (call[1] as RequestInit).method)).toContain("PATCH");
    });
  });

  it("cancels without writing", async () => {
    const user = userEvent.setup();
    const fetchMock = stubAccessApi();

    renderAccess(ADMIN);
    await screen.findByTestId("grants-table");

    await user.click(screen.getByLabelText("Actions for session sess-1"));
    await user.click(screen.getAllByTestId("session-toggle")[0]);
    await screen.findByTestId("access-confirm");
    await user.click(screen.getByTestId("access-confirm-cancel"));

    expect(screen.queryByTestId("access-confirm")).not.toBeInTheDocument();
    expect(fetchMock.mock.calls.filter((call) => (call[1] as RequestInit)?.method)).toHaveLength(0);
  });
});

describe("AccessWorkspace drill-down", () => {
  it("moves focus into each newly opened creation form", async () => {
    const user = userEvent.setup();
    stubAccessApi();
    renderAccess(ADMIN);
    await screen.findByTestId("grants-table");
    await user.click(screen.getByTestId("grant-create-toggle"));
    expect(screen.getByTestId("grant-name")).toHaveFocus();
    await user.click(screen.getByTestId("session-create-toggle"));
    expect(screen.getByTestId("session-name")).toHaveFocus();
  });

  it("opens a grant detail and returns via the back path", async () => {
    const user = userEvent.setup();
    stubAccessApi();

    renderAccess(ADMIN);
    await screen.findByTestId("grants-table");

    await user.click(screen.getAllByTestId("grant-drilldown")[0]);

    const detail = await screen.findByTestId("access-detail");
    expect(detail).toHaveTextContent("acme-readonly");
    expect(screen.getByTestId("access-detail-kicker")).toHaveTextContent(
      "mcp-servers-org · Access grant"
    );

    await user.click(screen.getByTestId("access-detail-back"));
    await waitFor(() => expect(screen.getByTestId("grants-table")).toBeInTheDocument());
  });

  it("opens a session detail labelled as an agent session", async () => {
    const user = userEvent.setup();
    stubAccessApi();

    renderAccess(ADMIN);
    await screen.findByTestId("sessions-table");

    await user.click(screen.getAllByTestId("session-drilldown")[0]);

    expect(await screen.findByTestId("access-detail-kicker")).toHaveTextContent(
      "mcp-servers-org · Agent session"
    );
  });

  it("reports an analytics outage as an outage", async () => {
    const user = userEvent.setup();
    stubAccessApi({ "/events": { status: 502, body: { error: "upstream_error" } } });

    renderAccess(ADMIN);
    await screen.findByTestId("grants-table");
    await user.click(screen.getAllByTestId("grant-drilldown")[0]);

    const error = await screen.findByTestId("access-activity-error", {}, { timeout: 5000 });
    expect(error).toHaveTextContent("Could not load activity.");
    expect(error).toHaveTextContent("This does not mean there was none.");
    expect(error).toHaveTextContent("analytics service");
  });

  it("tells a non-admin the decision log needs admin access, not that analytics is down", async () => {
    const user = userEvent.setup();
    stubAccessApi({ "/events": { status: 403, body: { error: "forbidden" } } });

    renderAccess(TENANT);
    await screen.findByTestId("grants-table");
    await user.click(screen.getAllByTestId("grant-drilldown")[0]);

    const forbidden = await screen.findByTestId("access-activity-forbidden", {}, { timeout: 5000 });
    expect(forbidden).toHaveTextContent("You do not have permission to view gateway decisions.");
    expect(screen.queryByTestId("access-activity-error")).not.toBeInTheDocument();
  });
});

describe("AccessWorkspace accessibility", () => {
  it("has no detectable violations for a tenant user", async () => {
    stubAccessApi();

    const { container } = renderAccess(TENANT);
    await screen.findByTestId("grants-table");

    expect(await axe(container, AXE_OPTIONS)).toHaveNoViolations();
  });

  it("has no detectable violations on the grant drill-down", async () => {
    const user = userEvent.setup();
    stubAccessApi();

    const { container } = renderAccess(ADMIN);
    await screen.findByTestId("grants-table");
    await user.click(screen.getAllByTestId("grant-drilldown")[0]);
    await screen.findByTestId("access-detail");

    expect(await axe(container, AXE_OPTIONS)).toHaveNoViolations();
  });
});

it("keeps failed grant totals unavailable while session totals remain visible", async () => {
  stubAccessApi({ "/runtime/grants": { status: 503, body: { error: "unavailable" } } });
  renderAccess(ADMIN);
  await screen.findByTestId("grants-error");
  const summary = screen.getByTestId("access-stats");
  expect(within(summary).getByText("Inactive grants").nextElementSibling).toHaveTextContent("—");
  expect(within(summary).getByText("Active sessions").nextElementSibling).toHaveTextContent("1");
});

it("shows owner row actions after team permissions load", async () => {
  stubAccessApi({ "/runtime/teams": { body: { teams: [{ id: "acme", slug: "acme", namespace: "mcp-team-acme", role: "owner" }] } } });
  renderAccess(TENANT);
  await screen.findByTestId("grants-table");
  expect(await screen.findByLabelText("Actions for grant acme-readonly")).toBeInTheDocument();
});

it("does not loop on loading when a tenant's namespace read keeps failing", async () => {
  const fetchMock = stubAccessApi({ "/runtime/namespaces": { status: 500, body: { error: "boom" } } });
  renderAccess(TENANT);
  expect(await screen.findByTestId("grants-table", {}, { timeout: 5000 })).toBeInTheDocument();
  await new Promise((resolve) => setTimeout(resolve, 1500));
  expect(screen.queryByTestId("access-loading")).not.toBeInTheDocument();
  expect(fetchMock.mock.calls.some((call) => String(call[0]).includes("/runtime/grants"))).toBe(true);
}, 15000);

it("shows an expired grant as expired on its detail page", async () => {
  const user = userEvent.setup();
  stubAccessApi({ "/runtime/grants": { body: { grants: [{ ...GRANTS.grants[0], expires_at: "2020-01-01T00:00:00Z" }] } } });
  renderAccess(ADMIN);
  await screen.findByTestId("grants-table");
  await user.click(screen.getByTestId("grant-drilldown"));
  const detail = await screen.findByTestId("access-detail");
  expect(within(detail).getByText("Status").nextElementSibling).toHaveTextContent("Expired");
  expect(within(detail).getByText("Expires").nextElementSibling).not.toHaveTextContent("No expiry");
});

it("offers a way back when a linked record cannot be found", async () => {
  const user = userEvent.setup();
  const onClear = vi.fn();
  stubAccessApi();
  render(
    <AppProviders>
      <AccessWorkspace auth={ADMIN} onSignIn={() => {}} params={{ kind: "grant", namespace: "n", name: "gone" }} onClearReference={onClear} />
    </AppProviders>
  );
  await user.click(await screen.findByRole("button", { name: "Back to Access control" }));
  expect(onClear).toHaveBeenCalled();
  expect(screen.getByRole("heading", { name: "Access control" })).toBeInTheDocument();
});

describe("AccessWorkspace guidance", () => {
  const sessionsWith = (extra: Record<string, unknown>) => ({ body: { sessions: [{ ...SESSIONS.sessions[0], ...extra }] } });

  it("warns that restoring a session of a retired server will be refused", async () => {
    const user = userEvent.setup();
    stubAccessApi({ "/runtime/sessions": sessionsWith({ revoked: true, revocation_cause: "server_retired" }) });
    renderAccess(ADMIN);
    await screen.findByTestId("sessions-table");
    expect(screen.getByTestId("sessions-table")).toHaveTextContent("Server was retired");
    await user.click(screen.getByLabelText("Actions for session sess-1"));
    await user.click(screen.getByTestId("session-toggle"));
    expect(await screen.findByTestId("access-confirm")).toHaveTextContent("Restoring will be refused while the server remains retired");
  });

  it("warns that restoring a session of a deactivated agent will be refused", async () => {
    const user = userEvent.setup();
    stubAccessApi({ "/runtime/sessions": sessionsWith({ revoked: true, revocation_cause: "agent_deactivated" }) });
    renderAccess(ADMIN);
    await screen.findByTestId("sessions-table");
    await user.click(screen.getByLabelText("Actions for session sess-1"));
    await user.click(screen.getByTestId("session-toggle"));
    expect(await screen.findByTestId("access-confirm")).toHaveTextContent("Restoring will be refused while the agent remains deactivated");
  });

  it("says restoring an expired session will not make it usable", async () => {
    const user = userEvent.setup();
    stubAccessApi({ "/runtime/sessions": sessionsWith({ revoked: true, revocation_cause: "manual", expires_at: "2020-01-01T00:00:00Z" }) });
    renderAccess(ADMIN);
    await screen.findByTestId("sessions-table");
    await user.click(screen.getByLabelText("Actions for session sess-1"));
    await user.click(screen.getByTestId("session-toggle"));
    expect(await screen.findByTestId("access-confirm")).toHaveTextContent("restoring it will not make it usable");
  });

  it("keeps the plain restore wording for a manually revoked live session", async () => {
    const user = userEvent.setup();
    stubAccessApi({ "/runtime/sessions": sessionsWith({ revoked: true, revocation_cause: "manual" }) });
    renderAccess(ADMIN);
    await screen.findByTestId("sessions-table");
    await user.click(screen.getByLabelText("Actions for session sess-1"));
    await user.click(screen.getByTestId("session-toggle"));
    expect(await screen.findByTestId("access-confirm")).toHaveTextContent("The session becomes usable again until its expiry");
  });

  it("labels grant buttons, explains revocation and renames the summary tile", async () => {
    const user = userEvent.setup();
    stubAccessApi();
    renderAccess(ADMIN);
    await screen.findByTestId("grants-table");
    expect(screen.getByTestId("access-stats")).toHaveTextContent("Revoked or expired sessions");
    expect(screen.getByTestId("access-stats")).not.toHaveTextContent("Other sessions");
    await user.click(screen.getByLabelText("Actions for grant acme-readonly"));
    expect(screen.getAllByTestId("grant-toggle")[0]).toHaveTextContent("Disable grant");
    await user.click(screen.getAllByTestId("grant-toggle")[0]);
    expect(await screen.findByTestId("access-confirm")).toHaveTextContent("Disable grant");
    await user.click(screen.getByTestId("access-confirm-cancel"));
    await user.click(screen.getAllByTestId("grant-revoke-sessions")[0]);
    expect(await screen.findByTestId("access-confirm")).toHaveTextContent("The grant itself remains enabled");
    await user.click(screen.getByTestId("access-confirm-cancel"));
    await user.click(screen.getByLabelText("Actions for session sess-1"));
    await user.click(screen.getByTestId("session-toggle"));
    const dialog = await screen.findByTestId("access-confirm");
    expect(dialog).toHaveTextContent("denied immediately");
    expect(dialog).toHaveTextContent("mcp-runtime access session unrevoke sess-1");
  });

  it("shows why an access record could not be loaded", async () => {
    stubAccessApi({ "/runtime/grants": { status: 500, body: { error: "grant store offline" } } });
    render(<AppProviders><AccessWorkspace auth={ADMIN} onSignIn={() => {}} params={{ kind: "grant", namespace: "mcp-servers-org", name: "acme-readonly" }} /></AppProviders>);
    expect(await screen.findByText("Access record is unavailable.", {}, { timeout: 8000 })).toBeInTheDocument();
    expect(screen.getByRole("alert")).toHaveTextContent(/grant store offline/i);
  });
  it("shows next steps for denial reasons and says when a revocation time is not recorded", async () => {
    stubAccessApi({
      "/runtime/sessions": sessionsWith({ revoked: true, revocation_cause: "access_revoked" }),
      "/events": { body: { events: [{ timestamp: new Date().toISOString(), namespace: "mcp-servers-org", tool_name: "add", decision: "deny", payload: { reason: "session_expired", matched_session: "sess-1", matched_session_namespace: "mcp-servers-org" } }] } },
    });
    render(<AppProviders><AccessWorkspace auth={ADMIN} onSignIn={() => {}} params={{ kind: "session", namespace: "mcp-servers-org", name: "sess-1" }} /></AppProviders>);
    expect(await screen.findByText("Not recorded")).toBeInTheDocument();
    expect(screen.getByText("Session revoked")).toBeInTheDocument();
    expect(await screen.findByText(/The session has expired/)).toBeInTheDocument();
  });
});


describe("access control clarity", () => {
  const EXPIRED_GRANT = { ...GRANTS.grants[0], name: "acme-lapsed", expires_at: "2020-01-01T00:00:00Z" };
  const RULED_GRANT = {
    ...GRANTS.grants[0],
    name: "acme-ruled",
    tool_rules: [
      { name: "search_docs", decision: "allow", required_trust: "high" },
      { name: "delete_docs", decision: "deny" },
    ],
  };
  const LINKED_SESSION = { ...SESSIONS.sessions[0], grant_name: "acme-readonly", grant_namespace: "mcp-servers-org" };

  it("says why grants and sessions are not active, in the summary and on each row", async () => {
    stubAccessApi({
      "/runtime/grants": { body: { grants: [...GRANTS.grants, EXPIRED_GRANT] } },
      "/runtime/sessions": { body: { sessions: [LINKED_SESSION, { ...LINKED_SESSION, name: "sess-old", expires_at: "2020-01-01T00:00:00Z" }, { ...LINKED_SESSION, name: "sess-gone", revoked: true, revocation_cause: "manual" }] } },
    });
    renderAccess(ADMIN);
    const table = await screen.findByTestId("grants-table");
    const breakdown = screen.getByTestId("access-stats-breakdown");
    expect(breakdown).toHaveTextContent("Inactive grants: 1 disabled, 1 expired");
    expect(breakdown).toHaveTextContent("Revoked or expired sessions: 1 revoked, 1 expired");
    expect(table).toHaveTextContent("Turned off by an operator");
    expect(table).toHaveTextContent("Past its expiry time");
    const sessions = screen.getByTestId("sessions-table");
    expect(sessions).toHaveTextContent("Past its expiry time");
    expect(sessions).toHaveTextContent("Manually revoked");
  });

  it("filters both tables to records that are not active", async () => {
    const user = userEvent.setup();
    stubAccessApi({ "/runtime/sessions": { body: { sessions: [LINKED_SESSION, { ...LINKED_SESSION, name: "sess-gone", revoked: true }] } } });
    renderAccess(ADMIN);
    await screen.findByTestId("grants-table");
    await user.selectOptions(screen.getByTestId("access-status-filter"), "inactive");
    expect(screen.getAllByTestId("grants-table-row")).toHaveLength(1);
    expect(screen.getByTestId("grants-table")).toHaveTextContent("acme-retired");
    expect(screen.getAllByTestId("sessions-table-row")).toHaveLength(1);
    expect(screen.getByTestId("sessions-table")).toHaveTextContent("sess-gone");
    await user.selectOptions(screen.getByTestId("access-status-filter"), "active");
    expect(screen.getByTestId("grants-table")).not.toHaveTextContent("acme-retired");
  });

  it("shows which tools a grant reaches in the list and on its detail page", async () => {
    const user = userEvent.setup();
    stubAccessApi({ "/runtime/grants": { body: { grants: [RULED_GRANT, GRANTS.grants[1]] } } });
    renderAccess(ADMIN);
    const table = await screen.findByTestId("grants-table");
    expect(table).toHaveTextContent("Named tools only: 1 allowed, 1 denied");
    expect(table).toHaveTextContent("All tools within these limits");
    await user.click(screen.getAllByTestId("grant-drilldown")[0]);
    const permits = await screen.findByTestId("grant-permits");
    expect(permits).toHaveTextContent("Only the tools named in the tool rules below");
    const rules = within(screen.getByTestId("grant-tool-rules")).getAllByRole("listitem");
    expect(rules[0]).toHaveTextContent("search_docs");
    expect(rules[0]).toHaveTextContent("Allowed");
    expect(rules[0]).toHaveTextContent("Needs high trust");
    expect(rules[1]).toHaveTextContent("delete_docs");
    expect(rules[1]).toHaveTextContent("Denied");
  });

  it("explains that a grant without tool rules reaches every tool inside its limits", async () => {
    const user = userEvent.setup();
    stubAccessApi();
    renderAccess(ADMIN);
    await screen.findByTestId("grants-table");
    await user.click(screen.getAllByTestId("grant-drilldown")[1]);
    const permits = await screen.findByTestId("grant-permits");
    expect(permits).toHaveTextContent("Every tool on workspace-assistant that fits the limits below");
    expect(permits).toHaveTextContent("Tools may read data or change data.");
    expect(permits).toHaveTextContent("This grant is disabled, so it permits nothing right now.");
    expect(screen.queryByTestId("grant-tool-rules")).not.toBeInTheDocument();
  });

  it("links each session to the grant it was issued under", async () => {
    stubAccessApi({ "/runtime/sessions": { body: { sessions: [LINKED_SESSION, { ...SESSIONS.sessions[0], name: "sess-unlinked" }] } } });
    renderAccess(ADMIN);
    const sessions = await screen.findByTestId("sessions-table");
    expect(within(sessions).getByRole("link", { name: "mcp-servers-org/acme-readonly" })).toHaveAttribute("href", "#/access?kind=grant&namespace=mcp-servers-org&name=acme-readonly&agent=agent-7");
    expect(sessions).toHaveTextContent("Grant not recorded");
  });

  it("offers manual session creation beside the sessions and checks for a grant on the chosen server", async () => {
    const user = userEvent.setup();
    stubAccessApi();
    renderAccess(ADMIN);
    await screen.findByTestId("grants-table");
    const panel = screen.getByTestId("sessions-panel");
    await user.click(within(panel).getByTestId("session-create-toggle"));
    const form = within(panel).getByTestId("session-create-form");
    await user.type(within(form).getByRole("textbox", { name: "Server (required)" }), "elsewhere");
    expect(within(form).getByTestId("session-grant-coverage")).toHaveTextContent("No active grant for elsewhere is listed");
    await user.clear(within(form).getByRole("textbox", { name: "Server (required)" }));
    await user.type(within(form).getByRole("textbox", { name: "Server (required)" }), "workspace-assistant");
    expect(within(form).getByTestId("session-grant-coverage")).toHaveTextContent("acme-readonly");
    expect(within(form).getByTestId("session-grant-coverage")).not.toHaveTextContent("acme-retired");
  }, 20000);

  it("states how many listed sessions a grant-wide revoke will end", async () => {
    const user = userEvent.setup();
    stubAccessApi({ "/runtime/sessions": { body: { sessions: [LINKED_SESSION, { ...LINKED_SESSION, name: "sess-2" }, { ...LINKED_SESSION, name: "sess-3", revoked: true }] } } });
    renderAccess(ADMIN);
    await screen.findByTestId("sessions-table");
    await user.click(screen.getByLabelText("Actions for grant acme-readonly"));
    await user.click(screen.getAllByTestId("grant-revoke-sessions")[0]);
    const dialog = await screen.findByTestId("access-confirm");
    expect(dialog).toHaveTextContent("2 active sessions listed here");
    expect(dialog).toHaveTextContent("restored one at a time");
  });
});
