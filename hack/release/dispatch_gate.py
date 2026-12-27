"""Start both release-gate runs for one ref: Pre-release Regression and Release Staging.

The two workflows are separate top-level runs so that a failed regression job
can be re-run as soon as its own run completes, without waiting for the
serialized disposable-VM staging cells. This helper only dispatches them; it
grants nothing. verify_gate.py (run by release.yaml) remains the authorization.
"""
import argparse
import json
import re
import subprocess

import verify_gate


def head(repository, ref):
    return json.loads(subprocess.check_output(['gh', 'api', f'repos/{repository}/commits/{ref}'], text=True))['sha']


def dispatch(repository, ref, commit=None):
    if (not re.fullmatch(r'[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+', repository)
            or not re.fullmatch(r'[A-Za-z0-9_.][A-Za-z0-9_./-]*', ref)
            or (commit is not None and not re.fullmatch(r'[0-9a-f]{40}', commit))):
        raise ValueError('expected OWNER/REPO, a branch or tag name, and optionally a full commit SHA')
    try:
        before = head(repository, ref)
    except (subprocess.CalledProcessError, KeyError, ValueError) as error:
        raise ValueError(f'could not resolve {ref}: {error}') from error
    if commit is not None and before != commit:
        raise ValueError(f'{ref} is at {before}, not the expected {commit}; nothing was dispatched')
    started = []
    for workflow in verify_gate.REQUIRED_EVIDENCE:
        try:
            subprocess.check_output(['gh', 'workflow', 'run', workflow, '--repo', repository, '--ref', ref], text=True)
        except subprocess.CalledProcessError as error:
            raise ValueError(
                f'could not dispatch {workflow} (already dispatched: {", ".join(started) or "none"}); '
                f'both runs are required on the same commit: {error}') from error
        started.append(workflow)
        print(f'Dispatched {workflow} on {ref} ({before})')
    try:
        after = head(repository, ref)
    except (subprocess.CalledProcessError, KeyError, ValueError) as error:
        raise ValueError(f'dispatched both runs but could not re-resolve {ref}: {error}') from error
    if after != before:
        raise ValueError(
            f'{ref} moved from {before} to {after} during dispatch; the two runs may be on different '
            'commits and the gate will then block. Check both runs and dispatch again if needed.')
    print(f'Both gate runs target {before}. Re-run failed jobs in either run with: gh run rerun <run-id> --failed')
    print(f'Verify with: python3 hack/release/verify_gate.py --repository {repository} --commit {before}')
    return before


if __name__ == '__main__':
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument('--repository', required=True)
    parser.add_argument('--ref', required=True, help='branch or tag to test, for example main')
    parser.add_argument('--commit', help='expected full SHA of --ref; dispatch nothing if it differs')
    args = parser.parse_args()
    try:
        dispatch(args.repository, args.ref, args.commit)
    except ValueError as error:
        parser.exit(1, f'Release gate not started: {error}\n')
