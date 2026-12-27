import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { App } from "./App";
import { AppProviders } from "./providers/AppProviders";

function renderApp() {
  return render(
    <AppProviders>
      <App />
    </AppProviders>
  );
}

async function openAccountSignIn(user: ReturnType<typeof userEvent.setup>) {
  await user.click(await screen.findByTestId("account-trigger"));
  await user.click(await screen.findByTestId("account-menu-signin"));
}

async function signOut(user: ReturnType<typeof userEvent.setup>) {
  await user.click(await screen.findByTestId("account-trigger"));
  await user.click(await screen.findByTestId("logout-button"));
}

type Route = { status: number; body: unknown };

function stubRoutes(routes: Record<string, Route | Route[]>) {
  const calls: Array<{ url: string; init: RequestInit }> = [];
  const pending = new Map<string, Route[]>();
  for (const [key, value] of Object.entries(routes)) {
    pending.set(key, Array.isArray(value) ? [...value] : [value]);
  }

  const fetchMock = vi.fn(async (input: RequestInfo | URL, init: RequestInit = {}) => {
    const url = String(input);
    calls.push({ url, init });
    const match = [...pending.keys()].find((key) => url.startsWith(key));
    const queue = match ? pending.get(match) : undefined;
    const route = queue && (queue.length > 1 ? queue.shift() : queue[0]);
    if (!route) {
      return { ok: false, status: 404, text: async () => "not stubbed" } as unknown as Response;
    }
    return {
      ok: route.status < 400,
      status: route.status,
      json: async () => route.body,
      text: async () => JSON.stringify(route.body),
    } as unknown as Response;
  });

  vi.stubGlobal("fetch", fetchMock);
  return { fetchMock, calls };
}

const SIGNED_OUT: Route = { status: 200, body: { authenticated: false } };
const ADMIN: Route = {
  status: 200,
  body: { authenticated: true, principal: { role: "admin", email: "admin@mcpruntime.org" } },
};
const EMPTY_CATALOG = {
  "/api/ui/v1/runtime/namespaces": { status: 200, body: { namespaces: [] } },
  "/api/ui/v1/runtime/servers": { status: 200, body: { servers: [] } },
  "/api/ui/v1/runtime/tools": { status: 200, body: { tools: [] } },
};

beforeEach(() => {
  delete window.MCP_API_BASE;
  window.localStorage.removeItem("mcp-theme");
});

afterEach(() => {
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
  window.localStorage.removeItem("mcp-theme");
});

