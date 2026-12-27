"""Offline policy gate for who may write the shared GHCR image cache.

The unscoped cache namespace is read by Staging E2E and releases, so only
merged code on refs/heads/main may write it. These checks read the workflow
files (PyYAML when importable, otherwise a small built-in parser) and never
touch a registry, a cluster or the network. Every rule is also exercised
against a deliberately bad fixture so a weakened rule fails this file.

Set IMAGE_CACHE_POLICY_STRICT=1 to ignore the temporary ci.yaml allowlist.
"""
import datetime
import os
import re
import unittest
import warnings
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]
WORKFLOWS = ROOT / '.github/workflows'
SPECS_GO = ROOT / 'internal/cli/setup/platform/imagecache/specs.go'

WARM = 'image-cache-warm.yaml'
RELEASE_STAGING = 'release-staging.yaml'
TRUSTED_REGISTRY_PREFIX = 'ghcr.io/${{ github.repository_owner }}/'

# ci.yaml's qa-e2e job still pushes from pull_request. Until the lead applies
# the PR-scoped env contract (E2E_GHCR_PUSH "0" for untrusted events,
# E2E_IMAGE_CACHE_SCOPE, read-only registries) it is the single allowlisted
# violator. TODO: delete CI_ALLOWLISTED and this date once ci.yaml is fixed;
# the test fails when the date passes.
CI_ALLOWLISTED = 'ci.yaml'
ALLOW_CI_PUSH_UNTIL = datetime.date(2027, 1, 26)


# ---------------------------------------------------------------- parsing

def _scalar(text):
    text = text.strip()
    if text == '':
        return None
    if text == '{}':
        return {}
    if text == '[]':
        return []
    if len(text) >= 2 and text[0] == text[-1] and text[0] in '"\'':
        return text[1:-1]
    if text.startswith('['):
        return [_scalar(p) for p in text[1:-1].split(',') if p.strip()]
    if text.startswith('{'):
        out = {}
        for part in text[1:-1].split(','):
            if ':' in part:
                key, value = part.split(':', 1)
                out[key.strip()] = _scalar(value)
        return out
    return text


def _strip_comment(line):
    for match in re.finditer(r'\s#', line):
        head = line[:match.start()]
        if head.count('"') % 2 == 0 and head.count("'") % 2 == 0:
            return head.rstrip()
    return line.rstrip()


_KEY = re.compile(r'^([A-Za-z0-9_.\-"\']+):(?:\s+(.*))?$')


def mini_yaml(text):
    """Parse the block-style YAML subset used by the repository workflows."""
    lines = text.split('\n')
    pos = 0

    def indent_of(line):
        return len(line) - len(line.lstrip(' '))

    def skip():
        nonlocal pos
        while pos < len(lines) and (not lines[pos].strip() or lines[pos].lstrip().startswith('#')):
            pos += 1

    def node(min_indent):
        skip()
        ind = indent_of(lines[pos])
        stripped = lines[pos].strip()
        if stripped == '-' or stripped.startswith('- '):
            return seq(ind)
        return mapping(ind)

    def block_scalar(parent_indent, style='|'):
        nonlocal pos
        body = []
        while pos < len(lines) and (not lines[pos].strip() or indent_of(lines[pos]) > parent_indent):
            body.append(lines[pos])
            pos += 1
        base = min((indent_of(b) for b in body if b.strip()), default=0)
        body = [b[base:] for b in body]
        if style.startswith('>'):
            text = ' '.join(b for b in body if b.strip())
            return text if style.endswith('-') else text + '\n'
        text = '\n'.join(body).rstrip('\n')
        return text if style.endswith('-') else text + '\n'

    def mapping(ind):
        nonlocal pos
        out = {}
        while True:
            skip()
            if pos >= len(lines) or indent_of(lines[pos]) != ind:
                return out
            stripped = _strip_comment(lines[pos].strip())
            if stripped.startswith('- '):
                return out
            match = _KEY.match(stripped)
            if not match:
                raise ValueError('unparsable line %d: %r' % (pos + 1, lines[pos]))
            key = match.group(1).strip('"\'')
            value = (match.group(2) or '').strip()
            pos += 1
            if value[:1] in ('|', '>'):
                out[key] = block_scalar(ind, value)
            elif value == '':
                skip()
                nxt = lines[pos] if pos < len(lines) else ''
                is_seq = nxt.strip().startswith('- ') or nxt.strip() == '-'
                if pos < len(lines) and (indent_of(nxt) > ind or (is_seq and indent_of(nxt) == ind)):
                    out[key] = node(ind)
                else:
                    out[key] = None
            else:
                # A plain scalar may continue on deeper-indented lines (folded).
                while pos < len(lines) and lines[pos].strip() and indent_of(lines[pos]) > ind \
                        and not lines[pos].lstrip().startswith('#') and value[:1] not in '"\'[{':
                    value += ' ' + _strip_comment(lines[pos].strip())
                    pos += 1
                out[key] = _scalar(value)

    def seq(ind):
        nonlocal pos
        out = []
        while True:
            skip()
            if pos >= len(lines) or indent_of(lines[pos]) != ind:
                return out
            stripped = lines[pos].strip()
            if not (stripped == '-' or stripped.startswith('- ')):
                return out
            rest = _strip_comment(stripped[1:].strip())
            if rest == '':
                pos += 1
                out.append(node(ind))
            elif _KEY.match(rest) and rest[0] not in '"\'':
                offset = len(lines[pos]) - len(lines[pos].lstrip(' -'))
                lines[pos] = ' ' * offset + rest
                out.append(mapping(offset))
            else:
                pos += 1
                out.append(_scalar(rest))

    skip()
    return node(0) if pos < len(lines) else {}


