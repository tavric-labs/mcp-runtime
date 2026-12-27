#!/usr/bin/env python3
"""Offline tests for central_gateway_assertions.py against a loopback fake of the
central gateway and its sidecars. They check the helper's verdicts; the Kind
scenario remains the only proof of the deployed gateway."""
import contextlib
import hashlib
import io
import json
import os
import sys
import tempfile
import threading
import unittest
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))

import central_gateway_assertions as a  # noqa: E402

PROTOCOL = "2025-06-18"
FORGED = "X-MCP-Verified-SPIFFE-ID"
TENANTS = {"/a/mcp": "team-1", "/b/mcp": "team-1", "/c/mcp": "team-2"}


class FakeGateway:
    """One replica: a per-tenant in-flight cap, relayed sidecar answers and gateway errors."""

    def __init__(self):
        self.lock = threading.Lock()
        self.in_flight = {}
        self.cap = 0                 # 0 disables the tenant cap
        self.per_route = False       # True models the bug: one counter per route
        self.b_answers = []          # statuses server B gives before it is healthy again
        self.a_status = 200
        self.trust_forged = False    # True models a sidecar that believes the header
        self.cut_stream = False
        self.refuse_streams = False  # True refuses every GET as over the tenant limit
        self.enrolled = False        # True models a proxy that adds an enrolled identity
        self.release = threading.Event()
        self.sessions = 0
        self.server = ThreadingHTTPServer(("127.0.0.1", 0), self.handler())
        self.server.daemon_threads = True
        threading.Thread(target=self.server.serve_forever, daemon=True).start()

    def url(self, path):
        return "http://127.0.0.1:%d%s" % (self.server.server_address[1], path)

    def target(self, path):
        return {"url": self.url(path), "host": "mcp.test", "server": "ns" + path[:2], "tenant": TENANTS[path]}

    def close(self):
        self.release.set()
        self.server.shutdown()
        self.server.server_close()

    def admit(self, path):
        key = path if self.per_route else TENANTS[path]
        with self.lock:
            if self.cap and self.in_flight.get(key, 0) >= self.cap:
                return None
            self.in_flight[key] = self.in_flight.get(key, 0) + 1
        return key

    def done(self, key):
        with self.lock:
            self.in_flight[key] -= 1

    def handler(self):
        fake = self

        class Handler(BaseHTTPRequestHandler):
            protocol_version = "HTTP/1.1"

            def log_message(self, *_):
                pass

            def reply(self, status, body, headers=None, gateway=False):
                data = json.dumps(body).encode()
                self.send_response(status)
                self.send_header("Content-Type", "application/json")
                self.send_header("Content-Length", str(len(data)))
                if gateway:
                    self.send_header("X-MCP-Central-Gateway", "1")
                if self.headers.get("traceparent"):
                    self.send_header("X-Trace-ID", self.headers["traceparent"].split("-")[1])
                for name, value in (headers or {}).items():
                    self.send_header(name, value)
                self.end_headers()
                self.wfile.write(data)

            def edge(self):
                """Return the admission key, or None after the gateway answered itself."""
                if self.path not in TENANTS:
                    self.reply(404, {"error": "route_not_found"}, gateway=True)
                    return None
                key = fake.admit(self.path)
                if key is None:
                    self.reply(429, {"error": "tenant_limit_exceeded", "limit": "in_flight"}, {"Retry-After": "1"}, gateway=True)
                return key

            def do_POST(self):
                body = json.loads(self.rfile.read(int(self.headers.get("Content-Length", "0"))) or b"{}")
                key = self.edge()
                if key is None:
                    return
                try:
                    if self.path == "/b/mcp" and fake.b_answers:
                        status = fake.b_answers.pop(0)
                        if status == 502:
                            self.reply(502, {"error": "target_unreachable"}, gateway=True)
                        elif status == 503:
                            self.reply(503, {"error": "target_unavailable"}, {"Retry-After": "5"}, gateway=True)
                        else:
                            self.reply(status, {"error": "sidecar"})
                    elif body.get("method") == "tools/call":
                        if fake.enrolled or (fake.trust_forged and self.headers.get(FORGED)):
                            self.reply(200, {"result": {"content": [{"type": "text", "text": "pong"}]}})
                        else:
                            self.reply(401, {"error": "missing_identity", "request_id": os.urandom(4).hex()})
                    elif self.path == "/a/mcp" and fake.a_status != 200:
                        self.reply(fake.a_status, {"error": "upstream_unavailable"})
                    else:
                        fake.sessions += 1
                        self.reply(200, {"result": {}}, {"Mcp-Session-Id": "session-%d" % fake.sessions})
                finally:
                    fake.done(key)

            def do_GET(self):
                self.close_connection = True
                if fake.refuse_streams:
                    self.reply(429, {"error": "tenant_limit_exceeded", "limit": "in_flight"}, {"Retry-After": "1"}, gateway=True)
                    return
                key = self.edge()
                if key is None:
                    return
                try:
                    self.send_response(200)
                    self.send_header("Content-Type", "text/event-stream")
                    self.send_header("Transfer-Encoding", "chunked")
                    self.end_headers()
                    frame = b": ok\n\n"
                    self.wfile.write(b"%x\r\n%s\r\n" % (len(frame), frame))
                    self.wfile.flush()
                    if not fake.cut_stream:
                        fake.release.wait(10)
                    self.wfile.write(b"0\r\n\r\n")
                except OSError:
                    pass
                finally:
                    fake.done(key)

        return Handler


