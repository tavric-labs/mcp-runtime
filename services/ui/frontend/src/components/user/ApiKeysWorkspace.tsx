import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useState } from "react";

import { ApiKeyTable } from "./ApiKeyTable";
import { CreateKeyForm } from "./CreateKeyForm";
import { OneTimeKeyNotice, cliLoginCommand } from "./OneTimeKeyNotice";
import { ConfirmDialog } from "../../ui/ConfirmDialog";
import { CopyButton } from "../../ui/CopyButton";
import { Icon } from "../../ui/Icon";
import { PageHeader } from "../../ui/PageHeader";
import { EmptyState, ErrorState, LoadingState } from "../../ui/States";
import { Button } from "../../ui/Button";
import { CSRFError, UnauthorizedError } from "../../api/client";
import { createUserAPIKey, listUserAPIKeys, revokeUserAPIKey } from "../../api/userWorkflows";
import type { AuthStatus, UserAPIKey } from "../../api/types";
import { hasUserIdentity } from "../../api/types";
import { formatTimestamp, readableError } from "../../lib/format";

export const USER_KEYS_QUERY_KEY = ["user", "api-keys"];

type ApiKeysWorkspaceProps = {
  auth: AuthStatus;
  onSignIn: () => void;
};

export function mutationErrorMessage(err: unknown, fallback = "The request failed. Try again."): string {
  if (err instanceof CSRFError) {
    return "This page is out of date. Reload it and try again.";
  }
  if (err instanceof UnauthorizedError) {
    return "Your session expired. Sign in again to continue.";
  }
  const raw = err instanceof Error ? err.message : "";
  if (raw.includes("forbidden")) {
    return "You do not have permission to do that.";
  }
  if (raw.includes("name required") || raw.includes("invalid request body")) {
    return "That name was rejected. Enter a different name.";
  }
  return readableError(err, fallback);
}

