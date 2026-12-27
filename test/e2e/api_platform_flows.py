"""API platform request flows for QA E2E.

Entry point: ``python3 test/e2e/api_platform_flows.py`` with the environment
set by ``run_api_platform_http_flows`` in ``qa-e2e.sh``. The flow lives in the
sibling ``api_platform_*`` modules; each section takes the shared context and
the sections run in the order listed in ``SECTIONS``.
"""
import os

import api_platform_admin
import api_platform_auth
import api_platform_registry
import api_platform_runtime
import api_platform_teams
import api_platform_teardown
from _helpers_loader import load_e2e_helpers
from api_platform_context import FlowContext

SECTIONS = (
    ("auth", api_platform_auth.run),
    ("teams", api_platform_teams.run),
    ("registry", api_platform_registry.run),
    ("runtime", api_platform_runtime.run),
    ("admin", api_platform_admin.run),
    ("teardown", api_platform_teardown.run),
)


def run_sections(ctx):
    for _name, run in SECTIONS:
        run(ctx)


def main():
    _helpers = load_e2e_helpers()
    ctx = FlowContext.from_env(os.environ, check=_helpers.check)
    run_sections(ctx)


if __name__ == "__main__":
    main()
