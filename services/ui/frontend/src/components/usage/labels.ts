// Display wording shared by the request, decision and activity tables. These
// only change what is shown: sort values, filters and API payloads stay raw.

export function decisionLabel(decision: string | undefined): string {
  switch ((decision || "").toLowerCase()) {
    case "":
    case "unknown":
      return "Unknown";
    case "allow":
    case "allowed":
      return "Allowed";
    case "deny":
    case "denied":
      return "Denied";
    case "would_deny":
      return "Would be denied";
    default:
      return decision as string;
  }
}

// Reason codes come from the gateway policy evaluator (pkg/policy) and the
// gateway itself (services/mcp-gateway).
const REASONS: Record<string, string> = {
  no_matching_grant: "No grant covers this caller and server",
  tool_not_granted: "No grant includes this tool",
  tool_denied: "A grant rule blocks this tool",
  tool_not_allowed: "This tool is not allowed",
  grant_expired: "The grant has expired",
  grant_without_trust: "The grant sets no trust level",
  trust_too_low: "The trust level is too low for this tool",
  side_effect_not_allowed: "The grant does not allow this side effect",
  tool_side_effect_unknown: "The tool does not declare its side effect",
  primitive_not_granted: "No grant includes this resource or prompt",
  primitive_denied: "A grant rule blocks this resource or prompt",
  primitive_target_missing: "The request did not name a resource or prompt",
  missing_identity: "The caller was not identified",
  missing_session: "No session was sent",
  session_not_found: "The session was not found",
  session_revoked: "The session was revoked",
  session_expired: "The session has expired",
  authentication_failed: "Sign-in failed",
  credential_unavailable: "The server credential was not available",
  policy_unavailable: "The policy could not be loaded",
};

export function reasonText(code: string): string | undefined {
  return Object.prototype.hasOwnProperty.call(REASONS, code) ? REASONS[code] : undefined;
}

// Who did something: an email instead of "password:<email>", a team name
// instead of its ID. Callers keep the raw value available in a title.
export function actorLabel(raw: string, teamNames?: ReadonlyMap<string, string>): string {
  if (raw.startsWith("api_key:")) return "API key";
  const identity = raw.replace(/^(platform_jwt|password|oidc):/, "");
  return teamNames?.get(identity) || identity;
}