export function ApiKeysWorkspace({ auth, onSignIn }: ApiKeysWorkspaceProps) {
  const queryClient = useQueryClient();
  // Cleartext key material lives only here, and only until dismissed.
  const [oneTimeKey, setOneTimeKey] = useState<{ name: string; value: string } | null>(null);
  const [pendingRevoke, setPendingRevoke] = useState<UserAPIKey | null>(null);
  const [notice, setNotice] = useState("");
  const [revokeError, setRevokeError] = useState("");

  const enabled = hasUserIdentity(auth);

  const keysQuery = useQuery({
    queryKey: USER_KEYS_QUERY_KEY,
    queryFn: listUserAPIKeys,
    enabled,
  });

  const createMutation = useMutation({
    mutationFn: createUserAPIKey,
    onSuccess: (created, name) => {
      setNotice("");
      if (created.oneTimeKey) {
        setOneTimeKey({ name, value: created.oneTimeKey });
      }
      void queryClient.invalidateQueries({ queryKey: USER_KEYS_QUERY_KEY });
    },
  });

  const revokeMutation = useMutation({
    mutationFn: revokeUserAPIKey,
    onSuccess: (_result, id) => {
      const name = keysQuery.data?.find((item) => item.id === id)?.name;
      setPendingRevoke(null);
      setRevokeError("");
      setNotice(name ? `Key "${name}" revoked. It can no longer authenticate.` : "Key revoked.");
      void queryClient.invalidateQueries({ queryKey: USER_KEYS_QUERY_KEY });
    },
    onError: (error) => {
      setPendingRevoke(null);
      setNotice("");
      setRevokeError(mutationErrorMessage(error, "Could not revoke the key. Try again."));
    },
  });

  if (!auth.authenticated) {
    return (
      <>
        <PageHeader title="API keys" />
        <EmptyState
          icon="key"
          title="Sign in to manage your API keys."
          detail="API keys belong to your platform account. They sign in the CLI, agents and CI jobs as you."
          testId="keys-signed-out"
          action={
            <Button variant="primary" icon="login" onClick={onSignIn}>
              Sign in
            </Button>
          }
        />
      </>
    );
  }

  if (!enabled) {
    // A session without a
    // user subject (for example UI API-key login) owns no personal keys.
    return (
      <>
        <PageHeader title="API keys" />
        <EmptyState
          icon="key"
          title="This sign-in has no personal account."
          detail="The console admin key has no personal account, so it has no keys of its own. Sign out, then sign in with your email and password to create and manage API keys."
          testId="keys-no-identity"
          action={
            <Button variant="primary" icon="login" onClick={onSignIn}>
              Sign in
            </Button>
          }
        />
      </>
    );
  }

  if (keysQuery.isPending) {
    return (
      <>
        <PageHeader title="API keys" />
        <LoadingState label="Loading your API keys…" testId="keys-loading" />
      </>
    );
  }

  if (keysQuery.error instanceof UnauthorizedError) {
    return (
      <>
        <PageHeader title="API keys" />
        <ErrorState
          title="Your session expired."
          detail="Sign in again to manage your API keys."
          onRetry={onSignIn}
          retryLabel="Sign in"
          testId="keys-unauthorized"
        />
      </>
    );
  }

  if (keysQuery.error) {
    return (
      <>
        <PageHeader title="API keys" />
        <ErrorState
          title="Your API keys could not be loaded."
          detail={mutationErrorMessage(keysQuery.error, "Could not load your API keys. Try again.")}
          onRetry={() => void keysQuery.refetch()}
          testId="keys-error"
        />
      </>
    );
  }

  const keys = keysQuery.data ?? [];
  const activeCount = keys.filter((key) => !key.revoked).length;
  const createError = createMutation.error
    ? mutationErrorMessage(createMutation.error, "Could not create the key. Try again.")
    : "";

  return (
    <>
      <PageHeader
        title="API keys"
        description="API keys sign in the CLI, agents and CI jobs as you. A key has the same access as your account, so keep it in a secret store and create one per machine or job. Revoking a key takes effect immediately."
      />

      {/* Open for someone with no working key; one click away for everyone else. */}
      <details className="key-usage" data-testid="keys-usage-help" open={activeCount === 0 || undefined}>
        <summary>How to use a key</summary>
        <div className="key-usage-body">
          <p>
            A key works in the CLI, agents and CI jobs. It does not work on the console sign-in page: the{" "}
            <strong>API key</strong> option there takes the console admin key, not a personal key. Sign in to the
            console with your email and password.
          </p>
          <ol>
            <li>Create a key below and copy it when it is shown. It is shown once.</li>
            <li>
              On your machine, run this and paste the key when asked:
              <span className="key-usage-command">
                <code>{cliLoginCommand()}</code>
                <CopyButton value={cliLoginCommand()} label="Copy the sign-in command" testId="keys-cli-command-copy" />
              </span>
            </li>
            <li>
              In CI, keep the key in your secret store and pipe it in, so it never appears in the command:
              <span className="key-usage-command">
                <code>{cliLoginCommand()} --token-stdin &lt; key.txt</code>
              </span>
            </li>
          </ol>
        </div>
      </details>

      <CreateKeyForm
        onCreate={async (name) => {
          try {
            await createMutation.mutateAsync(name);
            return true;
          } catch {
            return false;
          }
        }}
        busy={createMutation.isPending}
        error={createError}
      />

      {oneTimeKey ? (
        <OneTimeKeyNotice
          name={oneTimeKey.name}
          value={oneTimeKey.value}
          onDismiss={() => setOneTimeKey(null)}
        />
      ) : null}

      {notice ? (
        <p className="notice notice-success" role="status" data-testid="keys-notice">
          <Icon name="check" />
          <span className="notice-body">{notice}</span>
        </p>
      ) : null}
      {revokeError ? (
        <p className="notice notice-danger" role="alert" data-testid="revoke-error">
          <Icon name="alert" />
          <span className="notice-body">{revokeError}</span>
        </p>
      ) : null}

      <section className="section">
        <div className="section-head">
          <h2 className="section-title" id="api-keys-title">
            Your keys
          </h2>
          <p className="section-note">
            {keys.length === 0 ? "None yet" : `${activeCount} active, ${keys.length - activeCount} revoked`}
          </p>
        </div>

        {keys.length === 0 ? (
          <EmptyState
            icon="key"
            title="No API keys yet."
            detail="Create a key above to sign in the CLI, an agent or a CI job as you. You can revoke it here at any time."
            testId="api-keys-empty"
          />
        ) : (
          <ApiKeyTable
            keys={keys}
            revokingId={revokeMutation.isPending ? (revokeMutation.variables ?? "") : ""}
            onRequestRevoke={(key) => {
              setNotice("");
              setRevokeError("");
              revokeMutation.reset();
              setPendingRevoke(key);
            }}
          />
        )}
      </section>

      {pendingRevoke ? (
        <ConfirmDialog
          title={`Revoke ${pendingRevoke.name || "this key"}?`}
          body={
            <>
              <p>
                Any CLI sign-in, agent or CI job still using this key stops working immediately and its requests
                are rejected. This cannot be undone: to restore access you create a new key and update everything
                that used the old one.
              </p>
              <p className="revoke-key-facts">
                Key <code>{pendingRevoke.prefix}…</code>
                {pendingRevoke.created_at ? <>, created {formatTimestamp(pendingRevoke.created_at)}</> : null}
              </p>
            </>
          }
          confirmLabel="Revoke key"
          destructive
          busy={revokeMutation.isPending}
          testId="revoke-confirm"
          confirmTestId="revoke-confirm-yes"
          cancelTestId="revoke-confirm-cancel"
          onCancel={() => setPendingRevoke(null)}
          onConfirm={() => {
            void revokeMutation.mutateAsync(pendingRevoke.id).catch(() => {});
          }}
        />
      ) : null}
    </>
  );
}
