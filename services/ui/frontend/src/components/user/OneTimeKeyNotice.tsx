import { useEffect, useRef, useState } from "react";

import { Button } from "../../ui/Button";
import { Icon } from "../../ui/Icon";

type OneTimeKeyNoticeProps = {
  name: string;
  value: string;
  onDismiss: () => void;
};

// How to use a key from the CLI. The key itself never goes in the command: the
// CLI asks for it, or reads it from stdin.
export function CliKeyHint() {
  return (
    <>
      Use it with the CLI: run <code>mcp-runtime auth login --api-url {window.location.origin}</code> and paste
      the key when asked. In CI, save it to a file and run{" "}
      <code>mcp-runtime auth login --api-url {window.location.origin} --token-stdin &lt; key.txt</code>.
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

  useEffect(() => {
    // Move focus here so a keyboard or screen-reader user lands on the only
    // chance they get to copy this value.
    headingRef.current?.focus();
  }, []);

  async function copy() {
    try {
      if (!navigator.clipboard?.writeText) {
        throw new Error("clipboard unavailable");
      }
      await navigator.clipboard.writeText(value);
      setCopyState("copied");
    } catch {
      setCopyState("failed");
    }
  }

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
      <p id="one-time-key-help" className="muted" style={{ marginTop: "var(--space-2)" }}>
        This is the only time the key for <strong>{name}</strong> is shown. Copy it, then choose{" "}
        <strong>I have saved it</strong>. The key is not shown again; if you lose it, create a new key.
      </p>
      <output className="one-time-key-value" data-testid="one-time-key-value">
        {value}
      </output>
      <div className="inline-actions">
        <Button variant="primary" icon="copy" data-testid="one-time-key-copy" onClick={() => void copy()}>
          Copy
        </Button>
        <Button variant="secondary" data-testid="one-time-key-dismiss" onClick={onDismiss}>
          I have saved it
        </Button>
        <span role="status" className={copyState === "failed" ? "copy-status fail" : "copy-status ok"}>
          {copyState === "copied"
            ? "Copied to the clipboard."
            : copyState === "failed"
              ? "Copy failed. Select the value above and copy it manually."
              : ""}
        </span>
      </div>
      <p className="muted" style={{ marginTop: "var(--space-3)" }}>
        <CliKeyHint />
      </p>
    </section>
  );
}
