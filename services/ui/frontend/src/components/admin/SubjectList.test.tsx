import { render, screen } from "@testing-library/react";
import { expect, it } from "vitest";
import { SubjectList } from "./AccessControlPanel";

// The platform stores a team's UUID on a grant, not its slug. The label has to
// say so, or a reader looks for a team name that is not there.
it("labels the stored team value as an ID", () => {
  render(<SubjectList subject={{ agent_id: "agt_01abc", team_id: "2c18cd4b-2021-49fa-a903-27d33d2dac13" }} />);
  expect(screen.getByText("Team ID")).toBeInTheDocument();
  expect(screen.queryByText("Team")).not.toBeInTheDocument();
  expect(screen.getByText("2c18cd4b-2021-49fa-a903-27d33d2dac13")).toBeInTheDocument();
  expect(screen.getByText("agt_01abc")).toBeInTheDocument();
});

it("says so plainly when a grant reports no subject", () => {
  render(<SubjectList subject={undefined} />);
  expect(screen.getByText("Unreported subject")).toBeInTheDocument();
});
