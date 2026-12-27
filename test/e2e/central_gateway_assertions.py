#!/usr/bin/env python3
"""Probes and assertions for the central-gateway QA scenario (scenarios/central-gateway.sh).

Every subcommand prints the failed check to stderr and exits 1. Requests carry
no credentials: the scenario only needs to tell a response the central gateway
produced itself (`X-MCP-Central-Gateway: 1`) from one a sidecar produced.
"""
import argparse
import hashlib
import http.client
import json
import math
import re
import socket
import ssl
import sys
import threading
import time
import urllib.parse

MARKER_HEADER = "x-mcp-central-gateway"
CENTRAL_SERVICE = "mcp-central-gateway"
CENTRAL_PORT = 8092
ROUTES_KEY = "routes.json"
REVISION_ANNOTATION = "mcpruntime.org/routes-revision"
SERVER_NAME_LABEL = "mcpruntime.org/server-name"
SERVER_NAMESPACE_LABEL = "mcpruntime.org/server-namespace"
SERVER_UID_LABEL = "mcpruntime.org/server-uid"
CENTRAL_ROUTE_LABEL = "mcpruntime.org/central-route"
REQUESTS_METRIC = "mcp_central_gateway_requests_total"
TRANSPORT_ERRORS = (OSError, http.client.HTTPException)
# Latency measurement: below 100 samples p99 is only the slowest request.
MIN_LATENCY_SAMPLES = 100
MAX_LATENCY_SAMPLES = 10000
LATENCY_WARMUP = 10
MEASUREMENT_NOTE = ("Recorded on a disposable Kind cluster through kubectl port-forward. The two routes are measured "
                    "minutes apart, either side of an operator rollout. Not a capacity or production latency result.")


class CheckFailed(Exception):
    """A scenario assertion did not hold."""


def read_json(path):
    with open(path, encoding="utf-8") as handle:
        return json.load(handle)


def write_json(path, document):
    if not path:
        return
    with open(path, "w", encoding="utf-8") as handle:
        json.dump(document, handle, indent=2, sort_keys=True)
        handle.write("\n")


# --- HTTP ------------------------------------------------------------------


def _connect(url, timeout):
    parsed = urllib.parse.urlsplit(url)
    port = parsed.port or (443 if parsed.scheme == "https" else 80)
    if parsed.scheme == "https":
        # The Kind Traefik port-forward serves its local default certificate.
        connection = http.client.HTTPSConnection(
            parsed.hostname, port, timeout=timeout, context=ssl._create_unverified_context()
        )
    else:
        connection = http.client.HTTPConnection(parsed.hostname, port, timeout=timeout)
    target = parsed.path or "/"
    if parsed.query:
        target += "?" + parsed.query
    return connection, target, parsed.netloc


def _send(connection, target, netloc, method, host, headers, body):
    connection.putrequest(method, target, skip_host=True, skip_accept_encoding=True)
    connection.putheader("Host", host or netloc)
    for name, value in (headers or {}).items():
        connection.putheader(name, value)
    data = body.encode() if isinstance(body, str) else body
    if data is not None:
        connection.putheader("Content-Length", str(len(data)))
    connection.endheaders(data)
    return connection.getresponse()


def _headers_of(response):
    return {name.lower(): value for name, value in response.getheaders()}


def http_call(url, method="POST", host="", headers=None, body=None, timeout=10.0):
    """Send one request and return {"status", "headers", "body"}; header names are lower case."""
    connection, target, netloc = _connect(url, timeout)
    try:
        response = _send(connection, target, netloc, method, host, headers, body)
        return {
            "status": response.status,
            "headers": _headers_of(response),
            "body": response.read().decode("utf-8", "replace"),
        }
    finally:
        connection.close()


def try_call(*args, **kwargs):
    """http_call that reports a transport failure as status 0 instead of raising."""
    try:
        return http_call(*args, **kwargs)
    except TRANSPORT_ERRORS as error:
        return {"status": 0, "headers": {}, "body": "", "transport_error": type(error).__name__ + ": " + str(error)}


def mcp_headers(protocol, session="", extra=None):
    headers = {
        "content-type": "application/json",
        "accept": "application/json, text/event-stream",
        "Mcp-Protocol-Version": protocol,
    }
    if session:
        headers["Mcp-Session-Id"] = session
    headers.update(extra or {})
    return headers


def initialize_body(protocol):
    return json.dumps({
        "jsonrpc": "2.0",
        "id": 1,
        "method": "initialize",
        "params": {
            "protocolVersion": protocol,
            "capabilities": {},
            "clientInfo": {"name": "central-gateway-e2e", "version": "1"},
        },
    })


def initialize(target, protocol, extra=None, timeout=10.0, tolerate_transport=False):
    call = try_call if tolerate_transport else http_call
    return call(target["url"], "POST", target["host"], mcp_headers(protocol, extra=extra), initialize_body(protocol), timeout)


# --- Reading a response ----------------------------------------------------


def has_marker(result):
    return result.get("headers", {}).get(MARKER_HEADER) == "1"


def gateway_denial(result):
    """Return (error, limit) of a response the central gateway produced itself, else ("", "")."""
    if not has_marker(result):
        return "", ""
    try:
        document = json.loads(result.get("body") or "")
    except ValueError:
        return "", ""
    if not isinstance(document, dict):
        return "", ""
    return str(document.get("error", "")), str(document.get("limit", ""))


def summarize(result):
    error, limit = gateway_denial(result)
    summary = {
        "status": result.get("status", 0),
        "marker": has_marker(result),
        "error": error,
        "limit": limit,
        "retry_after": result.get("headers", {}).get("retry-after", ""),
    }
    if result.get("transport_error"):
        summary["transport_error"] = result["transport_error"]
    return summary


def is_tenant_limit(summary):
    return (
        summary["status"] == 429
        and summary["marker"]
        and summary["error"] == "tenant_limit_exceeded"
        and bool(summary["retry_after"])
    )


def denial_reason(body):
    """Reduce a sidecar denial body to its stable reason fields, ignoring per-request values."""
    try:
        document = json.loads(body)
    except ValueError:
        return body.strip()[:200]
    found = []

    def walk(node):
        if isinstance(node, dict):
            for key in ("reason", "error", "code"):
                value = node.get(key)
                if isinstance(value, (str, int)) and not isinstance(value, bool):
                    found.append("%s=%s" % (key, value))
            for value in node.values():
                walk(value)
        elif isinstance(node, list):
            for value in node:
                walk(value)

    walk(document)
    return ";".join(found)