def parse_yaml(text):
    try:
        import yaml  # type: ignore
    except ImportError:
        return mini_yaml(text)
    return yaml.safe_load(text)


def load_workflows():
    return {p.name: parse_yaml(p.read_text()) for p in sorted(WORKFLOWS.glob('*.y*ml'))}


# ------------------------------------------------------------ model helpers

def triggers(wf):
    on = wf.get('on', wf.get(True))
    if isinstance(on, str):
        return {on: {}}
    if isinstance(on, list):
        return {name: {} for name in on}
    return on or {}


def pr_triggered(wf):
    return bool({'pull_request', 'pull_request_target'} & set(triggers(wf)))


def jobs(wf):
    return (wf.get('jobs') or {}).items()


def job_env(wf, job):
    """Every value assigned to each env var at workflow, job or step level."""
    values = {}
    scopes = [wf.get('env'), job.get('env')] + [s.get('env') for s in job.get('steps') or []]
    for env in scopes:
        for key, value in (env or {}).items():
            values.setdefault(key, []).append(str(value))
    return values


def packages_permission(wf, job):
    perms = job['permissions'] if 'permissions' in job else wf.get('permissions')
    if isinstance(perms, str):
        return perms  # read-all / write-all
    return (perms or {}).get('packages')


def callers_of(workflows):
    """Map a reusable workflow name to the workflows that call it."""
    called = {}
    for name, wf in workflows.items():
        for _, job in jobs(wf):
            uses = job.get('uses') or ''
            match = re.match(r'\./\.github/workflows/([^@/]+\.ya?ml)$', uses)
            if match:
                called.setdefault(match.group(1), set()).add(name)
    return called


def untrusted_event(name, workflows, called=None, seen=()):
    """True when the workflow can run for a pull request, directly or via a caller."""
    called = callers_of(workflows) if called is None else called
    if pr_triggered(workflows[name]):
        return True
    return any(
        untrusted_event(caller, workflows, called, seen + (name,))
        for caller in called.get(name, ()) if caller not in seen
    )


# ------------------------------------------------------------------- rules
# Each rule returns a list of violation strings for one parsed workflow.

def rule_a_pr_cannot_write_trusted_cache(name, wf, pr_context):
    if not pr_context:
        return []
    out = []
    for job_name, job in jobs(wf):
        env = job_env(wf, job)
        if '1' in env.get('E2E_GHCR_PUSH', []):
            out.append('%s/%s: PR-reachable job sets E2E_GHCR_PUSH to a literal "1"' % (name, job_name))
        if packages_permission(wf, job) in ('write', 'write-all') and 'E2E_IMAGE_CACHE_SCOPE' not in env:
            out.append('%s/%s: PR-reachable job has packages: write without E2E_IMAGE_CACHE_SCOPE' % (name, job_name))
    return out