def configmap(routes, revision=None):
    raw = json.dumps({"version": 1, "routes": routes}, separators=(",", ":"))
    if revision is None:
        revision = "sha256:" + hashlib.sha256(raw.encode()).hexdigest()
    return {"metadata": {"annotations": {a.REVISION_ANNOTATION: revision}}, "data": {a.ROUTES_KEY: raw}}


def route(name, uid, tenant="team-1"):
    return {"namespace": "ns", "name": name, "uid": uid, "tenant": tenant, "pathPrefix": "/%s/mcp" % name,
            "target": "http://%s.ns.svc.cluster.local:80" % name}


def ingress_route(name="a", uid="uid-a", namespace="mcp-platform", service="mcp-central-gateway", port=8092,
                  entry_points=("websecure",)):
    return {"items": [{
        "metadata": {"name": "mcp-route-ns-%s-12345678" % name, "namespace": namespace, "labels": {
            a.CENTRAL_ROUTE_LABEL: "true", a.SERVER_NAME_LABEL: name, a.SERVER_NAMESPACE_LABEL: "ns", a.SERVER_UID_LABEL: uid}},
        "spec": {"entryPoints": list(entry_points), "routes": [
            {"match": "PathPrefix(`/%s/mcp`)" % name, "kind": "Rule", "services": [{"name": service, "port": port}]}]},
    }]}