def check_response(result, statuses=(), marker="", error="", headers=None, present=()):
    """Raise CheckFailed unless result meets every stated expectation."""
    if result.get("transport_error"):
        raise CheckFailed("request failed before a response: " + result["transport_error"])
    summary = summarize(result)
    if statuses and result["status"] not in statuses:
        raise CheckFailed("HTTP %s, want %s: %s" % (
            result["status"], " or ".join(str(status) for status in statuses), result["body"][:300]))
    if marker == "present" and not summary["marker"]:
        raise CheckFailed("response has no X-MCP-Central-Gateway: 1, so the central gateway did not produce it")
    if marker == "absent" and summary["marker"]:
        raise CheckFailed("response carries X-MCP-Central-Gateway: 1 (%s), want a relayed sidecar response" % summary["error"])
    if error and summary["error"] != error:
        raise CheckFailed("gateway error %r, want %r: %s" % (summary["error"], error, result["body"][:300]))
    for name, value in (headers or {}).items():
        actual = result["headers"].get(name.lower(), "")
        if actual != value:
            raise CheckFailed("header %s is %r, want %r" % (name, actual, value))
    for name in present:
        if not result["headers"].get(name.lower()):
            raise CheckFailed("response has no %s header" % name)


# --- Kubernetes objects ----------------------------------------------------


def route_table(configmap):
    """Return (routes, raw bytes, revision annotation) of the route table ConfigMap."""
    raw = (configmap.get("data") or {}).get(ROUTES_KEY)
    if raw is None:
        raise CheckFailed("route table ConfigMap has no %s key" % ROUTES_KEY)
    try:
        document = json.loads(raw)
    except ValueError as error:
        raise CheckFailed("%s is not JSON: %s" % (ROUTES_KEY, error))
    if not isinstance(document, dict) or document.get("version") != 1 or not isinstance(document.get("routes"), list):
        raise CheckFailed("%s is not a version 1 route table" % ROUTES_KEY)
    revision = (configmap.get("metadata", {}).get("annotations") or {}).get(REVISION_ANNOTATION, "")
    return document["routes"], raw.encode("utf-8"), revision


def check_route_table(configmap, expected=None, expect_empty=False):
    """expected maps "namespace/name" to the MCPServer UID the entry must carry."""
    routes, raw, revision = route_table(configmap)
    digest = "sha256:" + hashlib.sha256(raw).hexdigest()
    if revision != digest:
        raise CheckFailed("route table revision annotation is %r, want %s (hash of %s)" % (revision, digest, ROUTES_KEY))
    if expect_empty and routes:
        listed = ", ".join("%s/%s" % (route.get("namespace"), route.get("name")) for route in routes)
        raise CheckFailed("route table still lists " + listed)
    by_server = {"%s/%s" % (route.get("namespace"), route.get("name")): route for route in routes}
    for server, uid in (expected or {}).items():
        route = by_server.get(server)
        if route is None:
            raise CheckFailed("route table does not list %s" % server)
        if route.get("uid") != uid:
            raise CheckFailed("route table lists %s with uid %r, want the MCPServer UID %s" % (server, route.get("uid"), uid))
        for field in ("tenant", "pathPrefix", "target"):
            if not route.get(field):
                raise CheckFailed("route table entry of %s has no %s" % (server, field))
    return routes


def route_of(routes, server):
    for route in routes:
        if "%s/%s" % (route.get("namespace"), route.get("name")) == server:
            return route
    raise CheckFailed("route table does not list %s" % server)


def target_of(route, origin, default_host):
    return {
        "server": "%s/%s" % (route["namespace"], route["name"]),
        "tenant": route["tenant"],
        "url": origin.rstrip("/") + route["pathPrefix"],
        "host": route.get("host") or default_host,
    }


def central_routes_of(route_list, name, namespace):
    return [
        item for item in route_list.get("items", [])
        if (item.get("metadata", {}).get("labels") or {}).get(CENTRAL_ROUTE_LABEL) == "true"
        and item["metadata"]["labels"].get(SERVER_NAME_LABEL) == name
        and item["metadata"]["labels"].get(SERVER_NAMESPACE_LABEL) == namespace
    ]


def origin_of(route_list, route, http_origin, https_origin):
    """Local origin that reaches a server's route: the TLS forward when the route is on websecure."""
    items = central_routes_of(route_list, route["name"], route["namespace"])
    if not items:
        raise CheckFailed("no central IngressRoute for %s/%s" % (route["namespace"], route["name"]))
    entry_points = (items[0].get("spec") or {}).get("entryPoints") or []
    if https_origin and "websecure" in entry_points:
        return https_origin
    if not http_origin:
        raise CheckFailed("%s/%s is served on %s and no matching local origin was given" % (
            route["namespace"], route["name"], ",".join(entry_points) or "the default entry point"))
    return http_origin


def check_central_route(route_list, name, namespace, uid, platform_namespace):
    """Check the labelled IngressRoute of one server and return its entry points."""
    items = central_routes_of(route_list, name, namespace)
    if len(items) != 1:
        raise CheckFailed("want exactly one central IngressRoute for %s/%s, found %d" % (namespace, name, len(items)))
    item = items[0]
    if item["metadata"].get("namespace") != platform_namespace:
        raise CheckFailed("central IngressRoute %s is in namespace %s, want %s" % (
            item["metadata"].get("name"), item["metadata"].get("namespace"), platform_namespace))
    if item["metadata"]["labels"].get(SERVER_UID_LABEL) != uid:
        raise CheckFailed("central IngressRoute %s carries server uid %r, want %s" % (
            item["metadata"].get("name"), item["metadata"]["labels"].get(SERVER_UID_LABEL), uid))
    spec = item.get("spec") or {}
    rules = spec.get("routes") or []
    if not rules:
        raise CheckFailed("central IngressRoute %s has no routes" % item["metadata"].get("name"))
    for rule in rules:
        services = rule.get("services") or []
        if not services:
            raise CheckFailed("central IngressRoute rule %r has no backend" % rule.get("match"))
        for service in services:
            if service.get("name") != CENTRAL_SERVICE or int(service.get("port", 0)) != CENTRAL_PORT:
                raise CheckFailed("central IngressRoute rule %r routes to %s:%s, want %s:%d" % (
                    rule.get("match"), service.get("name"), service.get("port"), CENTRAL_SERVICE, CENTRAL_PORT))
    return list(spec.get("entryPoints") or [])


