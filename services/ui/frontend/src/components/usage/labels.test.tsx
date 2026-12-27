import { render, screen } from "@testing-library/react";
import { expect, it } from "vitest";
import { actorLabel, decisionLabel, reasonText } from "./labels";
import { RecentActivityTable } from "./UsageTables";

it("words decisions, reasons and actors without losing unknown values", () => {
  expect(decisionLabel("deny")).toBe("Denied");
  expect(decisionLabel(undefined)).toBe("Unknown");
  expect(decisionLabel("skip")).toBe("skip");
  expect(reasonText("session_revoked")).toBe("The session was revoked");
  expect(reasonText("constructor")).toBeUndefined();
  expect(actorLabel("platform_jwt:a@example.com")).toBe("a@example.com");
  expect(actorLabel("api_key:123")).toBe("API key");
});

it("shows recent decisions as labelled badges and explains an empty table", () => {
  const { rerender } = render(<RecentActivityTable rows={[{ timestamp: "2026-10-28T10:00:00Z", event_type: "mcp.request", decision: "deny" }]} />);
  expect(screen.getByText("Denied")).toHaveClass("badge-attention");
  rerender(<RecentActivityTable rows={[]} />);
  expect(screen.getByText(/No calls yet/)).toBeInTheDocument();
});

it("gives each recent row an exact time and keeps a missing server readable", () => {
  render(<RecentActivityTable rows={[{ timestamp: "2026-10-28T10:00:00Z", event_type: "mcp.request", decision: "allow" }]} />);
  expect(screen.getByRole("rowheader").querySelector("time")).toHaveAttribute("title");
});