class StaticChecks(unittest.TestCase):
    def test_route_table_lists_servers_with_their_uids(self):
        routes = a.check_route_table(configmap([route("a", "uid-a"), route("b", "uid-b")]), {"ns/a": "uid-a", "ns/b": "uid-b"})
        self.assertEqual(a.route_of(routes, "ns/b")["tenant"], "team-1")

    def test_route_table_rejects_stale_uid_missing_server_and_wrong_revision(self):
        table = configmap([route("a", "uid-old")])
        with self.assertRaisesRegex(a.CheckFailed, "want the MCPServer UID uid-a"):
            a.check_route_table(table, {"ns/a": "uid-a"})
        with self.assertRaisesRegex(a.CheckFailed, "does not list ns/b"):
            a.check_route_table(table, {"ns/b": "uid-b"})
        with self.assertRaisesRegex(a.CheckFailed, "revision annotation"):
            a.check_route_table(configmap([route("a", "uid-a")], revision="sha256:0"), {"ns/a": "uid-a"})

    def test_route_table_empty_after_rollback(self):
        self.assertEqual(a.check_route_table(configmap([]), expect_empty=True), [])
        with self.assertRaisesRegex(a.CheckFailed, "still lists ns/a"):
            a.check_route_table(configmap([route("a", "uid-a")]), expect_empty=True)

    def test_central_route_must_point_at_the_central_gateway(self):
        self.assertEqual(a.check_central_route(ingress_route(), "a", "ns", "uid-a", "mcp-platform"), ["websecure"])
        cases = (
            (ingress_route(service="a"), "want mcp-central-gateway:8092"),
            (ingress_route(port=80), "want mcp-central-gateway:8092"),
            (ingress_route(uid="uid-old"), "want uid-a"),
            (ingress_route(namespace="ns"), "want mcp-platform"),
            ({"items": []}, "found 0"),
        )
        for document, message in cases:
            with self.assertRaisesRegex(a.CheckFailed, message):
                a.check_central_route(document, "a", "ns", "uid-a", "mcp-platform")

    def test_origin_follows_the_route_entry_points(self):
        entry = route("a", "uid-a")
        secure, plain = ingress_route(), ingress_route(entry_points=["web"])
        self.assertEqual(a.origin_of(secure, entry, "http://h:1", "https://h:2"), "https://h:2")
        self.assertEqual(a.origin_of(plain, entry, "http://h:1", "https://h:2"), "http://h:1")
        self.assertEqual(a.origin_of(secure, entry, "http://h:1", ""), "http://h:1")
        with self.assertRaisesRegex(a.CheckFailed, "no central IngressRoute for ns/b"):
            a.origin_of(secure, route("b", "uid-b"), "http://h:1", "https://h:2")

    def test_ready_pods_skip_terminating_and_unready(self):
        pods = {"items": [
            {"metadata": {"name": "gw-2"}, "status": {"conditions": [{"type": "Ready", "status": "True"}]}},
            {"metadata": {"name": "gw-1"}, "status": {"conditions": [{"type": "Ready", "status": "True"}]}},
            {"metadata": {"name": "old", "deletionTimestamp": "now"}, "status": {"conditions": [{"type": "Ready", "status": "True"}]}},
            {"metadata": {"name": "new"}, "status": {"conditions": [{"type": "Ready", "status": "False"}]}},
        ]}
        self.assertEqual(a.ready_pods(pods), ["gw-1", "gw-2"])

    def test_every_pod_must_serve_the_configmap_revision(self):
        table = configmap([route("a", "uid-a")])
        revision = table["metadata"]["annotations"][a.REVISION_ANNOTATION]
        a.check_served_table(table, [{"revision": revision, "routes": 1}, {"revision": revision, "routes": 1}])
        with self.assertRaisesRegex(a.CheckFailed, "serves route table"):
            a.check_served_table(table, [{"revision": revision, "routes": 1}, {"revision": "sha256:old", "routes": 0}])
        with self.assertRaisesRegex(a.CheckFailed, "no central gateway pod"):
            a.check_served_table(table, [])

    def test_tenant_metric_separates_tenants(self):
        limited = ('# TYPE mcp_central_gateway_requests_total counter\n'
                   'mcp_central_gateway_requests_total{tenant="team-1",route="ns/a",outcome="tenant_limit_exceeded",status_class="4xx"} 3\n'
                   'mcp_central_gateway_requests_total{tenant="team-1",route="ns/b",outcome="tenant_limit_exceeded",status_class="4xx"} 2\n'
                   'mcp_central_gateway_requests_total{tenant="team-2",route="ns/c",outcome="forwarded",status_class="2xx"} 9\n'
                   'mcp_central_gateway_in_flight_requests{tenant="team-2"} 0\n')
        self.assertEqual(a.check_tenant_metric([limited, limited], "team-1", "tenant_limit_exceeded"), {"team-1": 10.0})
        other = 'mcp_central_gateway_requests_total{tenant="team-2",route="ns/c",outcome="tenant_limit_exceeded",status_class="4xx"} 1\n'
        with self.assertRaisesRegex(a.CheckFailed, "other than team-1 were limited: team-2"):
            a.check_tenant_metric([limited, other], "team-1", "tenant_limit_exceeded")
        with self.assertRaisesRegex(a.CheckFailed, "no tenant_limit_exceeded sample"):
            a.check_tenant_metric([other], "team-1", "tenant_limit_exceeded")

    def test_trace_services_reads_both_tempo_spellings(self):
        def batch(name):
            return {"resource": {"attributes": [{"key": "service.name", "value": {"stringValue": name}}]}}
        self.assertEqual(a.trace_services({"batches": [batch("mcp-central-gateway"), batch("a-gateway")]}),
                         ["a-gateway", "mcp-central-gateway"])
        self.assertEqual(a.trace_services({"resourceSpans": [batch("traefik-ingress")]}), ["traefik-ingress"])

    def test_denial_reason_ignores_per_request_fields(self):
        self.assertEqual(a.denial_reason('{"error":"missing_identity","request_id":"1"}'),
                         a.denial_reason('{"error":"missing_identity","request_id":"2"}'))
        self.assertNotEqual(a.denial_reason('{"error":"missing_identity"}'), a.denial_reason('{"error":"tool_denied"}'))


