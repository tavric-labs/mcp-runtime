import { StatusBadge } from "../../ui/Badge";
import type { GrantSummary } from "../../api/types";

// The runtime API's grant summary (pkg/access/summaries.go) also carries the
// grant's per-tool rules. They are read here as an optional field so the
// console can say what a grant permits without changing the shared API type.
export type GrantToolRule = { name: string; decision: string; required_trust?: string };
export type GrantWithRules = GrantSummary & { tool_rules?: GrantToolRule[] };

const SIDE_EFFECT_PHRASES: Record<string, string> = {
  read: "read data",
  write: "change data",
  destructive: "delete data or make changes that cannot be undone",
};

export function toolRulesOf(grant: GrantSummary): GrantToolRule[] {
  const rules = (grant as GrantWithRules).tool_rules;
  return Array.isArray(rules) ? rules.filter((rule) => rule && typeof rule.name === "string" && rule.name) : [];
}

function isDeny(rule: GrantToolRule): boolean {
  return (rule.decision || "").toLowerCase() === "deny";
}

function joinWords(words: string[]): string {
  if (words.length <= 1) return words.join("");
  return `${words.slice(0, -1).join(", ")} or ${words[words.length - 1]}`;
}

// Short wording for a table cell: which tools the grant reaches.
export function toolScopeLabel(grant: GrantSummary): string {
  const rules = toolRulesOf(grant);
  if (rules.length === 0) return "All tools within these limits";
  const denied = rules.filter(isDeny).length;
  const allowed = rules.length - denied;
  const parts = [`${allowed} allowed`];
  if (denied) parts.push(`${denied} denied`);
  return `Named tools only: ${parts.join(", ")}`;
}

// What side effects a tool call may have, in plain words.
export function sideEffectSentence(effects: string[] | undefined): string {
  const known = (effects || []).filter(Boolean);
  if (known.length === 0) return "No side effects are reported for this grant.";
  return `Tools may ${joinWords(known.map((effect) => SIDE_EFFECT_PHRASES[effect] || effect))}.`;
}

// Mirrors pkg/policy's grant selection: with no tool rules a grant reaches every
// tool inside its trust and side-effect limits; with rules it reaches only the
// tools a rule allows, and a deny rule blocks its tool outright.
export function grantPermissionLines(grant: GrantSummary): string[] {
  const rules = toolRulesOf(grant);
  const server = grant.server_ref?.name || "its server";
  const lines: string[] = [];
  lines.push(
    rules.length === 0
      ? `Every tool on ${server} that fits the limits below. No per-tool rules are set.`
      : `Only the tools named in the tool rules below. Any other tool on ${server} is not covered by this grant.`
  );
  lines.push(
    grant.max_trust
      ? `Tools that need up to ${grant.max_trust} trust. A session's consented trust can lower this, never raise it.`
      : "No maximum trust is reported, so the gateway cannot allow calls under this grant."
  );
  lines.push(sideEffectSentence(grant.allowed_side_effects));
  if (grant.mode === "monitor") {
    lines.push("Monitor mode: calls outside these limits are recorded as “would be denied” but are not blocked by this grant.");
  }
  return lines;
}

export function GrantToolRules({ grant }: { grant: GrantSummary }) {
  const rules = toolRulesOf(grant);
  if (rules.length === 0) return null;
  return (
    <ul className="access-tool-rules" aria-label="Tool rules" data-testid="grant-tool-rules">
      {rules.map((rule) => (
        <li key={rule.name}>
          <code className="wrap-anywhere">{rule.name}</code>
          <StatusBadge tone={isDeny(rule) ? "attention" : "ready"}>{isDeny(rule) ? "Denied" : "Allowed"}</StatusBadge>
          <span className="cell-detail">
            {isDeny(rule)
              ? "Blocked, even if another grant allows it"
              : rule.required_trust
                ? `Needs ${rule.required_trust} trust`
                : "Within the grant's limits"}
          </span>
        </li>
      ))}
    </ul>
  );
}