def rule_b_push_needs_ref_guard(name, wf):
    out = []
    for job_name, job in jobs(wf):
        env = job_env(wf, job)
        pushes = [v for v in env.get('E2E_GHCR_PUSH', []) if v != '0']
        if not pushes:
            continue
        guarded = '1' in env.get('E2E_GHCR_PUSH_REF_GUARD', []) and \
            all(v == '1' for v in env.get('E2E_GHCR_PUSH_REF_GUARD', []))
        warm_main = name == WARM and 'refs/heads/main' in str(job.get('if', ''))
        if not (guarded or warm_main):
            out.append('%s/%s: E2E_GHCR_PUSH is not "0" without E2E_GHCR_PUSH_REF_GUARD "1"' % (name, job_name))
    return out


def rule_c_staging_reads_trusted_only(name, wf):
    out = []
    if name == 'staging-e2e.yaml':
        for job_name, job in jobs(wf):
            env = job_env(wf, job)
            if packages_permission(wf, job) not in (None, 'read'):
                out.append('%s/%s: staging must not hold packages: %s' % (name, job_name, packages_permission(wf, job)))
            if 'E2E_IMAGE_CACHE_SCOPE' in env:
                out.append('%s/%s: staging must not set E2E_IMAGE_CACHE_SCOPE' % (name, job_name))
            for value in env.get('E2E_IMAGE_CACHE_READ_REGISTRIES', []):
                for registry in filter(None, (r.strip() for r in value.split(','))):
                    if registry != TRUSTED_REGISTRY_PREFIX + 'mcp-runtime':
                        out.append('%s/%s: staging reads non-trusted cache registry %r' % (name, job_name, registry))
        if packages_permission(wf, {}) not in ('read',):
            out.append('%s: top-level permissions must be packages: read' % name)
    if name == RELEASE_STAGING:
        job = (wf.get('jobs') or {}).get('staging-e2e')
        if job is None:
            out.append('%s: staging-e2e job not found' % name)
        elif packages_permission(wf, job) != 'read':
            out.append('%s/staging-e2e: must have packages: read only' % name)
        # No job in the release staging run may write the cache it reads.
        for job_name, other in jobs(wf):
            if packages_permission(wf, other) not in (None, 'read'):
                out.append('%s/%s: release staging must not hold packages: %s' % (
                    name, job_name, packages_permission(wf, other)))
    elif any(str(job.get('uses', '')).endswith('/staging-e2e.yaml') for _, job in jobs(wf)):
        out.append('%s: only %s may call staging-e2e.yaml' % (name, RELEASE_STAGING))
    return out


def rule_d_warm_is_main_only(name, wf):
    if name != WARM:
        return []
    out = []
    on = set(triggers(wf))
    if on != {'push', 'workflow_dispatch'}:
        out.append('%s: triggers must be exactly push and workflow_dispatch, got %s' % (name, sorted(map(str, on))))
    if (triggers(wf).get('push') or {}).get('branches') != ['main']:
        out.append('%s: push must be limited to branches: [main]' % name)
    for job_name, job in jobs(wf):
        if 'refs/heads/main' not in str(job.get('if', '')):
            out.append('%s/%s: job if must test refs/heads/main' % (name, job_name))
        if job.get('uses'):
            out.append('%s/%s: must not call a reusable workflow' % (name, job_name))
        if 'E2E_IMAGE_CACHE_SCOPE' in job_env(wf, job):
            out.append('%s/%s: trusted warm job must not set a cache scope' % (name, job_name))
    if (wf.get('concurrency') or {}).get('group') != 'image-cache-warm' or \
            str((wf.get('concurrency') or {}).get('cancel-in-progress')).lower() != 'false':
        out.append('%s: concurrency must be group image-cache-warm with cancel-in-progress false' % name)
    return out


def specs_keys(text):
    return re.findall(r'^\t"([a-z0-9-]+)": \{', text, re.M)


def warm_table(wf):
    """Return {component: (image, dockerfile)} from the WARM_COMPONENTS env."""
    table = {}
    for _, job in jobs(wf):
        for step in job.get('steps') or []:
            raw = (step.get('env') or {}).get('WARM_COMPONENTS')
            for line in (raw or '').splitlines():
                if line.strip():
                    component, image, dockerfile = line.strip().split('|')
                    table[component] = (image, dockerfile)
    return table


