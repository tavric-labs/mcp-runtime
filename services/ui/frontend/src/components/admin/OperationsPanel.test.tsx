import { render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";
import { AppProviders } from "../../providers/AppProviders";
import { OperationsPanel } from "./OperationsPanel";
import { traceExploreURL } from "./UsageAnalyticsPanel";

afterEach(() => { vi.unstubAllGlobals(); vi.restoreAllMocks(); });

const TRACE = "4bf92f3577b34da6a3ce929d0e0e4736";

describe("OperationsPanel audit trail", () => {
  it("links each traced entry to its trace in Grafana and shows a dash when none was recorded", async () => {
    vi.stubGlobal("fetch", vi.fn(async () => ({
      ok: true, status: 200, text: async () => "",
      json: async () => ({
        users: [], images: [],
        audit_logs: [
          { action: "grant.create", resource: "g-1", status: "success", trace_id: TRACE, request_id: "req-1", created_at: "2026-10-28T10:00:00Z" },
          { action: "login", resource: "u-1", status: "success", created_at: "2026-10-28T09:00:00Z" },
        ],
      }),
    })));
    render(<AppProviders><OperationsPanel onSignIn={() => {}} /></AppProviders>);
    await userEvent.click(await screen.findByRole("tab", { name: /Audit trail/ }));
    const table = await screen.findByTestId("operations-audit-table");
    const links = within(table).getAllByTestId("audit-trace-link");
    expect(links).toHaveLength(1);
    expect(links[0]).toHaveAttribute("href", traceExploreURL(TRACE));
    expect(links[0]).toHaveAttribute("target", "_blank");

    await userEvent.click(within(table).getAllByTestId("audit-inspect")[0]);
    const detail = await screen.findByTestId("audit-detail");
    expect(within(detail).getByText(TRACE)).toBeInTheDocument();
    expect(within(detail).getByText("req-1")).toBeInTheDocument();
  });
});

describe("OperationsPanel empty and copy states", () => {
  it("names what is missing, mentions filters only when filtering, and offers the user ID", async () => {
    vi.stubGlobal("fetch", vi.fn(async () => ({
      ok: true, status: 200, text: async () => "",
      json: async () => ({ users: [{ id: "u-1", email: "alice@example.com" }], images: [], audit_logs: [] }),
    })));
    render(<AppProviders><OperationsPanel onSignIn={() => {}} /></AppProviders>);
    expect(await screen.findByRole("button", { name: "Copy the user ID for alice@example.com" })).toBeInTheDocument();
    expect(screen.getByTestId("operations-summary")).toHaveTextContent("1 user · 0 audit entries · 0 image events");
    await userEvent.click(screen.getByRole("tab", { name: /Audit trail/ }));
    expect(screen.getByTestId("operations-audit-table")).toHaveTextContent("No audit entries yet.");
    await userEvent.type(screen.getByTestId("operations-user-filter"), "bob@example.com");
    await userEvent.click(screen.getByTestId("operations-apply"));
    expect(await screen.findByText("No audit entries match these filters. Clear filters to see all.")).toBeInTheDocument();
  });
});

describe("OperationsPanel incident view", () => {
  function stub(body: unknown, hang = false) {
    vi.stubGlobal("fetch", vi.fn(async () => hang ? new Promise(() => {}) : ({ ok: true, status: 200, text: async () => "", json: async () => body })));
  }

  it("puts failures first and narrows the audit trail to them", async () => {
    stub({
      users: [{ id: "u-1", email: "alice@example.com", failed_action_count: 2 }, { id: "u-2", email: "bob@example.com" }],
      images: [{ image_ref: "registry/demo:1", action: "push", status: "success", created_at: "2026-10-28T08:00:00Z" }],
      audit_logs: [
        { action: "grant.create", resource: "g-1", status: "failed", created_at: "2026-10-28T10:00:00Z" },
        { action: "login", resource: "u-1", status: "success", created_at: "2026-10-28T09:00:00Z" },
      ],
    });
    render(<AppProviders><OperationsPanel onSignIn={() => {}} /></AppProviders>);
    const attention = await screen.findByTestId("operations-attention");
    expect(attention).toHaveTextContent("1 failed audit entry");
    expect(attention).toHaveTextContent("1 user with failed actions");
    expect(attention).not.toHaveTextContent("image");
    await userEvent.click(within(attention).getByRole("button", { name: "Show failed audit entries" }));
    expect(screen.getByRole("tab", { name: /Audit trail/ })).toHaveAttribute("aria-selected", "true");
    const table = screen.getByTestId("operations-audit-table");
    expect(table).toHaveTextContent("grant.create");
    expect(table).not.toHaveTextContent("login");
    const toggle = screen.getByRole("checkbox", { name: "Only failed entries" });
    expect(toggle).toBeChecked();
    await userEvent.click(toggle);
    expect(screen.getByTestId("operations-audit-table")).toHaveTextContent("login");
  });

  it("says so when nothing loaded has failed", async () => {
    stub({ users: [{ id: "u-1", email: "alice@example.com" }], images: [], audit_logs: [{ action: "login", resource: "u-1", status: "success", created_at: "2026-10-28T09:00:00Z" }] });
    render(<AppProviders><OperationsPanel onSignIn={() => {}} /></AppProviders>);
    expect(await screen.findByTestId("operations-attention")).toHaveTextContent("No failed actions in the loaded users, audit entries and image events.");
    const status = screen.getByTestId("operations-refresh-status");
    await within(status).findByText(/^Updated/);
  });

  it("does not report zero rows while the first read is still in flight", () => {
    stub({}, true);
    render(<AppProviders><OperationsPanel onSignIn={() => {}} /></AppProviders>);
    expect(screen.getByTestId("operations-summary")).toHaveTextContent("Loading users, audit entries and image events…");
    expect(screen.getByTestId("operations-summary")).not.toHaveTextContent("0 users");
    expect(screen.getByTestId("operations-stats")).toHaveTextContent("Loading…");
  });

  it("refuses a date range that ends before it starts", async () => {
    const fetchMock = vi.fn(async () => ({ ok: true, status: 200, text: async () => "", json: async () => ({ users: [], images: [], audit_logs: [] }) }));
    vi.stubGlobal("fetch", fetchMock);
    render(<AppProviders><OperationsPanel onSignIn={() => {}} /></AppProviders>);
    await screen.findByTestId("operations-users-table");
    const calls = fetchMock.mock.calls.length;
    await userEvent.type(screen.getByTestId("operations-since"), "2026-10-28");
    await userEvent.type(screen.getByTestId("operations-until"), "2026-10-27");
    await userEvent.click(screen.getByTestId("operations-apply"));
    expect(await screen.findByRole("alert")).toHaveTextContent("To must be on or after From.");
    expect(screen.getByTestId("operations-until")).toHaveAttribute("aria-invalid", "true");
    expect(fetchMock.mock.calls.length).toBe(calls);
  });
});
