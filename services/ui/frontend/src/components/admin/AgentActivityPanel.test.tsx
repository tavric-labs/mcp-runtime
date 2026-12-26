import { render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";
import { AppProviders } from "../../providers/AppProviders";
import { AgentActivityPanel } from "./AgentActivityPanel";
import { axe } from "vitest-axe";

afterEach(() => { vi.unstubAllGlobals(); vi.restoreAllMocks(); });

describe("AgentActivityPanel", () => {
  it("requests exact agent tool calls and changes the bounded time window", async () => {
    const fetchMock = vi.fn(async (_input: RequestInfo | URL) => ({ok:true,status:200,json:async()=>({filters:{agent_id:"agent-one"},totals:{events:12,allowed:10,denied:2,http_failures:2},requests:[],recent:[]})}));
    vi.stubGlobal("fetch",fetchMock);
    const { container } = render(<AppProviders><AgentActivityPanel agentID="agent-one" platformAdmin={false} /></AppProviders>);
    expect(await screen.findByRole("group",{name:"Agent tool call totals"})).toHaveTextContent("12");
    expect(String(fetchMock.mock.calls[0]?.[0])).toContain("agent_id=agent-one");
    expect(String(fetchMock.mock.calls[0]?.[0])).toContain("rpc_method=tools%2Fcall");
    expect(screen.getByText(/shared catalog servers may be excluded/)).toBeInTheDocument();
    expect(screen.getByText(/401 missing_identity/)).toHaveTextContent("without an adapter identity");
    await userEvent.selectOptions(screen.getByLabelText("Activity time range"),"24");
    await screen.findByRole("group",{name:"Agent tool call totals"});
    expect(fetchMock.mock.calls.some(call=>String(call[0]).includes("window_hours=24"))).toBe(true);
    expect(await axe(container, { rules: { "color-contrast": { enabled: false } } })).toHaveNoViolations();
  });

  it("does not attribute unfiltered backend totals to an agent", async () => {
    vi.stubGlobal("fetch",vi.fn(async()=>({ok:true,status:200,json:async()=>({filters:{},totals:{events:9999}})})));
    render(<AppProviders><AgentActivityPanel agentID="agent-one" platformAdmin={true} /></AppProviders>);
    expect(await screen.findByTestId("agent-activity-error")).toHaveTextContent("did not confirm the agent filter");
    expect(screen.queryByText("9,999")).not.toBeInTheDocument();
    expect(screen.queryByRole("group",{name:"Agent tool call totals"})).not.toBeInTheDocument();
  });
  it("shows decisions as badges, says Not recorded, and links empty activity to the connection steps", async () => {
    const onConnect = vi.fn();
    const event = { timestamp: "2026-10-25T05:00:00Z", namespace: "ns", server: "srv", tool_name: "echo", decision: "deny" };
    vi.stubGlobal("fetch",vi.fn(async()=>({ok:true,status:200,json:async()=>({filters:{agent_id:"agent-one"},totals:{events:0},requests:[{namespace:"ns",server:"srv",tool_name:"echo",decision:"allow",events:1,http_failures:0}],recent:[event]})})));
    render(<AppProviders><AgentActivityPanel agentID="agent-one" platformAdmin={false} onConnect={onConnect} /></AppProviders>);
    const recent = await screen.findByTestId("agent-recent-calls");
    expect(within(recent).getByText("Denied")).toBeInTheDocument();
    expect(within(recent).getAllByText("Not recorded").length).toBeGreaterThan(0);
    expect(within(screen.getByTestId("agent-tool-calls")).getByText("Allowed")).toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: "View connection steps" }));
    expect(onConnect).toHaveBeenCalledOnce();
  });
  it("renders identical recent events as separate rows", async () => {
    const event = { timestamp: "2026-10-25T05:00:00Z", namespace: "ns", server: "srv", tool_name: "echo", decision: "allow", session: "s1" };
    vi.stubGlobal("fetch",vi.fn(async()=>({ok:true,status:200,json:async()=>({filters:{agent_id:"agent-one"},totals:{events:2},requests:[],recent:[event,event]})})));
    const errors = vi.spyOn(console, "error").mockImplementation(() => {});
    render(<AppProviders><AgentActivityPanel agentID="agent-one" platformAdmin={false} /></AppProviders>);
    const table = await screen.findByTestId("agent-recent-calls");
    expect(table.querySelectorAll("tbody tr")).toHaveLength(2);
    expect(errors.mock.calls.flat().join(" ")).not.toMatch(/same key/);
  });
});