def ready_pods(pod_list):
    """Names of pods that are Ready and not being deleted."""
    names = []
    for item in pod_list.get("items", []):
        if item.get("metadata", {}).get("deletionTimestamp"):
            continue
        conditions = item.get("status", {}).get("conditions") or []
        if any(condition.get("type") == "Ready" and condition.get("status") == "True" for condition in conditions):
            names.append(item["metadata"]["name"])
    return sorted(names)


def check_served_table(configmap, statuses):
    """Every gateway pod must serve the revision and route count of the ConfigMap."""
    routes, _, revision = route_table(configmap)
    if not statuses:
        raise CheckFailed("no central gateway pod reported its route table")
    for status in statuses:
        if status.get("revision") != revision:
            raise CheckFailed("a central gateway pod serves route table %r, want %s" % (status.get("revision"), revision))
        if status.get("routes") != len(routes):
            raise CheckFailed("a central gateway pod serves %r routes, want %d" % (status.get("routes"), len(routes)))


# --- Metrics and traces ----------------------------------------------------

_SAMPLE = re.compile(r"^([a-zA-Z_:][a-zA-Z0-9_:]*)\{(.*)\}\s+(\S+)")
_LABEL = re.compile(r'([a-zA-Z_][a-zA-Z0-9_]*)="((?:[^"\\]|\\.)*)"')


def requests_by_tenant(text, outcome):
    """Sum mcp_central_gateway_requests_total for one outcome, keyed by tenant label."""
    totals = {}
    for line in text.splitlines():
        match = _SAMPLE.match(line)
        if not match or match.group(1) != REQUESTS_METRIC:
            continue
        labels = dict(_LABEL.findall(match.group(2)))
        if labels.get("outcome") != outcome:
            continue
        try:
            value = float(match.group(3))
        except ValueError:
            continue
        totals[labels.get("tenant", "")] = totals.get(labels.get("tenant", ""), 0.0) + value
    return totals


def check_tenant_metric(texts, tenant, outcome):
    totals = {}
    for text in texts:
        for name, value in requests_by_tenant(text, outcome).items():
            totals[name] = totals.get(name, 0.0) + value
    if totals.get(tenant, 0.0) <= 0:
        raise CheckFailed("%s has no %s sample for tenant %s" % (REQUESTS_METRIC, outcome, tenant))
    others = sorted(name for name, value in totals.items() if name != tenant and value > 0)
    if others:
        raise CheckFailed("tenants other than %s were limited: %s" % (tenant, ", ".join(others)))
    return totals


def trace_services(document):
    """service.name values of a Tempo trace document (OTLP JSON, either field spelling)."""
    names = set()
    for batch in document.get("batches") or document.get("resourceSpans") or []:
        for attribute in (batch.get("resource") or {}).get("attributes") or []:
            if attribute.get("key") == "service.name":
                value = attribute.get("value") or {}
                names.add(value.get("stringValue") or value.get("string_value") or "")
    names.discard("")
    return sorted(names)


# --- Live probes -----------------------------------------------------------


def session_of(result, what):
    session = result.get("headers", {}).get("mcp-session-id", "")
    if result.get("status") != 200 or not session:
        raise CheckFailed("%s: initialize returned HTTP %s without a usable Mcp-Session-Id: %s" % (
            what, result.get("status"), result.get("body", "")[:300]))
    return session


def open_stream(target, protocol, session, timeout):
    """Open the session's GET stream. Returns (summary, connection); the connection is None unless held."""
    connection, path, netloc = _connect(target["url"], timeout)
    headers = {"accept": "text/event-stream", "Mcp-Protocol-Version": protocol, "Mcp-Session-Id": session}
    try:
        response = _send(connection, path, netloc, "GET", target["host"], headers, None)
        result = {"status": response.status, "headers": _headers_of(response), "body": ""}
        if response.status == 200:
            summary = summarize(result)
            summary["held"] = True
            return summary, connection
        result["body"] = response.read().decode("utf-8", "replace")
    except TRANSPORT_ERRORS as error:
        connection.close()
        return {"status": 0, "marker": False, "error": "", "limit": "", "retry_after": "", "held": False,
                "transport_error": type(error).__name__ + ": " + str(error)}, None
    connection.close()
    summary = summarize(result)
    summary["held"] = False
    return summary, None


def run_shared_limit(target_a, target_b, others, protocol, streams, probes, timeout=10.0):
    """Hold GET streams on server A, then probe A, B and other tenants one request at a time.

    Sessions are created before any stream is opened, so the stream requests
    reach the gateway replicas back to back and fill each replica's share.
    The probes are sequential and finish at once: a probe can only be refused
    for `in_flight` by the streams held on server A.
    """
    sessions = [session_of(initialize(target_a, protocol, timeout=timeout), "server A") for _ in range(streams)]
    summary = {"streams": [], "a": [], "b": [], "other": []}
    held = []
    try:
        for session in sessions:
            opened, connection = open_stream(target_a, protocol, session, timeout)
            summary["streams"].append(opened)
            if connection is not None:
                held.append(connection)
        for _ in range(probes):
            summary["a"].append(summarize(initialize(target_a, protocol, timeout=timeout, tolerate_transport=True)))
        for _ in range(probes):
            summary["b"].append(summarize(initialize(target_b, protocol, timeout=timeout, tolerate_transport=True)))
        for other in others:
            for _ in range(probes):
                probe = summarize(initialize(other, protocol, timeout=timeout, tolerate_transport=True))
                probe["server"], probe["tenant"] = other["server"], other["tenant"]
                summary["other"].append(probe)
    finally:
        for connection in held:
            connection.close()
    return summary