class LiveChecks(unittest.TestCase):
    def setUp(self):
        self.fake = FakeGateway()
        self.addCleanup(self.fake.close)
        self.dir = Path(tempfile.mkdtemp())

    def run_cmd(self, *argv):
        stdout, stderr = io.StringIO(), io.StringIO()
        with contextlib.redirect_stdout(stdout), contextlib.redirect_stderr(stderr):
            code = a.main(list(argv))
        return code, stdout.getvalue(), stderr.getvalue()

    def test_relayed_response_has_no_marker_and_unknown_path_has_it(self):
        trace = "0af7651916cd43dd8448eb211c80319c"
        code, out, err = self.run_cmd(
            "request", "--url", self.fake.url("/a/mcp"), "--host", "mcp.test", "--initialize", "--protocol", PROTOCOL,
            "--header", "traceparent=00-%s-b7ad6b7169203331-01" % trace, "--expect-status", "200",
            "--expect-marker", "absent", "--expect-header", "X-Trace-ID=" + trace, "--print-status")
        self.assertEqual((code, out.strip()), (0, "200"), err)
        unknown = ["request", "--url", self.fake.url("/a/mcp-unknown"), "--initialize", "--protocol", PROTOCOL,
                   "--expect-status", "404", "--expect-error", "route_not_found"]
        self.assertEqual(self.run_cmd(*unknown, "--expect-marker", "present")[0], 0)
        code, _, err = self.run_cmd(*unknown, "--expect-marker", "absent")
        self.assertEqual(code, 1)
        self.assertIn("want a relayed sidecar response", err)
        code, _, err = self.run_cmd("request", "--url", self.fake.url("/a/mcp"), "--initialize", "--protocol", PROTOCOL,
                                    "--expect-marker", "present")
        self.assertEqual(code, 1)
        self.assertIn("did not produce it", err)

    def test_request_reports_wrong_trace_id_and_transport_failure(self):
        code, _, err = self.run_cmd("request", "--url", self.fake.url("/a/mcp"), "--initialize", "--protocol", PROTOCOL,
                                    "--header", "traceparent=00-%s-b7ad6b7169203331-01" % ("1" * 32),
                                    "--expect-header", "X-Trace-ID=" + "2" * 32)
        self.assertEqual(code, 1)
        self.assertIn("header X-Trace-ID", err)
        code, _, err = self.run_cmd("request", "--url", "http://127.0.0.1:9/a/mcp", "--initialize", "--protocol", PROTOCOL,
                                    "--timeout", "1", "--expect-status", "200")
        self.assertEqual(code, 1)
        self.assertIn("request failed before a response", err)

    def shared(self):
        return a.run_shared_limit(self.fake.target("/a/mcp"), self.fake.target("/b/mcp"), [self.fake.target("/c/mcp")],
                                  PROTOCOL, streams=3, probes=2, timeout=5)

    def test_streams_on_one_server_limit_the_tenants_other_server(self):
        self.fake.cap = 1
        summary = self.shared()
        self.assertEqual(a.evaluate_shared_limit(summary), [])
        self.assertEqual([stream["held"] for stream in summary["streams"]], [True, False, False])
        self.assertTrue(all(a.is_tenant_limit(entry) and entry["limit"] == "in_flight" for entry in summary["b"]))
        self.assertEqual({entry["status"] for entry in summary["other"]}, {200})
        self.assertIn("server B 2/2", a.describe_shared_limit(summary))

    def test_per_route_counters_fail_the_shared_limit_check(self):
        self.fake.cap, self.fake.per_route = 1, True
        problems = a.evaluate_shared_limit(self.shared())
        self.assertEqual(len(problems), 1)
        self.assertIn("not shared across the tenant's servers", problems[0])

    def test_no_limit_and_limited_other_tenant_fail(self):
        problems = a.evaluate_shared_limit(self.shared())
        self.assertTrue(any("server A's route never returned 429" in problem for problem in problems))
        limited = {"status": 429, "marker": True, "error": "tenant_limit_exceeded", "limit": "in_flight", "retry_after": "1"}
        summary = {"streams": [dict(limited, held=False), {"status": 200, "marker": False, "error": "", "limit": "",
                                                           "retry_after": "", "held": True}],
                   "a": [limited], "b": [limited], "other": [dict(limited, server="ns/c", tenant="team-2")]}
        self.assertEqual(a.evaluate_shared_limit(summary), ["a server of another tenant was limited: ns/c"])
        summary["other"] = []
        summary["b"] = [dict(limited, retry_after="")]
        self.assertTrue(any("not shared" in problem for problem in a.evaluate_shared_limit(summary)))

    def test_shared_limit_command_reads_targets_from_the_route_table(self):
        self.fake.cap = 1
        table = self.dir / "routes.json"
        table.write_text(json.dumps(configmap([route("a", "uid-a"), route("b", "uid-b"), route("c", "uid-c", "team-2")])))
        route_list = self.dir / "ingressroutes.json"
        route_list.write_text(json.dumps({"items": [
            ingress_route(name, "uid-" + name, entry_points=points)["items"][0]
            for name, points in (("a", ["websecure"]), ("b", ["websecure"]), ("c", ["web"]))]}))
        # Only servers A and B are on websecure; the fake listens on one port for both origins.
        argv = ["shared-limit", "--configmap", str(table), "--ingressroutes", str(route_list),
                "--http-origin", self.fake.url(""), "--https-origin", self.fake.url("") + "/", "--default-host", "mcp.test",
                "--server-a", "ns/a", "--server-b", "ns/b", "--protocol", PROTOCOL, "--streams", "2", "--probes", "2",
                "--out", str(self.dir / "shared.json")]
        code, out, err = self.run_cmd(*argv)
        self.assertEqual(code, 0, err)
        self.assertIn("streams held=1", out)
        self.assertEqual(json.loads((self.dir / "shared.json").read_text())["other_tenant_servers"], ["ns/c"])
        argv[argv.index("ns/b")] = "ns/c"
        code, _, err = self.run_cmd(*argv)
        self.assertEqual(code, 1)
        self.assertIn("not servers of one tenant", err)

    def isolation(self, deadline=5):
        return a.run_isolation(self.fake.target("/a/mcp"), self.fake.target("/b/mcp"), PROTOCOL, deadline=deadline,
                               interval=0, timeout=5)

    def test_unhealthy_target_opens_its_breaker_while_the_other_server_answers(self):
        self.fake.b_answers = [200, 502, 502, 503]
        summary = self.isolation()
        self.assertEqual(summary["b"], ["200", "502:target_unreachable", "502:target_unreachable", "503:target_unavailable"])
        self.assertEqual((summary["open"], summary["a_ok"]), (True, 4))

    def test_isolation_fails_when_the_healthy_server_is_affected_or_breaker_never_opens(self):
        self.fake.b_answers = [502, 502, 503]
        self.fake.a_status = 503
        with self.assertRaisesRegex(a.CheckFailed, "server A was affected"):
            self.isolation()
        self.fake.a_status = 200
        self.fake.b_answers = [502] * 200
        with self.assertRaisesRegex(a.CheckFailed, "never returned 503 target_unavailable"):
            self.isolation(deadline=0.2)

    def test_forged_identity_header_changes_nothing(self):
        summary = a.run_forged(self.fake.target("/a/mcp"), PROTOCOL, FORGED, "spiffe://example.org/ns/x/sa/y", timeout=5)
        self.assertEqual(summary["forged"], {"status": 401, "reason": "error=missing_identity", "marker": False})
        self.fake.trust_forged = True
        with self.assertRaisesRegex(a.CheckFailed, "changed the answer: HTTP 200 with the header, HTTP 401 without"):
            a.run_forged(self.fake.target("/a/mcp"), PROTOCOL, FORGED, "spiffe://example.org/ns/x/sa/y", timeout=5)

    def test_tool_call_needs_an_enrolled_session(self):
        argv = ["tool-call", "--url", self.fake.url("/a/mcp"), "--protocol", PROTOCOL, "--tool", "aaa-ping",
                "--expect-text", "pong"]
        code, _, err = self.run_cmd(*argv)
        self.assertEqual(code, 1)
        self.assertIn("tool aaa-ping returned HTTP 401", err)
        self.fake.enrolled = True
        self.assertEqual(self.run_cmd(*argv)[0], 0)
        code, _, err = self.run_cmd(*argv[:-1], "other")
        self.assertEqual(code, 1)
        self.assertIn("answered without 'other'", err)

    def test_stream_must_deliver_a_frame_and_stay_open(self):
        summary = a.run_stream(self.fake.target("/a/mcp"), PROTOCOL, hold=0.5, timeout=5)
        self.assertEqual((summary["status"], summary["frames"], summary["cut"]), (200, 1, False))
        self.fake.cut_stream = True
        with self.assertRaisesRegex(a.CheckFailed, "was cut after 1 frame"):
            a.run_stream(self.fake.target("/a/mcp"), PROTOCOL, hold=0.5, timeout=5)

    def test_stream_refused_by_the_gateway_is_reported(self):
        self.fake.refuse_streams = True
        with self.assertRaisesRegex(a.CheckFailed, "HTTP 429 from the central gateway"):
            a.run_stream(self.fake.target("/b/mcp"), PROTOCOL, hold=0.5, timeout=5)


if __name__ == "__main__":
    unittest.main()
