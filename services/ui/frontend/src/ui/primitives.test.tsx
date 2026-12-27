import { render, screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { Button } from "./Button";
import { MetricCard } from "./MetricCard";
import { ProportionList } from "./ProportionBar";
import { EmptyState, ErrorState, LoadingState } from "./States";
import { Unavailable } from "./Unavailable";

describe("loading, empty and error states", () => {
  it("are three distinct surfaces with distinct roles", () => {
    render(
      <>
        <EmptyState title="No servers yet" />
        <ErrorState title="Could not load servers" />
        <LoadingState label="Loading servers" />
        <LoadingState label="Loading tools" variant="inline" testId="inline-loading" />
      </>
    );
    const empty = screen.getByTestId("empty-state");
    const error = screen.getByTestId("error-state");
    const loading = screen.getByTestId("loading-state");
    const inline = screen.getByTestId("inline-loading");

    expect(empty).toHaveClass("state", "state-empty");
    expect(empty).not.toHaveAttribute("role");
    expect(error).toHaveClass("state", "state-error");
    expect(error).toHaveAttribute("role", "alert");
    expect(loading).toHaveAttribute("role", "status");
    expect(loading).toHaveAttribute("aria-busy", "true");
    expect(loading).toHaveTextContent("Loading servers");
    expect(inline).toHaveClass("state", "state-loading");
    expect(inline).toHaveAttribute("aria-busy", "true");
  });
});

describe("unavailable values", () => {
  it("gives the dash a spoken and hoverable meaning", () => {
    render(<Unavailable />);
    const mark = screen.getByText("—");
    expect(mark).toHaveAttribute("aria-hidden", "true");
    expect(screen.getByText("Not available")).toHaveClass("visually-hidden");
    expect(mark.parentElement).toHaveAttribute("title", "Not available");
  });

  it("accepts a specific reason", () => {
    render(<Unavailable label="No requests in this window" />);
    expect(screen.getByText("No requests in this window")).toBeInTheDocument();
  });

  it("is what a metric shows when its value is unknown, and never a zero", () => {
    render(
      <>
        <MetricCard label="Requests" value={undefined} testId="unknown" />
        <MetricCard label="Denied" value={0} testId="zero" />
      </>
    );
    expect(screen.getByTestId("unknown")).toHaveTextContent("—");
    expect(screen.getByTestId("unknown")).toHaveTextContent("Not available");
    // Browser and staging drivers read the figure itself: it must be the dash alone.
    expect(screen.getByTestId("unknown").querySelector(".metric-value")?.textContent).toBe("—");
    expect(screen.getByTestId("unknown")).not.toHaveTextContent("0");
    expect(screen.getByTestId("zero")).toHaveTextContent("0");
    expect(screen.getByTestId("zero")).not.toHaveTextContent("Not available");
  });
});

describe("Button", () => {
  it("announces a running action as busy and blocks a second submit", () => {
    render(<Button busy>Save</Button>);
    const button = screen.getByRole("button", { name: "Save" });
    expect(button).toBeDisabled();
    expect(button).toHaveAttribute("aria-busy", "true");
  });

  it("is not marked busy at rest", () => {
    render(<Button>Save</Button>);
    expect(screen.getByRole("button", { name: "Save" })).not.toHaveAttribute("aria-busy");
  });
});

describe("ProportionList", () => {
  it("draws no bar for a zero total", () => {
    render(
      <ProportionList
        label="Requests by server"
        unit="requests"
        rows={[
          { id: "a", name: "payments", value: 10 },
          { id: "b", name: "idle", value: 0 },
        ]}
      />
    );
    const idle = screen.getByRole("img", { name: "idle: 0 requests" });
    expect(idle.firstElementChild).toHaveClass("is-empty");
    const busy = screen.getByRole("img", { name: "payments: 10 requests" });
    expect(busy.firstElementChild).not.toHaveClass("is-empty");
  });
});