def evaluate_shared_limit(summary):
    """Return the list of failed expectations of a run_shared_limit summary (empty when it passed)."""
    problems = []
    if not any(stream.get("held") for stream in summary["streams"]):
        problems.append("no stream on server A was admitted, so nothing held the tenant's in-flight share")
    if not any(is_tenant_limit(entry) for entry in summary["streams"] + summary["a"]):
        problems.append("server A's route never returned 429 tenant_limit_exceeded with "
                        "X-MCP-Central-Gateway: 1 and Retry-After")
    shared = [entry for entry in summary["b"] if is_tenant_limit(entry)]
    if not shared:
        problems.append("server B's route never returned 429 tenant_limit_exceeded while server A held the "
                        "tenant's streams: the limit is not shared across the tenant's servers")
    elif not any(entry["limit"] == "in_flight" for entry in shared):
        problems.append("server B was limited by %s, want in_flight (held by server A's streams)" % shared[0]["limit"])
    limited = sorted({entry["server"] for entry in summary["other"] if entry["status"] == 429 and entry["marker"]})
    if limited:
        problems.append("a server of another tenant was limited: " + ", ".join(limited))
    return problems


def describe_shared_limit(summary):
    def ratio(entries):
        return "%d/%d" % (sum(1 for entry in entries if is_tenant_limit(entry)), len(entries))
    return "streams held=%d refused=%s; probes refused: server A %s, server B %s, other tenants %s" % (
        sum(1 for stream in summary["streams"] if stream.get("held")), ratio(summary["streams"]),
        ratio(summary["a"]), ratio(summary["b"]), ratio(summary["other"]))


def run_isolation(target_a, target_b, protocol, deadline, interval, timeout=10.0, sleep=time.sleep, clock=time.monotonic):
    """Call B until its breaker answers 503 target_unavailable; A must answer 200 on every round.

    Before the breaker opens B answers 502 target_unreachable (or its last
    healthy response while the pod terminates); those rounds are recorded and
    retried until the deadline.
    """
    summary = {"b": [], "a_ok": 0, "a_transport_errors": 0, "open": False}
    end = clock() + deadline
    consecutive = 0
    while True:
        b = summarize(initialize(target_b, protocol, timeout=timeout, tolerate_transport=True))
        summary["b"].append("%s%s" % (b["status"], ":" + b["error"] if b["error"] else ""))
        opened = b["status"] == 503 and b["error"] == "target_unavailable" and b["marker"] and bool(b["retry_after"])
        a = initialize(target_a, protocol, timeout=timeout, tolerate_transport=True)
        if a.get("transport_error"):
            consecutive += 1
            summary["a_transport_errors"] += 1
            if consecutive >= 3:
                raise CheckFailed("server A could not be reached three times in a row: " + a["transport_error"])
        else:
            consecutive = 0
            if a["status"] != 200 or has_marker(a):
                raise CheckFailed("server A was affected while server B was unavailable: HTTP %s %s (server B: %s)" % (
                    a["status"], a["body"][:200], ", ".join(summary["b"][-5:])))
            summary["a_ok"] += 1
            if opened:
                summary["open"] = True
                return summary
        if clock() >= end:
            raise CheckFailed("server B never returned 503 target_unavailable with X-MCP-Central-Gateway: 1 and "
                              "Retry-After within %ss; saw %s" % (deadline, ", ".join(summary["b"][-12:])))
        sleep(interval)


def run_forged(target, protocol, header_name, header_value, timeout=10.0):
    """A caller-supplied verified-identity header must change nothing about an unauthenticated call."""
    session = session_of(initialize(target, protocol, timeout=timeout), "forged identity")
    call = json.dumps({"jsonrpc": "2.0", "id": 2, "method": "tools/call", "params": {"name": "aaa-ping", "arguments": {}}})
    plain = http_call(target["url"], "POST", target["host"], mcp_headers(protocol, session), call, timeout)
    forged = http_call(target["url"], "POST", target["host"],
                       mcp_headers(protocol, session, {header_name: header_value}), call, timeout)
    summary = {
        "plain": {"status": plain["status"], "reason": denial_reason(plain["body"]), "marker": has_marker(plain)},
        "forged": {"status": forged["status"], "reason": denial_reason(forged["body"]), "marker": has_marker(forged)},
    }
    if plain["status"] not in (401, 403):
        raise CheckFailed("a tool call without identity returned HTTP %s, want 401 or 403; the route is not "
                          "identity-protected, so the forged-identity check proves nothing" % plain["status"])
    if forged["status"] == 200 or forged["status"] != plain["status"]:
        raise CheckFailed("a forged %s changed the answer: HTTP %s with the header, HTTP %s without it" % (
            header_name, forged["status"], plain["status"]))
    if summary["forged"]["reason"] != summary["plain"]["reason"]:
        raise CheckFailed("a forged %s changed the denial: %r with the header, %r without it" % (
            header_name, summary["forged"]["reason"], summary["plain"]["reason"]))
    if summary["plain"]["marker"] or summary["forged"]["marker"]:
        raise CheckFailed("the denial came from the central gateway, want the sidecar's own decision")
    return summary


def run_tool_call(target, protocol, tool, expect_text, timeout=20.0):
    """Initialize and call one tool; used through a proxy that already carries an enrolled identity."""
    session = session_of(initialize(target, protocol, timeout=timeout, tolerate_transport=True), "tool call")
    headers = mcp_headers(protocol, session)
    http_call(target["url"], "POST", target["host"], headers,
              json.dumps({"jsonrpc": "2.0", "method": "notifications/initialized"}), timeout)
    result = http_call(target["url"], "POST", target["host"], headers, json.dumps(
        {"jsonrpc": "2.0", "id": 2, "method": "tools/call", "params": {"name": tool, "arguments": {}}}), timeout)
    if result["status"] != 200:
        raise CheckFailed("tool %s returned HTTP %s%s: %s" % (
            tool, result["status"], " from the central gateway" if has_marker(result) else "", result["body"][:300]))
    if expect_text not in result["body"]:
        raise CheckFailed("tool %s answered without %r: %s" % (tool, expect_text, result["body"][:300]))
    return {"status": result["status"], "marker": has_marker(result)}


def _read_held(response, hold):
    """Read an open stream whose socket timeout is `hold`. Returns (bytes received, cut)."""
    received = b""
    limit = time.monotonic() + 4 * hold
    while time.monotonic() < limit:
        try:
            chunk = response.read1(65536)
        except (socket.timeout, TimeoutError):
            break  # nothing for `hold` seconds and no end of stream: still open
        if not chunk:
            return received, True
        received += chunk
    return received, False


