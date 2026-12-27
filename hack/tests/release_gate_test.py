"""Release authorization must use complete evidence for the exact source commit."""
import importlib.util
from pathlib import Path
import re
import sys
import unittest
from unittest.mock import patch

ROOT = Path(__file__).resolve().parents[2]
REPO = 'tavric-labs/mcp-runtime'
REGRESSION = 'pre-release-regression.yaml'
STAGING = 'release-staging.yaml'

# Every job the single-run gate required before staging moved to its own run.
# The split may add required jobs; it must never drop one of these.
REQUIRED_BEFORE_SPLIT = (
    'Release gate', 'Static + Generated Checks', 'Root, CLI + Integration Tests',
    'Automation Regression', 'UI unit and browser regressions',
    'Plugin Tests', 'Native registry authorization acceptance',
    'Protocol and transport matrix', 'Benchmarks', 'Repository SBOM',
    'Gosec Scan', 'Gitleaks Scan', 'Supply chain / Trivy FS Scan',
    'macOS companion / Compile universal companion preview',
    'Scoped observability / Cilium Scoped Observability',
    'Supply chain / Trivy operator Image', 'Supply chain / Trivy platform-api Image',
    'Supply chain / Trivy analytics-api Image', 'Supply chain / Trivy runtime-api Image',
    'Supply chain / Trivy ui Image', 'Supply chain / Trivy ingest Image',
    'Supply chain / Trivy processor Image', 'Supply chain / Trivy mcp-gateway Image',
    'Supply chain / Trivy mcp-central-gateway Image',
    'Supply chain / Trivy doctor-smoke Image',
    'Platform Service Tests (platform-api)', 'Platform Service Tests (runtime-api)',
    'Platform Service Tests (analytics-api)', 'Platform Service Tests (ingest)',
    'Platform Service Tests (processor)', 'Platform Service Tests (mcp-gateway)',
    'Platform Service Tests (mcp-central-gateway)', 'Platform Service Tests (ui)',
    'Release CLI cross-platform builds / Build linux-amd64',
    'Release CLI cross-platform builds / Build linux-arm64',
    'Release CLI cross-platform builds / Build darwin-amd64',
    'Release CLI cross-platform builds / Build darwin-arm64',
    'Release CLI cross-platform builds / Build windows-amd64',
    'Kind (org, single) / Full QA E2E', 'Kind (org, multi) / Full QA E2E',
    'Kind (public, single) / Full QA E2E', 'Kind (public, multi) / Full QA E2E',
    'Staging (org, disabled) / staging-e2e', 'Staging (org, enabled) / staging-e2e',
    'Staging (public, disabled) / staging-e2e', 'Staging (public, enabled) / staging-e2e',
)
STAGING_CELLS = tuple(name for name in REQUIRED_BEFORE_SPLIT if name.startswith('Staging ('))

# The helpers import verify_gate from their own directory, as when run as scripts.
sys.path.insert(0, str(ROOT / 'hack/release'))


def load(name):
    spec = importlib.util.spec_from_file_location(name.replace('.py', ''), ROOT / 'hack/release' / name)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


