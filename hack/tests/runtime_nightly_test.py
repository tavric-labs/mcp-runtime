import importlib.util
from pathlib import Path
import tempfile
import unittest
from unittest.mock import patch

MODULE = Path(__file__).parents[1] / "dev" / "runtime_nightly.py"
spec = importlib.util.spec_from_file_location("runtime_nightly", MODULE)
nightly = importlib.util.module_from_spec(spec)
spec.loader.exec_module(nightly)


def pull_request(**overrides):
    return {
        "number": 42,
        "author": {"login": "app/dependabot"},
        "state": "OPEN",
        "isDraft": False,
        "headRepository": {"name": "mcp-runtime"},
        "headRepositoryOwner": {"login": "tavric-labs"},
        "headRefName": "dependabot/go_modules/example",
        "headRefOid": "expected-head",
        **overrides,
    }


class NightlyJobTest(unittest.TestCase):
    def test_only_verified_dependabot_branches_are_eligible(self):
        self.assertTrue(nightly.is_dependabot(pull_request()))
        for changes in (
            {"author": {"login": "developer"}},
            {"headRepositoryOwner": {"login": "fork"}},
            {"isDraft": True},
            {"state": "CLOSED"},
        ):
            self.assertFalse(nightly.is_dependabot(pull_request(**changes)))

    def test_pending_and_missing_ci_do_not_merge(self):
        with patch.object(nightly, "merge") as merge:
            for statuses in ([], [{"status": "IN_PROGRESS"}]):
                self.assertIn("waiting", nightly.dependabot(
                    pull_request(statusCheckRollup=statuses), Path("."), {},
                ))
            merge.assert_not_called()

    def test_existing_repair_is_not_repeated_for_same_head(self):
        with patch.object(nightly, "checkout") as checkout:
            result = nightly.dependabot(
                pull_request(statusCheckRollup=[{"conclusion": "FAILURE"}]), Path("."),
                {"42": {"base": "expected-head"}},
            )
            self.assertIn("review needed", result)
            checkout.assert_not_called()

    def test_green_merge_uses_the_reviewed_head_and_no_admin_override(self):
        with patch.object(nightly, "run") as run:
            run.return_value.returncode = 0
            result = nightly.dependabot(pull_request(
                mergeStateStatus="CLEAN", statusCheckRollup=[{"conclusion": "SUCCESS"}],
            ), Path("."), {})
            command = run.call_args.args[0]
            self.assertEqual(command[command.index("--match-head-commit") + 1], "expected-head")
            self.assertNotIn("--admin", command)
            self.assertIn("merged", result)

    def test_dry_run_reads_issues_without_editing_github_or_calling_claude(self):
        with patch.object(nightly, "gh_json", side_effect=[
            [[{"number": 42, "user": {"login": "dependabot[bot]"}}]],
            [{"number": 99, "title": "Already tracked"}],
        ]) as gh, patch.object(nightly, "claude") as model, patch.object(
            nightly, "dependabot",
        ) as process, patch("sys.argv", ["runtime_nightly.py", "--dry-run"]), patch("builtins.print"):
            nightly.main()
            self.assertEqual(gh.call_args_list[1].args[:2], ("issue", "list"))
            model.assert_not_called()
            process.assert_not_called()

    def test_private_reports_can_be_replaced_without_loose_permissions(self):
        with tempfile.TemporaryDirectory() as directory:
            path = Path(directory) / "review.md"
            nightly.write_private(path, "first")
            nightly.write_private(path, "new")
            self.assertEqual(path.read_text(), "new")
            self.assertEqual(path.stat().st_mode & 0o777, 0o600)
