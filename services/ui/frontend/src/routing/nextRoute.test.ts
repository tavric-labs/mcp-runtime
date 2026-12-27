import { describe, expect, it } from "vitest";

import { nextRouteHash, signInRoute } from "./nextRoute";
import { isKnownRouteHash, parseRoute } from "./route";

describe("sign-in next route", () => {
  it.each([
    ["#/keys", "#/keys"],
    ["#/servers?namespace=team-a&server=team-a%2Fexample", "#/servers?namespace=team-a&server=team-a%2Fexample"],
    ["#/admin/overview", "#/admin/overview"],
    ["#/workspace/team?team=acme", "#/workspace/team?team=acme"],
  ])("accepts the in-app route %s", (value, expected) => {
    expect(nextRouteHash(value)).toBe(expected);
  });

  it.each([
    undefined,
    "",
    "keys",
    "/keys",
    "https://evil.example/",
    "http://evil.example/#/keys",
    "//evil.example",
    "#//evil.example",
    "#/\\evil.example",
    "javascript:alert(1)",
    "#javascript:alert(1)",
    "#/javascript:alert(1)",
    "#/unknown",
    "#/signin",
    "#/signin?next=%23%2Fkeys",
    "#/keys\nx",
    "#/keys\u0000",
    "#/%6Beys\\x",
    "#/%",
    "data:text/html,x",
  ])("falls back to Servers for %j", (value) => {
    expect(nextRouteHash(value)).toBe("#/servers");
  });

  it("builds a sign-in route that carries the origin", () => {
    const route = signInRoute(parseRoute("#/access?team=a"));
    expect(route.workspace).toBe("signin");
    expect(nextRouteHash(route.params.next)).toBe("#/access?team=a");
  });
});

describe("known route hashes", () => {
  it("opens Servers for a malformed address instead of failing", () => {
    expect(parseRoute("#/%").workspace).toBe("servers");
  });

  it.each(["", "#", "#/", "#/servers", "#/keys?x=1", "#/admin/overview", "#/signin?next=%23%2Fkeys"])(
    "treats %j as a console page",
    (hash) => expect(isKnownRouteHash(hash)).toBe(true)
  );

  it.each(["#/nope", "#/Servers", "#servers-list", "#/%"])("treats %j as unknown", (hash) =>
    expect(isKnownRouteHash(hash)).toBe(false)
  );
});
