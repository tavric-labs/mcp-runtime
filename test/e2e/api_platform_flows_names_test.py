"""Run-suffix uniqueness for the api_platform_* flow module fixtures."""
import ast
import os
from pathlib import Path
import unittest

E2E_DIR = Path(__file__).resolve().parent
# The entry script and every sibling flow module; offline tests are excluded.
SOURCES = {
    path.name: path.read_text()
    for path in sorted(E2E_DIR.glob("api_platform_*.py"))
    if not path.name.endswith("_test.py")
}
MODULES = {name: ast.parse(source) for name, source in SOURCES.items()}


def load_suffix_factory():
    found = [
        (name, n)
        for name, module in MODULES.items()
        for n in module.body
        if isinstance(n, ast.FunctionDef) and n.name == "new_run_suffix"
    ]
    assert len(found) == 1, f"expected one new_run_suffix, found {[name for name, _ in found]}"
    name, fn = found[0]
    ns = {"os": os, "uuid": __import__("uuid")}
    exec(compile(ast.Module(body=[fn], type_ignores=[]), name, "exec"), ns)
    return ns["new_run_suffix"]


class RunSuffixTest(unittest.TestCase):
    def test_flow_modules_are_covered(self):
        self.assertIn("api_platform_flows.py", SOURCES)
        self.assertGreater(len(SOURCES), 1)

    def test_simultaneous_suffixes_are_distinct(self):
        make = load_suffix_factory()
        values = {make() for _ in range(1000)}
        self.assertEqual(len(values), 1000)

    def test_suffix_is_dns_label_safe(self):
        suffix = load_suffix_factory()()
        self.assertRegex(suffix, r"^[0-9a-f]+$")
        self.assertLessEqual(len(f"e2e-api-other-{suffix}"), 63)

    def test_suffix_is_not_time_based(self):
        for name, source in SOURCES.items():
            self.assertNotIn("int(time.time())", source, name)

    def test_created_identities_use_suffix(self):
        names = set()
        for name, module in MODULES.items():
            for node in ast.walk(module):
                if isinstance(node, ast.JoinedStr):
                    literal = "".join(v.value for v in node.values if isinstance(v, ast.Constant))
                    if "e2e-" in literal or "API flow agent" in literal or "E2E API" in literal:
                        refs = {n.id for v in node.values if isinstance(v, ast.FormattedValue)
                                for n in ast.walk(v.value) if isinstance(n, ast.Name)}
                        names.add(literal)
                        self.assertIn(
                            "suffix", refs, f"identity without suffix in {name}: {literal!r}"
                        )
        self.assertGreaterEqual(len(names), 10)


if __name__ == "__main__":
    unittest.main()
