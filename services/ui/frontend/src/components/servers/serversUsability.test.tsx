import { render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { ServersWorkspace } from "./ServersWorkspace";
import { AppProviders } from "../../providers/AppProviders";

const OBSERVABILITY = {
  namespace: "team-a",
  server: "notes",
  prometheus: { queries: [], direct_admin_only: true },
  grafana: { available: false, direct_admin_only: true },
};

const LAST_ERROR = {
  reason: "DeploymentNotReady",
  message: "The previous rollout failed.",
  observed_at: "2026-10-16T11:00:00Z",
};

type Fixture = {
  server?: Record<string, unknown>;
  runtimeStatus?: Record<string, unknown>;
  // Resolves the metrics request; leave unset for a request that never settles.
  metrics?: () => Promise<Response> | Response;
  detail?: () => Promise<Response> | Response;
};

function json(payload: unknown): Response {
  return { ok: true, status: 200, json: async () => payload } as unknown as Response;
}

function unavailable(): Response {
  return { ok: false, status: 503, text: async () => "unavailable" } as unknown as Response;
}

function stub(fixture: Fixture = {}) {
  const server = {
    name: "notes",
    namespace: "team-a",
    ready: "1/1",
    status: "Ready",
    endpoint: "https://platform.example.org/mcp/team-a/notes/mcp",
    access_json: { mcpServers: { notes: { type: "http", url: "https://platform.example.org/mcp" } } },
    ...fixture.server,
  };
  const fetchMock = vi.fn(async (input: RequestInfo | URL) => {
    const url = String(input);
    if (url.includes("/runtime/observability/metrics")) {
      return fixture.metrics ? fixture.metrics() : new Promise<Response>(() => {});
    }
    if (url.includes("/runtime/namespaces")) return json({ namespaces: [{ namespace: "team-a" }] });
    if (url.includes("/runtime/servers/")) {
      if (fixture.detail) return fixture.detail();
      return json({ server: { ...server, runtime_status: fixture.runtimeStatus ?? server.runtime_status } });
    }
    if (url.includes("/runtime/servers")) return json({ servers: [server] });
    if (url.includes("/runtime/server-events")) return json({ events: [] });
    if (url.includes("/runtime/observability/logs")) return json({ entries: [] });
    return json({ tools: [] });
  });
  vi.stubGlobal("fetch", fetchMock);
  return fetchMock;
}

function renderWorkspace(authenticated = true) {
  return render(
    <AppProviders>
      <ServersWorkspace
        auth={{ authenticated, principal: authenticated ? { role: "user", email: "test@mcpruntime.org" } : undefined }}
        onSignIn={() => {}}
      />
    </AppProviders>
  );
}

async function openDetails() {
  const user = userEvent.setup();
  await screen.findByTestId("server-list");
  await user.click(screen.getByTestId("server-card-details"));
  await screen.findByTestId("server-detail");
  return user;
}

beforeEach(() => {
  delete window.MCP_API_BASE;
  delete window.MCP_PLATFORM_MODE;
});

afterEach(() => {
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

describe("server card metrics states", () => {
  it("shows a short loading note instead of a sentence while metrics are pending", async () => {
    stub({ server: { observability: OBSERVABILITY } });
    renderWorkspace();

    const metrics = await screen.findByTestId("server-card-metric-summary");
    expect(await within(metrics).findByTestId("server-card-metrics-loading")).toHaveTextContent("Loading");
    expect(metrics).not.toHaveTextContent("Loading one-hour metrics");
    // A pending read is not an alert and must not interrupt a screen reader once per card.
    expect(within(metrics).queryByRole("alert")).not.toBeInTheDocument();
    expect(within(metrics).queryByRole("status")).not.toBeInTheDocument();
  });

  it("says metrics are unavailable and retries on demand", async () => {
    let calls = 0;
    stub({
      server: { observability: OBSERVABILITY },
      metrics: () => {
        calls += 1;
        return unavailable();
      },
    });
    renderWorkspace();
    const user = userEvent.setup();

    const metrics = await screen.findByTestId("server-card-metric-summary");
    const note = await within(metrics).findByTestId("server-card-metrics-unavailable", {}, { timeout: 5000 });
    expect(note).toHaveTextContent("Unavailable right now");
    const before = calls;
    await user.click(within(metrics).getByRole("button", { name: "Retry loading metrics for notes" }));
    await waitFor(() => expect(calls).toBeGreaterThan(before));
  });

  it("says there was no traffic instead of a row of dashes", async () => {
    stub({ server: { observability: OBSERVABILITY }, metrics: () => json({ window: "1h" }) });
    renderWorkspace();

    const metrics = await screen.findByTestId("server-card-metric-summary");
    expect(await within(metrics).findByText("No calls recorded in the last hour")).toBeInTheDocument();
    expect(metrics).not.toHaveTextContent("—");
  });

  it("labels the numbers in plain words", async () => {
    stub({
      server: { observability: OBSERVABILITY },
      metrics: () =>
        json({ window: "1h", tools_call_rate_per_second: 0.25, tools_call_p95_seconds: 0.4, upstream_5xx_rate_per_second: 0, policy_deny_count: 3 }),
    });
    renderWorkspace();

    const metrics = await screen.findByTestId("server-card-metric-summary");
    expect(await within(metrics).findByText("0.25/s")).toBeInTheDocument();
    expect(metrics).toHaveTextContent("Calls 0.25/s");
    expect(metrics).toHaveTextContent("p95 latency 400 ms");
    expect(metrics).toHaveTextContent("Errors (5xx) 0.000/s");
    expect(metrics).toHaveTextContent("Denied 3");
  });
});

describe("server card identity", () => {
  it("names the namespace and endpoint for assistive technology", async () => {
    stub();
    renderWorkspace();
    const card = await screen.findByTestId("server-card");

    expect(within(card).getByTestId("server-card-namespace")).toHaveTextContent("Namespace: team-a");
    const endpoint = within(card).getByTestId("server-card-endpoint");
    expect(endpoint).toHaveTextContent("Endpoint");
    expect(endpoint).toHaveTextContent("https://platform.example.org/mcp/team-a/notes/mcp");
  });
});

describe("server inspector runtime status", () => {
  it("presents an error on a ready server as an earlier, recovered event", async () => {
    stub({ runtimeStatus: { transport: "streamable-http", connection_state: "ready", auth_source: "oauth", last_error: LAST_ERROR } });
    renderWorkspace();
    await openDetails();

    const row = await screen.findByTestId("server-detail-last-error");
    expect(row).toHaveAttribute("data-state", "past");
    expect(row).toHaveTextContent("Earlier error");
    expect(row).toHaveTextContent("Recovered");
    expect(row).toHaveTextContent("The previous rollout failed.");
    expect(row).toHaveTextContent("DeploymentNotReady");
    expect(row).toHaveTextContent("The server is ready now");
    expect(row).not.toHaveTextContent("Latest error");
  });

  it("presents an error on a server that is not ready as the latest error", async () => {
    stub({
      server: { ready: "0/1", status: "Pending" },
      runtimeStatus: { transport: "streamable-http", connection_state: "not_ready", auth_source: "oauth", last_error: LAST_ERROR },
    });
    renderWorkspace();
    await openDetails();

    const row = await screen.findByTestId("server-detail-last-error");
    expect(row).toHaveAttribute("data-state", "current");
    expect(row).toHaveTextContent("Latest error");
    expect(row).toHaveTextContent("The server is not ready");
    expect(row).not.toHaveTextContent("Recovered");
  });

  it("uses readable words for the connection and authentication source", async () => {
    stub({ runtimeStatus: { transport: "streamable-http", connection_state: "not_ready", auth_source: "header" } });
    renderWorkspace();
    await openDetails();

    const section = screen.getByTestId("server-detail-runtime-status");
    await waitFor(() => expect(section).toHaveTextContent("Not ready"));
    expect(section).not.toHaveTextContent("not_ready");
    expect(section).toHaveTextContent("Header credentials");
  });

  it("says it is checking rather than reporting nothing while the status loads", async () => {
    stub({ detail: () => new Promise<Response>(() => {}) });
    renderWorkspace();
    await openDetails();

    const section = screen.getByTestId("server-detail-runtime-status");
    expect(section).toHaveTextContent("Checking…");
    expect(section).not.toHaveTextContent("Not reported");
  });
});

describe("server inspector client config tabs", () => {
  it("moves between client tabs with the arrow keys and ties the config to the tab", async () => {
    stub();
    renderWorkspace();
    const user = await openDetails();

    const tabs = within(screen.getByRole("tablist", { name: "MCP client configuration" })).getAllByRole("tab");
    const panel = screen.getByRole("tabpanel");
    expect(panel).toHaveAttribute("aria-labelledby", tabs[0].id);
    expect(tabs[0]).toHaveAttribute("aria-controls", panel.id);

    tabs[0].focus();
    await user.keyboard("{ArrowRight}");
    expect(tabs[1]).toHaveAttribute("aria-selected", "true");
    expect(tabs[1]).toHaveFocus();
    expect(screen.getByRole("tabpanel")).toHaveAttribute("aria-labelledby", tabs[1].id);

    await user.keyboard("{ArrowLeft}{ArrowLeft}");
    expect(tabs[tabs.length - 1]).toHaveAttribute("aria-selected", "true");
    await user.keyboard("{Home}");
    expect(tabs[0]).toHaveAttribute("aria-selected", "true");
  });
});

describe("signed-out servers page", () => {
  it("says what signing in unlocks and how to get access", () => {
    const fetchMock = stub();
    const onSignIn = vi.fn();
    render(
      <AppProviders>
        <ServersWorkspace auth={{ authenticated: false }} onSignIn={onSignIn} />
      </AppProviders>
    );

    const help = screen.getByTestId("landing-signin-help");
    expect(help).toHaveTextContent("Nothing is listed until you sign in");
    expect(help).toHaveTextContent("platform administrator or team owner");
    expect(help).toHaveTextContent("mcp-runtime auth login");
    expect(screen.getByTestId("landing-signin-button")).toHaveAccessibleName("Sign in to your workspace");
    expect(fetchMock).not.toHaveBeenCalled();
  });
});
