import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";

import { AppProviders } from "../providers/AppProviders";
import type { AuthStatus } from "../api/types";
import { AccountMenu } from "./AccountMenu";

const ADMIN: AuthStatus = {
  authenticated: true,
  principal: { role: "admin", email: "admin@example.test", auth_type: "platform_jwt" },
};

describe("AccountMenu", () => {
  afterEach(() => vi.unstubAllGlobals());

  it("keeps the account popover focused on identity and does not fetch the server catalog", async () => {
    const user = userEvent.setup();
    const fetchMock = vi.fn();
    vi.stubGlobal("fetch", fetchMock);

    render(
      <AppProviders>
        <AccountMenu
          auth={ADMIN}
          authBusy={false}
          workspace="servers"
          onSignIn={vi.fn()}
          onSignOut={vi.fn()}
        />
      </AppProviders>
    );

    expect(screen.getByTestId("account-trigger")).toHaveAccessibleName("Account: admin@example.test");
    await user.click(screen.getByTestId("account-trigger"));

    expect(screen.getAllByText("admin@example.test")).toHaveLength(2);
    expect(screen.getByText("Administrator")).toBeInTheDocument();
    expect(screen.getByTestId("logout-button")).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "My workspace" })).toHaveAttribute("href", "#/workspace");
    expect(screen.queryByText("Deployed MCP servers")).not.toBeInTheDocument();
    expect(screen.queryByText("Platform jwt")).not.toBeInTheDocument();
    expect(fetchMock).not.toHaveBeenCalled();
  });

  it("names the signed-out trigger by what it shows, and closes when focus moves on", async () => {
    const user = userEvent.setup();
    render(
      <AppProviders>
        <AccountMenu auth={{ authenticated: false }} authBusy={false} workspace="servers" onSignIn={vi.fn()} onSignOut={vi.fn()} />
        <button type="button">Elsewhere</button>
      </AppProviders>
    );
    const trigger = screen.getByTestId("account-trigger");
    expect(trigger).toHaveAccessibleName("Sign in");
    expect(trigger).toHaveClass("is-signed-out");

    await user.click(trigger);
    expect(trigger).toHaveAttribute("aria-expanded", "true");
    await user.tab();
    expect(screen.getByTestId("account-menu-signin")).toHaveFocus();
    expect(trigger).toHaveAttribute("aria-expanded", "true");
    await user.tab();
    expect(screen.getByRole("button", { name: "Elsewhere" })).toHaveFocus();
    expect(trigger).toHaveAttribute("aria-expanded", "false");
  });
});
