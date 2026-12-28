import { afterEach, describe, expect, it, vi } from "vitest";

import { createTeam } from "./admin";
import { clearCSRFToken } from "./client";
import { readableError } from "../lib/format";

afterEach(() => {
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
  clearCSRFToken();
});

function reply(status: number, body: unknown) {
  return { ok: status < 400, status, text: async () => JSON.stringify(body), json: async () => body };
}

// The runtime API answers a rejected create with only the upstream status:
// {"error":"invalid_request_body","message":"create team: status 400"}.
const opaque = reply(400, { error: "invalid_request_body", message: "create team: status 400" });

async function createError(fetchMock: ReturnType<typeof vi.fn>): Promise<string> {
  vi.stubGlobal("fetch", fetchMock);
  const failure = await createTeam("acme", "Acme").then(() => undefined, (cause: unknown) => cause);
  return readableError(failure, "fallback");
}

describe("createTeam", () => {
  it("says the slug is taken when the API rejects a duplicate with only a status", async () => {
    const fetchMock = vi.fn()
      .mockResolvedValueOnce(opaque)
      .mockResolvedValueOnce(reply(200, { teams: [{ slug: "acme", name: "Acme" }] }));
    expect(await createError(fetchMock)).toBe('A team with the slug "acme" already exists. Choose a different slug.');
    expect(fetchMock.mock.calls[1][0]).toContain("/runtime/teams");
    expect(fetchMock.mock.calls[1][1]?.method ?? "GET").toBe("GET");
  });

  it("does not claim a duplicate when the slug is not in use", async () => {
    const fetchMock = vi.fn().mockResolvedValueOnce(opaque).mockResolvedValueOnce(reply(200, { teams: [{ slug: "other" }] }));
    const message = await createError(fetchMock);
    expect(message).not.toContain("status 400");
    expect(message).not.toContain("already exists");
    expect(message).toContain('"acme"');
  });

  it("keeps a neutral message when the team list cannot be read", async () => {
    const fetchMock = vi.fn().mockResolvedValueOnce(opaque).mockRejectedValueOnce(new Error("offline"));
    const message = await createError(fetchMock);
    expect(message).not.toContain("status 400");
    expect(message).not.toContain("already exists");
  });

  it("keeps a reason the API does give", async () => {
    const fetchMock = vi.fn().mockResolvedValueOnce(reply(409, { error: "conflict", message: "team already exists" }));
    expect(await createError(fetchMock)).toBe("team already exists");
    expect(fetchMock).toHaveBeenCalledTimes(1);
  });
});
