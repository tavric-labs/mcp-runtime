import { useCallback, useEffect, useMemo, useState } from "react";
import { useQueryClient } from "@tanstack/react-query";

import { AppShell } from "./components/AppShell";
import { ActivityWorkspace } from "./components/user/ActivityWorkspace";
import { ApiKeysWorkspace } from "./components/user/ApiKeysWorkspace";
import { MyWorkspace } from "./components/user/MyWorkspace";
import { SignInPanel } from "./components/SignInPanel";
import { ServersWorkspace } from "./components/servers/ServersWorkspace";
import { AdminWorkspace } from "./components/admin/AdminWorkspace";
import { AgentsPanel } from "./components/admin/AgentsPanel";
import { AccessWorkspace } from "./components/access/AccessWorkspace";
import { adminSection } from "./components/admin/adminSections";
import { visibleWorkspaceTabs, WORKSPACE_TABS } from "./components/WorkspaceNavigation";
import { useHashRoute } from "./routing/useHashRoute";
import { grafanaReturnPath } from "./routing/grafanaReturn";
import { nextRouteHash, signInRoute } from "./routing/nextRoute";
import { parseRoute, type WorkspaceId } from "./routing/route";
import { login, logout, readAuthStatus, type LoginInput } from "./api/auth";
import { APIRequestError } from "./api/client";
import { isAdmin, type AuthStatus } from "./api/types";
import { Icon } from "./ui/Icon";

type ThemeMode = "dark" | "light";
const THEME_STORAGE_KEY = "mcp-theme";

function initialTheme(): ThemeMode {
  try {
    return window.localStorage.getItem(THEME_STORAGE_KEY) === "light" ? "light" : "dark";
  } catch {
    return "dark";
  }
}

function loginErrorMessage(err: unknown, input?: LoginInput): string {
  const raw = err instanceof Error ? err.message : "";
  if (raw.includes("api_key_not_configured")) {
    return "API key sign-in is not enabled on this installation. Use your account email and password.";
  }
  if (err instanceof TypeError || (err instanceof APIRequestError && [502, 503, 504].includes(err.status))) {
    return "Could not reach the platform. Check your connection and try again in a moment.";
  }
  if (err instanceof APIRequestError && err.status >= 500) {
    return "The platform had a problem signing you in. Try again in a moment.";
  }
  if (!raw || raw.includes("unauthorized") || raw.includes("401")) {
    // Say what to do next. None of these may reveal whether an account exists.
    if (input && "apiKey" in input) {
      return "That API key was not accepted. This tab takes only the console admin key set at install. Keys from the API keys page are for the CLI, agents and CI; to sign in with your own account, use Email and password.";
    }
    if (input && "idToken" in input) {
      return "That Google sign-in was not accepted. Try again, or sign in with your email and password.";
    }
    return "That email or password was not accepted. Check both and try again. If you still cannot sign in, ask a platform administrator to check your account or reset your password.";
  }
  if (raw.includes("too_many_requests")) {
    return "Too many sign-in attempts. Wait a moment and try again.";
  }
  if (raw.includes("missing_credentials")) {
    return "Enter an email and password, or an API key.";
  }
  return "Sign-in failed. Try again.";
}

function workspaceLabel(id: WorkspaceId): string {
  return WORKSPACE_TABS.find((tab) => tab.id === id)?.label || "that page";
}

