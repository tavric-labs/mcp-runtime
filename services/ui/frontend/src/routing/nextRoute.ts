import { HOME, formatRoute, parseRoute, type Route } from "./route";

// The "next" parameter on #/signin names the in-app route to return to after
// sign-in or Cancel. It is untrusted (hand-edited links), so it is accepted
// only as a known in-app hash route and is re-serialised from the parsed
// route; anything else falls back to Servers.
const HOME_HASH = formatRoute(HOME);
const UNSAFE = /[\\\u0000-\u001f\u007f]/;

export function nextRouteHash(value: string | undefined): string {
  if (!value || !value.startsWith("#/") || value.startsWith("#//") || UNSAFE.test(value)) {
    return HOME_HASH;
  }
  try {
    const [pathPart] = value.slice(2).split("?");
    const decoded = pathPart.split("/").map((part) => decodeURIComponent(part));
    if (decoded.some((part) => UNSAFE.test(part))) {
      return HOME_HASH;
    }
    const first = decoded[0];
    const route = parseRoute(value);
    // parseRoute maps unknown workspaces to HOME; require an exact match so
    // "#/unknown" is rejected rather than treated as Servers by accident.
    if (route.workspace === "signin" || route.workspace !== first) {
      return HOME_HASH;
    }
    return formatRoute(route);
  } catch {
    return HOME_HASH;
  }
}

export function signInRoute(origin: Route): Route {
  if (origin.workspace === "signin") {
    return { ...origin };
  }
  return { workspace: "signin", section: "", params: { next: formatRoute(origin) } };
}
