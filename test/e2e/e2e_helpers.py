"""Shared assertion helpers for e2e test Python blocks.

Load in E2E scripts with:

    from _helpers_loader import load_e2e_helpers

    _helpers = load_e2e_helpers()
    check = _helpers.check
"""
from __future__ import annotations

import http.client
import json
import os
import sys
import time
import urllib.error
import urllib.request


def _color_enabled() -> bool:
    if os.environ.get("NO_COLOR"):
        return False

    setting = os.environ.get("E2E_COLOR", "auto").strip().lower()
    if setting in {"always", "1", "true", "yes", "on"}:
        return True
    if setting in {"never", "0", "false", "no", "off"}:
        return False
    return sys.stdout.isatty()


_USE_COLOR = _color_enabled()
_RESET = "\033[0m" if _USE_COLOR else ""
_PASS = "\033[32m" if _USE_COLOR else ""
_FAIL = "\033[31m" if _USE_COLOR else ""


def _tag(text: str, color: str) -> str:
    if not color:
        return text
    return f"{color}{text}{_RESET}"


def fail(message: str) -> None:
    print(f"{_tag('[assert][fail]', _FAIL)} {message}")
    raise AssertionError(message)


def ok(message: str) -> None:
    print(f"{_tag('[assert][pass]', _PASS)} {message}")


def check(condition: bool, success_message: str, failure_message: str) -> None:
    if condition:
        ok(success_message)
        return
    fail(failure_message)


def make_initialize_payload(protocol: str, id: int = 1) -> dict:
    return {
        "jsonrpc": "2.0",
        "id": id,
        "method": "initialize",
        "params": {
            "protocolVersion": protocol,
            "capabilities": {},
            "clientInfo": {"name": "mcp-runtime-e2e", "version": "1.0.0"},
        },
    }


class NotReady(Exception):
    """Raised by a poll step to say the observed state is not ready yet."""


class WaitTimeout(Exception):
    """Raised by wait_for when the deadline passes; carries the last error/value."""

    def __init__(self, message, last_error=None, last_value=None):
        super().__init__(message)
        self.last_error = last_error
        self.last_value = last_value


_TRANSIENT_HTTP_CODES = {404, 429}


def is_transient(exc) -> bool:
    """True for errors worth retrying while a service warms up.

    Connection errors, timeouts, HTTP 404/429/5xx and not-ready or truncated
    JSON are transient. HTTP 401/403 and every other 4xx, assertion errors and
    schema errors (KeyError, TypeError, ...) are not.
    """
    if isinstance(exc, urllib.error.HTTPError):
        return exc.code in _TRANSIENT_HTTP_CODES or exc.code >= 500
    return isinstance(
        exc,
        (NotReady, json.JSONDecodeError, urllib.error.URLError, TimeoutError,
         ConnectionError, http.client.HTTPException, OSError),
    )


def wait_for(predicate, deadline_s, interval_s=0.5, *, max_interval_s=2.0,
             retry_on=is_transient, sleep=time.sleep, clock=time.monotonic):
    """Call predicate() until it returns a truthy value and return that value.

    Sleeps exactly once after each failed attempt (interval grows by 1.5x from
    interval_s up to max_interval_s, never past the deadline). Exceptions for
    which retry_on(exc) is false propagate immediately. After the deadline
    passes, WaitTimeout is raised with the last transient error/falsy value.
    """
    end = clock() + deadline_s
    interval = min(interval_s, max_interval_s)
    last_error = None
    last_value = None
    while True:
        try:
            value = predicate()
            if value:
                return value
            last_value = value
            last_error = None
        except Exception as exc:  # noqa: BLE001 - filtered by retry_on
            if not retry_on(exc):
                raise
            last_error = exc
        remaining = end - clock()
        if remaining <= 0:
            raise WaitTimeout("timed out after %ss" % deadline_s, last_error, last_value)
        sleep(min(interval, remaining))
        interval = min(interval * 1.5, max_interval_s)


def fetch_json(url, headers=None, timeout=10):
    req = urllib.request.Request(url, headers=headers or {})
    with urllib.request.urlopen(req, timeout=timeout) as resp:
        return json.loads(resp.read().decode())


def get_json(url, headers=None, retries=30, delay=2, sleep_on_fail=True, sleep=time.sleep):
    """GET url as JSON, retrying only transient errors up to `retries` attempts.

    With sleep_on_fail=False the caller owns pacing (wait_for_json), so a failed
    attempt never sleeps here.
    """
    for attempt in range(retries):
        try:
            return fetch_json(url, headers)
        except Exception as exc:  # noqa: BLE001 - filtered by is_transient
            if not is_transient(exc) or attempt == retries - 1:
                raise
            if sleep_on_fail:
                sleep(delay)


def wait_for_json(url, predicate, *, headers=None, retries=60, delay=2,
                  description="response", sleep=time.sleep, clock=time.monotonic):
    """Poll url until predicate(doc) is truthy; ceiling is retries * delay seconds.

    Returns the matching document; on timeout fails with the last document, or
    re-raises the last transient error when no document was ever received.
    """
    seen = {}

    def step():
        doc = get_json(url, headers=headers, retries=1, delay=delay, sleep_on_fail=False)
        seen["doc"] = doc
        return (doc,) if predicate(doc) else None

    try:
        doc = wait_for(step, retries * delay, min(0.5, delay), max_interval_s=delay,
                       sleep=sleep, clock=clock)[0]
        ok(f"waited for {description}")
        return doc
    except WaitTimeout as timeout:
        if "doc" in seen:
            fail(f"timed out waiting for {description}: {json.dumps(seen['doc'], indent=2)}")
        if timeout.last_error is not None:
            raise timeout.last_error
        fail(f"timed out waiting for {description}")
