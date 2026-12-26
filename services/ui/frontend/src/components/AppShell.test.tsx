import { render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type { ComponentProps, ReactNode } from "react";
import { afterEach, describe, expect, it, vi } from "vitest";

import { AppProviders } from "../providers/AppProviders";
import type { AuthStatus } from "../api/types";
import { AppShell } from "./AppShell";

const USER: AuthStatus = {
  authenticated: true,
  principal: { role: "user", email: "dev@example.test", subject: "dev" },
};

function shell(props: Partial<ComponentProps<typeof AppShell>>, children: ReactNode = <p>Page body</p>) {
  return (
    <AppProviders>
      <AppShell auth={USER} authBusy={false} theme="dark" onToggleTheme={vi.fn()} workspace="servers"
        section="" onSelectWorkspace={vi.fn()} onSelectAdminSection={vi.fn()} onSignIn={vi.fn()}
        onSignOut={vi.fn()} {...props}>
        {children}
      </AppShell>
    </AppProviders>
  );
}

function Broken(): never {
  throw new Error("boom");
}

describe("AppShell", () => {
  afterEach(() => vi.restoreAllMocks());

  it("keeps navigation when a page fails to render and recovers on the next page", () => {
    vi.spyOn(console, "error").mockImplementation(() => {});
    const view = render(shell({}, <Broken />));

    expect(screen.getByRole("alert")).toHaveTextContent("This page could not be displayed.");
    expect(screen.getByRole("button", { name: "Reload" })).toBeInTheDocument();
    expect(screen.getByTestId("workspace-tab-agents")).toBeInTheDocument();
    expect(screen.getByTestId("account-trigger")).toBeInTheDocument();

    view.rerender(shell({ workspace: "agents" }));
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
    expect(screen.getByText("Page body")).toBeInTheDocument();
  });

  it("skips to the content without changing the route", async () => {
    window.location.hash = "#/agents";
    render(shell({ workspace: "agents" }));

    screen.getByRole("link", { name: "Skip to content" }).focus();
    await userEvent.setup().keyboard("{Enter}");

    expect(window.location.hash).toBe("#/agents");
    expect(document.getElementById("workspace-content")).toHaveFocus();
  });

  it("starts each new page at the top and names it in the tab title", () => {
    const scrollTo = vi.spyOn(window, "scrollTo").mockImplementation(() => {});
    vi.spyOn(window, "scrollY", "get").mockReturnValue(400);
    const view = render(shell({}));
    expect(document.title).toBe("Servers · MCP Runtime");
    expect(scrollTo).not.toHaveBeenCalled();

    view.rerender(shell({ workspace: "agents" }));
    expect(scrollTo).toHaveBeenCalledWith(0, 0);
    expect(document.title).toBe("Agents · MCP Runtime");
  });

  it("offers sign-in from the sidebar when signed out", async () => {
    const user = userEvent.setup();
    const onSignIn = vi.fn();
    render(shell({ auth: { authenticated: false }, onSignIn }));

    await user.click(screen.getByTestId("sidebar-signin-button"));
    expect(onSignIn).toHaveBeenCalledTimes(1);
  });

  it("shows page descriptions as visible text in the compact menu", async () => {
    const user = userEvent.setup();
    render(shell({}));

    await user.click(screen.getByTestId("nav-toggle"));
    expect(screen.getByTestId("mobile-tab-access").querySelector(".nav-item-desc")).not.toBeEmptyDOMElement();
  });

  it("filters pages by description as well as name", async () => {
    const user = userEvent.setup();
    render(shell({}));

    await user.type(screen.getByRole("searchbox", { name: "Filter navigation" }), "grants");

    expect(screen.getByTestId("workspace-tab-access")).toBeInTheDocument();
    expect(screen.queryByTestId("workspace-tab-servers")).not.toBeInTheDocument();
  });

  it("shows sign-in state and hides the filter when signed out", () => {
    render(shell({ auth: { authenticated: false } }));

    expect(screen.getByText("Not signed in")).toBeInTheDocument();
    expect(screen.getByTestId("account-trigger")).toHaveTextContent("Sign in");
    expect(screen.queryByRole("searchbox", { name: "Filter navigation" })).not.toBeInTheDocument();
    expect(screen.queryByText("Workspace")).not.toBeInTheDocument();
  });

  describe("compact navigation", () => {
    it("moves focus into the menu on open and returns it to the toggle on Escape", async () => {
      const user = userEvent.setup();
      render(shell({}));
      const toggle = screen.getByTestId("nav-toggle");
      await user.click(toggle);
      expect(screen.getByRole("navigation", { name: "Primary (compact)" }).contains(document.activeElement)).toBe(true);
      await user.keyboard("{Escape}");
      expect(toggle).toHaveAttribute("aria-expanded", "false");
      expect(toggle).toHaveFocus();
    });

    it("closes on a click outside the menu and returns focus to the toggle", async () => {
      const user = userEvent.setup();
      render(shell({}));
      const toggle = screen.getByTestId("nav-toggle");
      await user.click(toggle);
      expect(toggle).toHaveAttribute("aria-expanded", "true");
      await user.click(screen.getByText("Page body"));
      expect(toggle).toHaveAttribute("aria-expanded", "false");
      expect(toggle).toHaveFocus();
    });

    it("stays open for clicks inside the menu", async () => {
      const user = userEvent.setup();
      render(shell({}));
      const toggle = screen.getByTestId("nav-toggle");
      await user.click(toggle);
      await user.click(within(screen.getByRole("navigation", { name: "Primary (compact)" })).getAllByRole("heading")[0]);
      expect(toggle).toHaveAttribute("aria-expanded", "true");
    });
  });
});