class FakeGitHub:
    """Routes the verifier's read-only API paths to per-workflow fixtures."""

    def __init__(self, gate, sha):
        self.sha = sha
        self.calls = []
        self.runs = {
            REGRESSION: [self.run(REGRESSION, 100)],
            STAGING: [self.run(STAGING, 200)],
        }
        self.jobs = {
            100: self.passed(gate.REQUIRED_EVIDENCE[REGRESSION]),
            200: self.passed(gate.REQUIRED_EVIDENCE[STAGING]),
        }

    def run(self, workflow, run_id, **changes):
        record = dict(id=run_id, head_sha=self.sha, status='completed', conclusion='success',
                      event='workflow_dispatch', path=f'.github/workflows/{workflow}',
                      head_repository={'full_name': REPO})
        record.update(changes)
        return record

    @staticmethod
    def passed(names):
        return [{'name': name, 'status': 'completed', 'conclusion': 'success'} for name in names]

    def api(self, path):
        self.calls.append(path)
        listing = re.fullmatch(r'repos/' + re.escape(REPO) + r'/actions/workflows/([^/]+)/runs\?(.*)', path)
        if listing:
            return {'workflow_runs': list(self.runs.get(listing.group(1), []))}
        jobs = re.fullmatch(r'repos/' + re.escape(REPO) + r'/actions/runs/(\d+)/jobs\?(.*)', path)
        if jobs:
            page = int(re.search(r'(?:^|&)page=(\d+)', jobs.group(2)).group(1))
            records = self.jobs[int(jobs.group(1))]
            return {'jobs': records[(page - 1) * 100:page * 100]}
        raise AssertionError(f'unexpected API path: {path}')


