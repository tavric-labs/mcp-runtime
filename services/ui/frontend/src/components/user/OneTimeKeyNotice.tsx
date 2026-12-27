import { useEffect, useRef, useState } from "react";

import { Button } from "../../ui/Button";
import { Icon } from "../../ui/Icon";

type OneTimeKeyNoticeProps = {
  name: string;
  value: string;
  onDismiss: () => void;
};

// The interactive CLI sign-in. The key itself never goes in the command: the
// CLI asks for it, or reads it from stdin.
export function cliLoginCommand(): string {
  return `mcp-runtime auth login --api-url ${window.location.origin}`;
}

// How to use a key from the CLI.
export function CliKeyHint() {
  return (
    <>
      Use it with the CLI: run <code>{cliLoginCommand()}</code> and paste
      the key when asked. In CI, save it to a file and run{" "}
      <code>{cliLoginCommand()} --token-stdin &lt; key.txt</code>.
    </>
  );
}

// The cleartext key exists only in React state for the life of this notice.
// It is never written to localStorage, sessionStorage, a cookie, the URL, or a
// query cache, so a refresh or any navigation loses it permanently - which is
// the intended contract, not a limitation.
export function OneTimeKeyNotice({ name, value, onDismiss }: OneTimeKeyNoticeProps) {
  const headingRef = useRef<HTMLHeadingElement>(null);
  const [copyState, setCopyState] = useState<"idle" | "copied" | "failed">("idle");
  // Set when someone tries to close the notice without having used Copy.
  const [closeWarning, setCloseWarning] = useState(false);

  useEffect(() => {
    // Move focus here so a keyboard or screen-reader user lands on the only
    // chance they get to copy this value.
    headingRef.current?.focus();
  }, []);

  useEffect(() => {
    // A reload or closed tab loses the key for good, so the browser asks first.
    function warn(event: BeforeUnloadEvent) {
      event.preventDefault();
    }
    window.addEventListener("beforeunload", warn);
    return () => window.removeEventListener("beforeunload", warn);
  }, []);

  async function copy() {
    try {
      if (!navigator.clipboard?.writeText) {
        throw new Error("clipboard unavailable");
      }
      await navigator.clipboard.writeText(value);
      setCopyState("copied");
      setCloseWarning(false);
    } catch {
      setCopyState("failed");
    }
  }

  function dismiss() {
    if (copyState !== "copied" && !closeWarning) {
      setCloseWarning(true);
      return;
    }
    onDismiss();
  }

  const copied = copyState === "copied";

  return (
    <section
      className="one-time-key"
      role="alertdialog"
      aria-labelledby="one-time-key-title"
      aria-describedby="one-time-key-help"
      data-testid="one-time-key"
    >
      <h3 id="one-time-key-title" ref={headingRef} tabIndex={-1} className="section-title">
        <Icon name="key" size={15} /> Copy your new API key now
      </h3>
      <p id="one-time-key-help" className="one-time-key-warning">
        <Icon name="alert" />
        <span>
          This is the only time the key for <strong>{name}</strong> is shown. Copy it, store it somewhere safe, then
          choose <strong>I have saved it</strong>. The key is not shown again; if you lose it, create a new key.
        </span>
      </p>
      <output className="one-time-key-value" data-testid="one-time-key-value" aria-label="New API key">
        {value}
      </output>
      <div className="inline-actions">
        <Button
          variant="primary"
          icon={copied ? "check" : "copy"}
          data-testid="one-time-key-copy"
          onClick={() => void copy()}
        >
          {copied ? "Copied" : "Copy key"}
        </Button>
        <Button variant="secondary" data-testid="one-time-key-dismiss" onClick={dismiss}>
          {closeWarning && !copied ? "Close without copying" : "I have saved it"}
        </Button>
        <span role="status" className={copyState === "failed" ? "copy-status fail" : "copy-status ok"}>
          {copied
            ? "Copied to the clipboard. Paste it into your secret store now."
            : copyState === "failed"
              ? "Copy failed. Select the value above and copy it manually."
              : ""}
        </span>
      </div>
      {closeWarning && !copied ? (
        <p className="one-time-key-unsaved" role="alert" data-testid="one-time-key-unsaved">
          You have not used <strong>Copy key</strong>. Once this closes, the key cannot be shown again. Copy it now,
          or choose <strong>Close without copying</strong> if you already saved it another way.
        </p>
      ) : null}
      <p className="muted" style={{ marginTop: "var(--space-3)" }}>
        <CliKeyHint />
      </p>
    </section>
  );
}