export function App() {
  const queryClient = useQueryClient();
  const { route, notFound, navigate, setParams } = useHashRoute();
  const grafanaReturn = route.workspace === "signin" ? grafanaReturnPath(route.params.return_to) : "";
  const [auth, setAuth] = useState<AuthStatus>({ authenticated: false });
  const [authReady, setAuthReady] = useState(false);
  const [authBusy, setAuthBusy] = useState(false);
  const [loginError, setLoginError] = useState("");
  const [theme, setTheme] = useState<ThemeMode>(initialTheme);
  // The workspace a signed-in person was just turned away from, so the
  // fallback to Servers is explained instead of silent.
  const [deniedWorkspace, setDeniedWorkspace] = useState<WorkspaceId | "">("");

  useEffect(() => {
    document.documentElement.dataset.theme = theme;
    try {
      window.localStorage.setItem(THEME_STORAGE_KEY, theme);
    } catch {
      // The theme still applies when storage is unavailable (for example in a
      // locked-down browser profile); persistence is a progressive enhancement.
    }
  }, [theme]);

  useEffect(() => {
    let cancelled = false;
    readAuthStatus()
      .then((status) => {
        if (!cancelled) {
          setAuth(status);
        }
      })
      .catch(() => {
        if (!cancelled) {
          setAuth({ authenticated: false });
        }
      })
      .finally(() => {
        if (!cancelled) {
          setAuthReady(true);
        }
      });
    return () => {
      cancelled = true;
    };
  }, []);

  const allowedTabs = useMemo(() => visibleWorkspaceTabs(auth), [auth]);

  // A workspace that role gating no longer permits must not stay rendered, and
  // a shared deep link into one must not either. Both fall back to Servers.
  // A signed-out visitor keeps the route: each workspace renders its own
  // signed-out state with a sign-in prompt.
  useEffect(() => {
    if (!authReady || !auth.authenticated || route.workspace === "signin") {
      return;
    }
    const allowed = allowedTabs.some((tab) => tab.id === route.workspace);
    if (!allowed) {
      setDeniedWorkspace(route.workspace);
      navigate({ workspace: "servers" }, { replace: true });
    }
  }, [authReady, auth.authenticated, allowedTabs, route.workspace, navigate]);

  // Second line of defence behind AdminGuard.
  useEffect(() => {
    if (authReady && auth.authenticated && route.workspace === "admin" && !isAdmin(auth)) {
      setDeniedWorkspace("admin");
      navigate({ workspace: "servers" }, { replace: true });
    }
  }, [authReady, route.workspace, auth, navigate]);

  // The explanation belongs to the Servers page the person was sent to; it
  // goes away when they move on or the session changes.
  useEffect(() => {
    if (route.workspace !== "servers" && allowedTabs.some((tab) => tab.id === route.workspace)) {
      setDeniedWorkspace("");
    }
  }, [route.workspace, allowedTabs]);
  useEffect(() => {
    if (!auth.authenticated) {
      setDeniedWorkspace("");
    }
  }, [auth.authenticated]);

  const handleSignIn = useCallback(() => {
    setLoginError("");
    queryClient.clear();
    setAuth({ authenticated: false });
    navigate(signInRoute(route));
  }, [queryClient, navigate, route]);

  const returnToOrigin = useCallback(
    (options?: { replace?: boolean }) => {
      navigate(parseRoute(nextRouteHash(route.params.next)), options);
    },
    [navigate, route.params.next]
  );

  const handleSubmit = useCallback(
    async (input: LoginInput) => {
      setAuthBusy(true);
      setLoginError("");
      try {
        const status = await login(input);
        queryClient.clear();
        setAuth(status);
        if (grafanaReturn) {
          if (isAdmin(status)) {
            window.location.assign(grafanaReturn);
          } else {
            setLoginError("This account is not a platform administrator. Sign in with an administrator account to open Grafana.");
          }
          return;
        }
        returnToOrigin({ replace: true });
      } catch (err) {
        setLoginError(loginErrorMessage(err, input));
      } finally {
        setAuthBusy(false);
      }
    },
    [queryClient, returnToOrigin, grafanaReturn]
  );

  const handleSignOut = useCallback(async () => {
    setAuthBusy(true);
    try {
      await logout();
    } finally {
      queryClient.clear();
      setAuth({ authenticated: false });
      navigate({ workspace: "servers" }, { replace: true });
      setAuthBusy(false);
    }
  }, [queryClient, navigate]);

  const selectWorkspace = useCallback(
    (id: WorkspaceId) => {
      navigate({ workspace: id });
    },
    [navigate]
  );

  const signInDestination = parseRoute(nextRouteHash(route.params.next)).workspace;
  let signInDescription: string | undefined;
  if (grafanaReturn) {
    signInDescription = "Sign in with a platform administrator account to open Grafana. Grafana has a separate login after this step.";
  } else if (signInDestination !== "servers" && signInDestination !== "signin") {
    signInDescription = `Sign in to continue to ${workspaceLabel(signInDestination)}. You will return there after signing in.`;
  }

  let notice: { title: string; detail: string; dismiss: () => void } | null = null;
  if (authReady && notFound) {
    notice = {
      title: "Page not found.",
      detail: "That address does not match a page in this console, so Servers is shown instead. Check the link, or pick a page from the menu.",
      dismiss: () => navigate({ workspace: "servers" }, { replace: true }),
    };
  } else if (authReady && auth.authenticated && deniedWorkspace && route.workspace === "servers") {
    notice = {
      title: `You do not have access to ${workspaceLabel(deniedWorkspace)}.`,
      detail: deniedWorkspace === "admin"
        ? "Those pages are limited to platform administrators, so Servers is shown instead. Ask a platform administrator if you need access."
        : "That page is not available for the account you are signed in with, so Servers is shown instead.",
      dismiss: () => setDeniedWorkspace(""),
    };
  }

  let content;
  if (!authReady) {
    content = (
      <div className="state state-loading" role="status" aria-live="polite">
        <span className="skeleton" style={{ width: 18, height: 18, borderRadius: "50%" }} />
        <p className="state-title">Checking your sign-in…</p>
      </div>
    );
  } else if (route.workspace === "signin") {
    content = (
      <SignInPanel
        onSubmit={handleSubmit}
        onCancel={() => returnToOrigin()}
        error={loginError}
        onModeChange={() => setLoginError("")}
        busy={authBusy}
        description={signInDescription}
      />
    );
  } else if (route.workspace === "admin") {
    content = (
      <AdminWorkspace
        auth={auth}
        onSignIn={handleSignIn}
        section={adminSection(route.section).id}
      />
    );
  } else if (route.workspace === "workspace") {
    content = <MyWorkspace auth={auth} onSignIn={handleSignIn} section={route.section} team={route.params.team} />;
  } else if (route.workspace === "agents") {
    content = <AgentsPanel auth={auth} onSignIn={handleSignIn} initialTeam={route.params.team} initialAgent={route.params.agent} initialView={route.params.view} onViewChange={view => setParams({ view })} onTeamChange={(team) => setParams({ team })} onAgentChange={(agent) => setParams({ agent, view: "" })} />;
  } else if (route.workspace === "access") {
    content = <AccessWorkspace auth={auth} onSignIn={handleSignIn} params={route.params} onClearReference={() => navigate({ workspace: "access" })} />;
  } else if (route.workspace === "activity") {
    content = <ActivityWorkspace auth={auth} onSignIn={handleSignIn} />;
  } else if (route.workspace === "keys") {
    content = <ApiKeysWorkspace auth={auth} onSignIn={handleSignIn} />;
  } else {
    content = (
      <ServersWorkspace
        auth={auth}
        onSignIn={handleSignIn}
        params={route.params}
        onParamsChange={setParams}
      />
    );
  }

  return (
    <AppShell
      auth={auth}
      authBusy={authBusy}
      theme={theme}
      onToggleTheme={() => setTheme((current) => (current === "dark" ? "light" : "dark"))}
      workspace={route.workspace}
      section={route.section}
      onSelectAdminSection={(section) => navigate({ workspace: "admin", section })}
      onSelectWorkspace={selectWorkspace}
      onSignIn={handleSignIn}
      onSignOut={handleSignOut}
    >
      {notice ? (
        <div className="route-notice" role="alert" data-testid="route-notice">
          <Icon name="alert" size={16} />
          <p><strong>{notice.title}</strong> {notice.detail}</p>
          <button type="button" className="btn btn-ghost btn-sm" onClick={notice.dismiss}>Dismiss</button>
        </div>
      ) : null}
      {content}
    </AppShell>
  );
}