def _frames(received):
    text = received.decode("utf-8", "replace").replace("\r\n", "\n")
    return len([frame for frame in text.split("\n\n") if frame.strip()])


def run_stream(target, protocol, hold, timeout=10.0):
    """Open the session's SSE stream through the route and require it to stay open for `hold` seconds."""
    session = session_of(initialize(target, protocol, timeout=timeout), "stream")
    # One timeout serves both reads: the first frame must arrive within `hold`
    # seconds, and the read that follows must then block for all of them.
    connection, path, netloc = _connect(target["url"], hold)
    headers = {"accept": "text/event-stream", "Mcp-Protocol-Version": protocol, "Mcp-Session-Id": session}
    summary = {"status": 0, "content_type": "", "frames": 0, "data_events": 0, "bytes": 0, "cut": False}
    try:
        response = _send(connection, path, netloc, "GET", target["host"], headers, None)
        result = {"status": response.status, "headers": _headers_of(response), "body": ""}
        summary["status"] = response.status
        summary["content_type"] = result["headers"].get("content-type", "")
        if response.status != 200:
            result["body"] = response.read().decode("utf-8", "replace")
            raise CheckFailed("GET stream returned HTTP %s%s: %s" % (
                response.status, " from the central gateway" if has_marker(result) else "", result["body"][:300]))
        if has_marker(result):
            raise CheckFailed("GET stream response carries X-MCP-Central-Gateway: 1, want the relayed stream")
        if not summary["content_type"].lower().startswith("text/event-stream"):
            raise CheckFailed("GET stream has content type %r, want text/event-stream" % summary["content_type"])
        received, summary["cut"] = _read_held(response, hold)
        text = received.decode("utf-8", "replace").replace("\r\n", "\n")
        summary["bytes"] = len(received)
        summary["frames"] = _frames(received)
        summary["data_events"] = len([line for line in text.split("\n") if line.startswith("data:")])
    except TRANSPORT_ERRORS as error:
        raise CheckFailed("GET stream failed: %s: %s" % (type(error).__name__, error))
    finally:
        connection.close()
    if summary["frames"] < 1:
        raise CheckFailed("GET stream delivered no SSE frame%s" % (" before it ended" if summary["cut"] else ""))
    if summary["cut"]:
        raise CheckFailed("GET stream was cut after %d frame(s); it must stay open for %ss" % (summary["frames"], hold))
    return summary


# --- Measurement -----------------------------------------------------------
# These numbers describe one Kind run. They are recorded for comparison of the
# central and the direct route on the same cluster, never as capacity.


def distribution(values):
    """n, p50, p95 and p99 by the lower nearest-rank rule of hack/qa/perf_suite.py."""
    if not values or any(type(value) not in (int, float) or not math.isfinite(value) or value < 0 for value in values):
        raise CheckFailed("missing, negative or non-finite latency samples")
    ordered = sorted(values)
    result = {"n": len(ordered)}
    for quantile in (50, 95, 99):
        result["p%d" % quantile] = ordered[int(quantile / 100 * (len(ordered) - 1))]
    return result


def measure_latency(target, protocol, samples, route, timeout=10.0, clock=time.perf_counter):
    """Time `samples` sequential initialize requests, one new connection each.

    Every request, warm-up included, must be a relayed 200. The first one that
    is not ends the measurement: a failed sample is never dropped or retried.
    """
    if type(samples) is not int or not MIN_LATENCY_SAMPLES <= samples <= MAX_LATENCY_SAMPLES:
        raise CheckFailed("latency needs between %d and %d samples, got %r" % (
            MIN_LATENCY_SAMPLES, MAX_LATENCY_SAMPLES, samples))

    def one(label):
        started = clock()
        result = initialize(target, protocol, timeout=timeout, tolerate_transport=True)
        elapsed = (clock() - started) * 1000
        try:
            check_response(result, (200,), "absent")
        except CheckFailed as error:
            raise CheckFailed("%s route latency abandoned at %s (a failed request is never dropped): %s" % (
                route, label, error))
        return round(elapsed, 3)

    for index in range(LATENCY_WARMUP):
        one("warm-up request %d of %d" % (index + 1, LATENCY_WARMUP))
    values = [one("sample %d of %d" % (index + 1, samples)) for index in range(samples)]
    document = {"route": route, "request": "initialize", "connection": "new connection per request",
                "warmup": LATENCY_WARMUP, "errors": 0}
    document.update(distribution(values))
    document["samples_ms"] = values
    return document


def validate_latency(document, route):
    """Re-derive the percentiles a latency file claims from its raw samples."""
    if not isinstance(document, dict) or document.get("route") != route:
        raise CheckFailed("the %s latency file does not describe the %s route" % (route, route))
    if document.get("errors") != 0 or type(document.get("errors")) is not int:
        raise CheckFailed("the %s latency file records failed requests; they cannot be a measurement" % route)
    samples = document.get("samples_ms")
    if not isinstance(samples, list) or type(document.get("n")) is not int or document["n"] != len(samples):
        raise CheckFailed("the %s latency file has a missing or inconsistent sample count" % route)
    if len(samples) < MIN_LATENCY_SAMPLES:
        raise CheckFailed("the %s route has %d latency samples, want at least %d" % (route, len(samples), MIN_LATENCY_SAMPLES))
    stats = distribution(samples)
    if any(type(document.get(key)) not in (int, float) or document[key] != stats[key] for key in ("p50", "p95", "p99")):
        raise CheckFailed("the %s latency percentiles do not match the recorded samples" % route)
    return stats


