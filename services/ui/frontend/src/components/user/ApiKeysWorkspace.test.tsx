import { render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { ApiKeysWorkspace } from "./ApiKeysWorkspace";
import { AppProviders } from "../../providers/AppProviders";
import { setCSRFToken } from "../../api/client";
import type { AuthStatus } from "../../api/types";

const TENANT: AuthStatus = {
  authenticated: true,
  principal: { role: "user", subject: "user-1", email: "dev@example.com" },
};

const NO_IDENTITY: AuthStatus = {
  authenticated: true,
  principal: { role: "admin", auth_type: "ui_api_key" },
};

const KEYS = {
  keys: [
    {
      id: "uk_1",
      name: "laptop",
      prefix: "mcpu_abc",
      created_at: "2026-09-01T10:00:00Z",
      revoked: false,
    },
    {
      id: "uk_2",
      name: "old-ci",
      prefix: "mcpu_xyz",
      created_at: "2026-08-01T10:00:00Z",
      revoked: true,
      revoked_at: "2026-08-20T10:00:00Z",
    },
  ],
};

type Handler = (url: string, init: RequestInit) => { status: number; body: unknown };

function stub(handler: Handler) {
  const calls: Array<{ url: string; init: RequestInit }> = [];
  const fetchMock = vi.fn(async (input: RequestInfo | URL, init: RequestInit = {}) => {
    const url = String(input);
    calls.push({ url, init });
    const { status, body } = handler(url, init);
    return {
      ok: status < 400,
      status,
      json: async () => body,
      text: async () => JSON.stringify(body),
    } as unknown as Response;
  });
  vi.stubGlobal("fetch", fetchMock);
  return { fetchMock, calls };
}

function listOnly(): Handler {
  return () => ({ status: 200, body: KEYS });
}

function renderKeys(auth: AuthStatus = TENANT) {
  return render(
    <AppProviders>
      <ApiKeysWorkspace auth={auth} onSignIn={() => {}} />
    </AppProviders>
  );
}

beforeEach(() => {
  delete window.MCP_API_BASE;
  setCSRFToken("csrf-token-1");
});

afterEach(() => {
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
  setCSRFToken("");
});

describe("ApiKeysWorkspace", () => {
  it("prompts signed-out users to sign in and fetches nothing", () => {
    const { fetchMock } = stub(listOnly());

    render(
      <AppProviders>
        <ApiKeysWorkspace auth={{ authenticated: false }} onSignIn={() => {}} />
      </AppProviders>
    );

    expect(screen.getByTestId("keys-signed-out")).toBeInTheDocument();
    expect(fetchMock).not.toHaveBeenCalled();
  });

  it("offers a sign-in action when the session has no personal account", async () => {
    const user = userEvent.setup();
    const onSignIn = vi.fn();
    stub(listOnly());
    render(
      <AppProviders>
        <ApiKeysWorkspace auth={NO_IDENTITY} onSignIn={onSignIn} />
      </AppProviders>
    );
    await user.click(within(screen.getByTestId("keys-no-identity")).getByRole("button", { name: "Sign in" }));
    expect(onSignIn).toHaveBeenCalledOnce();
  });

  it("warns that a key carries the account's access", async () => {
    stub(listOnly());
    renderKeys();
    await screen.findByTestId("api-keys-table");
    expect(screen.getByText(/A key has the same access as your account, so keep it in a secret store and create one per machine or job\./)).toBeInTheDocument();
  });

  it("keeps the typed name when creation fails and clears it on success", async () => {
    const user = userEvent.setup();
    let fail = true;
    stub((url, init) =>
      init.method === "POST"
        ? fail
          ? { status: 403, body: { error: "forbidden" } }
          : { status: 200, body: { key: { id: "uk_3", name: "ci", prefix: "mcpu_new", revoked: false }, api_key: "mcpu_secret" } }
        : { status: 200, body: KEYS }
    );
    renderKeys();
    await screen.findByTestId("api-keys-table");
    await user.type(screen.getByTestId("create-key-name"), "ci");
    await user.click(screen.getByTestId("create-key-submit"));
    await screen.findByTestId("create-key-error");
    expect(screen.getByTestId("create-key-name")).toHaveValue("ci");
    fail = false;
    await user.click(screen.getByTestId("create-key-submit"));
    await screen.findByTestId("one-time-key");
    expect(screen.getByTestId("create-key-name")).toHaveValue("");
  });

  it("hides personal keys from a session with no user identity", () => {
    const { fetchMock } = stub(listOnly());

    renderKeys(NO_IDENTITY);

    expect(screen.getByTestId("keys-no-identity")).toBeInTheDocument();
    expect(screen.getByTestId("keys-no-identity")).toHaveTextContent("admin key has no personal account");
    expect(screen.getByTestId("keys-no-identity")).toHaveTextContent("Sign out, then sign in with your email and password");
    expect(screen.queryByTestId("create-key-form")).not.toBeInTheDocument();
    expect(fetchMock).not.toHaveBeenCalled();
  });

  it("shows a loading state and then the key table", async () => {
    stub(listOnly());

    renderKeys();
    expect(screen.getByTestId("keys-loading")).toBeInTheDocument();

    await screen.findByTestId("api-keys-table");
    expect(screen.getAllByTestId("api-key-row")).toHaveLength(2);
    expect(screen.getByTestId("api-keys-table")).toHaveTextContent("laptop");
    expect(screen.getByTestId("api-keys-table")).toHaveTextContent("Revoked");
    expect(screen.getByTestId("api-keys-table")).toHaveTextContent("Revoked on");
    expect(screen.getByTestId("api-keys-table")).toHaveTextContent("Cannot be restored");
    expect(screen.getByTestId("api-keys-table")).not.toHaveTextContent("No further action");
  });

  it("reads keys through the session proxy without credential headers", async () => {
    const { calls } = stub(listOnly());

    renderKeys();
    await screen.findByTestId("api-keys-table");

    expect(calls[0].url).toBe("/api/ui/v1/user/api-keys");
    expect(calls[0].init.credentials).toBe("same-origin");
    const headers = new Headers(calls[0].init.headers);
    expect(headers.get("authorization")).toBeNull();
    expect(headers.get("x-api-key")).toBeNull();
    // Reads must not carry the CSRF token.
    expect(headers.get("x-csrf-token")).toBeNull();
  });

  it("renders an empty state when the user has no keys", async () => {
    stub(() => ({ status: 200, body: { keys: [] } }));

    renderKeys();

    expect(await screen.findByTestId("api-keys-empty")).toBeInTheDocument();
  });

  it("renders an error state and retries", async () => {
    const user = userEvent.setup();
    let failing = true;
    stub(() =>
      failing ? { status: 500, body: { error: "boom" } } : { status: 200, body: KEYS }
    );

    renderKeys();

    const error = await screen.findByTestId("keys-error", {}, { timeout: 5000 });
    expect(error).toHaveAttribute("role", "alert");

    failing = false;
    await user.click(within(error).getByRole("button", { name: "Try again" }));
    await waitFor(() => expect(screen.getByTestId("api-keys-table")).toBeInTheDocument());
  });

  it("renders a session-expired state on 401", async () => {
    stub(() => ({ status: 401, body: { error: "unauthorized" } }));

    renderKeys();

    expect(await screen.findByTestId("keys-unauthorized")).toHaveTextContent(
      "Your session expired."
    );
  });

  it("validates the key name before sending a request", async () => {
    const user = userEvent.setup();
    const { calls } = stub(listOnly());

    renderKeys();
    await screen.findByTestId("api-keys-table");
    const before = calls.length;

    await user.click(screen.getByTestId("create-key-submit"));

    expect(screen.getByTestId("create-key-error")).toHaveTextContent(
      "Enter a name so you can recognise this key later."
    );
    expect(calls).toHaveLength(before);
  });

  it("creates a key with the CSRF header and shows it exactly once", async () => {
    const user = userEvent.setup();
    const { calls } = stub((url, init) => {
      if (init.method === "POST") {
        return {
          status: 200,
          body: { key: { id: "uk_3", name: "ci", prefix: "mcpu_new", revoked: false }, api_key: "mcpu_supersecret" },
        };
      }
      return { status: 200, body: KEYS };
    });

    renderKeys();
    await screen.findByTestId("api-keys-table");

    await user.type(screen.getByTestId("create-key-name"), "ci");
    await user.click(screen.getByTestId("create-key-submit"));

    const notice = await screen.findByTestId("one-time-key");
    expect(within(notice).getByTestId("one-time-key-value")).toHaveTextContent("mcpu_supersecret");

    const post = calls.find((call) => call.init.method === "POST");
    expect(post?.url).toBe("/api/ui/v1/user/api-keys");
    const headers = new Headers(post?.init.headers);
    expect(headers.get("x-csrf-token")).toBe("csrf-token-1");
    expect(headers.get("authorization")).toBeNull();

    // The notice says how to use the key, without putting it in the command.
    expect(notice).toHaveTextContent(`mcp-runtime auth login --api-url ${window.location.origin}`);
    expect(notice).toHaveTextContent("--token-stdin < key.txt");
    expect(notice).toHaveTextContent("I have saved it");
    expect(notice).toHaveTextContent("not shown again");
    expect(notice).not.toHaveTextContent("before you close this message");
    for (const code of notice.querySelectorAll("code")) {
      expect(code).not.toHaveTextContent("mcpu_supersecret");
    }
    expect(within(notice).getByTestId("one-time-key-copy")).toHaveClass("btn-primary");
    expect(within(notice).getByTestId("one-time-key-dismiss")).not.toHaveClass("btn-primary");

    // Closing before using Copy asks once more, because the key cannot be shown again.
    await user.click(screen.getByTestId("one-time-key-dismiss"));
    expect(screen.getByTestId("one-time-key-unsaved")).toHaveTextContent("cannot be shown again");
    expect(within(notice).getByTestId("one-time-key-value")).toHaveTextContent("mcpu_supersecret");
    expect(screen.getByTestId("one-time-key-dismiss")).toHaveTextContent("Close without copying");

    // Dismissing destroys the only copy.
    await user.click(screen.getByTestId("one-time-key-dismiss"));
    expect(screen.queryByTestId("one-time-key")).not.toBeInTheDocument();
    expect(document.body.innerHTML).not.toContain("mcpu_supersecret");
  });

  it("confirms a copy and then closes on the first acknowledgement", async () => {
    const user = userEvent.setup();
    stub((url, init) =>
      init.method === "POST"
        ? { status: 200, body: { key: { id: "uk_3", name: "ci", prefix: "mcpu_new", revoked: false }, api_key: "mcpu_supersecret" } }
        : { status: 200, body: KEYS }
    );

    renderKeys();
    await screen.findByTestId("api-keys-table");
    await user.type(screen.getByTestId("create-key-name"), "ci");
    await user.click(screen.getByTestId("create-key-submit"));

    const notice = await screen.findByTestId("one-time-key");
    expect(notice).toHaveTextContent("only time");
    await user.click(within(notice).getByRole("button", { name: "Copy key" }));
    expect(await within(notice).findByRole("button", { name: "Copied" })).toBeInTheDocument();
    expect(within(notice).getByText(/Copied to the clipboard\./)).toBeInTheDocument();
    expect(await navigator.clipboard.readText()).toBe("mcpu_supersecret");

    await user.click(screen.getByTestId("one-time-key-dismiss"));
    expect(screen.queryByTestId("one-time-key")).not.toBeInTheDocument();
  });

  it("says what a key is for and that it does not work on the console sign-in page", async () => {
    stub(listOnly());
    renderKeys();
    await screen.findByTestId("api-keys-table");

    const help = screen.getByTestId("keys-usage-help");
    expect(help).toHaveTextContent("CLI, agents and CI jobs");
    expect(help).toHaveTextContent("does not work on the console sign-in page");
    expect(help).toHaveTextContent(`mcp-runtime auth login --api-url ${window.location.origin}`);
    expect(within(help).getByRole("button", { name: "Copy the sign-in command" })).toBeInTheDocument();
    // Someone who already has an active key does not need the steps expanded.
    expect(help).not.toHaveAttribute("open");
  });

  it("opens the usage steps for someone with no keys yet", async () => {
    stub(() => ({ status: 200, body: { keys: [] } }));
    renderKeys();
    await screen.findByTestId("api-keys-empty");
    expect(screen.getByTestId("keys-usage-help")).toHaveAttribute("open");
  });

  it("does not retain one-time key material across a remount", async () => {
    const user = userEvent.setup();
    stub((url, init) =>
      init.method === "POST"
        ? { status: 200, body: { key: { id: "uk_3", name: "ci" }, api_key: "mcpu_supersecret" } }
        : { status: 200, body: KEYS }
    );

    const view = renderKeys();
    await screen.findByTestId("api-keys-table");
    await user.type(screen.getByTestId("create-key-name"), "ci");
    await user.click(screen.getByTestId("create-key-submit"));
    await screen.findByTestId("one-time-key");

    // A refresh or navigation loses the value permanently, by design.
    view.unmount();
    renderKeys();
    await screen.findByTestId("api-keys-table");

    expect(screen.queryByTestId("one-time-key")).not.toBeInTheDocument();
    expect(document.body.innerHTML).not.toContain("mcpu_supersecret");
    expect(window.localStorage.length).toBe(0);
    expect(window.sessionStorage.length).toBe(0);
  });

  it("disables the submit button while a create is in flight", async () => {
    const user = userEvent.setup();
    let release: (() => void) | undefined;
    const gate = new Promise<void>((resolve) => {
      release = resolve;
    });
    vi.stubGlobal(
      "fetch",
      vi.fn(async (input: RequestInfo | URL, init: RequestInit = {}) => {
        if (init.method === "POST") {
          await gate;
          return {
            ok: true,
            status: 200,
            json: async () => ({ key: { id: "uk_3" }, api_key: "k" }),
            text: async () => "",
          } as unknown as Response;
        }
        return {
          ok: true,
          status: 200,
          json: async () => KEYS,
          text: async () => "",
        } as unknown as Response;
      })
    );

    renderKeys();
    await screen.findByTestId("api-keys-table");
    await user.type(screen.getByTestId("create-key-name"), "ci");
    await user.click(screen.getByTestId("create-key-submit"));

    await waitFor(() =>
      expect(screen.getByTestId("create-key-submit")).toBeDisabled()
    );
    expect(screen.getByTestId("create-key-submit")).toHaveTextContent("Creating…");

    release?.();
    await waitFor(() => expect(screen.getByTestId("create-key-submit")).toBeEnabled());
  });

  it("surfaces a CSRF failure as a reload prompt", async () => {
    const user = userEvent.setup();
    stub((url, init) =>
      init.method === "POST"
        ? { status: 403, body: { error: "csrf_failed" } }
        : { status: 200, body: KEYS }
    );

    renderKeys();
    await screen.findByTestId("api-keys-table");
    await user.type(screen.getByTestId("create-key-name"), "ci");
    await user.click(screen.getByTestId("create-key-submit"));

    expect(await screen.findByTestId("create-key-error")).toHaveTextContent(
      "This page is out of date. Reload it and try again."
    );
  });

  it("surfaces a forbidden create failure", async () => {
    const user = userEvent.setup();
    stub((url, init) =>
      init.method === "POST"
        ? { status: 403, body: { error: "forbidden" } }
        : { status: 200, body: KEYS }
    );

    renderKeys();
    await screen.findByTestId("api-keys-table");
    await user.type(screen.getByTestId("create-key-name"), "ci");
    await user.click(screen.getByTestId("create-key-submit"));

    expect(await screen.findByTestId("create-key-error")).toHaveTextContent(
      "You do not have permission to do that."
    );
  });

  it("never shows a raw response body as the error message", async () => {
    stub(() => ({ status: 500, body: { error: "boom" } }));

    renderKeys();

    const error = await screen.findByTestId("keys-error", {}, { timeout: 5000 });
    expect(error).not.toHaveTextContent("{");
  });

  it("requires an explicit confirmation before revoking", async () => {
    const user = userEvent.setup();
    const { calls } = stub((url, init) =>
      init.method === "DELETE" ? { status: 200, body: {} } : { status: 200, body: KEYS }
    );

    renderKeys();
    await screen.findByTestId("api-keys-table");

    await user.click(screen.getAllByTestId("revoke-key")[0]);
    const confirm = screen.getByTestId("revoke-confirm");
    // Confirmation names the affected key.
    expect(confirm).toHaveTextContent("Revoke laptop?");
    // It says what breaks, and how to recognise the key.
    expect(confirm).toHaveTextContent("mcpu_abc…");
    expect(confirm).toHaveTextContent("CLI sign-in, agent or CI job");
    expect(confirm).toHaveTextContent("cannot be undone");
    expect(screen.getByRole("button", { name: "Revoke laptop", hidden: true })).toBeInTheDocument();
    expect(calls.some((call) => call.init.method === "DELETE")).toBe(false);

    await user.click(screen.getByTestId("revoke-confirm-cancel"));
    expect(screen.queryByTestId("revoke-confirm")).not.toBeInTheDocument();
    expect(calls.some((call) => call.init.method === "DELETE")).toBe(false);

    await user.click(screen.getAllByTestId("revoke-key")[0]);
    await user.click(screen.getByTestId("revoke-confirm-yes"));

    await waitFor(() => {
      const del = calls.find((call) => call.init.method === "DELETE");
      expect(del?.url).toBe("/api/ui/v1/user/api-keys/uk_1");
      expect(new Headers(del?.init.headers).get("x-csrf-token")).toBe("csrf-token-1");
    });
  });

  it("surfaces a revoke failure without losing the table", async () => {
    const user = userEvent.setup();
    stub((url, init) =>
      init.method === "DELETE"
        ? { status: 500, body: { error: "upstream_error" } }
        : { status: 200, body: KEYS }
    );

    renderKeys();
    await screen.findByTestId("api-keys-table");
    await user.click(screen.getAllByTestId("revoke-key")[0]);
    await user.click(screen.getByTestId("revoke-confirm-yes"));

    expect(await screen.findByTestId("revoke-error")).toBeInTheDocument();
    expect(screen.getByTestId("api-keys-table")).toBeInTheDocument();
  });

  it("revoked keys expose no revoke action", async () => {
    stub(listOnly());

    renderKeys();
    await screen.findByTestId("api-keys-table");

    // Two keys, one already revoked, so only one revoke button.
    expect(screen.getAllByTestId("revoke-key")).toHaveLength(1);
  });
});
