// Shared formatting for timestamps, ages, durations, counts, sizes and shares.
//
// Every timestamp the platform returns is an absolute instant. The tables show
// a short local form and keep the full value available on hover and to
// assistive technology, so nobody has to guess what "2d ago" resolves to.

export function formatTimestamp(value: string | undefined): string {
  if (!value) {
    return "—";
  }
  const parsed = new Date(value);
  if (Number.isNaN(parsed.getTime())) {
    return value;
  }
  return parsed.toLocaleString();
}

export function formatAbsolute(value: string | undefined): string {
  if (!value) {
    return "Not recorded";
  }
  const parsed = new Date(value);
  if (Number.isNaN(parsed.getTime())) {
    return value;
  }
  return parsed.toISOString();
}

export type ExpiryState = "none" | "valid" | "expired" | "unparseable";

// An expiry we cannot parse is reported as unknown, never as "still valid".
export function expiryState(value: string | undefined, now = Date.now()): ExpiryState {
  const raw = (value || "").trim();
  if (!raw) {
    return "none";
  }
  const parsed = Date.parse(raw);
  if (Number.isNaN(parsed)) {
    return "unparseable";
  }
  return parsed <= now ? "expired" : "valid";
}

// One placeholder for every value the platform could not supply. It is never
// "0": a zero is a measurement, and an unknown must not look like a healthy one.
// Screens pair it with UNAVAILABLE_LABEL (or the <Unavailable> primitive) so
// the dash is announced and explained rather than left bare.
export const UNAVAILABLE = "—";
export const UNAVAILABLE_LABEL = "Not available";

type Measurement = number | null | undefined;

function measured(value: Measurement): value is number {
  return typeof value === "number" && Number.isFinite(value) && value >= 0;
}

// True for the ways an absent value reaches the screen: nothing, blank text,
// or a placeholder a formatter (or an older API build) already produced.
export function isUnavailable(value: unknown): boolean {
  if (value === undefined || value === null) return true;
  if (typeof value === "number") return !Number.isFinite(value);
  if (typeof value !== "string") return false;
  const text = value.trim().toLowerCase();
  return text === "" || text === UNAVAILABLE || text === "-" || text === "–" || text === "n/a";
}

function trimmed(value: number, digits: number): string {
  return String(Number(value.toFixed(digits)));
}

// Whole counts with locale grouping; `compact` shortens them (12.3K, 2.5M) for
// tiles and chart ticks where the exact figure is available elsewhere.
export function formatCount(value: Measurement, options: { compact?: boolean } = {}): string {
  if (!measured(value)) return UNAVAILABLE;
  if (options.compact && value >= 1000) {
    return new Intl.NumberFormat(undefined, { notation: "compact", maximumFractionDigits: 1 }).format(value);
  }
  return value.toLocaleString();
}

const BYTE_UNITS = ["B", "KiB", "MiB", "GiB", "TiB", "PiB"];

// Binary units, matching the Ki/Mi/Gi quantities Kubernetes reports.
export function formatBytes(value: Measurement): string {
  if (!measured(value)) return UNAVAILABLE;
  let amount = value;
  let unit = 0;
  while (unit < BYTE_UNITS.length - 1 && Number(amount.toFixed(1)) >= 1024) {
    amount /= 1024;
    unit += 1;
  }
  return `${unit === 0 ? Math.round(amount) : trimmed(amount, 1)} ${BYTE_UNITS[unit]}`;
}

// A length of time given in milliseconds, in the largest unit that keeps it
// readable: 850 ms, 1.2 s, 2m 5s, 1h 3m, 2d 4h.
export function formatDuration(milliseconds: Measurement): string {
  if (!measured(milliseconds)) return UNAVAILABLE;
  if (milliseconds === 0) return "0 ms";
  if (milliseconds < 1) return "<1 ms";
  if (milliseconds < 999.5) return `${Math.round(milliseconds)} ms`;
  if (milliseconds < 59950) return `${trimmed(milliseconds / 1000, 1)} s`;

  const pair = (major: number, majorUnit: string, minor: number, minorUnit: string) =>
    minor ? `${major}${majorUnit} ${minor}${minorUnit}` : `${major}${majorUnit}`;
  const seconds = Math.round(milliseconds / 1000);
  if (seconds < 3600) return pair(Math.floor(seconds / 60), "m", seconds % 60, "s");
  const minutes = Math.round(seconds / 60);
  if (minutes < 1440) return pair(Math.floor(minutes / 60), "h", minutes % 60, "m");
  const hours = Math.round(minutes / 60);
  return pair(Math.floor(hours / 24), "d", hours % 24, "h");
}

// A percentage that is already computed (0-100). A small non-zero share is
// never rounded down to "0%", nor a partial one up to "100%".
export function formatPercent(value: Measurement, options: { digits?: number } = {}): string {
  if (!measured(value)) return UNAVAILABLE;
  const digits = options.digits ?? 0;
  const rounded = Number(value.toFixed(digits));
  if (value > 0 && rounded === 0) return digits === 0 ? "<1%" : `<${1 / 10 ** digits}%`;
  if (value < 100 && rounded >= 100) return ">99%";
  return `${trimmed(value, digits)}%`;
}

export function percent(part: number, total: number): string {
  if (!total || !measured(total)) {
    return UNAVAILABLE;
  }
  return formatPercent((part / total) * 100);
}

// The runtime API reports a resource's creation time (created_at) as an absolute timestamp. Showing it
// raw makes a card read like a log line, so it becomes a compact duration with
// the exact instant still available through the title attribute.
export function formatAge(value: string | undefined, now = Date.now()): string {
  const raw = (value || "").trim();
  if (!raw) {
    return "";
  }
  const parsed = Date.parse(raw);
  if (Number.isNaN(parsed)) {
    // Already a duration such as "3d" from an older API build.
    return raw;
  }
  const seconds = Math.max(0, Math.round((now - parsed) / 1000));
  if (seconds < 60) return `${seconds}s`;
  const minutes = Math.round(seconds / 60);
  if (minutes < 60) return `${minutes}m`;
  const hours = Math.round(minutes / 60);
  if (hours < 48) return `${hours}h`;
  const days = Math.round(hours / 24);
  if (days < 60) return `${days}d`;
  if (days < 730) return `${Math.round(days / 30)}mo`;
  return `${Math.round(days / 365)}y`;
}

// Turns a failed request into a sentence a person can act on. Raw response
// bodies, HTML error pages and bare machine codes never reach the screen.
export function readableError(error: unknown, fallback: string): string {
  if (!(error instanceof Error)) return fallback;
  if (error.name === "ForbiddenError") {
    // A specific reason from the server is kept; codes and generic text are not.
    const reason = sentence(error.message, "");
    return reason.includes(" ") && reason !== "insufficient permissions"
      ? reason
      : "You do not have permission to view or change this. Ask a team owner or administrator.";
  }
  if (error.name === "UnauthorizedError") return "Your session ended. Sign in again.";
  if (error.name === "CSRFError") return "Your session security token expired. Reload the page and try again.";

  return sentence(error.message, fallback);
}

function sentence(raw: string, fallback: string): string {
  const message = raw.trim();
  if (!message || message.startsWith("<")) return fallback;
  try {
    const body: unknown = JSON.parse(message);
    if (body && typeof body === "object") {
      const { message: text, error: code } = body as { message?: unknown; error?: unknown };
      if (typeof text === "string" && text) return text;
      return typeof code === "string" && code.includes(" ") ? code : fallback;
    }
  } catch {
    // Not JSON: fall through to the plain-text checks.
  }
  return /^[a-z0-9_]+$/.test(message) ? fallback : message;
}
