import { readFileSync } from "node:fs";
import { join } from "node:path";

import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { axe } from "vitest-axe";

import { App } from "./App";
import { AppProviders } from "./providers/AppProviders";
import { StatusBadge } from "./ui/Badge";
import { ConfirmDialog } from "./ui/ConfirmDialog";
import { DetailSheet } from "./ui/DetailSheet";
import { SelectField, TextField } from "./ui/Field";
import { MetricGrid } from "./ui/MetricCard";
import { EmptyState, ErrorState, LoadingState } from "./ui/States";

function renderApp() {
  return render(
    <AppProviders>
      <App />
    </AppProviders>
  );
}

// Colour contrast needs real layout, which jsdom does not provide; the browser
// QA pass covers it. Everything else runs here.
const AXE_OPTIONS = { rules: { "color-contrast": { enabled: false } } };

const CATALOG = {
  "/api/ui/v1/runtime/namespaces": { namespaces: [{ namespace: "mcp-servers-org" }] },
  "/api/ui/v1/runtime/servers": {
    servers: [
      {
        name: "workspace-assistant",
        namespace: "mcp-servers-org",
        ready: "1/1",
        status: "Running",
        description: "Workspace helper",
      },
    ],
  },
  "/api/ui/v1/runtime/tools": {
    tools: [
      {
        tool_name: "add",
        description: "Add two numeric values",
        server_name: "workspace-assistant",
        namespace: "mcp-servers-org",
        declared: true,
        live: true,
        drift_status: "declared",
        required_trust: "low",
        side_effect: "read",
        risk_level: "low",
      },
    ],
  },
};

function stub(authenticated: boolean) {
  vi.stubGlobal(
    "fetch",
    vi.fn(async (input: RequestInfo | URL) => {
      const url = String(input);
      if (url === "/auth/status") {
        return {
          ok: true,
          status: 200,
          json: async () => ({
            authenticated,
            principal: authenticated ? { role: "admin", email: "admin@mcpruntime.org" } : undefined,
          }),
        } as unknown as Response;
      }
      const key = Object.keys(CATALOG).find((path) => url.startsWith(path));
      return {
        ok: true,
        status: 200,
        json: async () => (key ? CATALOG[key as keyof typeof CATALOG] : {}),
      } as unknown as Response;
    })
  );
}

beforeEach(() => {
  delete window.MCP_API_BASE;
});

