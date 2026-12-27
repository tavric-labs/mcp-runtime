"""Run context for the API platform request flows.

``FlowContext`` carries the values read from the environment, the HTTP
helpers, and everything a section creates for the sections after it.
Importing this module reads no environment and performs no I/O; the entry
script calls ``FlowContext.from_env`` once.
"""
import os
import uuid

from api_platform_http import Http


def new_run_suffix():
    # Unique per run and per concurrent process: time alone collides when two
    # runs start within the same second.
    return f"{uuid.uuid4().hex[:12]}{os.getpid():x}"


class FlowContext:
    def __init__(
        self,
        *,
        check,
        api_base,
        gateway_api_base,
        api_key,
        server_name,
        session_id,
        human_id,
        agent_id,
        platform_admin_email,
        platform_admin_password,
        check_multitenancy,
        request=None,
    ):
        self.check = check
        self.http = Http(check) if request is None else Http(check, request)

        # Environment.
        self.api_base = api_base
        self.gateway_api_base = gateway_api_base
        self.api_key = api_key
        self.server_name = server_name
        self.session_id = session_id
        self.human_id = human_id
        self.agent_id = agent_id
        self.platform_admin_email = platform_admin_email
        self.platform_admin_password = platform_admin_password
        self.grant_name = f"{server_name}-grant"
        self.test_user_password = "test-password-123"
        self.check_multitenancy = check_multitenancy

        self.suffix = new_run_suffix()
        self.admin_key_headers = {"x-api-key": api_key}

        # Set by api_platform_auth.
        self.admin_headers = None
        self.signup_email = None
        self.user_id = None
        self.user_namespace = None
        self.user_headers = None
        self.user_key_id = None
        self.user_key_headers = None
        self.credential_id = None
        self.registry_username = None
        self.registry_password = None

        # Set by api_platform_teams; the other_* values only with multitenancy.
        self.team_slug = None
        self.team_namespace = None
        self.other_team_slug = None
        self.other_team_headers = None

        # Set by api_platform_registry.
        self.registry_basic_headers = None

    @classmethod
    def from_env(cls, environ, *, check, request=None):
        """Read the flow's variables in the original order.

        A missing required variable raises KeyError before any request.
        """
        api_base = environ["API_BASE"]
        gateway_api_base = environ["GATEWAY_API_BASE"]
        api_key = environ["API_KEY"]
        server_name = environ["SERVER_NAME"]
        session_id = environ["SESSION_ID"]
        human_id = environ["HUMAN_ID"]
        agent_id = environ["AGENT_ID"]
        platform_admin_email = environ["PLATFORM_ADMIN_EMAIL"]
        platform_admin_password = environ["PLATFORM_ADMIN_PASSWORD"]
        check_multitenancy = environ.get("E2E_MULTITENANCY") == "1"
        return cls(
            check=check,
            request=request,
            api_base=api_base,
            gateway_api_base=gateway_api_base,
            api_key=api_key,
            server_name=server_name,
            session_id=session_id,
            human_id=human_id,
            agent_id=agent_id,
            platform_admin_email=platform_admin_email,
            platform_admin_password=platform_admin_password,
            check_multitenancy=check_multitenancy,
        )
