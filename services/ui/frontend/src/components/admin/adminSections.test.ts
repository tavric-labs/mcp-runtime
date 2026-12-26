import { describe, expect, it } from "vitest";

import { adminErrorMessage } from "../../hooks/useAdminData";
import { ADMIN_GROUPS, ADMIN_SECTIONS, adminSection } from "./adminSections";

describe("adminSection", () => {
  it("resolves a known section id", () => {
    const section = ADMIN_SECTIONS[ADMIN_SECTIONS.length - 1];
    expect(adminSection(section.id)).toBe(section);
  });

  it("sends the retired health route to Platform overview", () => {
    expect(adminSection("platform").id).toBe(ADMIN_SECTIONS[0].id);
    expect(ADMIN_SECTIONS[0].label).toBe("Platform overview");
  });
});

describe("administration navigation", () => {
  it("groups every admin page under Administration", () => {
    expect(ADMIN_GROUPS).toEqual(["Administration"]);
    expect(ADMIN_SECTIONS.map((section) => section.group)).toEqual(ADMIN_SECTIONS.map(() => "Administration"));
  });
});

describe("adminErrorMessage", () => {
  it("never shows raw JSON or HTML as error detail", () => {
    expect(adminErrorMessage(new Error('{"error":"internal"}'))).not.toContain("{");
    expect(adminErrorMessage(new Error("<html><body>Bad gateway</body></html>"))).not.toContain("<");
    expect(adminErrorMessage(undefined)).toBe("");
  });
});
