"""Keep shared Go dependencies aligned and example modules maintained."""
import re
import importlib.util
import unittest
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]
SHARED = ("github.com/getkin/kin-openapi", "k8s.io/api",
          "k8s.io/apimachinery", "k8s.io/client-go")
SPEC = importlib.util.spec_from_file_location("go_module_policy", ROOT / "hack/ci/check-go-modules.py")
POLICY = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(POLICY)


class GoModulePolicy(unittest.TestCase):
    def test_bumps_must_change_the_selected_dependency(self):
        bumped = {"Path": "k8s.io/client-go", "Version": "v0.37.4"}
        self.assertIsNone(POLICY.selected_error("v0.37.4", bumped))
        overridden = {**bumped, "Replace": {"Path": "k8s.io/client-go", "Version": "v0.37.3"}}
        self.assertIn("replacement", POLICY.selected_error("v0.37.4", overridden))
        self.assertIn("selected", POLICY.selected_error("v0.37.4", {**bumped, "Version": "v0.38.0"}))

    def test_shared_requirements_match_root_and_have_no_remote_replacements(self):
        root = (ROOT / "go.mod").read_text()
        for path in sorted(ROOT.glob("services/*/go.mod")):
            source = path.read_text()
            for dependency in SHARED:
                pattern = rf"(?m)^\s*{re.escape(dependency)}\s+(v\S+)(?:\s|$)"
                expected = re.search(pattern, root).group(1)
                actual = re.search(pattern, source)
                if actual:
                    with self.subTest(module=str(path.relative_to(ROOT)), dependency=dependency):
                        self.assertEqual(actual.group(1), expected)
                        self.assertNotRegex(source, rf"{re.escape(dependency)}\s+(?:v\S+\s+)?=>")

    def test_every_example_module_has_dependabot_coverage(self):
        config = (ROOT / ".github/dependabot.yml").read_text()
        for path in ROOT.glob("examples/**/go.mod"):
            directory = "/" + path.parent.relative_to(ROOT).as_posix()
            with self.subTest(directory=directory):
                self.assertRegex(config, rf"(?m)^      - {re.escape(directory)}$")


if __name__ == "__main__":
    unittest.main()
