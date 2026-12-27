"""Offline tests for the bounded wait helpers in e2e_helpers.py.

Run from test/e2e (the module imports e2e_helpers by bare name):

    cd test/e2e && KUBECONFIG="$(mktemp)" python3 -m unittest e2e_helpers_wait_test

`python3 -m unittest discover -s test/e2e -p '*_test.py'` also works because
discover puts the start directory on sys.path. No cluster is contacted.
"""
import http.server
import json
import os
import threading
import unittest
import urllib.error

os.environ.setdefault("E2E_COLOR", "never")
import e2e_helpers as h


class FakeClock:
    def __init__(self):
        self.now = 0.0
        self.sleeps = []

    def clock(self):
        return self.now

    def sleep(self, seconds):
        self.sleeps.append(seconds)
        self.now += seconds


class Handler(http.server.BaseHTTPRequestHandler):
    script = []  # list of (code, body)

    def do_GET(self):
        code, body = self.script.pop(0) if len(self.script) > 1 else self.script[0]
        data = body.encode()
        self.send_response(code)
        self.end_headers()
        self.wfile.write(data)

    def log_message(self, *args):
        pass


class WaitTests(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.server = http.server.HTTPServer(("127.0.0.1", 0), Handler)
        cls.url = f"http://127.0.0.1:{cls.server.server_port}/x"
        threading.Thread(target=cls.server.serve_forever, daemon=True).start()

    @classmethod
    def tearDownClass(cls):
        cls.server.shutdown()
        cls.server.server_close()

    def wait_json(self, script, predicate=lambda d: bool(d.get("ok")), retries=5, delay=2):
        Handler.script = list(script)
        fc = FakeClock()
        try:
            return fc, h.wait_for_json(self.url, predicate, retries=retries, delay=delay,
                                       sleep=fc.sleep, clock=fc.clock)
        except BaseException as exc:
            return fc, exc

    def test_single_sleep_per_failed_iteration(self):
        fc, result = self.wait_json([(200, '{"ok": false}')], retries=3, delay=2)
        self.assertIsInstance(result, AssertionError)
        # one sleep per failed attempt, total never past retries*delay
        self.assertLessEqual(sum(fc.sleeps), 6.0)
        self.assertAlmostEqual(sum(fc.sleeps), 6.0)
        self.assertEqual(fc.sleeps[0], 0.5)
        self.assertTrue(all(s <= 2.0 for s in fc.sleeps))

    def test_get_json_does_not_sleep_when_disabled(self):
        Handler.script = [(503, "no")]
        slept = []
        with self.assertRaises(urllib.error.HTTPError):
            h.get_json(self.url, retries=1, delay=2, sleep_on_fail=False, sleep=slept.append)
        self.assertEqual(slept, [])

    def test_get_json_sleeps_between_attempts_only(self):
        Handler.script = [(503, "no")]
        slept = []
        with self.assertRaises(urllib.error.HTTPError):
            h.get_json(self.url, retries=3, delay=2, sleep=slept.append)
        self.assertEqual(slept, [2, 2])

    def test_401_fails_immediately(self):
        fc, result = self.wait_json([(401, "nope"), (200, '{"ok": true}')])
        self.assertIsInstance(result, urllib.error.HTTPError)
        self.assertEqual(result.code, 401)
        self.assertEqual(fc.sleeps, [])

    def test_403_fails_immediately(self):
        fc, result = self.wait_json([(403, "nope"), (200, '{"ok": true}')])
        self.assertEqual(result.code, 403)
        self.assertEqual(fc.sleeps, [])

    def test_503_then_200_succeeds(self):
        fc, result = self.wait_json([(503, "x"), (404, "x"), (429, "x"), (200, "not json"),
                                     (200, '{"ok": true}')])
        self.assertEqual(result, {"ok": True})
        self.assertEqual(len(fc.sleeps), 4)

    def test_timeout_raises_last_error_when_no_document(self):
        fc, result = self.wait_json([(503, "x")], retries=3, delay=2)
        self.assertIsInstance(result, urllib.error.HTTPError)
        self.assertEqual(result.code, 503)
        self.assertAlmostEqual(sum(fc.sleeps), 6.0)

    def test_schema_error_in_predicate_fails_immediately(self):
        fc, result = self.wait_json([(200, '{"ok": true}')], predicate=lambda d: d["missing"])
        self.assertIsInstance(result, KeyError)
        self.assertEqual(fc.sleeps, [])

    def test_assertion_error_in_predicate_fails_immediately(self):
        def pred(doc):
            raise AssertionError("bad")
        fc, result = self.wait_json([(200, "{}")], predicate=pred)
        self.assertIsInstance(result, AssertionError)
        self.assertEqual(fc.sleeps, [])

    def test_wait_for_timeout_carries_last_error(self):
        fc = FakeClock()

        def boom():
            raise TimeoutError("slow")

        with self.assertRaises(h.WaitTimeout) as ctx:
            h.wait_for(boom, 5, 0.5, sleep=fc.sleep, clock=fc.clock)
        self.assertIsInstance(ctx.exception.last_error, TimeoutError)
        self.assertAlmostEqual(sum(fc.sleeps), 5.0)
        self.assertEqual(fc.sleeps[:3], [0.5, 0.75, 1.125])

    def test_wait_for_returns_first_truthy(self):
        fc = FakeClock()
        calls = iter([None, 0, "done"])
        self.assertEqual(h.wait_for(lambda: next(calls), 10, sleep=fc.sleep, clock=fc.clock), "done")
        self.assertEqual(len(fc.sleeps), 2)


if __name__ == "__main__":
    unittest.main()
