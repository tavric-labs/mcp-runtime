import { uiPath, docsPath } from "../api/config";
import { Component, useEffect, useRef, useState, type MouseEvent, type ReactNode } from "react";

import { visibleWorkspaceTabs, WORKSPACE_TABS, type WorkspaceId } from "./WorkspaceNavigation";
import { AccountMenu } from "./AccountMenu";
import { Button } from "../ui/Button";
import { Icon } from "../ui/Icon";
import { ErrorState } from "../ui/States";
import { ADMIN_GROUPS, ADMIN_SECTIONS, adminSection, type AdminSectionId } from "./admin/adminSections";
import { isAdmin } from "../api/types";
import type { AuthStatus } from "../api/types";

type AppShellProps = {
  auth: AuthStatus;
  authBusy: boolean;
  theme: "dark" | "light";
  onToggleTheme: () => void;
  workspace: WorkspaceId;
  onSelectWorkspace: (id: WorkspaceId) => void;
  section: string;
  onSelectAdminSection: (section: AdminSectionId) => void;
  onSignIn: () => void;
  onSignOut: () => void;
  children: ReactNode;
};

// Contains a page's render error so the sidebar and header stay usable. A new
// resetKey (another page) clears the error without remounting healthy pages.
class PageErrorBoundary extends Component<{ resetKey: string; children: ReactNode }, { failed: boolean }> {
  state = { failed: false };

  static getDerivedStateFromError() {
    return { failed: true };
  }

  componentDidUpdate(previous: { resetKey: string }) {
    if (this.state.failed && previous.resetKey !== this.props.resetKey) {
      this.setState({ failed: false });
    }
  }

  render() {
    if (!this.state.failed) return this.props.children;
    return <ErrorState title="This page could not be displayed."
      detail="Reload the page, or pick another page from the menu."
      retryLabel="Reload" onRetry={() => window.location.reload()} />;
  }
}