class ReleaseGateTest(unittest.TestCase):
    def setUp(self):
        self.gate = load('verify_gate.py')
        self.sha = 'a' * 40
        self.github = FakeGitHub(self.gate, self.sha)

    def run_record(self, workflow=REGRESSION, **changes):
        return self.github.run(workflow, 123, **changes)

    def verify(self):
        with patch.object(self.gate, 'api', side_effect=self.github.api), patch('builtins.print'):
            self.gate.verify(REPO, self.sha)

    def assert_blocked(self):
        with self.assertRaises(ValueError):
            self.verify()

    # ---- one run's identity and completion

    def test_requires_exact_commit_and_completed_success(self):
        for workflow in (REGRESSION, STAGING):
            self.gate.validate_run(self.run_record(workflow), self.sha, REPO, workflow)
            for changes in ({'head_sha': 'b' * 40}, {'status': 'in_progress'}, {'status': 'queued'},
                            {'conclusion': 'failure'}, {'conclusion': 'cancelled'},
                            {'conclusion': 'skipped'}, {'conclusion': None},
                            {'event': 'pull_request'}, {'event': 'push'}, {'event': 'schedule'},
                            {'path': '.github/workflows/ci.yaml'},
                            {'head_repository': {'full_name': 'someone/fork'}},
                            {'head_repository': None}):
                with self.subTest(workflow=workflow, changes=changes), self.assertRaises(ValueError):
                    self.gate.validate_run(self.run_record(workflow, **changes), self.sha, REPO, workflow)

    def test_accepts_exact_workflow_path_with_optional_ref(self):
        for workflow in (REGRESSION, STAGING):
            path = f'.github/workflows/{workflow}'
            for suffix in ('', '@refs/heads/main', '@refs/heads/release/0.15',
                           '@refs/tags/v0.15.0', '@' + self.sha):
                with self.subTest(workflow=workflow, suffix=suffix):
                    self.gate.validate_run(self.run_record(workflow, path=path + suffix),
                                           self.sha, REPO, workflow)

    def test_rejects_unexpected_or_malformed_workflow_paths(self):
        for workflow in (REGRESSION, STAGING):
            path = f'.github/workflows/{workflow}'
            for value in (None, '', path + '.backup', path + '/other',
                          path + '@', path + '@main@other', path + '@main\n',
                          '.github/workflows/ci.yaml@refs/heads/main',
                          path.replace('.yaml', 'Xyaml')):
                with self.subTest(workflow=workflow, path=value), self.assertRaises(ValueError):
                    self.gate.validate_run(self.run_record(workflow, path=value),
                                           self.sha, REPO, workflow)

    def test_one_workflow_cannot_stand_in_for_the_other(self):
        # A manual Staging E2E run, or either half presented as the other half,
        # is not release evidence.
        for expected, actual in ((REGRESSION, STAGING), (STAGING, REGRESSION),
                                 (STAGING, 'staging-e2e.yaml'), (REGRESSION, 'ci.yaml')):
            with self.subTest(expected=expected, actual=actual), self.assertRaises(ValueError):
                self.gate.validate_run(self.run_record(actual), self.sha, REPO, expected)

    def test_validate_run_only_accepts_a_required_workflow(self):
        with self.assertRaises(ValueError):
            self.gate.validate_run(self.run_record('ci.yaml'), self.sha, REPO, 'ci.yaml')

    def test_missing_skipped_failed_or_duplicate_jobs_block_release(self):
        for workflow, required in self.gate.REQUIRED_EVIDENCE.items():
            jobs = FakeGitHub.passed(required)
            self.gate.validate_jobs(jobs, required)
            for bad in (jobs[:-1], jobs[1:], jobs + [jobs[0]], [],
                        [{**job, 'conclusion': 'skipped'} for job in jobs],
                        [{**job, 'conclusion': 'failure'} for job in jobs],
                        [{**job, 'status': 'in_progress', 'conclusion': None} for job in jobs],
                        jobs + [{'name': 'extra', 'status': 'completed', 'conclusion': 'cancelled'}]):
                with self.subTest(workflow=workflow), self.assertRaises(ValueError):
                    self.gate.validate_jobs(bad, required)

    # ---- the required set

    def test_split_keeps_every_previously_required_job(self):
        evidence = self.gate.REQUIRED_EVIDENCE
        self.assertEqual([REGRESSION, STAGING], list(evidence))
        union = [name for required in evidence.values() for name in required]
        self.assertEqual(len(union), len(set(union)), 'a job name must identify one run only')
        self.assertEqual(set(), set(REQUIRED_BEFORE_SPLIT) - set(union))
        for cell in STAGING_CELLS:
            self.assertIn(cell, evidence[STAGING])
            self.assertNotIn(cell, evidence[REGRESSION])
        self.assertEqual(set(REQUIRED_BEFORE_SPLIT) - set(STAGING_CELLS), set(evidence[REGRESSION]))
        self.assertEqual(set(STAGING_CELLS) | {'Await regression prerequisites', 'Staging release gate'},
                         set(evidence[STAGING]))

    # ---- both runs together

    def test_complete_evidence_from_both_runs_passes(self):
        self.verify()
        listings = [call for call in self.github.calls if '/actions/workflows/' in call]
        self.assertEqual(2, len(listings))
        for workflow, listing in zip((REGRESSION, STAGING), listings):
            self.assertIn(f'/actions/workflows/{workflow}/runs?', listing)
            self.assertIn(f'head_sha={self.sha}', listing)
            self.assertIn('event=workflow_dispatch', listing)
        job_calls = [call for call in self.github.calls if '/jobs?' in call]
        self.assertEqual({'100', '200'}, {call.split('/runs/')[1].split('/')[0] for call in job_calls})
        for call in job_calls:
            self.assertIn('filter=latest', call)

    def test_only_one_of_the_two_runs_blocks_release(self):
        for missing in (REGRESSION, STAGING):
            with self.subTest(missing=missing):
                github = FakeGitHub(self.gate, self.sha)
                github.runs[missing] = []
                self.github = github
                self.assert_blocked()

    def test_runs_on_different_commits_block_release(self):
        for workflow in (REGRESSION, STAGING):
            with self.subTest(workflow=workflow):
                self.github = FakeGitHub(self.gate, self.sha)
                self.github.runs[workflow][0]['head_sha'] = 'b' * 40
                self.assert_blocked()

    def test_a_run_from_another_event_blocks_release(self):
        for workflow in (REGRESSION, STAGING):
            for event in ('push', 'pull_request', 'schedule', 'workflow_call', None):
                with self.subTest(workflow=workflow, event=event):
                    self.github = FakeGitHub(self.gate, self.sha)
                    self.github.runs[workflow][0]['event'] = event
                    self.assert_blocked()

    def test_a_run_still_in_progress_blocks_release(self):
        for workflow in (REGRESSION, STAGING):
            for status in ('queued', 'in_progress', 'waiting', 'pending'):
                with self.subTest(workflow=workflow, status=status):
                    self.github = FakeGitHub(self.gate, self.sha)
                    self.github.runs[workflow][0].update(status=status, conclusion=None)
                    self.assert_blocked()

    def test_a_failed_or_cancelled_run_blocks_release(self):
        for workflow in (REGRESSION, STAGING):
            for conclusion in ('failure', 'cancelled', 'timed_out', 'skipped', 'neutral', 'action_required'):
                with self.subTest(workflow=workflow, conclusion=conclusion):
                    self.github = FakeGitHub(self.gate, self.sha)
                    self.github.runs[workflow][0]['conclusion'] = conclusion
                    self.assert_blocked()

    def test_latest_failed_run_cannot_reuse_an_older_success(self):
        for workflow, run_id in ((REGRESSION, 100), (STAGING, 200)):
            with self.subTest(workflow=workflow):
                self.github = FakeGitHub(self.gate, self.sha)
                self.github.runs[workflow].append(self.github.run(workflow, run_id + 1000, conclusion='failure'))
                self.github.jobs[run_id + 1000] = self.github.jobs[run_id]
                self.assert_blocked()

    def test_later_attempt_failing_after_an_earlier_success_blocks_release(self):
        # A rerun replaces the run's own status and its latest-attempt jobs.
        for workflow, run_id in ((REGRESSION, 100), (STAGING, 200)):
            with self.subTest(workflow=workflow, case='rerun in progress'):
                self.github = FakeGitHub(self.gate, self.sha)
                self.github.runs[workflow][0].update(status='in_progress', conclusion=None, run_attempt=2)
                self.assert_blocked()
            with self.subTest(workflow=workflow, case='rerun failed'):
                self.github = FakeGitHub(self.gate, self.sha)
                self.github.runs[workflow][0].update(conclusion='failure', run_attempt=2)
                self.github.jobs[run_id][-1] = {**self.github.jobs[run_id][-1], 'conclusion': 'failure'}
                self.assert_blocked()
            with self.subTest(workflow=workflow, case='latest job failed under a stale run summary'):
                self.github = FakeGitHub(self.gate, self.sha)
                self.github.jobs[run_id][0] = {**self.github.jobs[run_id][0], 'conclusion': 'failure'}
                self.assert_blocked()

    def test_staging_cell_missing_or_duplicated_blocks_release(self):
        for cell in STAGING_CELLS:
            with self.subTest(cell=cell, case='missing'):
                self.github = FakeGitHub(self.gate, self.sha)
                self.github.jobs[200] = [job for job in self.github.jobs[200] if job['name'] != cell]
                self.assert_blocked()
            with self.subTest(cell=cell, case='duplicated'):
                self.github = FakeGitHub(self.gate, self.sha)
                self.github.jobs[200] += [job for job in self.github.jobs[200] if job['name'] == cell]
                self.assert_blocked()
            for conclusion in ('skipped', 'cancelled', 'failure'):
                with self.subTest(cell=cell, case=conclusion):
                    self.github = FakeGitHub(self.gate, self.sha)
                    self.github.jobs[200] = [
                        {**job, 'conclusion': conclusion} if job['name'] == cell else job
                        for job in self.github.jobs[200]]
                    self.assert_blocked()

    def test_staging_cells_in_the_regression_run_are_not_staging_evidence(self):
        self.github.jobs[100] += [job for job in self.github.jobs[200] if job['name'] in STAGING_CELLS]
        self.github.jobs[200] = [job for job in self.github.jobs[200] if job['name'] not in STAGING_CELLS]
        self.assert_blocked()

    def test_every_required_job_in_either_run_is_individually_required(self):
        for workflow, run_id in ((REGRESSION, 100), (STAGING, 200)):
            for name in self.gate.REQUIRED_EVIDENCE[workflow]:
                with self.subTest(workflow=workflow, name=name):
                    self.github = FakeGitHub(self.gate, self.sha)
                    self.github.jobs[run_id] = [job for job in self.github.jobs[run_id] if job['name'] != name]
                    self.assert_blocked()

    def test_wrong_workflow_path_blocks_release(self):
        for workflow, other in ((REGRESSION, STAGING), (STAGING, REGRESSION), (STAGING, 'staging-e2e.yaml')):
            with self.subTest(workflow=workflow, other=other):
                self.github = FakeGitHub(self.gate, self.sha)
                self.github.runs[workflow][0]['path'] = f'.github/workflows/{other}'
                self.assert_blocked()

    def test_a_run_from_a_fork_or_other_repository_blocks_release(self):
        for workflow in (REGRESSION, STAGING):
            for head in ({'full_name': 'someone/mcp-runtime'}, {'full_name': REPO + '-fork'}, {}, None):
                with self.subTest(workflow=workflow, head=head):
                    self.github = FakeGitHub(self.gate, self.sha)
                    self.github.runs[workflow][0]['head_repository'] = head
                    self.assert_blocked()

    def test_verify_accepts_ref_qualified_workflow_without_relaxing_jobs(self):
        for workflow, run_id in ((REGRESSION, 100), (STAGING, 200)):
            with self.subTest(workflow=workflow):
                self.github = FakeGitHub(self.gate, self.sha)
                self.github.runs[workflow][0]['path'] += '@refs/heads/main'
                self.verify()
                self.github.jobs[run_id] = self.github.jobs[run_id][:-1]
                self.assert_blocked()

    def test_job_pagination_checks_the_entire_run(self):
        for workflow, run_id in ((REGRESSION, 100), (STAGING, 200)):
            with self.subTest(workflow=workflow):
                self.github = FakeGitHub(self.gate, self.sha)
                jobs = self.github.jobs[run_id]
                jobs += FakeGitHub.passed(f'extra-{i}' for i in range(100 - len(jobs)))
                self.verify()
                jobs.append({'name': 'unexpected failure', 'status': 'completed', 'conclusion': 'failure'})
                self.assert_blocked()
                self.assertTrue(any(f'/runs/{run_id}/jobs?' in call and call.endswith('page=2')
                                    for call in self.github.calls))

    def test_no_run_or_invalid_source_blocks_release(self):
        self.github.runs = {REGRESSION: [], STAGING: []}
        self.assert_blocked()
        for repo, commit in (('bad/path?query', self.sha), ('owner/repo', 'main'),
                             ('owner/repo', self.sha[:39]), ('owner/repo', self.sha.upper())):
            with self.assertRaises(ValueError):
                self.gate.verify(repo, commit)

    def test_verifier_has_no_bypass_input(self):
        source = (ROOT / 'hack/release/verify_gate.py').read_text(encoding='utf-8')
        self.assertEqual(['--repository', '--commit'], re.findall(r"add_argument\('([^']+)'", source))
        self.assertNotIn('environ', source)

    def test_api_queries_remain_read_only(self):
        with patch.object(self.gate.subprocess, 'check_output', return_value='{}') as command:
            self.gate.api('repos/owner/repo/actions/runs/1/jobs')
            self.assertEqual(command.call_args.args[0], ['gh', 'api', 'repos/owner/repo/actions/runs/1/jobs'])


