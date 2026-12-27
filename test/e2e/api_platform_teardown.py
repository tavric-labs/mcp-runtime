"""Credential and key revocation, then the request-route summary."""
from api_platform_http import (
    quote_segment,
    registry_authz_headers,
)


def run(ctx):
    expect_status = ctx.http.expect_status
    expect_json = ctx.http.expect_json
    api_base = ctx.api_base
    user_headers = ctx.user_headers
    user_key_headers = ctx.user_key_headers
    credential_id = ctx.credential_id
    user_key_id = ctx.user_key_id
    registry_basic_headers = ctx.registry_basic_headers
    team_slug = ctx.team_slug

    expect_json(
        f"{api_base}/user/registry-credentials/{quote_segment(credential_id)}",
        method="DELETE",
        headers=user_headers,
    )
    expect_status(
        f"{api_base}/registry/authz",
        401,
        headers=registry_authz_headers(
            registry_basic_headers,
            repo_path=f"/v2/{team_slug}/demo/manifests/latest",
        ),
    )
    expect_json(
        f"{api_base}/user/api-keys/{quote_segment(user_key_id)}",
        method="DELETE",
        headers=user_headers,
    )
    expect_status(f"{api_base}/auth/me", 401, headers=user_key_headers)

    print("api-platform request routes:")
    for route in (
        "api:/api/auth/login",
        "api:/api/auth/oidc",
        "api:/api/auth/signup",
        "api:/api/auth/me",
        "api:/api/registry/authz",
        "api:/api/analytics/usage",
        "api:/api/user/analytics/usage",
        "api:/api/user/api-keys",
        "api:/api/user/api-keys/{id}",
        "api:/api/user/registry-credentials",
        "api:/api/user/registry-credentials/{id}",
        "api:/api/user/activity/image-publish",
        "api:/api/runtime/servers/{namespace}/{name}",
        "api:/api/runtime/server-events",
        "api:/api/runtime/teams",
        "api:/api/runtime/teams/{slug}",
        "api:/api/runtime/teams/{slug}/members/{userID}",
        "api:/api/users",
        "api:/api/runtime/namespaces",
        "api:/api/runtime/namespaces/{namespace}",
        "api:/api/runtime/grants/{namespace}/{name}",
        "api:/api/runtime/sessions/{namespace}/{name}",
        "api:/api/deployments",
        "api:/api/deployments/{namespace}/{name}",
        "api:/api/admin/namespaces",
        "api:/api/admin/audit",
        "api:/api/admin/operations",
        "api:/api/admin/deployments",
    ):
        print(f"  {route}")
