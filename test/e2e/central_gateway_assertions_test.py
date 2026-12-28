#!/usr/bin/env python3
"""Offline tests for central_gateway_assertions.py against a loopback fake of the
central gateway and its sidecars. They check the helper's verdicts; the Kind
scenario remains the only proof of the deployed gateway."""
import contextlib
import hashlib
import importlib.util
import io
import json
import os
import sys
import tempfile
import threading
import time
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
        self.fail_after = None       # initialize answers 503 from the sidecar once this many succeeded
        self.mark_relayed = False    # True models a 200 the gateway produced itself
        self.peak = {}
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
            self.peak[key] = max(self.peak.get(key, 0), self.in_flight[key])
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
                    elif fake.fail_after is not None and fake.sessions >= fake.fail_after:
                        self.reply(503, {"error": "upstream_unavailable"})
                    else:
                        fake.sessions += 1
                        self.reply(200, {"result": {}}, {"Mcp-Session-Id": "session-%d" % fake.sessions},
                                   gateway=fake.mark_relayed)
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


STREAMS = {"requested": 4, "held": 4, "hold_seconds": 5.0, "min_open_seconds": 5.01}


def latency_file(route, base, count=100):
    """A latency document as `latency --out` writes it: `count` samples from base to base + 0.99 ms."""
    samples = [round(base + index / 100, 3) for index in range(count)]
    document = {"route": route, "request": "initialize", "connection": "new connection per request",
                "warmup": a.LATENCY_WARMUP, "errors": 0, "samples_ms": samples}
    document.update(a.distribution(samples))
    return document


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

    def test_percentiles_use_the_perf_suite_rule(self):
        self.assertEqual(a.distribution(list(range(1, 101))), {"n": 100, "p50": 50, "p95": 95, "p99": 99})
        self.assertEqual(a.distribution([3.0, 1.0, 2.0]), {"n": 3, "p50": 2.0, "p95": 2.0, "p99": 2.0})
        self.assertEqual(a.distribution([7]), {"n": 1, "p50": 7, "p95": 7, "p99": 7})
        path = Path(__file__).resolve().parents[2] / "hack" / "qa" / "perf_suite.py"
        spec = importlib.util.spec_from_file_location("perf_suite_reference", path)
        perf = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(perf)
        for count in (1, 2, 100, 101, 200, 257, 1000):
            values = [((index * 7919) % 1009) / 8 for index in range(count)]
            self.assertEqual(a.distribution(values), perf.distribution(values), count)
        for bad in ([], [1.0, -0.1], [float("nan")], [float("inf")], [True], ["1"]):
            with self.assertRaisesRegex(a.CheckFailed, "missing, negative or non-finite"):
                a.distribution(bad)

    def test_measurement_json_shape_and_delta(self):
        report = a.build_measurement(latency_file("central", 12.0), latency_file("direct", 10.0), STREAMS,
                                     {"gateway_replicas": 2, "replica_count_setting": 2, "tenant_max_in_flight": 256},
                                     100, "2026-01-01T00:00:00Z")
        self.assertEqual(sorted(report), ["ceiling", "environment", "latency", "recorded_at", "scenario", "schema", "streams"])
        self.assertEqual(report["environment"], {
            "cluster": "kind", "capacity_result": False, "gateway_replicas": 2, "replica_count_setting": 2,
            "tenant_max_in_flight": 256, "note": a.MEASUREMENT_NOTE})
        latency = report["latency"]
        self.assertEqual(latency["central"], {"n": 100, "p50": 12.49, "p95": 12.94, "p99": 12.98})
        self.assertEqual(latency["direct"], {"n": 100, "p50": 10.49, "p95": 10.94, "p99": 10.98})
        self.assertEqual(latency["central_minus_direct_ms"], {"p50": 2.0, "p95": 2.0, "p99": 2.0})
        self.assertEqual((latency["errors"], latency["min_samples"], latency["warmup"]), (0, 100, a.LATENCY_WARMUP))
        self.assertEqual([len(latency["samples_ms"][name]) for name in ("central", "direct")], [100, 100])
        self.assertEqual(report["streams"], {"requested": 4, "held": 4, "hold_seconds": 5.0, "min_open_seconds": 5.01})
        self.assertEqual(report["ceiling"], {"metric": "central_minus_direct_ms.p50", "max_ms": 100, "exceeded": False})
        summary = a.describe_measurement(report)
        self.assertIn("central p50/p95/p99 12.5/12.9/13.0 ms; direct p50/p95/p99 10.5/10.9/11.0 ms", summary)
        self.assertIn("central minus direct +2.0/+2.0/+2.0 ms", summary)
        self.assertIn("4 concurrent stream(s) held 5.0s. Not a capacity result.", summary)
        self.assertNotIn("\n", summary)

    def test_ceiling_applies_to_the_p50_delta_only(self):
        environment = {"gateway_replicas": 1}
        over = a.build_measurement(latency_file("central", 150.0), latency_file("direct", 10.0), STREAMS, environment, 100)
        self.assertTrue(over["ceiling"]["exceeded"])
        self.assertFalse(a.build_measurement(latency_file("central", 150.0), latency_file("direct", 10.0), STREAMS,
                                             environment, 500)["ceiling"]["exceeded"])
        # A slow tail moves p95 and p99 but not the verdict.
        tail = latency_file("central", 10.0)
        tail["samples_ms"][-10:] = [5000.0] * 10
        tail.update(a.distribution(tail["samples_ms"]))
        report = a.build_measurement(tail, latency_file("direct", 10.0), STREAMS, environment, 100)
        self.assertGreater(report["latency"]["central_minus_direct_ms"]["p95"], 4000)
        self.assertFalse(report["ceiling"]["exceeded"])
        # A central route that measured faster is recorded as a negative delta, not an error.
        faster = a.build_measurement(latency_file("central", 8.0), latency_file("direct", 10.0), STREAMS, environment, 100)
        self.assertEqual((faster["latency"]["central_minus_direct_ms"]["p50"], faster["ceiling"]["exceeded"]), (-2.0, False))
        for bad in (0, -5, float("nan"), float("inf"), True, "100"):
            with self.assertRaisesRegex(a.CheckFailed, "ceiling must be a positive number"):
                a.build_measurement(latency_file("central", 12.0), latency_file("direct", 10.0), STREAMS, environment, bad)

    def test_measurement_rejects_inputs_that_are_not_a_strict_measurement(self):
        def build(central=None, direct=None, streams=STREAMS):
            return a.build_measurement(central or latency_file("central", 12.0), direct or latency_file("direct", 10.0),
                                       streams, {}, 100)
        with self.assertRaisesRegex(a.CheckFailed, "has 99 latency samples, want at least 100"):
            build(central=latency_file("central", 12.0, count=99))
        with self.assertRaisesRegex(a.CheckFailed, "different sample counts: central 100, direct 120"):
            build(direct=latency_file("direct", 10.0, count=120))
        with self.assertRaisesRegex(a.CheckFailed, "records failed requests"):
            build(central=dict(latency_file("central", 12.0), errors=1))
        with self.assertRaisesRegex(a.CheckFailed, "inconsistent sample count"):
            build(central=dict(latency_file("central", 12.0), n=200))
        with self.assertRaisesRegex(a.CheckFailed, "percentiles do not match the recorded samples"):
            build(direct=dict(latency_file("direct", 10.0), p50=1.0))
        with self.assertRaisesRegex(a.CheckFailed, "does not describe the direct route"):
            build(direct=latency_file("central", 10.0))
        with self.assertRaisesRegex(a.CheckFailed, "not measured the same way: warmup differs"):
            build(direct=dict(latency_file("direct", 10.0), warmup=0))
        with self.assertRaisesRegex(a.CheckFailed, "every requested stream as held"):
            build(streams=dict(STREAMS, held=3))

    def test_stream_share_is_one_replicas_part_of_the_tenant_limit(self):
        self.assertEqual([a.stream_share(256, 2), a.stream_share(256, 1), a.stream_share(5, 2), a.stream_share(0, 2),
                          a.stream_share(-1, 2)], [128, 256, 3, 0, 0])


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

    def latency_argv(self, route, path="/a/mcp", samples=100):
        return ["latency", "--route", route, "--url", self.fake.url(path), "--host", "mcp.test", "--protocol", PROTOCOL,
                "--samples", str(samples), "--timeout", "5", "--out", str(self.dir / ("latency-%s.json" % route))]

    def test_latency_records_every_sample_of_both_routes(self):
        for route in ("central", "direct"):
            code, out, err = self.run_cmd(*self.latency_argv(route))
            self.assertEqual(code, 0, err)
            self.assertRegex(out, r"^%s route: n=100 p50=\d+\.\d ms p95=\d+\.\d ms p99=\d+\.\d ms, 0 failed\n$" % route)
            document = json.loads((self.dir / ("latency-%s.json" % route)).read_text())
            self.assertEqual((document["route"], document["n"], document["errors"], len(document["samples_ms"])),
                             (route, 100, 0, 100))
            self.assertEqual(a.validate_latency(document, route), a.distribution(document["samples_ms"]))
        # Warm-up requests are sent and not counted.
        self.assertEqual(self.fake.sessions, 2 * (100 + a.LATENCY_WARMUP))

    def test_latency_refuses_fewer_samples_than_the_minimum(self):
        for samples in (99, 0, a.MAX_LATENCY_SAMPLES + 1):
            code, _, err = self.run_cmd(*self.latency_argv("central", samples=samples))
            self.assertEqual(code, 1)
            self.assertIn("latency needs between 100 and 10000 samples", err)
        self.assertEqual(self.fake.sessions, 0)
        self.assertFalse((self.dir / "latency-central.json").exists())

    def test_one_failed_latency_sample_fails_the_measurement(self):
        target = self.fake.target("/a/mcp")
        self.fake.fail_after = a.LATENCY_WARMUP + 40
        with self.assertRaisesRegex(a.CheckFailed, r"central route latency abandoned at sample 41 of 100 .*HTTP 503, want 200"):
            a.measure_latency(target, PROTOCOL, 100, "central", timeout=5)
        self.assertEqual(self.fake.sessions, a.LATENCY_WARMUP + 40)
        # A warm-up failure counts too, and so does a 200 the gateway produced itself.
        self.fake.sessions, self.fake.fail_after = 0, 3
        with self.assertRaisesRegex(a.CheckFailed, "abandoned at warm-up request 4 of 10"):
            a.measure_latency(target, PROTOCOL, 100, "direct", timeout=5)
        self.fake.fail_after = None
        # The fake releases a request's slot after it has answered, so the last
        # request above may still be counted; wait for it before pinning the count.
        deadline = time.monotonic() + 5
        while self.fake.in_flight.get("team-1", 0) and time.monotonic() < deadline:
            time.sleep(0.005)
        self.assertEqual(self.fake.in_flight.get("team-1", 0), 0)
        self.fake.cap = 1
        self.fake.in_flight["team-1"] = 1
        with self.assertRaisesRegex(a.CheckFailed, r"HTTP 429, want 200"):
            a.measure_latency(target, PROTOCOL, 100, "central", timeout=5)
        self.fake.cap, self.fake.in_flight["team-1"] = 0, 0
        self.fake.mark_relayed = True
        with self.assertRaisesRegex(a.CheckFailed, "carries X-MCP-Central-Gateway: 1"):
            a.measure_latency(target, PROTOCOL, 100, "central", timeout=5)
        code, _, err = self.run_cmd("latency", "--route", "direct", "--url", "http://127.0.0.1:9/a/mcp", "--protocol", PROTOCOL,
                                    "--samples", "100", "--timeout", "1", "--out", str(self.dir / "unreachable.json"))
        self.assertEqual(code, 1)
        self.assertIn("request failed before a response", err)
        self.assertFalse((self.dir / "unreachable.json").exists())

    def test_concurrent_streams_are_all_admitted_and_held_together(self):
        summary = a.run_stream_concurrency(self.fake.target("/a/mcp"), PROTOCOL, streams=6, hold=0.5, timeout=5)
        self.assertEqual((summary["requested"], summary["admitted"], summary["held"]), (6, 6, 6))
        self.assertEqual(self.fake.peak["team-1"], 6)
        self.assertGreaterEqual(summary["min_open_seconds"], 0.5)
        self.assertEqual(a.evaluate_stream_concurrency(summary), [])

    def test_a_refused_or_cut_stream_fails_the_concurrency_measurement(self):
        self.fake.cap = 4
        argv = ["stream-concurrency", "--url", self.fake.url("/a/mcp"), "--host", "mcp.test", "--protocol", PROTOCOL,
                "--streams", "6", "--hold", "0.5", "--timeout", "5", "--out", str(self.dir / "streams.json")]
        code, _, err = self.run_cmd(*argv)
        self.assertEqual(code, 1)
        self.assertIn("4 of 6 streams were admitted; the others: HTTP 429 tenant_limit_exceeded (in_flight)", err)
        recorded = json.loads((self.dir / "streams.json").read_text())
        self.assertEqual((recorded["requested"], recorded["held"]), (6, 0))
        self.fake.cap, self.fake.cut_stream = 0, True
        code, _, err = self.run_cmd(*argv)
        self.assertEqual(code, 1)
        self.assertIn("0 of 6 admitted streams delivered a frame and stayed open for 0.5s", err)

    def test_stream_count_above_one_replicas_share_is_refused_before_any_request(self):
        code, _, err = self.run_cmd("stream-concurrency", "--url", self.fake.url("/a/mcp"), "--protocol", PROTOCOL,
                                    "--streams", "129", "--tenant-max-in-flight", "256", "--replica-count", "2")
        self.assertEqual(code, 1)
        self.assertIn("129 streams exceed the 128 in-flight requests one replica admits per tenant", err)
        self.assertEqual(self.fake.sessions, 0)

    def test_measurement_command_writes_the_result_and_applies_the_ceiling(self):
        self.assertEqual(self.run_cmd(*self.latency_argv("central"))[0], 0)
        self.assertEqual(self.run_cmd(*self.latency_argv("direct"))[0], 0)
        streams = self.dir / "streams.json"
        code, out, err = self.run_cmd(
            "stream-concurrency", "--url", self.fake.url("/a/mcp"), "--host", "mcp.test", "--protocol", PROTOCOL,
            "--streams", "3", "--hold", "0.5", "--tenant-max-in-flight", "256", "--replica-count", "2", "--out", str(streams))
        self.assertEqual((code, out), (0, "3 concurrent event stream(s) admitted and held open together for 0.5s\n"), err)
        argv = ["measurement", "--central", str(self.dir / "latency-central.json"),
                "--direct", str(self.dir / "latency-direct.json"), "--streams", str(streams), "--gateway-replicas", "2",
                "--replica-count", "2", "--tenant-max-in-flight", "256", "--out", str(self.dir / "measurement.json")]
        code, out, err = self.run_cmd(*argv, "--max-p50-delta-ms", "100")
        self.assertEqual(code, 0, err)
        self.assertEqual(out.count("\n"), 1)
        self.assertRegex(out, r"^Kind, 2 gateway replica\(s\), n=100 per route: central p50/p95/p99 ")
        report = json.loads((self.dir / "measurement.json").read_text())
        self.assertEqual((report["environment"]["cluster"], report["environment"]["gateway_replicas"],
                          report["latency"]["central"]["n"], report["latency"]["direct"]["n"], report["streams"]["held"]),
                         ("kind", 2, 100, 100, 3))
        # Over the ceiling the result is still written, then the command fails.
        slow = json.loads((self.dir / "latency-central.json").read_text())
        slow["samples_ms"] = [value + 50 for value in slow["samples_ms"]]
        slow.update(a.distribution(slow["samples_ms"]))
        (self.dir / "latency-central.json").write_text(json.dumps(slow))
        (self.dir / "measurement.json").unlink()
        code, out, err = self.run_cmd(*argv, "--max-p50-delta-ms", "5")
        self.assertEqual(code, 1)
        self.assertIn("over the 5 ms ceiling", err)
        self.assertIn("Not a capacity result.", out)
        self.assertTrue(json.loads((self.dir / "measurement.json").read_text())["ceiling"]["exceeded"])
        # An unknown tenant limit is recorded as null, not as a number.
        self.assertEqual(self.run_cmd(*[("-1" if value == "256" else value) for value in argv], "--max-p50-delta-ms", "500")[0], 0)
        self.assertIsNone(json.loads((self.dir / "measurement.json").read_text())["environment"]["tenant_max_in_flight"])


if __name__ == "__main__":
    unittest.main()
