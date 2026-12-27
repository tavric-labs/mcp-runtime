"""Offline guards for the api_platform_* flow modules.

The flow itself needs a cluster. These tests prove that the section modules
import without side effects and that the entry point runs every section, in
order, against an in-memory platform that answers the requests the flow sends.
"""
import ast
import base64
import contextlib
import io
import json
import os
from pathlib import Path
import re
import subprocess
import sys
import unittest
import urllib.parse

E2E_DIR = Path(__file__).resolve().parent
ENTRY = "api_platform_flows"
SECTION_ORDER = ("auth", "teams", "registry", "runtime", "admin", "teardown")
ADMIN_EMAIL = "admin@fake.invalid"
ADMIN_PASSWORD = "fake-admin-password"
ADMIN_API_KEY = "fake-admin-key"


def flow_modules():
    return sorted(
        p.stem
        for p in E2E_DIR.glob("api_platform_*.py")
        if not p.name.endswith("_test.py")
    )


class FakePlatform:
    """In-memory stand-in for the platform API routes the flow calls.

    ``runtime_team=False`` makes the org server namespace report no owning
    team, which takes the flow's branch that skips the directory agent.
    """

    def __init__(self, *, runtime_team=True):
        self.runtime_team = runtime_team
        self.calls = []
        self.users = {ADMIN_EMAIL: {"id": "user-admin", "password": ADMIN_PASSWORD, "role": "admin"}}
        self.tokens = {}
        self.api_keys = {}
        self.credentials = {}
        self.teams = {}
        self.counter = 0

    def next_id(self, kind):
        self.counter += 1
        return f"{kind}-{self.counter}"

    # The signature of api_platform_http.request.
    def request(self, url, *, method="GET", headers=None, body=None):
        headers = dict(headers or {})
        if body is not None:
            headers.setdefault("content-type", "application/json")
        parts = urllib.parse.urlsplit(url)
        status, payload = self.handle(method, parts.path, parts.query, headers, body)
        return status, {}, "" if payload is None else json.dumps(payload)

    def principal(self, headers):
        headers = {k.lower(): v for k, v in headers.items()}
        key = headers.get("x-api-key")
        if key == ADMIN_API_KEY:
            return self.users[ADMIN_EMAIL] | {"email": ADMIN_EMAIL}
        email = None
        scheme, _, value = headers.get("authorization", "").partition(" ")
        if key:
            email = self.api_keys.get(key, {}).get("email")
        elif scheme == "Bearer":
            email = self.tokens.get(value)
        elif scheme == "Basic":
            username, _, password = base64.b64decode(value).decode().partition(":")
            credential = self.credentials.get(username)
            if credential and credential["password"] == password:
                email = credential["email"]
        if email is None:
            return None
        return self.users[email] | {"email": email}

    def can_see(self, who, team):
        return who["role"] == "admin" or who["id"] in team["members"]

    def issue_token(self, email):
        token = self.next_id("token")
        self.tokens[token] = email
        return token

    def handle(self, method, path, query, headers, body):
        self.calls.append((method, path, query))
        route = path.split("/api", 1)[1]
        route = re.sub(r"^/v1(?=/)", "", route)
        seg = [urllib.parse.unquote(s) for s in route.strip("/").split("/")]
        who = self.principal(headers)
        body = body or {}

        if route == "/auth/login":
            user = self.users.get(body.get("email"))
            if not user or user["password"] != body.get("password"):
                return 401, {"error": "invalid credentials"}
            return 200, {"access_token": self.issue_token(body["email"])}
        if route == "/auth/oidc":
            return 400, {"error": "missing id token"}
        if route == "/auth/signup":
            role = body.get("role", "user")
            if role not in ("user", "admin"):
                return 400, {"error": "invalid role"}
            if role == "admin":
                return 403, {"error": "admin signup denied"}
            return 201, self.create_user(body) | {"access_token": self.issue_token(body["email"])}
        if route == "/registry/authz":
            return self.registry_authz(who, {k.lower(): v for k, v in headers.items()}), None
        if who is None:
            return 401, {"error": "unauthenticated"}
        if route == "/auth/me":
            return 200, {"principal": {"email": who["email"], "role": who["role"]}}
        if route == "/users":
            return 201, self.create_user(body)

        if seg[0] == "user" and seg[1] in ("api-keys", "registry-credentials"):
            store = self.api_keys if seg[1] == "api-keys" else self.credentials
            if len(seg) == 3:
                for name in [n for n, item in store.items() if item["id"] == seg[2]]:
                    del store[name]
                return 200, {}
            if method == "GET":
                return 200, {"items": []}
            item_id = self.next_id(seg[1])
            if seg[1] == "api-keys":
                self.api_keys[f"secret-{item_id}"] = {"id": item_id, "email": who["email"]}
                return 201, {"key": {"id": item_id}, "api_key": f"secret-{item_id}"}
            self.credentials[f"robot-{item_id}"] = {"id": item_id, "password": f"pw-{item_id}", "email": who["email"]}
            return 201, {"credential": {"id": item_id}, "username": f"robot-{item_id}", "password": f"pw-{item_id}"}
        if route == "/user/activity/image-publish":
            return 202, {}
        if route in ("/analytics/usage", "/user/analytics/usage"):
            return 200, {"usage": []}

        if seg[:2] == ["runtime", "teams"]:
            return self.teams_route(method, seg[2:], who, body)
        if seg[:2] == ["runtime", "namespaces"]:
            return self.namespaces_route(seg[2:], who)
        if seg[:2] == ["runtime", "servers"]:
            name = body["name"] if method == "POST" else seg[3]
            return 200, {"server": {"name": name}}
        if route == "/runtime/server-events":
            return 200, {"events": []}
        if seg[:2] in (["runtime", "grants"], ["runtime", "sessions"]):
            return 200, ({"disabled": body["disabled"]} if method == "PATCH" else {})

        if route == "/deployments" and method == "POST":
            return 200, {"deployment": {"name": body["name"]}}
        if seg[0] == "deployments" or route == "/admin/deployments":
            return 200, {"deployments": []}
        if route == "/admin/namespaces":
            return 200, {"namespaces": []}
        if route == "/admin/audit":
            return 200, {"audit_logs": []}
        if route == "/admin/operations":
            return 200, {"audit_logs": [], "users": []}
        if route == "/dashboard/summary":
            return 200, {"total_events": 0}
        return 404, {"error": f"fake platform has no route {method} {route}"}

    def create_user(self, body):
        user_id = self.next_id("user")
        self.users[body["email"]] = {"id": user_id, "password": body["password"], "role": "user"}
        return {"user": {"id": user_id, "namespace": f"mcp-user-{user_id}"}}

    def registry_authz(self, who, headers):
        if who is None:
            return 401
        if who["role"] == "admin":
            return 204
        scope = headers.get("x-forwarded-url", "").split("/")[2]
        for slug, team in self.teams.items():
            if scope in (slug, team["namespace"]) and who["id"] in team["members"]:
                return 204
        return 403

    def teams_route(self, method, rest, who, body):
        if not rest:
            if method == "POST":
                team = {"slug": body["slug"], "namespace": f"mcp-team-{body['slug']}", "members": set()}
                self.teams[body["slug"]] = team
                return 200, {"team": {"slug": team["slug"], "namespace": team["namespace"]}}
            visible = [{"slug": s} for s, t in self.teams.items() if self.can_see(who, t)]
            return 200, {"teams": visible}
        if rest[1:] == ["agents"]:
            return 201, {"agent": {"id": self.next_id("agent"), "team_id": f"id-{rest[0]}"}}
        team = self.teams[rest[0]]
        if not self.can_see(who, team):
            return 403, {"error": "forbidden"}
        if len(rest) == 3:
            if method == "PUT":
                team["members"].add(rest[2])
                return 200, {"membership": {"user_id": rest[2], "role": body["role"]}}
            team["members"].discard(rest[2])
            return 200, {}
        if len(rest) == 2:
            return 200, {"members": sorted(team["members"])}
        return 200, {"team": {"slug": team["slug"], "namespace": team["namespace"]}}

    def namespaces_route(self, rest, who):
        if not rest:
            return 200, {"namespaces": [{"namespace": t["namespace"]} for t in self.teams.values()]}
        if rest[0] == "mcp-servers-org":
            item = {"namespace": rest[0]}
            if self.runtime_team:
                item |= {"team_slug": "org-runtime", "team_id": "id-org-runtime"}
            return 200, {"namespace": item}
        for team in self.teams.values():
            if team["namespace"] == rest[0] and not self.can_see(who, team):
                return 403, {"error": "forbidden"}
        return 200, {"namespace": {"namespace": rest[0]}}


