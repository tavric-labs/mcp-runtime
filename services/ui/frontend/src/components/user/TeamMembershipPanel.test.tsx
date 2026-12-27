import { render, screen, within } from "@testing-library/react";
import { expect, it } from "vitest";
import { axe } from "vitest-axe";

import { TeamMembershipPanel } from "./TeamMembershipPanel";

const teams = [
  { team_id: "t-1", team_slug: "acme", team_name: "Acme", team_namespace: "mcp-team-acme", user_id: "u-1", role: "owner" },
  { team_id: "t-2", team_slug: "globex", team_name: "Globex", team_namespace: "mcp-team-globex", user_id: "u-1", role: "member" },
];

it("labels the slug and team ID, says what they are for and lets both be copied", async () => {
  const { container } = render(<TeamMembershipPanel teams={teams} />);
  const acme = screen.getAllByTestId("team-item")[0];
  expect(acme).toHaveTextContent("Team slug");
  expect(acme).toHaveTextContent("Team ID");
  expect(within(acme).getByRole("button", { name: "Copy the slug for Acme" })).toBeInTheDocument();
  expect(within(acme).getByRole("button", { name: "Copy the team ID for Acme" })).toBeInTheDocument();
  expect(screen.getByTestId("team-id-help")).toHaveTextContent("CLI commands");
  expect(screen.getByTestId("team-id-help")).toHaveTextContent("access grants");
  expect(await axe(container, { rules: { "color-contrast": { enabled: false } } })).toHaveNoViolations();
});

it("links owners to member management and tells members who manages the team", () => {
  render(<TeamMembershipPanel teams={teams} />);
  const [acme, globex] = screen.getAllByTestId("team-item");
  expect(within(acme).getByRole("link", { name: "Manage members of Acme" })).toHaveAttribute("href", "#/workspace/team?team=acme");
  expect(within(globex).queryByRole("link", { name: /Manage members/ })).not.toBeInTheDocument();
  expect(globex).toHaveTextContent("Team owners manage members.");
  expect(within(globex).getByRole("link", { name: "View agents of Globex" })).toHaveAttribute("href", "#/agents?team=globex");
});
