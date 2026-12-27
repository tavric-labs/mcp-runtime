import { describe, expect, it } from "vitest";

import {
  UNAVAILABLE,
  UNAVAILABLE_LABEL,
  formatAge,
  formatBytes,
  formatCount,
  formatDuration,
  formatPercent,
  isUnavailable,
  percent,
  readableError,
} from "./format";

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

describe("unavailable values", () => {
  it("never renders a missing or invalid measurement as zero", () => {
    for (const value of [undefined, null, Number.NaN, Number.POSITIVE_INFINITY, -1]) {
      expect(formatCount(value)).toBe(UNAVAILABLE);
      expect(formatBytes(value)).toBe(UNAVAILABLE);
      expect(formatDuration(value)).toBe(UNAVAILABLE);
      expect(formatPercent(value)).toBe(UNAVAILABLE);
    }
    expect(percent(1, 0)).toBe(UNAVAILABLE);
    expect(percent(Number.NaN, 10)).toBe(UNAVAILABLE);
  });

  it("recognises placeholder text so a screen can give it a spoken meaning", () => {
    for (const value of [undefined, null, "", "  ", UNAVAILABLE, "-", "N/A", "n/a"]) {
      expect(isUnavailable(value)).toBe(true);
    }
    for (const value of ["0", "0%", "ready", 0]) {
      expect(isUnavailable(value)).toBe(false);
    }
    expect(UNAVAILABLE_LABEL).toBe("Not available");
  });
});

describe("formatCount", () => {
  it("keeps a real zero and groups thousands", () => {
    expect(formatCount(0)).toBe("0");
    expect(formatCount(1234567)).toBe((1234567).toLocaleString());
  });

  it("shortens large counts only when asked", () => {
    expect(formatCount(950, { compact: true })).toBe("950");
    expect(formatCount(12345, { compact: true })).toMatch(/^12[.,]3\s?K$/);
    expect(formatCount(2500000, { compact: true })).toMatch(/^2[.,]5\s?M$/);
  });
});

describe("formatBytes", () => {
  it("uses binary units with at most one decimal", () => {
    expect(formatBytes(0)).toBe("0 B");
    expect(formatBytes(512)).toBe("512 B");
    expect(formatBytes(1024)).toBe("1 KiB");
    expect(formatBytes(1536)).toBe("1.5 KiB");
    expect(formatBytes(5 * 1024 ** 2)).toBe("5 MiB");
    expect(formatBytes(1.25 * 1024 ** 3)).toBe("1.3 GiB");
    expect(formatBytes(3 * 1024 ** 4)).toBe("3 TiB");
  });

  it("moves to the next unit instead of printing 1024", () => {
    expect(formatBytes(1024 ** 2 - 1)).toBe("1 MiB");
  });
});

describe("formatDuration", () => {
  it("picks the unit a person would read", () => {
    expect(formatDuration(0)).toBe("0 ms");
    expect(formatDuration(0.4)).toBe("<1 ms");
    expect(formatDuration(850)).toBe("850 ms");
    expect(formatDuration(1200)).toBe("1.2 s");
    expect(formatDuration(2000)).toBe("2 s");
    expect(formatDuration(125000)).toBe("2m 5s");
    expect(formatDuration(3600000)).toBe("1h");
    expect(formatDuration(3780000)).toBe("1h 3m");
    expect(formatDuration(2 * 86400000 + 4 * 3600000)).toBe("2d 4h");
  });

  it("carries rounding into the next unit", () => {
    expect(formatDuration(999.6)).toBe("1 s");
    expect(formatDuration(59960)).toBe("1m");
    expect(formatDuration(3599600)).toBe("1h");
  });
});

describe("percentages", () => {
  it("does not round a small non-zero share down to nothing or a partial one up to all", () => {
    expect(percent(0, 200)).toBe("0%");
    expect(percent(1, 1000)).toBe("<1%");
    expect(percent(999, 1000)).toBe(">99%");
    expect(percent(1000, 1000)).toBe("100%");
    expect(percent(1, 4)).toBe("25%");
  });

  it("formats a ready-made percentage the same way", () => {
    expect(formatPercent(0)).toBe("0%");
    expect(formatPercent(0.2)).toBe("<1%");
    expect(formatPercent(99.7)).toBe(">99%");
    expect(formatPercent(42.4)).toBe("42%");
    expect(formatPercent(42.44, { digits: 1 })).toBe("42.4%");
    expect(formatPercent(100)).toBe("100%");
  });
});

describe("formatAge", () => {
  const now = Date.parse("2026-06-01T00:00:00Z");
  const ago = (ms: number) => new Date(now - ms).toISOString();
  const day = 86400000;

  it("keeps compact units and stays empty when there is no timestamp", () => {
    expect(formatAge(undefined, now)).toBe("");
    expect(formatAge(ago(30 * 1000), now)).toBe("30s");
    expect(formatAge(ago(5 * 60 * 1000), now)).toBe("5m");
    expect(formatAge(ago(3 * day), now)).toBe("3d");
    expect(formatAge(ago(90 * day), now)).toBe("3mo");
    expect(formatAge("3d", now)).toBe("3d");
  });

  it("switches to years instead of counting months forever", () => {
    expect(formatAge(ago(800 * day), now)).toBe("2y");
  });
});
