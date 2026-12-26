import { render, screen } from "@testing-library/react";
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