describe("App", () => {
  it("restores My workspace deep links and keeps navigation independent of analytics", async () => {
    window.location.hash = "#/workspace";
    stubRoutes({
      "/auth/status": { status: 200, body: { authenticated: true, principal: { role: "user", subject: "me" } } },
      "/api/ui/v1/runtime/workspace/teams": { status: 200, body: { teams: [] } },
      "/api/ui/v1/runtime/workspace/servers": { status: 200, body: { servers: [], deployment_attribution: "unavailable" } },
      "/api/ui/v1/runtime/workspace/access": { status: 200, body: { grants: [], sessions: [] } },
      "/api/ui/v1/user/analytics/usage": { status: 503, body: {} },
      ...EMPTY_CATALOG,
    });
    renderApp();
    expect(await screen.findByRole("heading", { name: "My workspace", level: 1 })).toBeInTheDocument();
    expect(await screen.findByText("No team memberships yet")).toBeInTheDocument();
    const user = userEvent.setup();
    await user.click(screen.getByTestId("workspace-tab-servers"));
    expect(window.location.hash).toBe("#/servers");
    window.location.hash = "#/workspace";
    expect(await screen.findByRole("heading", { name: "My workspace", level: 1 })).toBeInTheDocument();
  });
  it("renders the signed-out shell with a sign-in action", async () => {
    const user = userEvent.setup();
    stubRoutes({ "/auth/status": SIGNED_OUT });

    renderApp();

    expect(await screen.findByTestId("catalog-signed-out")).toBeInTheDocument();
    expect(screen.getByTestId("account-trigger")).toHaveTextContent("Sign in");
    await user.click(screen.getByTestId("account-trigger"));
    expect(screen.getByTestId("account-menu-signin")).toBeInTheDocument();
    expect(
      screen.getByRole("heading", { name: "See what’s running. Govern every tool call." })
    ).toBeInTheDocument();
    expect(screen.getByRole("link", { name: /Read the platform docs/ })).toHaveAttribute(
      "href",
      "/docs"
    );
  });

  it("switches themes and persists the preference", async () => {
    const user = userEvent.setup();
    stubRoutes({ "/auth/status": SIGNED_OUT });

    renderApp();

    const toggle = await screen.findByTestId("theme-toggle");
    expect(toggle).toHaveAttribute("aria-label", "Switch to light mode");
    expect(document.documentElement.dataset.theme).toBe("dark");

    await user.click(toggle);

    expect(toggle).toHaveAttribute("aria-label", "Switch to dark mode");
    expect(document.documentElement.dataset.theme).toBe("light");
    expect(window.localStorage.getItem("mcp-theme")).toBe("light");
  });

  it("filters navigation without offering pages outside the account's access", async () => {
    const user = userEvent.setup();
    stubRoutes({
      "/auth/status": { status: 200, body: { authenticated: true, principal: { role: "user", subject: "me" } } },
      ...EMPTY_CATALOG,
    });
    renderApp();
    await screen.findByTestId("workspace-tab-access");

    const filter = screen.getByRole("searchbox", { name: "Filter navigation" });
    await user.type(filter, "platform overview");
    expect(screen.getByText("No matching pages.")).toBeInTheDocument();
    expect(screen.queryByTestId("admin-section-overview")).not.toBeInTheDocument();
    await user.clear(filter);
    expect(screen.getByTestId("workspace-tab-servers")).toBeInTheDocument();
  });

  it("closes compact navigation when reselecting the current page or pressing Escape", async () => {
    const user = userEvent.setup();
    stubRoutes({ "/auth/status": SIGNED_OUT });
    renderApp();
    await screen.findByTestId("catalog-signed-out");
    const toggle = screen.getByTestId("nav-toggle");
    await user.click(toggle);
    expect(toggle).toHaveAttribute("aria-expanded", "true");
    await user.click(screen.getByTestId("mobile-tab-servers"));
    expect(toggle).toHaveAttribute("aria-expanded", "false");
    await user.click(toggle);
    await user.keyboard("{Escape}");
    expect(toggle).toHaveAttribute("aria-expanded", "false");
    expect(toggle).toHaveFocus();
  });

  it("signs in through the UI session endpoint and loads the catalog", async () => {
    const user = userEvent.setup();
    const { fetchMock, calls } = stubRoutes({
      "/auth/status": SIGNED_OUT,
      "/auth/login": ADMIN,
      ...EMPTY_CATALOG,
    });

    renderApp();
    await openAccountSignIn(user);

    await user.type(screen.getByTestId("login-email"), "admin@mcpruntime.org");
    await user.type(screen.getByTestId("login-password"), "admin@123");
    await user.click(screen.getByTestId("login-submit"));

    const loginCall = calls.find((call) => call.url === "/auth/login");
    expect(loginCall?.init.credentials).toBe("same-origin");
    expect(new Headers(loginCall?.init.headers).get("authorization")).toBeNull();
    expect(String(loginCall?.init.body)).not.toContain("api_key");

    await waitFor(() =>
      expect(fetchMock.mock.calls.map((call) => String(call[0]))).toContain(
        "/api/ui/v1/runtime/servers"
      )
    );

    const serverListRequests = calls.filter((call) => call.url === "/api/ui/v1/runtime/servers").length;
    await user.click(await screen.findByTestId("account-trigger"));
    expect(await screen.findByText("Administrator")).toBeInTheDocument();
    expect(screen.getAllByText("admin@mcpruntime.org")).toHaveLength(2);
    expect(screen.getByTestId("logout-button")).toBeInTheDocument();
    expect(screen.queryByText("Deployed MCP servers")).not.toBeInTheDocument();
    expect(screen.queryByText("Platform jwt")).not.toBeInTheDocument();
    expect(calls.filter((call) => call.url === "/api/ui/v1/runtime/servers")).toHaveLength(serverListRequests);
  });

  it("signs in with an API key without exposing it after submit", async () => {
    const user = userEvent.setup();
    const { calls } = stubRoutes({
      "/auth/status": SIGNED_OUT,
      "/auth/login": ADMIN,
      ...EMPTY_CATALOG,
    });

    renderApp();
    await openAccountSignIn(user);
    // Account and API-key credentials are separate modes now.
    await user.click(screen.getByTestId("signin-mode-api-key"));
    await user.type(screen.getByTestId("login-api-key"), "ui-key");
    await user.click(screen.getByTestId("login-submit"));

    await user.click(await screen.findByTestId("account-trigger"));
    await screen.findByTestId("logout-button");
    const loginCall = calls.find((call) => call.url === "/auth/login");
    expect(String(loginCall?.init.body)).toBe(JSON.stringify({ api_key: "ui-key" }));
    expect(document.body.innerHTML).not.toContain("ui-key");
  });

  it("signs in with a Google credential", async () => {
    const user = userEvent.setup();
    window.MCP_GOOGLE_CLIENT_ID = "test-client-id";
    const initialize = vi.fn();
    window.google = { accounts: { id: { initialize, renderButton: vi.fn() } } };
    const { calls } = stubRoutes({
      "/auth/status": SIGNED_OUT,
      "/auth/login": ADMIN,
      ...EMPTY_CATALOG,
    });

    renderApp();
    await openAccountSignIn(user);
    await waitFor(() => expect(initialize).toHaveBeenCalledTimes(1));

    const { callback } = initialize.mock.calls[0][0];
    callback({ credential: "google-id-token" });

    await user.click(await screen.findByTestId("account-trigger"));
    await screen.findByTestId("logout-button");
    const loginCall = calls.find((call) => call.url === "/auth/login");
    expect(String(loginCall?.init.body)).toBe(JSON.stringify({ id_token: "google-id-token" }));

    delete window.google;
    delete window.MCP_GOOGLE_CLIENT_ID;
  });

  it("shows a sign-in error without leaving the form", async () => {
    const user = userEvent.setup();
    stubRoutes({
      "/auth/status": SIGNED_OUT,
      "/auth/login": { status: 401, body: { error: "unauthorized" } },
    });

    renderApp();
    await openAccountSignIn(user);
    await user.type(screen.getByTestId("login-email"), "nobody@example.com");
    await user.type(screen.getByTestId("login-password"), "wrong");
    await user.click(screen.getByTestId("login-submit"));

    expect(await screen.findByTestId("login-error")).toHaveTextContent(
      "That email or password was not accepted."
    );
    expect(screen.getByTestId("login-form")).toBeInTheDocument();
  });

  it("names the API key when the key sign-in is rejected, and clears it on a tab switch", async () => {
    const user = userEvent.setup();
    stubRoutes({
      "/auth/status": SIGNED_OUT,
      "/auth/login": { status: 401, body: { error: "unauthorized" } },
    });

    renderApp();
    await openAccountSignIn(user);
    await user.click(screen.getByTestId("signin-mode-api-key"));
    await user.type(screen.getByTestId("login-api-key"), "bad");
    await user.click(screen.getByTestId("login-submit"));
    expect(await screen.findByTestId("login-error")).toHaveTextContent("That API key was not accepted.");

    await user.click(screen.getByTestId("signin-mode-account"));
    expect(screen.queryByTestId("login-error")).not.toBeInTheDocument();
  });

  it("distinguishes a gateway failure from a server-side sign-in failure", async () => {
    const user = userEvent.setup();
    stubRoutes({
      "/auth/status": SIGNED_OUT,
      "/auth/login": { status: 502, body: { error: "bad_gateway" } },
    });

    renderApp();
    await openAccountSignIn(user);
    await user.type(screen.getByTestId("login-email"), "a@example.com");
    await user.type(screen.getByTestId("login-password"), "x");
    await user.click(screen.getByTestId("login-submit"));

    expect(await screen.findByTestId("login-error")).toHaveTextContent("Could not reach the platform");
  });

  it("does not claim the platform was unreachable for a 500", async () => {
    const user = userEvent.setup();
    stubRoutes({
      "/auth/status": SIGNED_OUT,
      "/auth/login": { status: 500, body: { error: "internal" } },
    });

    renderApp();
    await openAccountSignIn(user);
    await user.type(screen.getByTestId("login-email"), "a@example.com");
    await user.type(screen.getByTestId("login-password"), "x");
    await user.click(screen.getByTestId("login-submit"));

    const err = await screen.findByTestId("login-error");
    expect(err).toHaveTextContent("The platform had a problem signing you in.");
    expect(err).not.toHaveTextContent("Could not reach");
  });

  it("explains that API key sign-in is not enabled instead of asking to retry", async () => {
    const user = userEvent.setup();
    stubRoutes({
      "/auth/status": SIGNED_OUT,
      "/auth/login": { status: 503, body: { error: "api_key_not_configured" } },
    });

    renderApp();
    await openAccountSignIn(user);
    await user.type(screen.getByTestId("login-email"), "nobody@example.com");
    await user.type(screen.getByTestId("login-password"), "wrong");
    await user.click(screen.getByTestId("login-submit"));

    expect(await screen.findByTestId("login-error")).toHaveTextContent(
      "API key sign-in is not enabled on this installation. Use your account email and password."
    );
  });

  it("returns to the signed-out state after sign out", async () => {
    const user = userEvent.setup();
    const { calls } = stubRoutes({
      "/auth/status": ADMIN,
      "/auth/logout": { status: 200, body: { authenticated: false } },
      ...EMPTY_CATALOG,
    });

    renderApp();
    await signOut(user);

    await waitFor(() =>
      expect(screen.getByTestId("account-trigger")).toHaveTextContent("Sign in")
    );
    expect(calls.some((call) => call.url === "/auth/logout" && call.init.method === "POST")).toBe(
      true
    );
  });

  it("no longer renders the nested legacy dashboard anywhere", async () => {
    stubRoutes({ "/auth/status": ADMIN, ...EMPTY_CATALOG });

    renderApp();
    await screen.findByTestId("workspace-tab-servers");

    expect(screen.queryByTestId("workspace-tab-legacy")).not.toBeInTheDocument();
    expect(screen.queryByTitle("MCP Runtime dashboard")).not.toBeInTheDocument();
    expect(document.querySelector("iframe")).toBeNull();
  });

  it("explains a rejected key and offers the account form without revealing the key", async () => {
    const user = userEvent.setup();
    stubRoutes({
      "/auth/status": SIGNED_OUT,
      "/auth/login": { status: 401, body: { error: "unauthorized" } },
    });

    renderApp();
    await openAccountSignIn(user);
    await user.click(screen.getByTestId("signin-mode-api-key"));
    await user.type(screen.getByTestId("login-api-key"), "mcpk_personal_secret");
    await user.click(screen.getByTestId("login-submit"));

    const error = await screen.findByTestId("login-error");
    expect(error).toHaveTextContent("Keys from the API keys page are for the CLI, agents and CI");
    expect(error).toHaveTextContent("Email and password");
    expect(document.body).not.toHaveTextContent("mcpk_personal_secret");

    await user.click(screen.getByTestId("signin-switch-to-account"));
    expect(screen.getByTestId("login-email")).toHaveFocus();
    expect(screen.queryByTestId("login-error")).not.toBeInTheDocument();
  });

  it("says what to do after a rejected password without saying whether the account exists", async () => {
    const user = userEvent.setup();
    stubRoutes({
      "/auth/status": SIGNED_OUT,
      "/auth/login": { status: 401, body: { error: "unauthorized" } },
    });

    renderApp();
    await openAccountSignIn(user);
    await user.type(screen.getByTestId("login-email"), "nobody@example.com");
    await user.type(screen.getByTestId("login-password"), "wrong");
    await user.click(screen.getByTestId("login-submit"));

    const error = await screen.findByTestId("login-error");
    expect(error).toHaveTextContent("Check both and try again");
    expect(error).toHaveTextContent("ask a platform administrator");
    expect(error).not.toHaveTextContent(/no account|not found|does not exist|wrong password/i);
  });

  it("names the destination on the sign-in page for a deep link", async () => {
    const user = userEvent.setup();
    window.location.hash = "#/keys";
    stubRoutes({ "/auth/status": SIGNED_OUT, ...EMPTY_CATALOG });

    renderApp();
    await openAccountSignIn(user);

    expect(await screen.findByText(/Sign in to continue to API keys\./)).toBeInTheDocument();
  });

  it("tells a non-admin why an admin link opened Servers, without calling admin APIs", async () => {
    const user = userEvent.setup();
    window.location.hash = "#/admin/overview";
    const { calls } = stubRoutes({
      "/auth/status": { status: 200, body: { authenticated: true, principal: { role: "user", subject: "me" } } },
      ...EMPTY_CATALOG,
    });

    renderApp();

    const notice = await screen.findByTestId("route-notice");
    expect(notice).toHaveTextContent("You do not have access to Administration.");
    expect(notice).toHaveTextContent("platform administrator");
    expect(window.location.hash).toBe("#/servers");
    expect(calls.filter((call) => call.url.includes("/admin/"))).toEqual([]);

    await user.click(screen.getByRole("button", { name: "Dismiss" }));
    expect(screen.queryByTestId("route-notice")).not.toBeInTheDocument();
  });

  it("drops the no-access notice once the person moves to another page", async () => {
    const user = userEvent.setup();
    window.location.hash = "#/admin/teams";
    stubRoutes({
      "/auth/status": { status: 200, body: { authenticated: true, principal: { role: "user", subject: "me" } } },
      ...EMPTY_CATALOG,
    });

    renderApp();
    await screen.findByTestId("route-notice");
    await user.click(screen.getByTestId("workspace-tab-agents"));

    await waitFor(() => expect(screen.queryByTestId("route-notice")).not.toBeInTheDocument());
  });

  it("says when an address matches no page instead of silently showing Servers", async () => {
    const user = userEvent.setup();
    window.location.hash = "#/no-such-page";
    stubRoutes({ "/auth/status": SIGNED_OUT, ...EMPTY_CATALOG });

    renderApp();

    const notice = await screen.findByTestId("route-notice");
    expect(notice).toHaveTextContent("Page not found.");
    expect(notice).not.toHaveTextContent("no-such-page");
    expect(await screen.findByTestId("catalog-signed-out")).toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "Dismiss" }));
    expect(screen.queryByTestId("route-notice")).not.toBeInTheDocument();
    expect(window.location.hash).toBe("#/servers");
  });

  it("keeps a signed-out deep link on its route and shows its signed-out state", async () => {
    window.location.hash = "#/keys";
    stubRoutes({ "/auth/status": SIGNED_OUT, ...EMPTY_CATALOG });

    renderApp();

    expect(await screen.findByTestId("keys-signed-out")).toBeInTheDocument();
    expect(window.location.hash).toBe("#/keys");
  });

  it("still sends a signed-in user away from a workspace their role cannot open", async () => {
    window.location.hash = "#/admin";
    stubRoutes({
      "/auth/status": { status: 200, body: { authenticated: true, principal: { role: "user", subject: "me" } } },
      ...EMPTY_CATALOG,
    });

    renderApp();

    await waitFor(() => expect(window.location.hash).toBe("#/servers"));
  });

  it("returns to the originating route after signing in from a deep link", async () => {
    const user = userEvent.setup();
    window.location.hash = "#/keys";
    stubRoutes({
      "/auth/status": SIGNED_OUT,
      "/auth/login": { status: 200, body: { authenticated: true, principal: { role: "user", subject: "me" } } },
      ...EMPTY_CATALOG,
    });

    renderApp();
    await openAccountSignIn(user);
    await user.type(screen.getByTestId("login-email"), "admin@mcpruntime.org");
    await user.type(screen.getByTestId("login-password"), "admin@123");
    await user.click(screen.getByTestId("login-submit"));

    await waitFor(() => expect(window.location.hash).toBe("#/keys"));
  });

  it("returns to the originating route, with its parameters, when sign-in is cancelled", async () => {
    const user = userEvent.setup();
    window.location.hash = "#/access?team=acme";
    stubRoutes({ "/auth/status": SIGNED_OUT, ...EMPTY_CATALOG });

    renderApp();
    await openAccountSignIn(user);
    expect(window.location.hash).toContain("#/signin?next=");
    await user.click(await screen.findByRole("button", { name: "Cancel" }));

    await waitFor(() => expect(window.location.hash).toBe("#/access?team=acme"));
  });

  it("ignores a hostile next parameter and returns to Servers", async () => {
    const user = userEvent.setup();
    window.location.hash = "#/signin?next=https%3A%2F%2Fevil.example%2F";
    stubRoutes({ "/auth/status": SIGNED_OUT, "/auth/login": ADMIN, ...EMPTY_CATALOG });

    renderApp();
    await user.type(await screen.findByTestId("login-email"), "admin@mcpruntime.org");
    await user.type(screen.getByTestId("login-password"), "admin@123");
    await user.click(screen.getByTestId("login-submit"));

    await waitFor(() => expect(window.location.hash).toBe("#/servers"));
  });
});
