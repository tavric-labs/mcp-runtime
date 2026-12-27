"""Read-only, fail-closed verification of a candidate's GitHub release evidence."""
import argparse
import json
import re
import subprocess


REGRESSION_WORKFLOW = 'pre-release-regression.yaml'
STAGING_WORKFLOW = 'release-staging.yaml'

# Release Staging waits for these regression jobs before it uses the VM: the
# Kind matrix publishes the content-hash images that staging reuses.
STAGING_PREREQUISITE_JOBS = (
    'Static + Generated Checks', 'Root, CLI + Integration Tests',
) + tuple(f'Platform Service Tests ({service})' for service in (
    'platform-api', 'runtime-api', 'analytics-api', 'ingest', 'processor', 'mcp-gateway',
    'mcp-central-gateway', 'ui',
)) + tuple(f'Kind ({mode}, {replicas}) / Full QA E2E' for mode in ('org', 'public') for replicas in ('single', 'multi'))

# The gate is two top-level runs on one commit, so a failed regression job can
# be re-run without waiting for the serialized staging cells. Both runs and
# every job listed here are required; nothing in either set is optional.
REQUIRED_EVIDENCE = {
    REGRESSION_WORKFLOW: (
        'Release gate', 'Automation Regression', 'UI unit and browser regressions',
        'Plugin Tests', 'Native registry authorization acceptance',
        'Protocol and transport matrix', 'Benchmarks', 'Repository SBOM',
        'Gosec Scan', 'Gitleaks Scan', 'Supply chain / Trivy FS Scan',
        'macOS companion / Compile universal companion preview',
        'Scoped observability / Cilium Scoped Observability',
    ) + STAGING_PREREQUISITE_JOBS + tuple(f'Supply chain / Trivy {image} Image' for image in (
        'operator', 'platform-api', 'analytics-api', 'runtime-api', 'ui', 'ingest',
        'processor', 'mcp-gateway', 'mcp-central-gateway', 'doctor-smoke',
    )) + tuple(f'Release CLI cross-platform builds / Build {target}' for target in (
        'linux-amd64', 'linux-arm64', 'darwin-amd64', 'darwin-arm64', 'windows-amd64',
    )),
    STAGING_WORKFLOW: (
        'Await regression prerequisites', 'Staging release gate',
    ) + tuple(f'Staging ({mode}, {auth}) / staging-e2e' for mode in ('org', 'public') for auth in ('disabled', 'enabled')),
}


def validate_source(run, commit, repository, workflow):
    """Require one of the gate workflows, dispatched in this repository on this commit."""
    if workflow not in REQUIRED_EVIDENCE:
        raise ValueError(f'{workflow} is not release evidence')
    # GitHub may qualify the workflow file with @<ref>. The source SHA and
    # repository remain independently required below; a ref is not evidence.
    path = run.get('path')
    expected_path = r'\.github/workflows/' + re.escape(workflow) + r'(?:@[^\s@]+)?'
    valid_path = isinstance(path, str) and re.fullmatch(expected_path, path) is not None
    if (run.get('head_sha') != commit or run.get('event') != 'workflow_dispatch'
            or not valid_path
            or (run.get('head_repository') or {}).get('full_name') != repository):
        raise ValueError(f'{workflow} must be dispatched on this exact commit in this repository')


def validate_run(run, commit, repository, workflow):
    validate_source(run, commit, repository, workflow)
    if run.get('status') != 'completed' or run.get('conclusion') != 'success':
        raise ValueError(f'{workflow} must complete successfully on this exact commit')


def validate_jobs(jobs, required):
    for name in required:
        matches = [job for job in jobs if job.get('name') == name]
        if len(matches) != 1 or matches[0].get('status') != 'completed' or matches[0].get('conclusion') != 'success':
            raise ValueError(f'required release check missing, incomplete or unsuccessful: {name}')
    if any(job.get('conclusion') not in ('success', 'skipped') for job in jobs):
        raise ValueError('a release check did not succeed')


def api(path):
    return json.loads(subprocess.check_output(['gh', 'api', path], text=True))


def validate_arguments(repository, commit):
    if not re.fullmatch(r'[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+', repository) or not re.fullmatch(r'[0-9a-f]{40}', commit):
        raise ValueError('expected OWNER/REPO and a full source commit SHA')


def latest_run(repository, commit, workflow):
    runs = api(f'repos/{repository}/actions/workflows/{workflow}/runs?head_sha={commit}&event=workflow_dispatch&per_page=100')['workflow_runs']
    if not runs:
        raise LookupError(f'no {workflow} run exists for this exact commit')
    # The latest run is authoritative; an older success cannot hide a later failure.
    return max(runs, key=lambda item: item['id'])


def latest_jobs(repository, run_id):
    # filter=latest: a re-run replaces the jobs of earlier attempts.
    jobs = []
    page = 1
    while True:
        batch = api(f'repos/{repository}/actions/runs/{run_id}/jobs?filter=latest&per_page=100&page={page}')['jobs']
        jobs.extend(batch)
        if len(batch) < 100:
            return jobs
        page += 1


def verify(repository, commit):
    validate_arguments(repository, commit)
    passed = []
    for workflow, required in REQUIRED_EVIDENCE.items():
        try:
            run = latest_run(repository, commit, workflow)
        except LookupError as error:
            raise ValueError(str(error)) from error
        validate_run(run, commit, repository, workflow)
        validate_jobs(latest_jobs(repository, run['id']), required)
        passed.append(f'{workflow} {run["id"]}')
    print(f'Release gate passed: {commit} ({", ".join(passed)})')


if __name__ == '__main__':
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--repository', required=True)
    parser.add_argument('--commit', required=True)
    args = parser.parse_args()
    try:
        verify(args.repository, args.commit)
    except (ValueError, KeyError, subprocess.CalledProcessError) as error:
        parser.exit(1, f'Release blocked: {error}\n')