def stream_share(tenant_max_in_flight, replica_count):
    """In-flight requests one replica admits per tenant; 0 when the limit is off (0) or unknown (negative)."""
    if tenant_max_in_flight <= 0:
        return 0
    return -(-tenant_max_in_flight // max(replica_count, 1))


def run_stream_concurrency(target, protocol, streams, hold, timeout=10.0):
    """Open `streams` GET event streams at once and hold them together for `hold` seconds.

    Each stream has its own session. A barrier releases the streams only after
    every one of them was admitted with a relayed 200, so the count in the
    summary is of streams that were open at the same time.
    """
    if streams < 1:
        raise CheckFailed("stream concurrency needs at least one stream, got %d" % streams)
    sessions = [session_of(initialize(target, protocol, timeout=timeout), "stream concurrency") for _ in range(streams)]
    barrier = threading.Barrier(streams)
    entries = [{"status": 0, "marker": False, "error": "", "limit": "", "admitted": False, "held": False,
                "frames": 0, "bytes": 0, "open_seconds": 0.0} for _ in sessions]

    def worker(entry, session):
        # As in run_stream, one socket timeout serves the header and the hold.
        connection, path, netloc = _connect(target["url"], hold)
        headers = {"accept": "text/event-stream", "Mcp-Protocol-Version": protocol, "Mcp-Session-Id": session}
        try:
            response = _send(connection, path, netloc, "GET", target["host"], headers, None)
            result = {"status": response.status, "headers": _headers_of(response), "body": ""}
            entry["status"] = response.status
            content_type = result["headers"].get("content-type", "")
            if response.status != 200:
                result["body"] = response.read().decode("utf-8", "replace")
            entry["marker"] = has_marker(result)
            entry["error"], entry["limit"] = gateway_denial(result)
            if response.status != 200 or entry["marker"] or not content_type.lower().startswith("text/event-stream"):
                barrier.abort()
                return
            entry["admitted"] = True
            barrier.wait(hold + timeout)
            started = time.monotonic()
            received, cut = _read_held(response, hold)
            entry["open_seconds"] = round(time.monotonic() - started, 3)
            entry["bytes"], entry["frames"] = len(received), _frames(received)
            entry["held"] = not cut and entry["frames"] >= 1
        except threading.BrokenBarrierError:
            pass  # another stream was not admitted; this one is closed unheld
        except TRANSPORT_ERRORS as error:
            entry["transport_error"] = type(error).__name__ + ": " + str(error)
            barrier.abort()
        finally:
            connection.close()

    threads = [threading.Thread(target=worker, args=pair, daemon=True) for pair in zip(entries, sessions)]
    for thread in threads:
        thread.start()
    for thread in threads:
        thread.join()
    held = [entry for entry in entries if entry["held"]]
    return {
        "requested": streams,
        "admitted": sum(1 for entry in entries if entry["admitted"]),
        "held": len(held),
        "hold_seconds": hold,
        "min_open_seconds": min(entry["open_seconds"] for entry in held) if held else 0.0,
        "streams": entries,
    }


def evaluate_stream_concurrency(summary):
    """Return the failed expectations of a run_stream_concurrency summary (empty when it passed)."""
    if summary["held"] == summary["requested"]:
        return []
    refused = [entry for entry in summary["streams"] if not entry["admitted"]]
    if refused:
        seen = set()
        for entry in refused:
            answer = "HTTP %s" % entry["status"] + (" " + entry["error"] if entry["error"] else "")
            seen.add(entry.get("transport_error") or answer + (" (%s)" % entry["limit"] if entry["limit"] else ""))
        return ["%d of %d streams were admitted; the others: %s" % (
            summary["admitted"], summary["requested"], ", ".join(sorted(seen)))]
    return ["%d of %d admitted streams delivered a frame and stayed open for %ss" % (
        summary["held"], summary["requested"], summary["hold_seconds"])]


def build_measurement(central, direct, streams, environment, max_p50_delta_ms, recorded_at=""):
    """Combine both latency files and the stream summary into the recorded result."""
    if type(max_p50_delta_ms) not in (int, float) or not math.isfinite(max_p50_delta_ms) or max_p50_delta_ms <= 0:
        raise CheckFailed("the p50 delta ceiling must be a positive number of milliseconds, got %r" % (max_p50_delta_ms,))
    stats = {"central": validate_latency(central, "central"), "direct": validate_latency(direct, "direct")}
    if stats["central"]["n"] != stats["direct"]["n"]:
        raise CheckFailed("the routes were measured with different sample counts: central %d, direct %d" % (
            stats["central"]["n"], stats["direct"]["n"]))
    for field in ("request", "connection", "warmup"):
        if central.get(field) != direct.get(field):
            raise CheckFailed("the routes were not measured the same way: %s differs" % field)
    if (not isinstance(streams, dict) or type(streams.get("requested")) is not int or streams["requested"] < 1
            or streams.get("held") != streams["requested"]):
        raise CheckFailed("the stream summary does not record every requested stream as held")
    delta = {key: round(stats["central"][key] - stats["direct"][key], 3) for key in ("p50", "p95", "p99")}
    return {
        "schema": 1,
        "scenario": "central-gateway",
        "recorded_at": recorded_at,
        "environment": dict(environment, cluster="kind", capacity_result=False, note=MEASUREMENT_NOTE),
        "latency": {
            "request": central["request"],
            "connection": central["connection"],
            "warmup": central["warmup"],
            "min_samples": MIN_LATENCY_SAMPLES,
            "errors": 0,
            "central": stats["central"],
            "direct": stats["direct"],
            "central_minus_direct_ms": delta,
            "samples_ms": {"central": central["samples_ms"], "direct": direct["samples_ms"]},
        },
        "streams": {"requested": streams["requested"], "held": streams["held"],
                    "hold_seconds": streams.get("hold_seconds"), "min_open_seconds": streams.get("min_open_seconds")},
        "ceiling": {"metric": "central_minus_direct_ms.p50", "max_ms": max_p50_delta_ms,
                    "exceeded": delta["p50"] > max_p50_delta_ms},
    }


def describe_measurement(report):
    latency = report["latency"]

    def row(name):
        return "%s p50/p95/p99 %.1f/%.1f/%.1f ms" % (name, latency[name]["p50"], latency[name]["p95"], latency[name]["p99"])

    delta = latency["central_minus_direct_ms"]
    return ("Kind, %s gateway replica(s), n=%d per route: %s; %s; central minus direct %+.1f/%+.1f/%+.1f ms "
            "(p50 ceiling %g ms); %d concurrent stream(s) held %ss. Not a capacity result." % (
                report["environment"].get("gateway_replicas"), latency["central"]["n"], row("central"), row("direct"),
                delta["p50"], delta["p95"], delta["p99"], report["ceiling"]["max_ms"],
                report["streams"]["held"], report["streams"]["hold_seconds"]))


# --- Command line ----------------------------------------------------------


def _pairs(values, what):
    pairs = {}
    for value in values or []:
        name, separator, rest = value.partition("=")
        if not separator or not name:
            raise CheckFailed("%s must be NAME=VALUE, got %r" % (what, value))
        pairs[name] = rest
    return pairs


def _target(args, suffix=""):
    return {"url": getattr(args, "url" + suffix), "host": getattr(args, "host" + suffix) or ""}


def cmd_request(args):
    headers = _pairs(args.header, "--header")
    if args.initialize:
        headers = mcp_headers(args.protocol, extra=headers)
        body = initialize_body(args.protocol)
    else:
        body = args.body
    result = try_call(args.url, args.method, args.host, headers, body, args.timeout)
    write_json(args.out, result)
    check_response(result, tuple(args.expect_status or ()), args.expect_marker, args.expect_error,
                   _pairs(args.expect_header, "--expect-header"), tuple(args.expect_header_present or ()))
    if args.print_status:
        print(result["status"])


def cmd_routes(args):
    routes = check_route_table(read_json(args.configmap), _pairs(args.expect, "--expect"), args.expect_empty)
    print("route table lists %d server(s)" % len(routes))


def cmd_route_field(args):
    routes, _, _ = route_table(read_json(args.configmap))
    print(route_of(routes, args.server).get(args.field, ""))


def cmd_route_url(args):
    routes, _, _ = route_table(read_json(args.configmap))
    route = route_of(routes, args.server)
    print(origin_of(read_json(args.ingressroutes), route, args.http_origin, args.https_origin).rstrip("/") + route["pathPrefix"])


def cmd_ingressroute(args):
    entry_points = check_central_route(read_json(args.file), args.server_name, args.server_namespace, args.uid,
                                       args.platform_namespace)
    print(",".join(entry_points))


def cmd_ready_pods(args):
    for name in ready_pods(read_json(args.file)):
        print(name)


def cmd_served(args):
    check_served_table(read_json(args.configmap), [read_json(path) for path in args.status])
    print("%d central gateway pod(s) serve the route table of the ConfigMap" % len(args.status))


def cmd_shared_limit(args):
    routes, _, _ = route_table(read_json(args.configmap))
    route_list = read_json(args.ingressroutes)

    def target(route):
        return target_of(route, origin_of(route_list, route, args.http_origin, args.https_origin), args.default_host)

    target_a = target(route_of(routes, args.server_a))
    target_b = target(route_of(routes, args.server_b))
    if target_a["tenant"] != target_b["tenant"]:
        raise CheckFailed("%s (tenant %s) and %s (tenant %s) are not servers of one tenant" % (
            args.server_a, target_a["tenant"], args.server_b, target_b["tenant"]))
    others = [target(route) for route in routes if route["tenant"] != target_a["tenant"]]
    summary = run_shared_limit(target_a, target_b, others, args.protocol, args.streams, args.probes, args.timeout)
    summary["tenant"] = target_a["tenant"]
    summary["other_tenant_servers"] = [other["server"] for other in others]
    write_json(args.out, summary)
    print(describe_shared_limit(summary))
    problems = evaluate_shared_limit(summary)
    if problems:
        raise CheckFailed("; ".join(problems))


def cmd_isolation(args):
    summary = run_isolation(_target(args, "_a"), _target(args, "_b"), args.protocol, args.deadline, args.interval, args.timeout)
    write_json(args.out, summary)
    print("server B: %s; server A answered 200 on %d round(s)" % (", ".join(summary["b"][-8:]), summary["a_ok"]))


def cmd_forged(args):
    summary = run_forged(_target(args), args.protocol, args.header_name, args.header_value, args.timeout)
    write_json(args.out, summary)
    print("with and without %s: HTTP %s %s" % (args.header_name, summary["plain"]["status"], summary["plain"]["reason"]))


def cmd_stream(args):
    summary = run_stream(_target(args), args.protocol, args.hold, args.timeout)
    write_json(args.out, summary)
    print("stream stayed open for %ss after %d frame(s) (%d data event(s), %d bytes)" % (
        args.hold, summary["frames"], summary["data_events"], summary["bytes"]))


def cmd_tool_call(args):
    run_tool_call(_target(args), args.protocol, args.tool, args.expect_text, args.timeout)
    print("tool %s answered %r" % (args.tool, args.expect_text))


def cmd_metrics(args):
    texts = []
    for path in args.file:
        with open(path, encoding="utf-8", errors="replace") as handle:
            texts.append(handle.read())
    totals = check_tenant_metric(texts, args.tenant, args.outcome)
    print("%s{outcome=%s}: %s" % (REQUESTS_METRIC, args.outcome, ", ".join(
        "%s=%d" % (name or "(none)", value) for name, value in sorted(totals.items()))))


def cmd_trace_services(args):
    print(",".join(trace_services(read_json(args.file))))


def cmd_latency(args):
    document = measure_latency(_target(args), args.protocol, args.samples, args.route, args.timeout)
    write_json(args.out, document)
    print("%s route: n=%d p50=%.1f ms p95=%.1f ms p99=%.1f ms, 0 failed" % (
        args.route, document["n"], document["p50"], document["p95"], document["p99"]))


def cmd_stream_concurrency(args):
    share = stream_share(args.tenant_max_in_flight, args.replica_count)
    if share and args.streams > share:
        raise CheckFailed("%d streams exceed the %d in-flight requests one replica admits per tenant "
                          "(TENANT_MAX_IN_FLIGHT=%d over REPLICA_COUNT=%d): that would test the limit, "
                          "not the streams carried" % (args.streams, share, args.tenant_max_in_flight, args.replica_count))
    summary = run_stream_concurrency(_target(args), args.protocol, args.streams, args.hold, args.timeout)
    write_json(args.out, summary)
    problems = evaluate_stream_concurrency(summary)
    if problems:
        raise CheckFailed("; ".join(problems))
    print("%d concurrent event stream(s) admitted and held open together for %ss" % (summary["held"], args.hold))


def cmd_measurement(args):
    environment = {"gateway_replicas": args.gateway_replicas, "replica_count_setting": args.replica_count,
                   "tenant_max_in_flight": args.tenant_max_in_flight if args.tenant_max_in_flight >= 0 else None}
    report = build_measurement(read_json(args.central), read_json(args.direct), read_json(args.streams), environment,
                               args.max_p50_delta_ms, time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime()))
    write_json(args.out, report)
    print(describe_measurement(report))
    if report["ceiling"]["exceeded"]:
        raise CheckFailed("the central route's p50 is %.1f ms above the direct route's, over the %g ms ceiling" % (
            report["latency"]["central_minus_direct_ms"]["p50"], args.max_p50_delta_ms))