def rule_e_warm_components_match_specs(name, wf, specs_text):
    if name != WARM:
        return []
    out = []
    table = warm_table(wf)
    keys = specs_keys(specs_text)
    if not keys:
        return ['%s: could not parse Specs keys' % name]
    if set(table) != set(keys):
        out.append('%s: components %s != Specs keys %s' % (name, sorted(table), sorted(keys)))
    blocks = re.split(r'^\t"[a-z0-9-]+": \{', specs_text, flags=re.M)[1:]
    for key, block in zip(keys, blocks):
        if key not in table:
            continue
        image, dockerfile = table[key]
        if 'UseMake:    true' in block or 'UseMake: true' in block:
            expected = '-'
        else:
            expected = re.search(r'Dockerfile:\s*"([^"]+)"', block).group(1)
        if dockerfile != expected:
            out.append('%s: %s dockerfile %r != Specs %r' % (name, key, dockerfile, expected))
    inverse = {}
    for local, comp in re.findall(r'case "(mcp-[a-z-]+)":\s*return "([a-z0-9-]+)"', specs_text):
        inverse[comp] = 'docker.io/library/%s:latest' % local
    for key, (image, _) in table.items():
        if key in inverse and image != inverse[key]:
            out.append('%s: %s image %r != ComponentFromLocalImage inverse %r' % (name, key, image, inverse[key]))
    return out


def rule_f_registry_is_owner_ghcr(name, wf):
    out = []
    for job_name, job in jobs(wf):
        for value in job_env(wf, job).get('E2E_IMAGE_CACHE_REGISTRY', []):
            if not value.startswith(TRUSTED_REGISTRY_PREFIX):
                out.append('%s/%s: E2E_IMAGE_CACHE_REGISTRY %r is not ghcr.io/<owner>' % (name, job_name, value))
    return out


def evaluate(workflows, specs_text):
    called = callers_of(workflows)
    result = {}
    for name, wf in workflows.items():
        pr = untrusted_event(name, workflows, called)
        result[name] = (
            rule_a_pr_cannot_write_trusted_cache(name, wf, pr)
            + rule_b_push_needs_ref_guard(name, wf)
            + rule_c_staging_reads_trusted_only(name, wf)
            + rule_d_warm_is_main_only(name, wf)
            + rule_e_warm_components_match_specs(name, wf, specs_text)
            + rule_f_registry_is_owner_ghcr(name, wf)
        )
    return result


# ----------------------------------------------------------------- fixtures

PR_PUSH_LITERAL = '''
on:
  pull_request: {}
permissions:
  contents: read
jobs:
  qa:
    runs-on: ubuntu-24.04
    steps:
      - run: x
        env:
          E2E_GHCR_PUSH: "1"
'''
PR_PACKAGES_WRITE = '''
on:
  pull_request_target: {}
jobs:
  qa:
    runs-on: ubuntu-24.04
    permissions:
      packages: write
    steps:
      - run: x
'''
PUSH_NO_GUARD = '''
on:
  workflow_dispatch: {}
jobs:
  qa:
    runs-on: ubuntu-24.04
    steps:
      - run: x
        env:
          E2E_GHCR_PUSH: ${{ github.ref == 'refs/heads/main' && '1' || '0' }}
'''
STAGING_WRITE = '''
on:
  workflow_dispatch: {}
permissions:
  packages: read
jobs:
  staging:
    runs-on: ubuntu-24.04
    permissions:
      packages: write
    steps:
      - run: x
        env:
          E2E_IMAGE_CACHE_READ_REGISTRIES: ghcr.io/${{ github.repository_owner }}/mcp-runtime,ghcr.io/${{ github.repository_owner }}/scratch
'''
WARM_PR = '''
on:
  pull_request: {}
  push:
    branches: [ "main" ]
jobs:
  warm:
    runs-on: ubuntu-24.04
    steps:
      - run: x
'''
WARM_BAD_COMPONENTS = '''
on:
  push:
    branches: [ "main" ]
  workflow_dispatch: {}
concurrency:
  group: image-cache-warm
  cancel-in-progress: false
jobs:
  warm:
    if: github.ref == 'refs/heads/main'
    runs-on: ubuntu-24.04
    steps:
      - run: x
        env:
          WARM_COMPONENTS: |
            operator|docker.io/library/mcp-runtime-operator:latest|-
            bogus|docker.io/library/mcp-bogus:latest|x/Dockerfile
'''
FOREIGN_REGISTRY = '''
on:
  workflow_dispatch: {}
jobs:
  qa:
    runs-on: ubuntu-24.04
    steps:
      - run: x
        env:
          E2E_IMAGE_CACHE_REGISTRY: docker.io/someone/else
'''