export function AppShell({
  auth,
  authBusy,
  theme,
  onToggleTheme,
  workspace,
  onSelectWorkspace,
  section,
  onSelectAdminSection,
  onSignIn,
  onSignOut,
  children,
}: AppShellProps) {
  const [menuOpen, setMenuOpen] = useState(false);
  const [navFilter, setNavFilter] = useState("");
  const [announcement, setAnnouncement] = useState("");
  const navFilterRef = useRef<HTMLInputElement>(null);
  const menuToggleRef = useRef<HTMLButtonElement>(null);
  const mobileNavRef = useRef<HTMLElement>(null);
  const tabs = visibleWorkspaceTabs(auth);
  const currentLabel = workspace === "admin" ? adminSection(section).label :
    WORKSPACE_TABS.find((tab) => tab.id === workspace)?.label || "Sign in";
  type NavItem = { id: string; label: string; icon: Parameters<typeof Icon>[0]["name"];
    description: string; active: boolean; select: () => void };
  const groups: { label: string; items: NavItem[] }[] = [
    { label: "Runtime", ids: ["servers", "agents", "access"] },
    { label: "Workspace", ids: ["workspace", "activity", "keys"] },
  ].map((group) => ({ label: group.label, items: tabs.filter((tab) => group.ids.includes(tab.id))
    .map((tab) => ({ ...tab, active: tab.id === workspace, select: () => onSelectWorkspace(tab.id) })) }));
  if (isAdmin(auth)) {
    const icons = { overview: "gauge", teams: "users", operations: "activity", requests: "chart" } as const;
    groups.push(...ADMIN_GROUPS.map((label) => ({ label, items: ADMIN_SECTIONS
      .filter((item) => item.group === label).map((item) => ({ ...item, id: `admin-${item.id}`,
        icon: icons[item.id], active: workspace === "admin" && adminSection(section).id === item.id,
        select: () => onSelectAdminSection(item.id) })) })));
  }
  // The filter is only offered to signed-in users, so ignore leftover text after sign-out.
  const query = auth.authenticated ? navFilter.trim().toLowerCase() : "";
  const filteredGroups = groups.map((group) => ({ ...group, items: group.items.filter((item) =>
    `${group.label} ${item.label} ${item.description}`.toLowerCase().includes(query)) })).filter((group) => group.items.length);
  const nextTheme = theme === "dark" ? "light" : "dark";
  // The compact menu is a navigation affordance, not state worth keeping: any
  // route change closes it.
  useEffect(() => {
    setMenuOpen(false);
  }, [workspace, section]);

  // Each page starts at the top. Query-only changes and the first load keep
  // their position.
  const page = `${workspace}/${section}`;
  const previousPage = useRef(page);
  useEffect(() => {
    if (previousPage.current === page) return;
    previousPage.current = page;
    if (window.scrollY > 0) window.scrollTo(0, 0);
    // A hash change is silent to a screen reader, so name the page that opened.
    setAnnouncement(`${currentLabel} page`);
  }, [page, currentLabel]);

  useEffect(() => {
    document.title = `${currentLabel} · MCP Runtime`;
  }, [currentLabel]);

  useEffect(() => {
    if (!menuOpen) return;
    let tabbing = false;
    function onKeyDown(event: KeyboardEvent) {
      tabbing = event.key === "Tab";
      if (event.key === "Escape") {
        setMenuOpen(false);
        menuToggleRef.current?.focus();
      }
    }
    function onOutsideClick(event: Event) {
      const target = event.target as Node | null;
      if (!target || mobileNavRef.current?.contains(target) || menuToggleRef.current?.contains(target)) return;
      setMenuOpen(false);
      menuToggleRef.current?.focus();
    }
    // Tabbing out of the menu must not leave it open over the page. Pointer
    // presses are handled by onOutsideClick, which also restores focus.
    function onFocusIn(event: FocusEvent) {
      const target = event.target as Node | null;
      if (!tabbing || !target || mobileNavRef.current?.contains(target) || menuToggleRef.current?.contains(target)) return;
      setMenuOpen(false);
    }
    // Move focus into the menu so keyboard and screen-reader users land in it:
    // on the current page when it is listed, otherwise on the first item.
    const nav = mobileNavRef.current;
    (nav?.querySelector<HTMLElement>('[aria-current="page"]') || nav?.querySelector<HTMLElement>("button, a[href]"))?.focus();
    document.addEventListener("keydown", onKeyDown);
    document.addEventListener("click", onOutsideClick);
    document.addEventListener("focusin", onFocusIn);
    return () => {
      document.removeEventListener("keydown", onKeyDown);
      document.removeEventListener("click", onOutsideClick);
      document.removeEventListener("focusin", onFocusIn);
    };
  }, [menuOpen]);

  // The hash is the route, so following the anchor would leave the current page.
  function skipToContent(event: MouseEvent) {
    event.preventDefault();
    const content = document.getElementById("workspace-content");
    content?.focus();
    content?.scrollIntoView?.();
  }

  function navItem(item: NavItem, compact = false) {
    const testId = item.id.startsWith("admin-") ? `admin-section-${item.id.slice(6)}` : `workspace-tab-${item.id}`;
    return <li key={item.id}>
      <button type="button" className="nav-item" aria-current={item.active ? "page" : undefined}
        title={item.description} data-testid={compact ? (item.id.startsWith("admin-") ? `mobile-${testId}` : `mobile-tab-${item.id}`) : testId}
        onClick={() => { setMenuOpen(false); item.select(); }}>
        <Icon name={item.icon} size={15} />
        {compact ? <span className="nav-item-text">{item.label}
          <small className="nav-item-desc" aria-hidden="true">{item.description}</small></span> : item.label}
      </button>
    </li>;
  }

  return (
    <div className="shell">
      <a className="skip-link" href="#workspace-content" onClick={skipToContent}>
        Skip to content
      </a>

      <aside className="sidebar" aria-label="Console sidebar">
        <div className="sidebar-brand">
          <img className={`brand-logo${theme === "dark" ? " brand-logo-dark" : ""}`}
            src={uiPath(theme === "dark" ? "/brand/mcp-runtime-logo-dark.png" : "/brand/mcp-runtime-logo.png")}
            alt="MCP Runtime" />
          <span className="console-tag">Console</span>
        </div>
        <div className="sidebar-context">
          <span className="sidebar-context-icon"><Icon name="server" size={18} /></span>
          <div><strong>MCP Runtime</strong><span>Control plane</span></div>
        </div>
        {auth.authenticated ? <label className="sidebar-filter">
          <Icon name="search" size={14} />
          <input type="search" aria-label="Filter navigation" placeholder="Filter navigation…" ref={navFilterRef}
            value={navFilter} onChange={(event) => setNavFilter(event.target.value)}
            onKeyDown={(event) => { if (event.key === "Escape" && navFilter) setNavFilter(""); }} />
        </label> : null}
        <nav className="primary-nav" aria-label="Primary">
          {filteredGroups.map((group) => <div className="sidebar-group" key={group.label}>
            <h2>{group.label}</h2>
            <ul className="primary-nav-list">{group.items.map((item) => navItem(item))}</ul>
          </div>)}
          {!filteredGroups.length ? <div className="sidebar-empty">
            <p role="status">No matching pages.</p>
            {query ? <Button variant="ghost" size="sm" onClick={() => { setNavFilter(""); navFilterRef.current?.focus(); }}>
              Clear filter</Button> : null}
          </div> : null}
        </nav>
        {!auth.authenticated ? <div className="sidebar-callout" data-testid="sidebar-signin-callout">
          <p>Sign in to see what your account can access.</p>
          <Button variant="primary" size="sm" icon="login" block onClick={onSignIn}
            data-testid="sidebar-signin-button">Sign in</Button>
        </div> : null}
        <div className="sidebar-footer">
          <a className="sidebar-docs" href={docsPath()} target="_blank"
            rel="noreferrer" aria-label="Documentation (opens in a new tab)" data-testid="docs-link">
            <Icon name="book" size={15} /> Documentation <Icon name="external" size={12} />
          </a>
        </div>
      </aside>

      <header className="topbar">
        <div className="topbar-inner">
          <span className="brand mobile-brand">
            <img
              className={`brand-logo${theme === "dark" ? " brand-logo-dark" : ""}`}
              src={uiPath(theme === "dark" ? "/brand/mcp-runtime-logo-dark.png" : "/brand/mcp-runtime-logo.png")}
              alt="MCP Runtime"
            />
          </span>

          <nav className="console-breadcrumb" aria-label="Breadcrumb">
            <ol>
              <li><Icon name="gauge" size={14} /><span>Console</span></li>
              <li><Icon name="chevronRight" size={12} /><strong aria-current="page">{currentLabel}</strong></li>
            </ol>
          </nav>

          <div className="topbar-actions">
            <span className={`session-indicator${auth.authenticated ? " is-authenticated" : ""}`}>
              <span aria-hidden="true" />{auth.authenticated ? "Signed in" : "Not signed in"}
            </span>
            <AccountMenu
              auth={auth}
              authBusy={authBusy}
              workspace={workspace}
              onSignIn={onSignIn}
              onSignOut={onSignOut}
            />

            <span className="topbar-divider" aria-hidden="true" />

            <button
              type="button"
              className="icon-btn"
              aria-label={`Switch to ${nextTheme} mode`}
              title={`Switch to ${nextTheme} mode`}
              onClick={onToggleTheme}
              data-testid="theme-toggle"
            >
              <Icon name={theme === "dark" ? "moon" : "sun"} />
            </button>

            <button
              type="button"
              ref={menuToggleRef}
              aria-label={menuOpen ? "Close navigation menu" : "Open navigation menu"}
              className="icon-btn nav-toggle"
              aria-expanded={menuOpen}
              aria-controls="mobile-nav"
              data-testid="nav-toggle"
              onClick={() => setMenuOpen((open) => !open)}
            >
              <Icon name={menuOpen ? "close" : "menu"} />
            </button>
          </div>
        </div>
      </header>

      <nav
        className={menuOpen ? "mobile-nav is-open" : "mobile-nav"}
        id="mobile-nav"
        ref={mobileNavRef}
        aria-label="Primary (compact)"
        hidden={!menuOpen}
      >
        {groups.filter((group) => group.items.length).map((group) => <div className="sidebar-group" key={group.label}>
          <h2>{group.label}</h2>
          <ul className="mobile-nav-list">{group.items.map((item) => navItem(item, true))}</ul>
        </div>)}
        {!auth.authenticated ? <div className="sidebar-callout">
          <p>Sign in to see what your account can access.</p>
          <Button variant="primary" icon="login" block onClick={() => { setMenuOpen(false); onSignIn(); }}
            data-testid="mobile-signin-button">Sign in</Button>
        </div> : null}
        <a className="sidebar-docs" href={docsPath()} target="_blank" rel="noreferrer">
          <Icon name="book" size={15} /> Documentation <Icon name="external" size={12} />
          <span className="visually-hidden"> (opens in a new tab)</span>
        </a>
      </nav>

      <p className="visually-hidden" role="status" data-testid="route-announcer">{announcement}</p>

      <main className="main" id="workspace-content" tabIndex={-1}>
        <PageErrorBoundary resetKey={page}>{children}</PageErrorBoundary>
      </main>
    </div>
  );
}
