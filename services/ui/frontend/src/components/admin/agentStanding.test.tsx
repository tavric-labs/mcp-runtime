import { expect, it } from "vitest";
import { agentStanding } from "./AgentDetailPanel";

// One line that says where an agent stands and the one thing to do next, using
// only data the page already has.
it("tells an inactive agent to be reactivated before anything else", () => {
  const standing = agentStanding({ active: false, usableGrants: 2, activeSessions: 1 });
  expect(standing.tone).toBe("attention");
  expect(standing.text).toMatch(/inactive/i);
  expect(standing.text).toMatch(/reactivate/i);
});

it("points an agent with no usable grant at granting access", () => {
  const standing = agentStanding({ active: true, usableGrants: 0, activeSessions: 0 });
  expect(standing.tone).toBe("attention");
  expect(standing.text).toMatch(/no usable access grant/i);
  expect(standing.text).toMatch(/grant access/i);
});

it("points a granted agent that is not connected at the Connect tab", () => {
  const standing = agentStanding({ active: true, usableGrants: 1, activeSessions: 0 });
  expect(standing.tone).toBe("attention");
  expect(standing.text).toMatch(/not connected/i);
  expect(standing.text).toMatch(/connect/i);
});

it("tells a non-manager to ask an owner or administrator instead of using controls they lack", () => {
  const inactive = agentStanding({ active: false, usableGrants: 1, activeSessions: 0, canManage: false });
  expect(inactive.text).toMatch(/ask a team owner or platform administrator to reactivate/i);
  expect(inactive.text).not.toMatch(/from Agent lifecycle/i);
  const none = agentStanding({ active: true, usableGrants: 0, activeSessions: 0, canManage: false });
  expect(none.text).toMatch(/ask a team owner or platform administrator to grant access/i);
  expect(none.text).not.toMatch(/Next: Grant access/);
});

it("reports a connected agent without asking for anything", () => {
  const one = agentStanding({ active: true, usableGrants: 1, activeSessions: 1 });
  expect(one.tone).toBe("ready");
  expect(one.text).toMatch(/connected.*1 active session\b/i);
  expect(agentStanding({ active: true, usableGrants: 3, activeSessions: 2 }).text).toMatch(/2 active sessions/i);
});
