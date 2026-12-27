import { useCallback, useEffect, useRef, useState, type FormEvent } from "react";

import { GoogleSignInButton } from "./GoogleSignInButton";
import { Button } from "../ui/Button";
import { TextField } from "../ui/Field";
import { Icon } from "../ui/Icon";
import { PageHeader } from "../ui/PageHeader";
import { readRuntimeConfig, uiPath } from "../api/config";
import type { LoginInput } from "../api/auth";

type SignInPanelProps = {
  onSubmit: (input: LoginInput) => Promise<void>;
  onCancel?: () => void;
  error: string;
  // Called when the sign-in method changes, so a stale error from the other
  // method can be cleared by the owner of `error`.
  onModeChange?: () => void;
  busy: boolean;
  description?: string;
};

type Mode = "account" | "api-key";

export function SignInPanel({ onSubmit, onCancel, error, onModeChange, busy, description }: SignInPanelProps) {
  const [mode, setMode] = useState<Mode>("account");
  const [email, setEmail] = useState("");
  const [password, setPassword] = useState("");
  const [apiKey, setApiKey] = useState("");
  const [googleError, setGoogleError] = useState("");
  const [validation, setValidation] = useState<{ email?: string; password?: string; apiKey?: string }>({});
  const formRef = useRef<HTMLFormElement>(null);
  const googleClientId = readRuntimeConfig().googleClientId;
  const platformUrl = `${window.location.origin}${uiPath("")}`;

  // GoogleSignInButton re-initialises when this identity changes, so it has to
  // be stable across renders or the GSI button is rebuilt on every keystroke.
  const handleGoogleCredential = useCallback(
    (idToken: string) => {
      setGoogleError("");
      void onSubmit({ idToken });
    },
    [onSubmit]
  );

  // Sign-in is the only task on this page: start in the first field, on
  // arrival and after choosing the other method.
  useEffect(() => {
    formRef.current?.querySelector<HTMLInputElement>("input")?.focus();
  }, [mode]);

  function switchMode(next: Mode) {
    setMode(next);
    setValidation({});
    setGoogleError("");
    if (next !== mode) onModeChange?.();
  }

  async function handleSubmit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    // Guard against a second submit while the first is still in flight.
    if (busy) {
      return;
    }

    if (mode === "api-key") {
      const key = apiKey.trim();
      if (!key) {
        setValidation({ apiKey: "Enter the console admin key." });
        return;
      }
      setValidation({});
      await onSubmit({ apiKey: key });
      return;
    }

    const next: { email?: string; password?: string } = {};
    if (!email.trim()) {
      next.email = "Enter the email address for your platform account.";
    }
    if (!password) {
      next.password = "Enter your password.";
    }
    setValidation(next);
    if (next.email || next.password) {
      return;
    }
    setGoogleError("");
    await onSubmit({ email: email.trim(), password });
  }

  return (
    <div className="signin-layout">
      <div>
        <PageHeader
          title="Sign in to MCP Runtime"
          description={description || "Sign in to see your MCP servers, control which tools agents can call, and review activity."}
        />

        <div className="signin-card">
          <fieldset className="segmented" style={{ marginBottom: "var(--space-4)" }}>
            <legend className="visually-hidden">Sign-in method</legend>
            <button
              type="button"
              className="segment"
              aria-pressed={mode === "account"}
              data-testid="signin-mode-account"
              onClick={() => switchMode("account")}
            >
              Email and password
            </button>
            <button
              type="button"
              className="segment"
              aria-pressed={mode === "api-key"}
              data-testid="signin-mode-api-key"
              onClick={() => switchMode("api-key")}
            >
              Admin console key
            </button>
          </fieldset>

          <form className="signin-form" ref={formRef} onSubmit={handleSubmit} data-testid="login-form" noValidate>
            {mode === "account" ? (
              <>
                <TextField
                  label="Email"
                  type="email"
                  autoComplete="username"
                  value={email}
                  error={validation.email}
                  data-testid="login-email"
                  onChange={(event) => {
                    setEmail(event.target.value);
                    if (validation.email) setValidation((v) => ({ ...v, email: undefined }));
                  }}
                />
                <TextField
                  label="Password"
                  type="password"
                  autoComplete="current-password"
                  value={password}
                  error={validation.password}
                  data-testid="login-password"
                  onChange={(event) => {
                    setPassword(event.target.value);
                    if (validation.password) setValidation((v) => ({ ...v, password: undefined }));
                  }}
                />
              </>
            ) : (
              <TextField
                label="Admin console key"
                type="password"
                autoComplete="off"
                spellCheck={false}
                value={apiKey}
                error={validation.apiKey}
                hint="For platform operators: the console admin key (UI_API_KEY) set at install. Keys from the API keys page are for the CLI, agents and CI and do not sign in here. The key is exchanged for a session cookie and never stored in the browser."
                data-testid="login-api-key"
                onChange={(event) => {
                  setApiKey(event.target.value);
                  if (validation.apiKey) setValidation((v) => ({ ...v, apiKey: undefined }));
                }}
              />
            )}

            {error || googleError ? (
              <p className="field-error" role="alert" data-testid="login-error">
                <Icon name="alert" size={13} />
                {error || googleError}
              </p>
            ) : null}
            {mode === "api-key" && error ? (
              <p className="signin-switch">
                <button type="button" className="link-button" data-testid="signin-switch-to-account"
                  onClick={() => switchMode("account")}>
                  Sign in with email and password instead
                </button>
              </p>
            ) : null}

            <div className="form-footer">
              {onCancel ? (
                <Button variant="ghost" onClick={onCancel} disabled={busy}>
                  Cancel
                </Button>
              ) : null}
              <Button type="submit" variant="primary" busy={busy} data-testid="login-submit">
                {busy ? "Signing in…" : "Sign in"}
              </Button>
            </div>
          </form>

          {googleClientId ? (
            <>
              <div className="signin-divider">or</div>
              <GoogleSignInButton onCredential={handleGoogleCredential} onError={setGoogleError} />
            </>
          ) : null}

          <div style={{ marginTop: "var(--space-4)" }}>
            <p className="field-hint">
              {googleClientId
                ? "No account, or forgot your password? Sign in with Google, or ask a platform administrator for help."
                : "No account, or forgot your password? Ask a platform administrator for help."}
            </p>
            <p className="field-hint" style={{ overflowWrap: "anywhere" }}>
              Same from the CLI: <code>mcp-runtime auth login --api-url {platformUrl}</code>
            </p>
          </div>
        </div>
      </div>
    </div>
  );
}
