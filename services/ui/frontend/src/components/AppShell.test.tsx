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

  it("exposes the breadcrumb as navigation and marks the current page", () => {
    render(shell({ workspace: "agents" }));

    const crumbs = screen.getByRole("navigation", { name: "Breadcrumb" });
    expect(within(crumbs).getByText("Agents")).toHaveAttribute("aria-current", "page");
  });

  it("announces the new page to assistive technology after navigation, not on first load", () => {
    const view = render(shell({}));
    expect(screen.getByTestId("route-announcer")).toBeEmptyDOMElement();

    view.rerender(shell({ workspace: "agents" }));
    expect(screen.getByTestId("route-announcer")).toHaveTextContent("Agents page");
  });

  it("clears the navigation filter with Escape or the clear action", async () => {
    const user = userEvent.setup();
    render(shell({}));
    const filter = screen.getByRole("searchbox", { name: "Filter navigation" });

    await user.type(filter, "zzz");
    expect(screen.getByText("No matching pages.")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Clear filter" }));
    expect(filter).toHaveValue("");
    expect(filter).toHaveFocus();
    expect(screen.getByTestId("workspace-tab-servers")).toBeInTheDocument();

    await user.type(filter, "zzz{Escape}");
    expect(filter).toHaveValue("");
  });

  it("names the theme action once, without a conflicting pressed state", () => {
    render(shell({}));
    const toggle = screen.getByTestId("theme-toggle");

    expect(toggle).toHaveAccessibleName("Switch to light mode");
    expect(toggle).not.toHaveAttribute("aria-pressed");
  });

  describe("compact navigation", () => {
    it("offers sign-in inside the menu when signed out", async () => {
      const user = userEvent.setup();
      const onSignIn = vi.fn();
      render(shell({ auth: { authenticated: false }, onSignIn }));

      await user.click(screen.getByTestId("nav-toggle"));
      await user.click(screen.getByTestId("mobile-signin-button"));

      expect(onSignIn).toHaveBeenCalledTimes(1);
      expect(screen.getByTestId("nav-toggle")).toHaveAttribute("aria-expanded", "false");
    });

    it("closes when keyboard focus leaves the menu", async () => {
      const user = userEvent.setup();
      render(shell({}));
      const toggle = screen.getByTestId("nav-toggle");
      await user.click(toggle);

      await user.tab({ shift: true });
      expect(toggle).toHaveFocus();
      expect(toggle).toHaveAttribute("aria-expanded", "true");

      await user.tab({ shift: true });
      expect(screen.getByTestId("theme-toggle")).toHaveFocus();
      expect(toggle).toHaveAttribute("aria-expanded", "false");
    });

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
