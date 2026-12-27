"""Run-suffix uniqueness for api_platform_flows.py fixtures."""
import ast
import os
from pathlib import Path
import unittest

SOURCE = (Path(__file__).resolve().parent / "api_platform_flows.py").read_text()
MODULE = ast.parse(SOURCE)


def load_suffix_factory():
    fn = [n for n in MODULE.body if isinstance(n, ast.FunctionDef) and n.name == "new_run_suffix"]
    assert fn, "new_run_suffix missing"
    ns = {"os": os, "uuid": __import__("uuid")}
    exec(compile(ast.Module(body=fn, type_ignores=[]), "api_platform_flows.py", "exec"), ns)
    return ns["new_run_suffix"]


class RunSuffixTest(unittest.TestCase):
    def test_simultaneous_suffixes_are_distinct(self):
        make = load_suffix_factory()
        values = {make() for _ in range(1000)}
        self.assertEqual(len(values), 1000)

    def test_suffix_is_dns_label_safe(self):
        suffix = load_suffix_factory()()
        self.assertRegex(suffix, r"^[0-9a-f]+$")
        self.assertLessEqual(len(f"e2e-api-other-{suffix}"), 63)

    def test_suffix_is_not_time_based(self):
        self.assertNotIn("int(time.time())", SOURCE)

    def test_created_identities_use_suffix(self):
        names = set()
        for node in ast.walk(MODULE):
            if isinstance(node, ast.JoinedStr):
                literal = "".join(v.value for v in node.values if isinstance(v, ast.Constant))
                if "e2e-" in literal or "API flow agent" in literal or "E2E API" in literal:
                    refs = {n.id for v in node.values if isinstance(v, ast.FormattedValue)
                            for n in ast.walk(v.value) if isinstance(n, ast.Name)}
                    names.add(literal)
                    self.assertIn("suffix", refs, f"identity without suffix: {literal!r}")
        self.assertGreaterEqual(len(names), 10)


if __name__ == "__main__":
    unittest.main()
