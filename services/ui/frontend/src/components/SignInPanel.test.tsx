import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";

import { SignInPanel } from "./SignInPanel";

function renderPanel() {
  return render(<SignInPanel onSubmit={vi.fn()} error="" busy={false} />);
}

describe("SignInPanel", () => {
  afterEach(() => {
    delete window.MCP_PUBLIC_ROUTES;
  });

  it("shows the CLI sign-in command for this platform, including a path prefix", () => {
    window.MCP_PUBLIC_ROUTES = { prefix: "/platform" };
    renderPanel();

    expect(
      screen.getByText(`mcp-runtime auth login --api-url ${window.location.origin}/platform`)
    ).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Sign in" })).toHaveAttribute("data-testid", "login-submit");
  });

  it("says that the API key tab takes the console admin key", async () => {
    const user = userEvent.setup();
    renderPanel();

    await user.click(screen.getByTestId("signin-mode-api-key"));

    expect(screen.getByTestId("login-api-key")).toHaveAccessibleDescription(/console admin key \(UI_API_KEY\)/);
  });

  it("puts the cursor in the first field so sign-in can start without a click", async () => {
    const user = userEvent.setup();
    renderPanel();
    expect(screen.getByTestId("login-email")).toHaveFocus();

    await user.click(screen.getByTestId("signin-mode-api-key"));
    expect(screen.getByTestId("login-api-key")).toHaveFocus();
  });

  it("offers the account form beside an API key error only", async () => {
    const user = userEvent.setup();
    const view = render(<SignInPanel onSubmit={vi.fn()} error="Rejected." busy={false} />);
    expect(screen.queryByTestId("signin-switch-to-account")).not.toBeInTheDocument();

    await user.click(screen.getByTestId("signin-mode-api-key"));
    view.rerender(<SignInPanel onSubmit={vi.fn()} error="Rejected." busy={false} />);
    expect(screen.getByTestId("signin-switch-to-account")).toBeInTheDocument();
  });
});