def flow_environ(multitenancy):
    environ = {
        "API_BASE": "http://platform.invalid/api/v1",
        "GATEWAY_API_BASE": "http://gateway.invalid/api/v1",
        "API_KEY": ADMIN_API_KEY,
        "SERVER_NAME": "fake-server",
        "SESSION_ID": "fake-session",
        "HUMAN_ID": "fake-human",
        "AGENT_ID": "fake-agent",
        "PLATFORM_ADMIN_EMAIL": ADMIN_EMAIL,
        "PLATFORM_ADMIN_PASSWORD": ADMIN_PASSWORD,
    }
    if multitenancy:
        environ["E2E_MULTITENANCY"] = "1"
    return environ


class ImportTest(unittest.TestCase):
    def test_section_modules_exist(self):
        modules = flow_modules()
        self.assertIn(ENTRY, modules)
        for name in ("http", "context") + SECTION_ORDER:
            self.assertIn(f"api_platform_{name}", modules)

    def test_modules_import_without_environment_or_helpers(self):
        # A fresh interpreter with an empty environment: an import-time
        # os.environ read, helper load or request would fail or hang here.
        names = [m for m in flow_modules() if m != ENTRY]
        code = (
            "import os, socket, sys\n"
            "assert 'E2E_HELPERS' not in os.environ and 'API_BASE' not in os.environ\n"
            "def refuse(*a, **k): raise AssertionError('network use at import')\n"
            "socket.socket.connect = refuse\n"
            "socket.create_connection = refuse\n"
            f"for name in {names!r}:\n"
            "    __import__(name)\n"
            "assert 'mcp_runtime_e2e_helpers' not in sys.modules\n"
            "assert '_helpers_loader' not in sys.modules\n"
        )
        result = subprocess.run(
            [sys.executable, "-c", code],
            cwd=E2E_DIR,
            env={},
            capture_output=True,
            text=True,
            check=False,
        )
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(result.stdout, "")

    def test_only_the_entry_script_reads_the_environment(self):
        for name in flow_modules():
            if name == ENTRY:
                continue
            tree = ast.parse((E2E_DIR / f"{name}.py").read_text())
            for node in ast.walk(tree):
                if isinstance(node, ast.Attribute) and node.attr in ("environ", "getenv"):
                    self.fail(f"{name}.py reads the process environment")


