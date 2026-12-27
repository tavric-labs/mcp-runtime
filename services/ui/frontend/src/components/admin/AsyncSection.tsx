import type { ReactNode } from "react";

import { ErrorState, LoadingState } from "../../ui/States";
import { adminErrorMessage, adminStatusOf } from "../../hooks/useAdminData";

type AsyncSectionProps = {
  query: { isPending: boolean; error: unknown };
  loadingLabel: string;
  errorTitle: string;
  onRetry?: () => void;
  onSignIn?: () => void;
  testId: string;
  loadingVariant?: "rows" | "cards" | "inline";
  children: ReactNode;
};

// Renders the loading / session-expired / error states for one admin query and
// only yields to `children` once the read succeeded, so a failed read can never
// be mistaken for an empty result.
export function AsyncSection({
  query,
  loadingLabel,
  errorTitle,
  onRetry,
  onSignIn,
  testId,
  loadingVariant = "rows",
  children,
}: AsyncSectionProps) {
  const status = adminStatusOf(query);

  if (status === "loading") {
    return <LoadingState label={loadingLabel} testId={`${testId}-loading`} variant={loadingVariant} />;
  }

  if (status === "unauthorized") {
    return (
      <ErrorState
        title="Your session expired."
        detail="Sign in again to reload this view."
        onRetry={onSignIn}
        retryLabel="Sign in"
        testId={`${testId}-unauthorized`}
      />
    );
  }

  if (status === "error") {
    return (
      <ErrorState
        title={errorTitle}
        detail={adminErrorMessage(query.error)}
        onRetry={onRetry}
        testId={`${testId}-error`}
      />
    );
  }

  return <>{children}</>;
}

type RefreshStatusProps = {
  // A read is in flight, whether the first load or a refresh.
  refreshing: boolean;
  // When the data on screen was last read successfully (epoch ms); 0 or
  // undefined when nothing has loaded yet.
  updatedAt?: number;
  // At least one read behind this view failed, so part of it may be stale.
  incomplete?: boolean;
  testId: string;
};

// Tells the administrator how fresh the page is and confirms that a refresh
// ran. The element stays mounted so assistive technology announces the change.
export function RefreshStatus({ refreshing, updatedAt, incomplete = false, testId }: RefreshStatusProps) {
  let content: ReactNode = "";
  if (refreshing) {
    content = <span>{updatedAt ? "Refreshing…" : "Loading…"}</span>;
  } else if (updatedAt) {
    const at = new Date(updatedAt);
    const sameDay = at.toDateString() === new Date().toDateString();
    content = (
      <span>
        Updated <time dateTime={at.toISOString()} title={at.toISOString()}>{sameDay ? at.toLocaleTimeString() : at.toLocaleString()}</time>
        {incomplete ? " · some sections could not be loaded" : ""}
      </span>
    );
  } else if (incomplete) {
    content = <span>Not loaded</span>;
  }
  return (
    <p className="refresh-status" role="status" data-testid={testId}>
      {content}
    </p>
  );
}
