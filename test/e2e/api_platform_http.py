"""HTTP and assertion helpers for the API platform request flows.

Importing this module performs no I/O. ``Http`` binds the assertion callback
(``check`` from the shared E2E helpers) and the request function, so the
section modules can run against a recording fake in offline tests.
"""
import base64
import json
import time
import urllib.error
import urllib.parse
import urllib.request


def request(url, *, method="GET", headers=None, body=None):
    headers = dict(headers or {})
    data = None
    if body is not None:
        data = json.dumps(body).encode()
        headers.setdefault("content-type", "application/json")
    req = urllib.request.Request(url, data=data, headers=headers, method=method)
    try:
        # Team provisioning has a 20-second server deadline. Allow the
        # response to arrive before this client cancels the mutation.
        with urllib.request.urlopen(req, timeout=30) as resp:
            return resp.status, dict(resp.headers.items()), resp.read().decode()
    except urllib.error.HTTPError as exc:
        return exc.code, dict(exc.headers.items()), exc.read().decode()


class Http:
    """expect_* assertions bound to one check callback and request function."""

    def __init__(self, check, request=request):
        self.check = check
        self.request = request

    def expect_status(
        self, url, status, *, method="GET", headers=None, body=None, contains=None
    ):
        check = self.check
        got_status, _, got_body = self.request(
            url, method=method, headers=headers, body=body
        )
        check(
            got_status == status,
            f"{method} {url} returned {status}",
            f"{method} {url} returned {got_status}: {got_body}",
        )
        if contains:
            check(
                contains in got_body,
                f"{method} {url} contained {contains!r}",
                f"{method} {url} missing {contains!r}: {got_body}",
            )
        return got_body

    def expect_json(self, url, status=200, *, method="GET", headers=None, body=None):
        return json.loads(
            self.expect_status(url, status, method=method, headers=headers, body=body)
        )

    def expect_json_retry(
        self, url, status=200, *, method="GET", headers=None, body=None, tries=5, delay_s=2
    ):
        last_err = None
        for attempt in range(1, tries + 1):
            try:
                return self.expect_json(
                    url, status, method=method, headers=headers, body=body
                )
            except AssertionError as exc:
                last_err = exc
                if attempt < tries:
                    time.sleep(delay_s)
        if last_err is not None:
            raise last_err
        raise AssertionError(f"{method} {url} failed after {tries} attempts")


def bearer_headers(token):
    return {"Authorization": f"Bearer {token}"}


def basic_headers(username, password):
    token = base64.b64encode(f"{username}:{password}".encode()).decode()
    return {"Authorization": f"Basic {token}"}


def merged_headers(*items):
    out = {}
    for item in items:
        out.update(item)
    return out


def registry_forwarded_headers(path):
    # Traefik on the platform gateway overwrites X-Forwarded-Uri with the API
    # route (/api/v1/registry/authz). Keep the registry repository path on
    # X-Forwarded-URL so scope checks still see /v2/... through the gateway.
    return {"X-Forwarded-Uri": path, "X-Forwarded-URL": path}


def registry_authz_headers(*header_groups, repo_path):
    return merged_headers(*header_groups, registry_forwarded_headers(repo_path))


def quote_segment(value):
    return urllib.parse.quote(str(value), safe="")