def build_parser():
    parser = argparse.ArgumentParser(description=__doc__)
    commands = parser.add_subparsers(dest="command", required=True)

    def add(name, handler):
        command = commands.add_parser(name)
        command.set_defaults(handler=handler)
        return command

    def add_probe(command, suffixes=("",)):
        for suffix in suffixes:
            flag = suffix.replace("_", "-")
            command.add_argument("--url" + flag, required=True)
            command.add_argument("--host" + flag, default="")
        command.add_argument("--protocol", required=True)
        command.add_argument("--timeout", type=float, default=10.0)
        command.add_argument("--out", default="")

    request = add("request", cmd_request)
    request.add_argument("--url", required=True)
    request.add_argument("--host", default="")
    request.add_argument("--method", default="POST")
    request.add_argument("--header", action="append")
    request.add_argument("--body")
    request.add_argument("--initialize", action="store_true")
    request.add_argument("--protocol", default="")
    request.add_argument("--timeout", type=float, default=10.0)
    request.add_argument("--expect-status", type=int, action="append")
    request.add_argument("--expect-marker", choices=("present", "absent"), default="")
    request.add_argument("--expect-error", default="")
    request.add_argument("--expect-header", action="append")
    request.add_argument("--expect-header-present", action="append")
    request.add_argument("--print-status", action="store_true")
    request.add_argument("--out", default="")

    routes = add("routes", cmd_routes)
    routes.add_argument("--configmap", required=True)
    routes.add_argument("--expect", action="append")
    routes.add_argument("--expect-empty", action="store_true")

    field = add("route-field", cmd_route_field)
    field.add_argument("--configmap", required=True)
    field.add_argument("--server", required=True)
    field.add_argument("--field", required=True, choices=("tenant", "pathPrefix", "host", "uid", "target"))

    def add_origins(command):
        command.add_argument("--configmap", required=True)
        command.add_argument("--ingressroutes", required=True)
        command.add_argument("--http-origin", default="")
        command.add_argument("--https-origin", default="")

    route_url = add("route-url", cmd_route_url)
    add_origins(route_url)
    route_url.add_argument("--server", required=True)

    ingressroute = add("ingressroute", cmd_ingressroute)
    ingressroute.add_argument("--file", required=True)
    ingressroute.add_argument("--server-name", required=True)
    ingressroute.add_argument("--server-namespace", required=True)
    ingressroute.add_argument("--uid", required=True)
    ingressroute.add_argument("--platform-namespace", required=True)

    add("ready-pods", cmd_ready_pods).add_argument("--file", required=True)

    served = add("served", cmd_served)
    served.add_argument("--configmap", required=True)
    served.add_argument("--status", action="append", default=[])

    shared = add("shared-limit", cmd_shared_limit)
    add_origins(shared)
    shared.add_argument("--default-host", default="")
    shared.add_argument("--server-a", required=True)
    shared.add_argument("--server-b", required=True)
    shared.add_argument("--protocol", required=True)
    shared.add_argument("--streams", type=int, required=True)
    shared.add_argument("--probes", type=int, required=True)
    shared.add_argument("--timeout", type=float, default=10.0)
    shared.add_argument("--out", default="")

    isolation = add("isolation", cmd_isolation)
    add_probe(isolation, ("_a", "_b"))
    isolation.add_argument("--deadline", type=float, default=150.0)
    isolation.add_argument("--interval", type=float, default=1.0)

    forged = add("forged", cmd_forged)
    add_probe(forged)
    forged.add_argument("--header-name", required=True)
    forged.add_argument("--header-value", required=True)

    stream = add("stream", cmd_stream)
    add_probe(stream)
    stream.add_argument("--hold", type=float, default=5.0)

    tool_call = add("tool-call", cmd_tool_call)
    add_probe(tool_call)
    tool_call.add_argument("--tool", required=True)
    tool_call.add_argument("--expect-text", required=True)

    metrics = add("metrics", cmd_metrics)
    metrics.add_argument("--tenant", required=True)
    metrics.add_argument("--outcome", default="tenant_limit_exceeded")
    metrics.add_argument("--file", action="append", required=True)

    latency = add("latency", cmd_latency)
    add_probe(latency)
    latency.add_argument("--route", required=True, choices=("central", "direct"))
    latency.add_argument("--samples", type=int, required=True)

    concurrency = add("stream-concurrency", cmd_stream_concurrency)
    add_probe(concurrency)
    concurrency.add_argument("--streams", type=int, required=True)
    concurrency.add_argument("--hold", type=float, default=5.0)
    concurrency.add_argument("--tenant-max-in-flight", type=int, default=0)
    concurrency.add_argument("--replica-count", type=int, default=1)

    measurement = add("measurement", cmd_measurement)
    measurement.add_argument("--central", required=True)
    measurement.add_argument("--direct", required=True)
    measurement.add_argument("--streams", required=True)
    measurement.add_argument("--gateway-replicas", type=int, required=True)
    measurement.add_argument("--replica-count", type=int, required=True)
    measurement.add_argument("--tenant-max-in-flight", type=int, required=True)
    measurement.add_argument("--max-p50-delta-ms", type=float, required=True)
    measurement.add_argument("--out", required=True)

    add("trace-services", cmd_trace_services).add_argument("--file", required=True)
    return parser


def main(argv=None):
    args = build_parser().parse_args(argv)
    try:
        args.handler(args)
    except CheckFailed as error:
        print("central-gateway check failed: %s" % error, file=sys.stderr)
        return 1
    except (OSError, ValueError, http.client.HTTPException) as error:
        print("central-gateway check could not run: %s: %s" % (type(error).__name__, error), file=sys.stderr)
        return 1
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
