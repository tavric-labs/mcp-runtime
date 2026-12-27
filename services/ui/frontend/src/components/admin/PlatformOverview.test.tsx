import { render, screen, within } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { PlatformOverview } from "./PlatformOverview";
import { AppProviders } from "../../providers/AppProviders";

afterEach(() => vi.unstubAllGlobals());
it("uses authoritative totals above list page limits and keeps health visible when audit fails", async () => {
  vi.stubGlobal("fetch", vi.fn(async (input: RequestInfo | URL) => {
    const url = String(input); const status = url.includes("/operations") ? 503 : 200;
    const body = url.includes("/overview/directory") ? { teams: 321, users: 1234, agents: 999, active_sessions: 543 } :
      url.includes("/overview/servers") ? { servers: 456, failures: [{ namespace: "team", name: "broken", status: "Error" }] } :
        { components: [{ key: "runtime", display: "Runtime API", status: "Ready", ready: "1/1" }] };
    return { ok: status < 400, status, json: async () => body, text: async () => JSON.stringify(body) } as Response;
  }));
  render(<AppProviders><PlatformOverview onSignIn={vi.fn()} /></AppProviders>);
  expect(await screen.findByText("1,234")).toBeInTheDocument();
  expect(screen.getByText("543")).toBeInTheDocument();
  expect(await screen.findByRole("link", { name: "team/broken" })).toHaveAttribute("href", "#/servers?namespace=team&server=team%2Fbroken");
  expect(await screen.findByText(/Runtime API/)).toBeInTheDocument();
  expect(await screen.findByTestId("overview-audit-error")).toBeInTheDocument();
});

it("includes component management and observability on the overview", async () => {
  vi.stubGlobal("fetch", vi.fn(async () => ({ ok: true, status: 200, json: async () => ({ components: [], audit_logs: [], failures: [], teams: 0, users: 0, agents: 0, active_sessions: 0, servers: 0 }) })));
  render(<AppProviders><PlatformOverview onSignIn={vi.fn()} /></AppProviders>);
  expect(await screen.findByTestId("platform-empty")).toBeInTheDocument();
  expect(screen.getByTestId("grafana-link")).toBeInTheDocument();
  expect(screen.getAllByRole("heading", { level: 1 })).toHaveLength(1);
});

it("shows who did each recent action and lists components needing attention first", async () => {
  vi.stubGlobal("fetch", vi.fn(async (input: RequestInfo | URL) => {
    const url = String(input);
    const body = url.includes("/operations") ? { users: [], images: [], audit_logs: [{ action: "team.create", resource: "acme", status: "success", auth_identity: "password:alice@example.com", created_at: "2026-10-28T10:00:00Z" }] } :
      url.includes("/overview/directory") ? { teams: 0, users: 0, agents: 0, active_sessions: 0 } :
      url.includes("/overview/servers") ? { servers: 0, failures: [] } :
      { components: [{ key: "a", display: "Healthy one", status: "Ready" }, { key: "b", display: "Broken one", status: "NotReady" }] };
    return { ok: true, status: 200, json: async () => body, text: async () => "" } as Response;
  }));
  render(<AppProviders><PlatformOverview onSignIn={vi.fn()} /></AppProviders>);
  expect(await screen.findByText("by alice@example.com")).toHaveAttribute("title", "password:alice@example.com");
  expect((await screen.findAllByTestId("platform-component"))[0]).toHaveTextContent("Broken one");
  expect(screen.getByTestId("platform-health-summary")).toHaveTextContent("1 of 2 components needs attention.");
});

it("explains an empty component list and words the overview states", async () => {
  vi.stubGlobal("fetch", vi.fn(async (input: RequestInfo | URL) => {
    const url = String(input);
    const status = url.includes("/overview/directory") ? 500 : 200;
    const body = url.includes("/overview/servers") ? { servers: 1, failures: [{ namespace: "team", name: "x", status: "" }] } :
      url.includes("/operations") ? { users: [], images: [], audit_logs: [{ action: "a", resource: "r", status: "success", created_at: "2026-10-28T10:00:00Z" }] } :
      { components: [] };
    return { ok: status < 400, status, json: async () => body, text: async () => "" } as Response;
  }));
  render(<AppProviders><PlatformOverview onSignIn={vi.fn()} /></AppProviders>);
  expect(await screen.findByTestId("platform-empty")).toHaveTextContent("No platform components were reported. You can also run mcp-runtime ops status.");
  expect(screen.getByText("Needs attention")).toBeInTheDocument();
  expect(screen.queryByText("Not ready")).not.toBeInTheDocument();
  expect(await screen.findByText("Unknown")).toBeInTheDocument();
  expect(screen.getByText("Servers reported as Error, Failed or Degraded. Select one to see its events and logs.")).toBeInTheDocument();
  expect(await screen.findByText("actor not recorded")).toBeInTheDocument();
});

