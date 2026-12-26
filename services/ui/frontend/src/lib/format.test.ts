import { describe, expect, it } from "vitest";

import { readableError } from "./format";

function named(name: string, message = "raw"): Error {
  const error = new Error(message);
  error.name = name;
  return error;
}

describe("readableError", () => {
  const fallback = "Could not load servers.";

  it("keeps a specific reason for a refusal and replaces generic ones", () => {
    const generic = "You do not have permission to view or change this. Ask a team owner or administrator.";
    expect(readableError(named("ForbiddenError", "server is not owned by this user"), fallback)).toBe(
      "server is not owned by this user"
    );
    for (const body of ["forbidden", "<html>403</html>", '{"error":"forbidden","message":"insufficient permissions"}']) {
      expect(readableError(named("ForbiddenError", body), fallback)).toBe(generic);
    }
  });

  it("explains permission, session and CSRF failures", () => {
    expect(readableError(named("ForbiddenError"), fallback)).toBe(
      "You do not have permission to view or change this. Ask a team owner or administrator."
    );
    expect(readableError(named("UnauthorizedError"), fallback)).toBe("Your session ended. Sign in again.");
    expect(readableError(named("CSRFError"), fallback)).toBe("Your session security token expired. Reload the page and try again.");
  });

  it("never shows HTML, machine codes or empty values", () => {
    for (const value of [new Error("<html>502</html>"), new Error("not_found"), new Error("  "), "boom", null]) {
      expect(readableError(value, fallback)).toBe(fallback);
    }
  });

  it("reads JSON bodies", () => {
    expect(readableError(new Error('{"message":"Name is taken","error":"conflict"}'), fallback)).toBe("Name is taken");
    expect(readableError(new Error('{"error":"team already exists"}'), fallback)).toBe("team already exists");
    expect(readableError(new Error('{"error":"conflict"}'), fallback)).toBe(fallback);
  });

  it("keeps a plain sentence, trimmed", () => {
    expect(readableError(new Error("  Registry is unavailable. "), fallback)).toBe("Registry is unavailable.");
  });
});