def norm(value):
    """Comparable form: string leaves, `on` key, YAML-vs-parser blank handling."""
    if isinstance(value, dict):
        return {('on' if k is True else str(k)): norm(v) for k, v in value.items()}
    if isinstance(value, list):
        return [norm(v) for v in value]
    return '' if value is None else str(value).lower() if isinstance(value, bool) else str(value)


def fixture(text):
    return parse_yaml(text)


class PolicyRules(unittest.TestCase):
    """Each rule must flag its bad fixture, proving the rule has teeth."""

    def test_a_pr_literal_push_is_flagged(self):
        self.assertTrue(rule_a_pr_cannot_write_trusted_cache('x.yaml', fixture(PR_PUSH_LITERAL), True))

    def test_a_pr_packages_write_without_scope_is_flagged(self):
        self.assertTrue(rule_a_pr_cannot_write_trusted_cache('x.yaml', fixture(PR_PACKAGES_WRITE), True))

    def test_a_scope_in_job_allows_packages_write(self):
        wf = fixture(PR_PACKAGES_WRITE.replace('- run: x', '- run: x\n        env:\n          E2E_IMAGE_CACHE_SCOPE: pr-1'))
        self.assertEqual([], rule_a_pr_cannot_write_trusted_cache('x.yaml', wf, True))

    def test_a_non_pr_workflow_is_not_checked(self):
        self.assertEqual([], rule_a_pr_cannot_write_trusted_cache('x.yaml', fixture(PR_PUSH_LITERAL), False))

    def test_a_reusable_workflow_inherits_pr_context(self):
        workflows = {
            'caller.yaml': fixture('on:\n  pull_request: {}\njobs:\n  c:\n    uses: ./.github/workflows/callee.yaml\n'),
            'callee.yaml': fixture('on:\n  workflow_call: {}\njobs:\n  j:\n    steps:\n      - run: x\n'),
        }
        self.assertTrue(untrusted_event('callee.yaml', workflows))

    def test_b_push_without_guard_is_flagged(self):
        self.assertTrue(rule_b_push_needs_ref_guard('x.yaml', fixture(PUSH_NO_GUARD)))

    def test_b_push_with_guard_passes(self):
        wf = fixture(PUSH_NO_GUARD.replace('E2E_GHCR_PUSH:', 'E2E_GHCR_PUSH_REF_GUARD: "1"\n          E2E_GHCR_PUSH:'))
        self.assertEqual([], rule_b_push_needs_ref_guard('x.yaml', wf))

    def test_b_literal_zero_needs_no_guard(self):
        wf = fixture(PUSH_NO_GUARD.replace("${{ github.ref == 'refs/heads/main' && '1' || '0' }}", '"0"'))
        self.assertEqual([], rule_b_push_needs_ref_guard('x.yaml', wf))

    def test_c_staging_write_and_foreign_registry_are_flagged(self):
        found = rule_c_staging_reads_trusted_only('staging-e2e.yaml', fixture(STAGING_WRITE))
        self.assertTrue(any('packages: write' in v for v in found), found)
        self.assertTrue(any('non-trusted' in v for v in found), found)

    def test_c_release_staging_job_must_be_read_only(self):
        source = 'on:\n  workflow_dispatch: {}\njobs:\n  staging-e2e:\n    permissions:\n      packages: %s\n    uses: ./.github/workflows/staging-e2e.yaml\n'
        self.assertTrue(rule_c_staging_reads_trusted_only(RELEASE_STAGING, fixture(source % 'write')))
        self.assertEqual([], rule_c_staging_reads_trusted_only(RELEASE_STAGING, fixture(source % 'read')))
        self.assertTrue(rule_c_staging_reads_trusted_only(
            RELEASE_STAGING, fixture('on:\n  workflow_dispatch: {}\njobs:\n  other:\n    runs-on: x\n')))
        helper = source % 'read' + '  helper:\n    permissions:\n      packages: write\n    runs-on: x\n'
        self.assertTrue(rule_c_staging_reads_trusted_only(RELEASE_STAGING, fixture(helper)))

    def test_c_only_release_staging_may_call_the_vm_workflow(self):
        wf = fixture('on:\n  workflow_dispatch: {}\njobs:\n  staging-e2e:\n    permissions:\n      packages: read\n    uses: ./.github/workflows/staging-e2e.yaml\n')
        for name in ('pre-release-regression.yaml', 'ci.yaml', 'x.yaml'):
            self.assertTrue(rule_c_staging_reads_trusted_only(name, wf), name)

    def test_d_warm_with_pull_request_trigger_is_flagged(self):
        found = rule_d_warm_is_main_only(WARM, fixture(WARM_PR))
        self.assertTrue(any('triggers' in v for v in found), found)
        self.assertTrue(any('refs/heads/main' in v for v in found), found)

    def test_e_wrong_components_are_flagged(self):
        found = rule_e_warm_components_match_specs(WARM, fixture(WARM_BAD_COMPONENTS), SPECS_GO.read_text())
        self.assertTrue(any('!= Specs keys' in v for v in found), found)

    def test_f_foreign_registry_is_flagged(self):
        self.assertTrue(rule_f_registry_is_owner_ghcr('x.yaml', fixture(FOREIGN_REGISTRY)))

    def test_mini_parser_matches_pyyaml_when_available(self):
        try:
            import yaml  # type: ignore
        except ImportError:
            self.skipTest('PyYAML not installed')
        for path in sorted(WORKFLOWS.glob('*.y*ml')):
            expected = norm(yaml.safe_load(path.read_text()))
            actual = norm(mini_yaml(path.read_text()))
            self.assertEqual(expected, actual, path.name)


