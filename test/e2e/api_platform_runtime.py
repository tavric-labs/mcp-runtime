"""Analytics, runtime server and events, agent/grant/session CRUD and a temporary server."""
import urllib.parse

from api_platform_http import (
    quote_segment,
)


def run(ctx):
    check = ctx.check
    expect_json = ctx.http.expect_json
    api_base = ctx.api_base
    suffix = ctx.suffix
    server_name = ctx.server_name
    human_id = ctx.human_id
    admin_key_headers = ctx.admin_key_headers
    admin_headers = ctx.admin_headers
    user_headers = ctx.user_headers
    team_slug = ctx.team_slug

    expect_json(f"{api_base}/analytics/usage?limit=3", headers=admin_key_headers)
    expect_json(f"{api_base}/user/analytics/usage?limit=3", headers=user_headers)
    expect_json(
        f"{api_base}/user/activity/image-publish",
        status=202,
        method="POST",
        headers=user_headers,
        body={
            "image_ref": f"registry.registry.svc.cluster.local:5000/{team_slug}/demo:{suffix}",
            "source_image": "docker.io/library/nginx:1.27-alpine",
            "mode": "pr-api-platform",
        },
    )

    server_item = expect_json(
        f"{api_base}/runtime/servers/mcp-servers-org/{quote_segment(server_name)}",
        headers=admin_key_headers,
    )
    check(
        server_item.get("server", {}).get("name") == server_name,
        "GET /api/runtime/servers/{namespace}/{name} returned server",
        f"server item response: {server_item}",
    )
    server_events = expect_json(
        f"{api_base}/runtime/server-events?namespace=mcp-servers-org&server={urllib.parse.quote(server_name)}&limit=5",
        headers=admin_key_headers,
    )
    check(
        "events" in server_events,
        "GET /api/runtime/server-events returned events key",
        f"server events response: {server_events}",
    )

    api_runtime_grant = f"{server_name}-e2e-api-grant-{suffix}"
    api_runtime_session = f"{server_name}-e2e-api-session-{suffix}"
    runtime_namespace = expect_json(
        f"{api_base}/runtime/namespaces/mcp-servers-org", headers=admin_key_headers
    ).get("namespace", {})
    api_runtime_subject = {"human_id": human_id}
    runtime_team_slug = runtime_namespace.get("team_slug", "")
    runtime_team_id = runtime_namespace.get("team_id", "")
    if runtime_team_slug and runtime_team_id:
        directory_agent = expect_json(
            f"{api_base}/runtime/teams/{quote_segment(runtime_team_slug)}/agents",
            status=201,
            method="POST",
            headers=admin_headers,
            body={"name": f"API flow agent {suffix}"},
        ).get("agent", {})
        check(
            bool(directory_agent.get("id"))
            and directory_agent.get("team_id") == runtime_team_id,
            "created runtime API test agent in the server namespace team",
            f"agent response: {directory_agent}",
        )
        api_runtime_subject.update(
            {
                "agent_id": directory_agent["id"],
                "team_id": runtime_team_id,
            }
        )
    expect_json(
        f"{api_base}/runtime/grants",
        method="POST",
        headers=admin_key_headers,
        body={
            "name": api_runtime_grant,
            "namespace": "mcp-servers-org",
            "server_ref": {"name": server_name, "namespace": "mcp-servers-org"},
            "subject": api_runtime_subject,
            "max_trust": "low",
            "allowed_side_effects": ["read"],
            "tool_rules": [{"name": "add", "decision": "allow", "required_trust": "low"}],
        },
    )
    expect_json(
        f"{api_base}/runtime/sessions",
        method="POST",
        headers=admin_key_headers,
        body={
            "name": api_runtime_session,
            "namespace": "mcp-servers-org",
            "server_ref": {"name": server_name, "namespace": "mcp-servers-org"},
            "subject": api_runtime_subject,
            "consented_trust": "low",
        },
    )
    expect_json(
        f"{api_base}/runtime/grants/mcp-servers-org/{quote_segment(api_runtime_grant)}",
        headers=admin_key_headers,
    )
    expect_json(
        f"{api_base}/runtime/sessions/mcp-servers-org/{quote_segment(api_runtime_session)}",
        headers=admin_key_headers,
    )
    grant_disable = expect_json(
        f"{api_base}/runtime/grants/mcp-servers-org/{quote_segment(api_runtime_grant)}",
        method="PATCH",
        headers=admin_key_headers,
        body={"disabled": True},
    )
    check(
        grant_disable.get("disabled") is True,
        "grant disable response marked disabled=true",
        f"grant disable response unexpected: {grant_disable}",
    )
    grant_enable = expect_json(
        f"{api_base}/runtime/grants/mcp-servers-org/{quote_segment(api_runtime_grant)}",
        method="PATCH",
        headers=admin_key_headers,
        body={"disabled": False},
    )
    check(
        grant_enable.get("disabled") is False,
        "grant enable response marked disabled=false",
        f"grant enable response unexpected: {grant_enable}",
    )
    expect_json(
        f"{api_base}/runtime/sessions/mcp-servers-org/{quote_segment(api_runtime_session)}",
        method="DELETE",
        headers=admin_key_headers,
    )
    expect_json(
        f"{api_base}/runtime/grants/mcp-servers-org/{quote_segment(api_runtime_grant)}",
        method="DELETE",
        headers=admin_key_headers,
    )

    temp_server_name = f"e2e-api-server-{suffix}"
    temp_server = expect_json(
        f"{api_base}/runtime/servers",
        method="POST",
        headers=admin_headers,
        body={
            "name": temp_server_name,
            "namespace": "mcp-servers-org",
            "spec": {
                "image": "docker.io/library/nginx:1.27-alpine",
                "port": 8080,
                "servicePort": 80,
                "publicPathPrefix": temp_server_name,
                "ingressPath": f"/{temp_server_name}/mcp",
                "gateway": {"enabled": False},
                "analytics": {"disabled": True},
            },
        },
    )
    check(
        temp_server.get("server", {}).get("name") == temp_server_name,
        "POST /api/runtime/servers created temporary server",
        f"temporary server response: {temp_server}",
    )
    expect_json(
        f"{api_base}/runtime/servers/mcp-servers-org/{quote_segment(temp_server_name)}",
        headers=admin_headers,
    )
    expect_json(
        f"{api_base}/runtime/servers/mcp-servers-org/{quote_segment(temp_server_name)}",
        method="DELETE",
        headers=admin_headers,
    )
