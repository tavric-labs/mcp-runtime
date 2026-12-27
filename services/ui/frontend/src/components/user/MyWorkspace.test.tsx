import { render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";
import { axe } from "vitest-axe";
import { AppProviders } from "../../providers/AppProviders";
import { MyWorkspace } from "./MyWorkspace";
import type { AuthStatus } from "../../api/types";

const TENANT: AuthStatus = { authenticated: true, principal: { subject: "me", role: "user" } };
function stub({ role = "member", activityStatus = 200, teamsStatus = 200, serverStatus = "Ready" } = {}) {
  const calls: string[] = [];
  vi.stubGlobal("fetch", vi.fn(async (input: RequestInfo | URL) => {
    const url = String(input); calls.push(url);
    let status = 200; let body: unknown = {};
    if (url.includes("/workspace/teams")) { status = teamsStatus; body = { teams: [{ id: "team", slug: "acme", name: "Acme", namespace: "mcp-team-acme", role }] }; }
    else if (url.includes("/workspace/servers")) body = { servers: [{ name: "mine", namespace: "mcp-team-acme", status: serverStatus, can_manage: true }, { name: "visible", namespace: "mcp-team-acme", status: "Ready", can_manage: false }], deployment_attribution: "unavailable" };
    else if (url.includes("/workspace/access")) body = { grants: [], sessions: [] };
    else if (url.includes("/user/analytics/usage")) { status = activityStatus; body = { recent: [] }; }
    else if (url.includes("/teams/acme/agents")) body = { agents: [{ id: "agent", name: "Team agent", status: "active" }] };
    else if (url.includes("/runtime/teams")) body = { teams: [{ id: "team", slug: "acme", name: "Acme", role, namespace: "mcp-team-acme" }], members: [] };
    return { ok: status < 400, status, json: async () => body, text: async () => JSON.stringify(body) } as Response;
  })); return calls;
}
afterEach(() => vi.unstubAllGlobals());
describe("My workspace", () => {
  it("separates catalog visibility from management and unavailable attribution while analytics fails", async () => {
    stub({ activityStatus: 503 });
    const { container } = render(<AppProviders><MyWorkspace auth={TENANT} onSignIn={vi.fn()} /></AppProviders>);
    expect(await screen.findByText("Accessible to me: 2")).toBeInTheDocument();
    expect(screen.getByText("Manageable by me: 1")).toBeInTheDocument();
    expect(screen.getByText(/Deployed by me: unavailable/)).toBeInTheDocument();
    expect(await screen.findByText("Team agent")).toBeInTheDocument();
    expect(screen.getByRole("region", { name: "Acme team" })).toContainElement(screen.getByRole("link", { name: /Team agent/ }));
    expect(screen.queryByRole("link", { name: "Manage members" })).not.toBeInTheDocument();
    expect(await screen.findByTestId("workspace-activity-error")).toBeInTheDocument();
    expect(screen.getAllByRole("heading", { name: "Acme" })).toHaveLength(1);
    expect(await axe(container, { rules: { "color-contrast": { enabled: false } } })).toHaveNoViolations();
  });
  it("marks a failing server the same way the Servers page does", async () => {
    stub({ serverStatus: "Error" });
    render(<AppProviders><MyWorkspace auth={TENANT} onSignIn={vi.fn()} /></AppProviders>);
    expect(await screen.findByText("Error")).toHaveClass("badge-attention");
  });
  it("offers owner membership management and keeps it separate from platform administration", async () => {
    stub({ role: "owner" });
    render(<AppProviders><MyWorkspace auth={TENANT} onSignIn={vi.fn()} /></AppProviders>);
    expect(await screen.findByRole("link", { name: "Manage members" })).toHaveAttribute("href", "#/workspace/team?team=acme");
    expect(screen.queryByRole("link", { name: "Manage platform teams" })).not.toBeInTheDocument();
  });
  it("does not request personal analytics for an administrator or label all teams as memberships", async () => {
    const calls = stub();
    render(<AppProviders><MyWorkspace auth={{ authenticated: true, principal: { role: "admin", subject: "admin" } }} onSignIn={vi.fn()} /></AppProviders>);
    expect(await screen.findByText("Your role: member")).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "Platform overview" })).toHaveAttribute("href", "#/admin/overview");
    expect(calls.some(url => url.includes("/user/analytics"))).toBe(false);
    expect(calls.some(url => url.endsWith("/runtime/teams"))).toBe(false);
  });
  it("denies a member's direct team-management deep link", async () => {
    const calls = stub();
    render(<AppProviders><MyWorkspace auth={TENANT} onSignIn={vi.fn()} section="team" team="acme" /></AppProviders>);
    expect(await screen.findByText("You cannot manage this team.")).toBeInTheDocument();
    expect(screen.getByText(/Only team owners and platform administrators can manage members/)).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "Back to My workspace" })).toHaveClass("btn");
    expect(calls.some(url => url.includes("/members"))).toBe(false);
    expect(screen.queryByTestId("team-create-toggle")).not.toBeInTheDocument();
  });
  it("reuses member management for owners without offering platform team creation", async () => {
    stub({ role: "owner" });
    render(<AppProviders><MyWorkspace auth={TENANT} onSignIn={vi.fn()} section="team" team="acme" /></AppProviders>);
    expect(await screen.findByTestId("team-members-table")).toBeInTheDocument();
    expect(screen.queryByTestId("team-create-toggle")).not.toBeInTheDocument();
  });
  it("shows a sign-in action for an expired section while other sections remain usable", async () => {
    stub({ teamsStatus: 401 }); const signIn = vi.fn(); const user = userEvent.setup();
    render(<AppProviders><MyWorkspace auth={TENANT} onSignIn={signIn} /></AppProviders>);
    const expired = await screen.findByTestId("workspace-teams-unauthorized");
    await user.click(within(expired).getByRole("button", { name: "Sign in" })); expect(signIn).toHaveBeenCalledOnce();
    expect(await screen.findByText("Accessible to me: 2")).toBeInTheDocument();
  });
  it("says what each empty or pending summary tile means instead of a bare dash", async () => {
    stub({ teamsStatus: 401 });
    render(<AppProviders><MyWorkspace auth={TENANT} onSignIn={vi.fn()} /></AppProviders>);
    const summary = screen.getByLabelText("Your workspace summary");
    expect(summary).toHaveTextContent("Loading…");
    expect(summary).not.toHaveTextContent("—");
    await screen.findByText("Accessible to me: 2");
    await waitFor(() => expect(within(summary).getByText("Unavailable")).toBeInTheDocument());
    expect(summary).not.toHaveTextContent("—");
  });
  it("explains the empty access state and defines grants and sessions", async () => {
    stub();
    render(<AppProviders><MyWorkspace auth={TENANT} onSignIn={vi.fn()} /></AppProviders>);
    expect(await screen.findByText("No grants or sessions yet")).toBeInTheDocument();
    expect(screen.getByText(/A grant says who may call which server tools; a session is the time-limited identity an agent uses/)).toBeInTheDocument();
  });
  it("points administrators to the Requests page from the platform activity panel", async () => {
    stub();
    render(<AppProviders><MyWorkspace auth={{ authenticated: true, principal: { role: "admin", subject: "admin" } }} onSignIn={vi.fn()} /></AppProviders>);
    expect(await screen.findByText("Platform-wide activity is on the Requests page.")).toBeInTheDocument();
  });
  it("gives the signed-out page a heading and says what signing in shows", () => {
    stub();
    render(<AppProviders><MyWorkspace auth={{ authenticated: false }} onSignIn={vi.fn()} /></AppProviders>);
    expect(screen.getByRole("heading", { level: 1, name: "My workspace" })).toBeInTheDocument();
    expect(screen.getByText(/Your teams, the servers you can reach and your access appear here/)).toBeInTheDocument();
  });
  it("does not style a pending or unavailable summary tile as a figure", async () => {
    stub({ teamsStatus: 401 });
    render(<AppProviders><MyWorkspace auth={TENANT} onSignIn={vi.fn()} /></AppProviders>);
    const summary = screen.getByLabelText("Your workspace summary");
    await waitFor(() => expect(within(summary).getByText("Unavailable")).toHaveClass("workspace-summary-unknown"), { timeout: 5000 });
    expect(await within(summary).findByText("2")).not.toHaveClass("workspace-summary-unknown");
  });
});
