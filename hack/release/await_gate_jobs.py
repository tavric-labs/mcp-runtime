"""Read-only wait for the regression jobs that Release Staging depends on.

Release Staging runs beside Pre-release Regression instead of inside it. This
keeps the previous ordering: no staging cell uses the disposable VM until the
regression run for the same commit has passed its static, unit and service
checks and its Kind matrix has published the content-hash images. It is not the
release authorization; verify_gate.py checks both complete runs.
"""
import argparse
import subprocess
import time

import verify_gate


def pending(repository, commit):
    """Return (run id, None) when every prerequisite passed, else (run id or None, reason)."""
    try:
        run = verify_gate.latest_run(repository, commit, verify_gate.REGRESSION_WORKFLOW)
    except LookupError as error:
        return None, str(error)
    verify_gate.validate_source(run, commit, repository, verify_gate.REGRESSION_WORKFLOW)
    jobs = verify_gate.latest_jobs(repository, run['id'])
    for name in verify_gate.STAGING_PREREQUISITE_JOBS:
        matches = [job for job in jobs if job.get('name') == name]
        if len(matches) != 1 or matches[0].get('status') != 'completed' or matches[0].get('conclusion') != 'success':
            return run['id'], f'run {run["id"]}: not yet successful: {name}'
    return run['id'], None


def wait(repository, commit, timeout_seconds, interval_seconds, sleep=time.sleep, clock=time.monotonic):
    verify_gate.validate_arguments(repository, commit)
    deadline = clock() + timeout_seconds
    while True:
        try:
            run_id, reason = pending(repository, commit)
        except (subprocess.CalledProcessError, KeyError) as error:
            # A failed read is never treated as a pass; retry until the deadline.
            run_id, reason = None, f'GitHub API read failed: {error}'
        if reason is None:
            print(f'Regression prerequisites passed for {commit} (Pre-release Regression {run_id})')
            return run_id
        print(f'Waiting: {reason}', flush=True)
        if clock() >= deadline:
            raise ValueError(f'regression prerequisites did not pass in time ({reason})')
        sleep(interval_seconds)


if __name__ == '__main__':
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument('--repository', required=True)
    parser.add_argument('--commit', required=True)
    parser.add_argument('--timeout-minutes', type=int, default=120)
    parser.add_argument('--interval-seconds', type=int, default=60)
    args = parser.parse_args()
    try:
        if args.timeout_minutes < 1 or args.interval_seconds < 10:
            raise ValueError('expected a timeout of at least 1 minute and an interval of at least 10 seconds')
        wait(args.repository, args.commit, args.timeout_minutes * 60, args.interval_seconds)
    except ValueError as error:
        parser.exit(1, f'Staging blocked: {error}\n')