class AwaitRegressionPrerequisitesTest(unittest.TestCase):
    """Staging starts only after the regression run's image-publishing jobs pass."""

    def setUp(self):
        self.waiter = load('await_gate_jobs.py')
        self.gate = self.waiter.verify_gate
        self.sha = 'a' * 40
        self.github = FakeGitHub(self.gate, self.sha)
        self.sleeps = []

    def wait(self, timeout=10):
        with patch.object(self.gate, 'api', side_effect=self.github.api), patch('builtins.print'):
            return self.waiter.wait(REPO, self.sha, timeout * 60, 60,
                                    sleep=self.sleep, clock=lambda: 60 * len(self.sleeps))

    def sleep(self, seconds):
        self.sleeps.append(seconds)

    def test_prerequisites_are_the_jobs_staging_used_to_need(self):
        self.assertEqual(
            {name for name in REQUIRED_BEFORE_SPLIT
             if name in ('Static + Generated Checks', 'Root, CLI + Integration Tests')
             or name.startswith(('Platform Service Tests (', 'Kind ('))},
            set(self.gate.STAGING_PREREQUISITE_JOBS))
        self.assertLessEqual(set(self.gate.STAGING_PREREQUISITE_JOBS),
                             set(self.gate.REQUIRED_EVIDENCE[REGRESSION]))

    def test_proceeds_once_every_prerequisite_succeeded_even_if_the_run_is_unfinished(self):
        self.github.runs[REGRESSION][0].update(status='in_progress', conclusion=None)
        self.github.jobs[100] = [job for job in self.github.jobs[100]
                                 if job['name'] in self.gate.STAGING_PREREQUISITE_JOBS]
        self.assertEqual(100, self.wait())
        self.assertEqual([], self.sleeps)

    def test_waits_for_a_missing_run_then_for_unfinished_or_failed_prerequisites(self):
        complete = self.github.jobs[100]
        states = [
            ([], complete),
            (None, [job for job in complete if not job['name'].startswith('Kind (')]),
            (None, [{**job, 'status': 'in_progress', 'conclusion': None} for job in complete]),
            (None, [{**job, 'conclusion': 'failure'} if job['name'].startswith('Kind (org, multi)') else job
                    for job in complete]),
            (None, complete + [job for job in complete if job['name'].startswith('Kind (org, multi)')]),
            (None, complete),
        ]
        original_runs = self.github.runs[REGRESSION]

        def advance(seconds):
            self.sleeps.append(seconds)
            runs, jobs = states[len(self.sleeps)]
            self.github.runs[REGRESSION] = original_runs if runs is None else runs
            self.github.jobs[100] = jobs
        self.github.runs[REGRESSION], self.github.jobs[100] = states[0]
        self.sleep = advance
        self.assertEqual(100, self.wait())
        self.assertEqual([60] * 5, self.sleeps)

    def test_times_out_closed_when_prerequisites_never_pass(self):
        self.github.jobs[100] = [{**job, 'conclusion': 'failure'} for job in self.github.jobs[100]]
        with self.assertRaises(ValueError):
            self.wait(timeout=3)
        self.assertEqual(3, len(self.sleeps))

    def test_uses_the_latest_regression_run_and_latest_attempt(self):
        self.github.runs[REGRESSION].append(self.github.run(REGRESSION, 300, status='in_progress', conclusion=None))
        self.github.jobs[300] = [{**job, 'conclusion': 'failure'} for job in self.github.jobs[100]]
        with self.assertRaises(ValueError):
            self.wait(timeout=2)
        self.assertTrue(all('/runs/300/jobs?filter=latest' in call
                            for call in self.github.calls if '/jobs?' in call))

    def test_wrong_source_identity_fails_immediately(self):
        for changes in ({'head_sha': 'b' * 40}, {'event': 'push'}, {'path': '.github/workflows/ci.yaml'},
                        {'head_repository': {'full_name': 'someone/fork'}}):
            with self.subTest(changes=changes):
                self.github = FakeGitHub(self.gate, self.sha)
                self.sleeps = []
                self.github.runs[REGRESSION][0].update(changes)
                with self.assertRaises(ValueError):
                    self.wait()
                self.assertEqual([], self.sleeps)

    def test_transient_api_errors_are_retried_until_the_deadline(self):
        error = self.gate.subprocess.CalledProcessError(1, ['gh'])
        with patch.object(self.gate, 'api', side_effect=error), patch('builtins.print'):
            with self.assertRaises(ValueError):
                self.waiter.wait(REPO, self.sha, 120, 60, sleep=self.sleep,
                                 clock=lambda: 60 * len(self.sleeps))
        self.assertEqual([60, 60], self.sleeps)


