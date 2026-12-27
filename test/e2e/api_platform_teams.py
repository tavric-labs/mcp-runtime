"""Teams, memberships, multitenancy isolation and namespaces."""
from api_platform_http import (
    bearer_headers,
    quote_segment,
)


def run(ctx):
    check = ctx.check
    expect_status = ctx.http.expect_status
    expect_json = ctx.http.expect_json
    api_base = ctx.api_base
    suffix = ctx.suffix
    test_user_password = ctx.test_user_password
    check_multitenancy = ctx.check_multitenancy
    admin_headers = ctx.admin_headers
    signup_email = ctx.signup_email
    user_id = ctx.user_id

    team_slug = f"e2e-api-{suffix}"
    team_created = expect_json(
        f"{api_base}/runtime/teams",
        method="POST",
        headers=admin_headers,
        body={"slug": team_slug, "name": f"E2E API {suffix}"},
    )
    team = team_created.get("team", {})
    team_namespace = team.get("namespace", "")
    check(
        team.get("slug") == team_slug and bool(team_namespace),
        "POST /api/runtime/teams created managed team",
        f"team create response: {team_created}",
    )
    teams = expect_json(f"{api_base}/runtime/teams", headers=admin_headers)
    check(
        team_slug in {item.get("slug") for item in teams.get("teams", [])},
        "GET /api/runtime/teams listed created team",
        f"created team missing: {teams}",
    )
    expect_json(
        f"{api_base}/runtime/teams/{quote_segment(team_slug)}", headers=admin_headers
    )
    expect_json(
        f"{api_base}/runtime/teams/{quote_segment(team_slug)}/members",
        headers=admin_headers,
    )
    membership = expect_json(
        f"{api_base}/runtime/teams/{quote_segment(team_slug)}/members/{quote_segment(user_id)}",
        method="PUT",
        headers=admin_headers,
        body={"role": "member"},
    )
    check(
        membership.get("membership", {}).get("user_id") == user_id,
        "PUT /api/runtime/teams/{slug}/members/{userID} added user",
        f"membership response: {membership}",
    )
    team_user_email = f"e2e-api-team-user-{suffix}@mcpruntime.org"
    team_user = expect_json(
        f"{api_base}/users",
        status=201,
        method="POST",
        headers=admin_headers,
        body={"email": team_user_email, "password": test_user_password, "role": "user"},
    )
    team_user_id = team_user.get("user", {}).get("id", "")
    check(
        bool(team_user_id),
        "POST /api/users created user",
        f"team user response: {team_user}",
    )
    expect_json(
        f"{api_base}/runtime/teams/{quote_segment(team_slug)}/members/{quote_segment(team_user_id)}",
        method="PUT",
        headers=admin_headers,
        body={"role": "owner"},
    )
    expect_json(
        f"{api_base}/runtime/teams/{quote_segment(team_slug)}/members/{quote_segment(team_user_id)}",
        method="DELETE",
        headers=admin_headers,
    )

    if check_multitenancy:
        other_team_slug = f"e2e-api-other-{suffix}"
        other_team = expect_json(
            f"{api_base}/runtime/teams",
            method="POST",
            headers=admin_headers,
            body={"slug": other_team_slug, "name": f"E2E API Other {suffix}"},
        ).get("team", {})
        other_team_namespace = other_team.get("namespace", "")
        check(
            other_team.get("slug") == other_team_slug and bool(other_team_namespace),
            "created a second managed team for isolation checks",
            f"second team response: {other_team}",
        )
        expect_json(
            f"{api_base}/runtime/teams/{quote_segment(other_team_slug)}/members/{quote_segment(team_user_id)}",
            method="PUT",
            headers=admin_headers,
            body={"role": "owner"},
        )
        first_login = expect_json(
            f"{api_base}/auth/login",
            method="POST",
            body={"email": signup_email, "password": test_user_password},
        )
        other_login = expect_json(
            f"{api_base}/auth/login",
            method="POST",
            body={"email": team_user_email, "password": test_user_password},
        )
        first_team_headers = bearer_headers(first_login["access_token"])
        other_team_headers = bearer_headers(other_login["access_token"])
        for own_slug, own_namespace, own_headers, foreign_slug, foreign_namespace in (
            (team_slug, team_namespace, first_team_headers, other_team_slug, other_team_namespace),
            (other_team_slug, other_team_namespace, other_team_headers, team_slug, team_namespace),
        ):
            listed_teams = expect_json(f"{api_base}/runtime/teams", headers=own_headers)
            visible_slugs = {item.get("slug") for item in listed_teams.get("teams", [])}
            check(
                own_slug in visible_slugs and foreign_slug not in visible_slugs,
                f"{own_slug} sees only its own team",
                f"visible teams: {listed_teams}",
            )
            expect_json(
                f"{api_base}/runtime/teams/{quote_segment(own_slug)}",
                headers=own_headers,
            )
            expect_status(
                f"{api_base}/runtime/teams/{quote_segment(foreign_slug)}",
                403,
                headers=own_headers,
            )
            expect_json(
                f"{api_base}/runtime/namespaces/{quote_segment(own_namespace)}",
                headers=own_headers,
            )
            expect_status(
                f"{api_base}/runtime/namespaces/{quote_segment(foreign_namespace)}",
                403,
                headers=own_headers,
            )

    namespaces = expect_json(f"{api_base}/runtime/namespaces", headers=admin_headers)
    check(
        team_namespace
        in {item.get("namespace") for item in namespaces.get("namespaces", [])},
        "GET /api/runtime/namespaces listed team namespace",
        f"team namespace missing: {namespaces}",
    )
    namespace_item = expect_json(
        f"{api_base}/runtime/namespaces/{quote_segment(team_namespace)}",
        headers=admin_headers,
    )
    check(
        namespace_item.get("namespace", {}).get("namespace") == team_namespace,
        "GET /api/runtime/namespaces/{namespace} returned team namespace",
        f"namespace item response: {namespace_item}",
    )

    ctx.team_slug = team_slug
    ctx.team_namespace = team_namespace
    if check_multitenancy:
        ctx.other_team_slug = other_team_slug
        ctx.other_team_headers = other_team_headers