# ------------------------------------------------------------- real files

class RepositoryWorkflows(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.workflows = load_workflows()
        cls.specs = SPECS_GO.read_text()
        cls.results = evaluate(cls.workflows, cls.specs)

    def violations(self):
        strict = os.environ.get('IMAGE_CACHE_POLICY_STRICT') == '1'
        allowed_active = not strict and datetime.date.today() <= ALLOW_CI_PUSH_UNTIL
        out = []
        for name, found in self.results.items():
            if name == CI_ALLOWLISTED and allowed_active:
                continue
            out.extend(found)
        return out

    def test_workflows_follow_cache_trust_policy(self):
        self.assertEqual([], self.violations())

    def test_ci_allowlist_has_not_expired(self):
        if os.environ.get('IMAGE_CACHE_POLICY_STRICT') == '1':
            return
        self.assertLessEqual(
            datetime.date.today(), ALLOW_CI_PUSH_UNTIL,
            'ALLOW_CI_PUSH_UNTIL passed: apply the ci.yaml PR-scope env contract and delete the allowlist',
        )
        if not self.results.get(CI_ALLOWLISTED):
            warnings.warn('ci.yaml no longer violates the policy; delete CI_ALLOWLISTED and ALLOW_CI_PUSH_UNTIL')

    def test_warm_workflow_exists_and_parsed_components(self):
        self.assertIn(WARM, self.workflows)
        self.assertEqual(set(specs_keys(self.specs)), set(warm_table(self.workflows[WARM])))
        self.assertGreaterEqual(len(specs_keys(self.specs)), 10)

    def test_full_qa_pushes_only_on_main(self):
        wf = self.workflows['full-qa-e2e.yaml']
        for _, job in jobs(wf):
            env = job_env(wf, job)
            self.assertTrue(all("github.ref == 'refs/heads/main'" in v for v in env['E2E_GHCR_PUSH']), env)
            self.assertEqual(['1'], env['E2E_GHCR_PUSH_REF_GUARD'])

    def test_scoped_observability_is_a_pull_only_reader(self):
        wf = self.workflows['scoped-observability-e2e.yaml']
        self.assertTrue(untrusted_event('scoped-observability-e2e.yaml', self.workflows))
        for _, job in jobs(wf):
            env = job_env(wf, job)
            self.assertEqual('read', packages_permission(wf, job))
            self.assertEqual(['1'], env['E2E_IMAGE_CACHE'])
            self.assertEqual(['0'], env['E2E_GHCR_PUSH'])
            self.assertEqual(['1'], env['E2E_GHCR_PUSH_REF_GUARD'])
            self.assertNotIn('E2E_IMAGE_CACHE_SCOPE', env)
        # A called workflow cannot exceed its caller: the gate must grant read, and only read.
        caller = self.workflows['pre-release-regression.yaml']['jobs']['scoped-observability']
        self.assertEqual('read', packages_permission(self.workflows['pre-release-regression.yaml'], caller))


if __name__ == '__main__':
    unittest.main()