afterEach(() => {
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

describe("accessibility", () => {
  it("has no detectable violations while signed out", async () => {
    stub(false);
    const { container } = renderApp();
    await screen.findByTestId("catalog-signed-out");

    expect(await axe(container, AXE_OPTIONS)).toHaveNoViolations();
  });

  it("has no detectable violations on the sign-in form", async () => {
    const user = userEvent.setup();
    stub(false);
    const { container } = renderApp();
    await user.click(await screen.findByTestId("account-trigger"));
    await user.click(await screen.findByTestId("account-menu-signin"));

    expect(await axe(container, AXE_OPTIONS)).toHaveNoViolations();
  });

  it("has no detectable violations on the servers workspace", async () => {
    stub(true);
    const { container } = renderApp();
    await screen.findByTestId("server-list");

    expect(await axe(container, AXE_OPTIONS)).toHaveNoViolations();
  });

  it("has no detectable violations with a tool selected", async () => {
    const user = userEvent.setup();
    stub(true);
    const { container } = renderApp();
    await screen.findByTestId("server-list");
    await user.click(screen.getAllByTestId("tool-row-select")[0]);
    await waitFor(() => expect(screen.getByTestId("tool-detail")).toBeInTheDocument());

    expect(await axe(container, AXE_OPTIONS)).toHaveNoViolations();
  });

  it("keeps every interactive control keyboard reachable", async () => {
    const user = userEvent.setup();
    stub(true);
    renderApp();
    await screen.findByTestId("server-list");

    const search = screen.getByTestId("tool-search");
    search.focus();
    expect(search).toHaveFocus();
    await user.tab();
    expect(document.activeElement).not.toBe(search);
    expect(document.activeElement?.tagName).toBe("SELECT");
  });
});

// jsdom cannot measure rendered contrast, so the design tokens are checked
// directly: each pair below is a foreground that the shared styles really put
// on that background. Translucent tints are composited over the surface first.
type RGB = [number, number, number];

// Vitest stubs CSS imports, so the stylesheets are read from disk.
const stylesheet = (name: string) => readFileSync(join(__dirname, "styles", name), "utf8");
const tokensCss = stylesheet("tokens.css");
const baseCss = stylesheet("base.css");
const componentsCss = stylesheet("components.css");

function themeTokens(theme: "dark" | "light"): Record<string, string> {
  const block = (selector: string) => {
    const start = tokensCss.indexOf(`${selector} {`);
    return tokensCss.slice(start, tokensCss.indexOf("\n}", start));
  };
  const tokens: Record<string, string> = {};
  const sources = theme === "dark" ? [block(":root")] : [block(":root"), block(':root[data-theme="light"]')];
  for (const source of sources) {
    for (const match of source.matchAll(/(--[\w-]+):\s*([^;]+);/g)) {
      tokens[match[1]] = match[2].trim();
    }
  }
  return tokens;
}

function parseColor(value: string): { rgb: RGB; alpha: number } {
  const hex = /^#([0-9a-f]{6})$/i.exec(value);
  if (hex) {
    const n = parseInt(hex[1], 16);
    return { rgb: [(n >> 16) & 255, (n >> 8) & 255, n & 255], alpha: 1 };
  }
  const rgba = /^rgba?\(([^)]+)\)$/.exec(value);
  if (!rgba) throw new Error(`unsupported colour ${value}`);
  const parts = rgba[1].split(",").map((part) => Number(part.trim()));
  return { rgb: [parts[0], parts[1], parts[2]], alpha: parts[3] ?? 1 };
}

function over(top: { rgb: RGB; alpha: number }, bottom: RGB): RGB {
  return top.rgb.map((channel, index) => channel * top.alpha + bottom[index] * (1 - top.alpha)) as RGB;
}

function luminance(rgb: RGB): number {
  const [r, g, b] = rgb.map((channel) => {
    const v = channel / 255;
    return v <= 0.03928 ? v / 12.92 : ((v + 0.055) / 1.055) ** 2.4;
  });
  return 0.2126 * r + 0.7152 * g + 0.0722 * b;
}

function contrast(a: RGB, b: RGB): number {
  const [hi, lo] = [luminance(a), luminance(b)].sort((x, y) => y - x);
  return (hi + 0.05) / (lo + 0.05);
}

describe.each(["dark", "light"] as const)("%s theme colour contrast", (theme) => {
  const tokens = themeTokens(theme);
  const solid = (name: string) => parseColor(tokens[name]).rgb;
  const surfaces = ["--canvas", "--surface", "--surface-raised", "--surface-hover", "--surface-selected", "--surface-sunken"];

  it.each(["--text", "--text-secondary", "--text-tertiary", "--link", "--accent", "--success", "--warning", "--danger"])(
    "%s is readable on every surface (4.5:1)",
    (foreground) => {
      for (const surface of surfaces) {
        expect(contrast(solid(foreground), solid(surface)), `${foreground} on ${surface}`).toBeGreaterThanOrEqual(4.5);
      }
    }
  );

  it.each([
    ["--success", "--success-soft"],
    ["--warning", "--warning-soft"],
    ["--danger", "--danger-soft"],
    ["--accent", "--accent-soft"],
    ["--text-secondary", "--neutral-soft"],
  ])("badge text %s is readable on its %s tint over every surface (4.5:1)", (foreground, tint) => {
    for (const surface of surfaces) {
      const background = over(parseColor(tokens[tint]), solid(surface));
      expect(contrast(solid(foreground), background), `${foreground} on ${tint} over ${surface}`).toBeGreaterThanOrEqual(4.5);
    }
  });

  it("keeps text readable on filled buttons (4.5:1)", () => {
    expect(contrast(solid("--text-on-accent"), solid("--accent"))).toBeGreaterThanOrEqual(4.5);
    expect(contrast(solid("--text-on-accent"), solid("--accent-hover"))).toBeGreaterThanOrEqual(4.5);
    expect(contrast(solid("--text-on-danger"), solid("--danger"))).toBeGreaterThanOrEqual(4.5);
  });

  it("draws form-control boundaries and focus rings at 3:1 or better", () => {
    for (const surface of ["--canvas", "--surface", "--surface-raised", "--surface-hover", "--surface-sunken"]) {
      expect(contrast(solid("--border-control"), solid(surface)), `--border-control on ${surface}`).toBeGreaterThanOrEqual(3);
      expect(contrast(solid("--focus"), solid(surface)), `--focus on ${surface}`).toBeGreaterThanOrEqual(3);
    }
  });

  it("keeps selected text readable on the selection highlight (4.5:1)", () => {
    for (const surface of surfaces) {
      const background = over(parseColor(tokens["--selection"]), solid(surface));
      expect(contrast(solid("--text"), background), `selection over ${surface}`).toBeGreaterThanOrEqual(4.5);
    }
  });
});

describe("shared style contracts", () => {
  const rule = (css: string, selector: string) => {
    const start = css.indexOf(`${selector} {`);
    expect(start, `missing rule ${selector}`).toBeGreaterThanOrEqual(0);
    return css.slice(start, css.indexOf("}", start));
  };

  it("uses the 3:1 control border for inputs, selects and textareas", () => {
    expect(rule(componentsCss, ".input,\n.select,\n.textarea")).toContain("border: 1px solid var(--border-control)");
  });

  it("shows a real focus ring on form controls instead of a tint", () => {
    expect(rule(componentsCss, ".input:focus-visible,\n.select:focus-visible,\n.textarea:focus-visible")).toContain(
      "outline: 2px solid var(--focus)"
    );
  });

  it("keeps placeholder text at full token contrast in every browser", () => {
    expect(rule(componentsCss, ".input::placeholder,\n.textarea::placeholder")).toContain("opacity: 1");
  });

  it("stops animation for people who ask for reduced motion", () => {
    const reduced = baseCss.slice(baseCss.indexOf("@media (prefers-reduced-motion: reduce)"));
    expect(reduced).toContain("animation-duration: 0.01ms !important");
    expect(reduced).toContain("transition-duration: 0.01ms !important");
    expect(componentsCss).toMatch(/prefers-reduced-motion: reduce\) \{\s*\.skeleton \{\s*animation: none;/);
  });

  it("gives every status tone a shape as well as a colour", () => {
    expect(componentsCss).toContain(".badge-warning .dot");
    expect(componentsCss).toContain(".badge-danger .dot");
    expect(componentsCss).toContain(".badge-unknown .dot");
  });

  it("keeps small controls at a 44px touch target on narrow screens", () => {
    expect(componentsCss).toContain(".btn-sm { min-height: var(--hit-target); }");
    expect(componentsCss).toContain(".icon-btn-sm::after");
  });
});

describe("shared primitives", () => {
  it("have no detectable violations", async () => {
    const { container } = render(
      <main>
        <h1>Primitives</h1>
        <StatusBadge tone="ready">Ready</StatusBadge>
        <StatusBadge tone="attention">Denied</StatusBadge>
        <StatusBadge tone="unknown">Unknown</StatusBadge>
        <MetricGrid label="Totals" metrics={[{ label: "Requests", value: undefined }, { label: "Denied", value: 0 }]} />
        <TextField label="Name" hint="Lowercase letters" error="Name is required" required />
        <SelectField label="Team" options={[{ value: "a", label: "Team A" }]} />
        <EmptyState title="No servers yet" detail="Deploy one to see it here." />
        <ErrorState title="Could not load servers" onRetry={() => {}} />
        <LoadingState label="Loading servers" />
        <LoadingState label="Loading tools" variant="cards" rows={2} testId="cards-loading" />
        <DetailSheet title="payments" eyebrow="Server" onClose={() => {}}>
          <p>Details</p>
        </DetailSheet>
      </main>
    );
    expect(await axe(container, AXE_OPTIONS)).toHaveNoViolations();
  });

  it("have no detectable violations in a destructive confirmation", async () => {
    const { baseElement } = render(
      <main>
        <h1>Servers</h1>
        <ConfirmDialog
          title="Delete server payments?"
          body="Agents lose access immediately."
          confirmLabel="Delete"
          destructive
          onConfirm={() => {}}
          onCancel={() => {}}
        />
      </main>
    );
    expect(await axe(baseElement, AXE_OPTIONS)).toHaveNoViolations();
  });
});
