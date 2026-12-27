import { expect, test, type Page } from "@playwright/test";
import { readFileSync } from "node:fs";

async function fixture(page: Page, role = "admin", empty = false) {
  const writes: string[] = [];
  await page.route("**/config.js", route => route.fulfill({ contentType: "application/javascript", body: "" }));
  await page.route("**/auth/status", route => route.fulfill({ json: { authenticated: true, principal: { role, subject: "me" } } }));
  await page.route("**/api/ui/v1/**", route => {
    const request = route.request();
    const path = new URL(request.url()).pathname.replace("/api/ui/v1", "");
    if (request.method() !== "GET") writes.push(path);
    const grant = { name: "build-read", namespace: "team-acme", server_ref: { name: "docs" }, subject: { human_id: "alice@example.test", agent_id: "agt_build", team_id: "acme" }, mode: "enforce", max_trust: "low", allowed_side_effects: ["read"], disabled: false };
    const session = { name: "build-session", namespace: "team-acme", server_ref: { name: "docs" }, subject: { human_id: "alice@example.test", agent_id: "agt_build" }, consented_trust: "low", revoked: false };
    const json = path === "/runtime/grants" ? { grants: empty ? [] : [grant, { ...grant, name: "expired", expires_at: "2020-01-01T00:00:00Z" }, { ...grant, name: "disabled", disabled: true }] } :
      path === "/runtime/sessions" ? { sessions: empty ? [] : [session, { ...session, name: "expired-session", expires_at: "2020-01-01T00:00:00Z" }] } :
      path === "/runtime/teams" ? { teams: [{ id: "acme", slug: "acme", name: "Acme", namespace: "team-acme", role: "member" }] } :
      path === "/runtime/namespaces" ? { namespaces: [{ namespace: "team-acme" }] } :
      path === "/runtime/servers" ? { servers: [] } : path === "/runtime/tools" ? { tools: [] } : {};
    return route.fulfill({ json });
  });
  return writes;
}

for (const width of [1440, 390]) for (const theme of ["dark", "light"]) {
  test(`access record hierarchy and safe actions at ${width}px in ${theme}`, async ({ page }) => {
    const writes = await fixture(page);
    await page.setViewportSize({ width, height: 900 });
    await page.goto("/#/access");
    await expect(page.getByTestId("grants-table")).toContainText("build-read");
    await page.evaluate(theme => { document.documentElement.dataset.theme = theme; }, theme);
    await page.waitForTimeout(200);
    await expect(page.getByTestId("grants-table")).toContainText("Human");
    await expect(page.getByTestId("grants-table")).toContainText("alice@example.test");
    await expect(page.locator(".access-summary > div").nth(1)).toHaveText("Inactive grants2");
    await expect(page.getByTestId("grant-toggle").first()).toBeHidden();
    await page.getByLabel("Actions for grant build-read", { exact: true }).click();
    await page.getByRole("button", { name: "Disable grant", exact: true }).click();
    await expect(page.getByTestId("access-confirm")).toContainText("build-read");
    await page.getByTestId("access-confirm-cancel").click();
    expect(writes).toEqual([]);
    await page.getByLabel("Actions for grant build-read", { exact: true }).click();
    await page.addScriptTag({ content: readFileSync(new URL("../node_modules/axe-core/axe.min.js", import.meta.url), "utf8") });
    const violations = await page.evaluate(async () => (await (window as unknown as { axe: { run: (selector: string) => Promise<{ violations: unknown[] }> } }).axe.run(".access-page")).violations);
    expect(violations).toEqual([]);
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true);
    await page.evaluate(() => {
      document.querySelectorAll(".table-region").forEach(region => { region.scrollLeft = 0; });
      window.scrollTo(0, 0);
    });
    await page.screenshot({ path: test.info().outputPath(`access-${width}-${theme}.png`), fullPage: true });
  });
}

test("empty access directories guide creation without empty table headers", async ({ page }) => {
  await fixture(page, "admin", true);
  await page.goto("/#/access");
  await expect(page.getByTestId("grants-empty")).toBeVisible();
  await expect(page.getByTestId("sessions-empty")).toBeVisible();
  await expect(page.getByTestId("grants-table")).toHaveCount(0);
  await page.getByRole("button", { name: "Create a grant", exact: true }).click();
  await expect(page.getByTestId("grant-create-form")).toBeVisible();
  await expect(page.getByTestId("grant-name")).toBeFocused();
  await expect(page.getByTestId("grant-name")).toBeInViewport();
  await page.getByTestId("grant-create-form").getByRole("button", { name: "Cancel", exact: true }).click();
  await expect(page.getByTestId("grant-create-form")).toHaveCount(0);
});

test("a member sees subjects and states without row management actions", async ({ page }) => {
  const writes = await fixture(page, "user");
  await page.goto("/#/access");
  await expect(page.getByTestId("grants-table")).toBeVisible();
  await expect(page.getByTestId("access-namespace")).toHaveValue("team-acme");
  await expect(page.getByTestId("grant-create-toggle")).toHaveCount(0);
  await expect(page.locator(".access-row-actions")).toHaveCount(0);
  expect(writes).toEqual([]);
});

test("row actions stay in view on a laptop and tables do not scroll sideways on a phone", async ({ page }) => {
  await fixture(page);
  await page.setViewportSize({ width: 1280, height: 900 });
  await page.goto("/#/access");
  const sessionActions = page.getByLabel("Actions for session build-session", { exact: true });
  await expect(page.getByTestId("sessions-table")).toContainText("build-session");
  await sessionActions.scrollIntoViewIfNeeded();
  // The sessions table is wider than its region at this width. Its Actions
  // column is pinned, so the control is inside the region without scrolling it.
  const inside = await sessionActions.evaluate(element => {
    const region = element.closest(".table-region")!;
    region.scrollLeft = 0;
    const box = element.getBoundingClientRect();
    const bounds = region.getBoundingClientRect();
    return box.left >= bounds.left && box.right <= bounds.right + 1;
  });
  expect(inside).toBe(true);
  await sessionActions.click();
  await expect(page.getByTestId("session-toggle").first()).toBeVisible();

  await page.setViewportSize({ width: 390, height: 900 });
  await page.reload();
  await expect(page.getByTestId("sessions-table")).toContainText("build-session");
  const scrolling = await page.evaluate(() => [...document.querySelectorAll(".table-region")].filter(region => region.scrollWidth > region.clientWidth + 1).length);
  expect(scrolling).toBe(0);
  // Each value carries its column name, since the header row is not shown.
  const firstCell = page.getByTestId("sessions-table").locator("tbody tr").first().locator("td").first();
  expect(await firstCell.evaluate(element => getComputedStyle(element, "::before").content)).toContain("Server");
  await expect(page.getByTestId("sessions-table").getByRole("row").nth(1)).toBeVisible();
});