it("words the component footer with the ready count", async () => {
  vi.stubGlobal("fetch", vi.fn(async (input: RequestInfo | URL) => {
    const url = String(input);
    const body = url.includes("/operations") ? { users: [], images: [], audit_logs: [] } :
      url.includes("/overview/directory") ? { teams: 0, users: 0, agents: 0, active_sessions: 0 } :
      url.includes("/overview/servers") ? { servers: 0, failures: [] } :
      { components: [{ key: "a", display: "Alpha", status: "Ready", kind: "Deployment", ready: "1/1" }, { key: "b", display: "Beta", status: "Ready", kind: "Deployment" }] };
    return { ok: true, status: 200, json: async () => body, text: async () => "" } as Response;
  }));
  render(<AppProviders><PlatformOverview onSignIn={vi.fn()} /></AppProviders>);
  const cards = await screen.findAllByTestId("platform-component");
  expect(cards.map((card) => card.textContent).join("|")).toContain("Deployment · ready 1/1");
  expect(cards.map((card) => card.textContent).join("|")).toContain("Deployment · ready count not reported");
});

function stubOverview(overrides: { servers?: unknown; serversStatus?: number; serversHang?: boolean; components?: unknown[] } = {}) {
  vi.stubGlobal("fetch", vi.fn(async (input: RequestInfo | URL) => {
    const url = String(input);
    if (url.includes("/overview/servers") && overrides.serversHang) return new Promise<Response>(() => {});
    const status = url.includes("/overview/servers") ? overrides.serversStatus ?? 200 : 200;
    const body = url.includes("/operations") ? { users: [], images: [], audit_logs: [] } :
      url.includes("/overview/directory") ? { teams: 2, users: 3, agents: 4, active_sessions: 5 } :
      url.includes("/overview/servers") ? overrides.servers ?? { servers: 6, failures: [] } :
      { components: overrides.components ?? [{ key: "a", display: "Alpha", status: "Ready" }, { key: "b", display: "Beta", status: "Ready" }] };
    return { ok: status < 400, status, json: async () => body, text: async () => "" } as Response;
  }));
}

function tile(label: string) {
  const group = screen.getByRole("group", { name: "Platform-wide totals" });
  return within(group).getByText(label, { exact: true }).closest(".metric-card") as HTMLElement;
}

it("says a count is still loading instead of showing a bare dash", async () => {
  stubOverview({ serversHang: true });
  render(<AppProviders><PlatformOverview onSignIn={vi.fn()} /></AppProviders>);
  expect(await screen.findByText("3")).toBeInTheDocument();
  expect(tile("Servers")).toHaveTextContent("Loading…");
  expect(tile("Users")).not.toHaveTextContent("Loading…");
  // The deployment check names what it is waiting for in visible text.
  expect(within(screen.getByTestId("overview-servers-loading")).getByText("Checking server health…")).toBeVisible();
  expect(screen.getByTestId("overview-status")).toHaveTextContent("Checking deployments and platform health…");
});

it("says a count is unavailable when its read failed", async () => {
  stubOverview({ serversStatus: 500 });
  render(<AppProviders><PlatformOverview onSignIn={vi.fn()} /></AppProviders>);
  expect(await screen.findByTestId("overview-servers-error", undefined, { timeout: 4000 })).toBeInTheDocument();
  expect(tile("Servers")).toHaveTextContent("Count unavailable");
  expect(tile("Servers").querySelector(".metric-value")).toHaveTextContent("—");
  expect(screen.getByTestId("overview-status")).toHaveTextContent("Could not check server health.");
});

it("reports no deployment issues as good news with the number of servers checked", async () => {
  stubOverview();
  render(<AppProviders><PlatformOverview onSignIn={vi.fn()} /></AppProviders>);
  const clear = await screen.findByTestId("overview-servers-clear");
  expect(clear).toHaveTextContent("No deployment issues.");
  expect(clear).toHaveTextContent("None of the 6 servers is reporting Error, Failed or Degraded.");
  expect(await screen.findByText("No deployment issues, and all 2 platform components are ready.")).toBeInTheDocument();
});

it("leads with what needs attention and counts the affected servers", async () => {
  stubOverview({ servers: { servers: 6, failures: [{ namespace: "team", name: "broken", status: "Error" }] }, components: [{ key: "a", display: "Alpha", status: "NotReady" }, { key: "b", display: "Beta", status: "Ready" }] });
  render(<AppProviders><PlatformOverview onSignIn={vi.fn()} /></AppProviders>);
  expect(await screen.findByTestId("overview-servers-count")).toHaveTextContent("1 of 6 servers needs attention");
  const status = screen.getByTestId("overview-status");
  await within(status).findByText(/1 platform component needs attention/);
  expect(status).toHaveTextContent("1 server is reporting a deployment issue");
});

it("shows when the overview was last refreshed and names each restart button", async () => {
  stubOverview();
  render(<AppProviders><PlatformOverview onSignIn={vi.fn()} /></AppProviders>);
  expect(await screen.findByRole("button", { name: "Restart Alpha" })).toBeInTheDocument();
  const status = screen.getByTestId("platform-refresh-status");
  await within(status).findByText(/^Updated/);
  expect(status.querySelector("time")).toHaveAttribute("datetime");
});
