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
import { visibleWorkspaceTabs } from "./components/WorkspaceNavigation";
import { useHashRoute } from "./routing/useHashRoute";
import { grafanaReturnPath } from "./routing/grafanaReturn";
import { nextRouteHash, signInRoute } from "./routing/nextRoute";
import { parseRoute, type WorkspaceId } from "./routing/route";
import { login, logout, readAuthStatus, type LoginInput } from "./api/auth";
import { APIRequestError } from "./api/client";
import { isAdmin, type AuthStatus } from "./api/types";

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
    if (input && "apiKey" in input) return "That API key was not accepted.";
    if (input && "idToken" in input) return "That Google sign-in was not accepted.";
    return "That email or password was not accepted.";
  }
  if (raw.includes("too_many_requests")) {
    return "Too many sign-in attempts. Wait a moment and try again.";
  }
  if (raw.includes("missing_credentials")) {
    return "Enter an email and password, or an API key.";
  }
  return "Sign-in failed. Try again.";
}

export function App() {
  const queryClient = useQueryClient();
  const { route, navigate, setParams } = useHashRoute();
  const grafanaReturn = route.workspace === "signin" ? grafanaReturnPath(route.params.return_to) : "";
  const [auth, setAuth] = useState<AuthStatus>({ authenticated: false });
  const [authReady, setAuthReady] = useState(false);
  const [authBusy, setAuthBusy] = useState(false);
  const [loginError, setLoginError] = useState("");
  const [theme, setTheme] = useState<ThemeMode>(initialTheme);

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
      navigate({ workspace: "servers" }, { replace: true });
    }
  }, [authReady, auth.authenticated, allowedTabs, route.workspace, navigate]);

  // Second line of defence behind AdminGuard.
  useEffect(() => {
    if (authReady && auth.authenticated && route.workspace === "admin" && !isAdmin(auth)) {
      navigate({ workspace: "servers" }, { replace: true });
    }
  }, [authReady, route.workspace, auth, navigate]);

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
        description={grafanaReturn ? "Sign in with a platform administrator account to open Grafana. Grafana has a separate login after this step." : undefined}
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
      {content}
    </AppShell>
  );
}
