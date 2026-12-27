import { fireEvent, render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { useState } from "react";
import { describe, expect, it, vi } from "vitest";

import { ConfirmDialog } from "./ConfirmDialog";

function Harness({ destructive = false, busy = false, onConfirm = () => {} }: { destructive?: boolean; busy?: boolean; onConfirm?: () => void }) {
  const [open, setOpen] = useState(false);
  return (
    <>
      <button type="button" onClick={() => setOpen(true)}>
        Delete server
      </button>
      <button type="button">Elsewhere</button>
      {open ? (
        <ConfirmDialog
          title="Delete server payments?"
          body="Agents lose access immediately."
          confirmLabel="Delete"
          destructive={destructive}
          busy={busy}
          onConfirm={onConfirm}
          onCancel={() => setOpen(false)}
        />
      ) : null}
    </>
  );
}

describe("modal overlay behaviour", () => {
  it("is a labelled, described modal alert dialog", async () => {
    render(<Harness />);
    await userEvent.click(screen.getByRole("button", { name: "Delete server" }));
    const dialog = screen.getByRole("alertdialog", { name: "Delete server payments?" });
    expect(dialog).toHaveAttribute("aria-modal", "true");
    expect(dialog).toHaveAccessibleDescription("Agents lose access immediately.");
  });

  it("starts on the confirm action for a routine confirmation", async () => {
    render(<Harness />);
    await userEvent.click(screen.getByRole("button", { name: "Delete server" }));
    expect(screen.getByTestId("confirm-dialog-confirm")).toHaveFocus();
  });

  it("starts on Cancel for a destructive confirmation so Enter cannot destroy by accident", async () => {
    const onConfirm = vi.fn();
    render(<Harness destructive onConfirm={onConfirm} />);
    await userEvent.click(screen.getByRole("button", { name: "Delete server" }));
    expect(screen.getByTestId("confirm-dialog-cancel")).toHaveFocus();
    await userEvent.keyboard("{Enter}");
    expect(onConfirm).not.toHaveBeenCalled();
    expect(screen.queryByRole("alertdialog")).not.toBeInTheDocument();
  });

  it("closes on Escape and returns focus to the control that opened it", async () => {
    render(<Harness />);
    const trigger = screen.getByRole("button", { name: "Delete server" });
    await userEvent.click(trigger);
    await userEvent.keyboard("{Escape}");
    expect(screen.queryByRole("alertdialog")).not.toBeInTheDocument();
    expect(trigger).toHaveFocus();
  });

  it("keeps Tab inside the dialog in both directions", async () => {
    render(<Harness />);
    await userEvent.click(screen.getByRole("button", { name: "Delete server" }));
    const cancel = screen.getByTestId("confirm-dialog-cancel");
    const confirm = screen.getByTestId("confirm-dialog-confirm");
    expect(confirm).toHaveFocus();
    await userEvent.tab();
    expect(cancel).toHaveFocus();
    await userEvent.tab({ shift: true });
    expect(confirm).toHaveFocus();
  });

  it("pulls focus back when it sits on the dialog itself or has escaped to the page", async () => {
    render(<Harness />);
    await userEvent.click(screen.getByRole("button", { name: "Delete server" }));
    const dialog = screen.getByRole("alertdialog");
    const cancel = screen.getByTestId("confirm-dialog-cancel");
    const confirm = screen.getByTestId("confirm-dialog-confirm");

    dialog.focus();
    fireEvent.keyDown(dialog, { key: "Tab", shiftKey: true });
    expect(confirm).toHaveFocus();

    dialog.focus();
    fireEvent.keyDown(dialog, { key: "Tab" });
    expect(cancel).toHaveFocus();

    const outside = screen.getByRole("button", { name: "Elsewhere" });
    outside.focus();
    fireEvent.keyDown(outside, { key: "Tab" });
    expect(cancel).toHaveFocus();
  });

  it("does not dismiss on Escape while the action is running", async () => {
    render(<Harness busy />);
    await userEvent.click(screen.getByRole("button", { name: "Delete server" }));
    await userEvent.keyboard("{Escape}");
    expect(screen.getByRole("alertdialog")).toBeInTheDocument();
  });
});
