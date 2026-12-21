"""Keep HTTP error checks independent of SDK message wording and JSON spacing."""
import importlib.util
import json
import os
from pathlib import Path
import re
import subprocess
import sys
import tempfile
import unittest

ROOT = Path(__file__).resolve().parents[2]
SPEC = importlib.util.spec_from_file_location("http_assertions", ROOT / "test/e2e/http_assertions.py")
ASSERTIONS = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(ASSERTIONS)


class RawHTTPAssertions(unittest.TestCase):
    def test_raw_probe_uses_structured_matcher(self):
        source = (ROOT / "test/e2e/qa-e2e.sh").read_text()
        function = re.search(r"(?ms)^wait_for_http_result\(\) \{\n.*?^\}", source).group()
        command = function + '''
recover_traefik_port_forwards_if_needed() { :; }
sleep() { :; }
wait_for_http_result http://fixture.test/mcp POST '{}' text '{}' 400 "$1"
'''
        expected = 'json:{"jsonrpc":"2.0","id":1,"error":{"code":-32022,"data":{"requested":"2099-01-01"}}}'
        with tempfile.TemporaryDirectory() as directory:
            path = Path(directory)
            tools = path / "tools"
            tools.mkdir()
            python = tools / "python3"
            python.write_text(f"#!{sys.executable}\n" + '''import io,json,os,sys,urllib.error,urllib.request
def response(*args, **kwargs):
    body=json.dumps({"jsonrpc":"2.0","id":1,"error":{"code":int(os.environ["FIXTURE_ERROR_CODE"]),"data":{"requested":"2099-01-01"}}},indent=2)
    raise urllib.error.HTTPError("http://fixture.test/mcp",400,"Bad Request",{},io.BytesIO(body.encode()))
urllib.request.urlopen=response
exec(compile(sys.stdin.read(),"raw-http-probe","exec"))
''')
            python.chmod(0o755)
            env = {**os.environ, "PATH": f"{tools}:{os.environ['PATH']}",
                   "SCRIPT_DIR": str(ROOT / "test/e2e"), "WORKDIR": directory,
                   "RAW_REQUEST_TRIES": "1"}
            for code, status in (("-32022", 0), ("-32600", 1)):
                result = subprocess.run(["bash", "-c", command, "probe", expected],
                                        env={**env, "FIXTURE_ERROR_CODE": code},
                                        capture_output=True, text=True, check=False)
                self.assertEqual(result.returncode, status, result.stdout + result.stderr)

    def test_unsupported_protocol_checks_structured_error(self):
        actual = json.dumps({"jsonrpc": "2.0", "id": 1, "error": {
            "code": -32022, "message": "protocol version is not supported by this server",
            "data": {"supported": ["2025-11-25"], "requested": "2099-01-01"}}}, indent=2)
        expected = 'json:{"jsonrpc":"2.0","id":1,"error":{"code":-32022,"data":{"requested":"2099-01-01"}}}'
        self.assertTrue(ASSERTIONS.body_matches(actual, expected))
        self.assertFalse(ASSERTIONS.body_matches(actual.replace('-32022', '-32600'), expected))
        self.assertFalse(ASSERTIONS.body_matches(actual.replace('2099-01-01', '2025-11-25'), expected))
        self.assertFalse(ASSERTIONS.body_matches('Unsupported protocol version', expected))
        self.assertFalse(ASSERTIONS.body_matches('{"error":null}', expected))
        self.assertFalse(ASSERTIONS.body_matches('null', expected))

    def test_existing_substring_and_empty_expectations(self):
        self.assertTrue(ASSERTIONS.body_matches('Bad Request: missing session', 'missing session'))
        self.assertFalse(ASSERTIONS.body_matches('different error', 'missing session'))
        self.assertTrue(ASSERTIONS.body_matches('', ''))


if __name__ == "__main__":
    unittest.main()