class DispatchGateTest(unittest.TestCase):
    """One operator action starts both gate runs on the same ref."""

    def setUp(self):
        self.dispatch = load('dispatch_gate.py')
        self.sha = 'a' * 40
        self.commands = []
        self.heads = [self.sha, self.sha]
        self.fail_on = None

    def fake(self, command, **_):
        self.commands.append(command)
        if self.fail_on and self.fail_on in command:
            raise self.dispatch.subprocess.CalledProcessError(1, command)
        if command[:2] == ['gh', 'api']:
            return '{"sha": "%s"}' % self.heads.pop(0)
        return ''

    def run_dispatch(self, ref='main', commit=None, repo=REPO):
        with patch.object(self.dispatch.subprocess, 'check_output', side_effect=self.fake), \
                patch('builtins.print'):
            return self.dispatch.dispatch(repo, ref, commit)

    def test_dispatches_both_gate_workflows_on_one_ref(self):
        self.assertEqual(self.sha, self.run_dispatch(commit=self.sha))
        self.assertEqual([
            ['gh', 'api', f'repos/{REPO}/commits/main'],
            ['gh', 'workflow', 'run', REGRESSION, '--repo', REPO, '--ref', 'main'],
            ['gh', 'workflow', 'run', STAGING, '--repo', REPO, '--ref', 'main'],
            ['gh', 'api', f'repos/{REPO}/commits/main'],
        ], self.commands)

    def test_dispatched_workflows_are_exactly_the_verified_ones(self):
        gate = load('verify_gate.py')
        self.assertEqual(tuple(gate.REQUIRED_EVIDENCE), tuple(self.dispatch.verify_gate.REQUIRED_EVIDENCE))
        self.run_dispatch()
        started = [command[3] for command in self.commands if command[:3] == ['gh', 'workflow', 'run']]
        self.assertEqual(list(gate.REQUIRED_EVIDENCE), started)

    def test_unexpected_commit_dispatches_nothing(self):
        with self.assertRaises(ValueError):
            self.run_dispatch(commit='b' * 40)
        self.assertFalse([command for command in self.commands if 'workflow' in command])

    def test_invalid_input_dispatches_nothing(self):
        for repo, ref, commit in (('bad/path?query', 'main', None), (REPO, '--ref=x', None),
                                  (REPO, 'main branch', None), (REPO, '', None),
                                  (REPO, 'main', 'abc123')):
            with self.subTest(repo=repo, ref=ref, commit=commit), self.assertRaises(ValueError):
                self.run_dispatch(ref=ref, commit=commit, repo=repo)
        self.assertEqual([], self.commands)

    def test_failed_second_dispatch_is_reported_not_hidden(self):
        self.fail_on = STAGING
        with self.assertRaises(ValueError) as raised:
            self.run_dispatch()
        self.assertIn(STAGING, str(raised.exception))

    def test_failed_first_dispatch_does_not_start_staging(self):
        self.fail_on = REGRESSION
        with self.assertRaises(ValueError):
            self.run_dispatch()
        self.assertFalse([command for command in self.commands if STAGING in command])

    def test_ref_that_moved_during_dispatch_is_reported(self):
        self.heads = [self.sha, 'b' * 40]
        with self.assertRaises(ValueError) as raised:
            self.run_dispatch()
        self.assertIn('moved', str(raised.exception))

    def test_dispatcher_never_writes_anything_but_the_two_dispatches(self):
        self.run_dispatch()
        for command in self.commands:
            self.assertIn(command[1], ('api', 'workflow'))
            if command[1] == 'api':
                self.assertEqual(3, len(command), 'gh api must stay a plain GET')


if __name__ == '__main__':
    unittest.main()