class FlowOrderTest(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        sys.path.insert(0, str(E2E_DIR))
        cls.addClassCleanup(sys.path.remove, str(E2E_DIR))
        import api_platform_context
        import api_platform_flows

        cls.context = api_platform_context
        cls.flows = api_platform_flows

    def run_flow(self, *, multitenancy, runtime_team=True):
        platform = FakePlatform(runtime_team=runtime_team)
        messages = []

        def check(condition, success_message, failure_message):
            if not condition:
                raise AssertionError(failure_message)
            messages.append(success_message)

        ctx = self.context.FlowContext.from_env(
            flow_environ(multitenancy), check=check, request=platform.request
        )
        out = io.StringIO()
        with contextlib.redirect_stdout(out):
            self.flows.run_sections(ctx)
        return platform, messages, out.getvalue(), ctx

    def test_sections_are_listed_in_documented_order(self):
        self.assertEqual(tuple(name for name, _ in self.flows.SECTIONS), SECTION_ORDER)
        for name, run in self.flows.SECTIONS:
            self.assertEqual(run.__module__, f"api_platform_{name}")

    def test_run_sections_calls_each_section_once_in_order(self):
        seen = []
        original = self.flows.SECTIONS
        self.flows.SECTIONS = tuple(
            (name, lambda ctx, name=name: seen.append((name, ctx))) for name, _ in original
        )
        try:
            marker = object()
            self.flows.run_sections(marker)
        finally:
            self.flows.SECTIONS = original
        self.assertEqual(seen, [(name, marker) for name in SECTION_ORDER])

    def test_missing_variable_fails_before_any_request(self):
        platform = FakePlatform()
        for missing in ("API_BASE", "SESSION_ID", "AGENT_ID", "PLATFORM_ADMIN_PASSWORD"):
            environ = flow_environ(False)
            del environ[missing]
            with self.assertRaises(KeyError):
                self.context.FlowContext.from_env(
                    environ, check=lambda *a: None, request=platform.request
                )
        self.assertEqual(platform.calls, [])

    def test_full_flow_runs_offline_in_section_order(self):
        for multitenancy in (False, True):
            with self.subTest(multitenancy=multitenancy):
                platform, messages, output, ctx = self.run_flow(multitenancy=multitenancy)
                # The first request each section sends, in flow order.
                firsts = (
                    ("POST", "/api/v1/auth/login"),
                    ("POST", "/api/v1/runtime/teams"),
                    ("GET", "/api/v1/registry/authz"),
                    ("GET", "/api/v1/analytics/usage"),
                    ("GET", "/api/v1/deployments"),
                    ("DELETE", f"/api/v1/user/registry-credentials/{ctx.credential_id}"),
                )
                calls = [(method, path) for method, path, _ in platform.calls]
                positions = [calls.index(first) for first in firsts]
                self.assertEqual(positions, sorted(positions))
                self.assertEqual(positions[0], 0)
                self.assertEqual(calls[-1], ("GET", "/api/v1/auth/me"))
                self.assertTrue(messages)

                # Every route the flow reports must have been requested.
                lines = output.splitlines()
                self.assertEqual(lines[0], "api-platform request routes:")
                paths = {path for _, path in calls}
                for line in lines[1:]:
                    self.assertTrue(line.startswith("  api:/api/"), line)
                    template = line[len("  api:/api"):]
                    pattern = re.compile(
                        "/api/v1" + re.sub(r"\\\{\w+\\\}", "[^/]+", re.escape(template)) + "$"
                    )
                    self.assertTrue(
                        any(pattern.match(path) for path in paths),
                        f"reported route was never requested: {line.strip()}",
                    )

    def test_multitenancy_adds_isolation_requests(self):
        single, _, _, _ = self.run_flow(multitenancy=False)
        multi, messages, _, ctx = self.run_flow(multitenancy=True)
        self.assertGreater(len(multi.calls), len(single.calls))
        self.assertIn(f"{ctx.team_slug} sees only its own team", messages)
        self.assertIn(f"{ctx.other_team_slug} sees only its own team", messages)

    def test_flow_without_runtime_team_skips_the_directory_agent(self):
        with_team, _, _, _ = self.run_flow(multitenancy=False)
        without, _, _, _ = self.run_flow(multitenancy=False, runtime_team=False)
        agents = [c for c in with_team.calls if c[1].endswith("/agents")]
        self.assertEqual(len(agents), 1)
        self.assertEqual(len(without.calls), len(with_team.calls) - 1)

    def test_assertion_failure_stops_the_flow(self):
        platform = FakePlatform()
        del platform.users[ADMIN_EMAIL]

        def check(condition, _success, failure_message):
            if not condition:
                raise AssertionError(failure_message)

        ctx = self.context.FlowContext.from_env(
            flow_environ(False), check=check, request=platform.request
        )
        with self.assertRaises(AssertionError):
            self.flows.run_sections(ctx)
        # Stopped at the admin login: nothing from the later sections ran.
        self.assertFalse([c for c in platform.calls if "/runtime/" in c[1]])


if __name__ == "__main__":
    unittest.main()
