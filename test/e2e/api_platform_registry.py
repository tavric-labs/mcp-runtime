"""Registry authorization matrix, including cross-team denial."""
from api_platform_http import (
    basic_headers,
    registry_authz_headers,
)


def run(ctx):
    expect_status = ctx.http.expect_status
    expect_json = ctx.http.expect_json
    api_base = ctx.api_base
    suffix = ctx.suffix
    check_multitenancy = ctx.check_multitenancy
    admin_key_headers = ctx.admin_key_headers
    user_key_headers = ctx.user_key_headers
    user_namespace = ctx.user_namespace
    registry_username = ctx.registry_username
    registry_password = ctx.registry_password
    team_slug = ctx.team_slug
    team_namespace = ctx.team_namespace
    other_team_slug = ctx.other_team_slug
    other_team_headers = ctx.other_team_headers

    expect_status(
        f"{api_base}/registry/authz",
        401,
        headers=registry_authz_headers(repo_path="/v2/_catalog"),
    )
    expect_status(
        f"{api_base}/registry/authz",
        204,
        headers=registry_authz_headers(
            admin_key_headers, repo_path=f"/v2/{team_slug}/demo/manifests/latest"
        ),
    )
    personal_scope = user_namespace or registry_username
    if personal_scope:
        expect_status(
            f"{api_base}/registry/authz",
            403,
            headers=registry_authz_headers(
                user_key_headers,
                repo_path=f"/v2/{personal_scope}/demo/manifests/latest",
            ),
        )
    registry_basic_headers = basic_headers(registry_username, registry_password)
    expect_status(
        f"{api_base}/registry/authz",
        204,
        headers=registry_authz_headers(
            registry_basic_headers,
            repo_path=f"/v2/{team_slug}/demo/manifests/latest",
        ),
    )
    expect_status(
        f"{api_base}/registry/authz",
        204,
        headers=registry_authz_headers(
            registry_basic_headers,
            repo_path=f"/v2/{team_namespace}/demo/manifests/latest",
        ),
    )
    if check_multitenancy:
        other_credential = expect_json(
            f"{api_base}/user/registry-credentials",
            status=201,
            method="POST",
            headers=other_team_headers,
            body={"name": f"e2e-registry-other-{suffix}"},
        )
        other_registry_headers = basic_headers(
            other_credential["username"], other_credential["password"]
        )
        for own_slug, own_headers, foreign_slug in (
            (team_slug, registry_basic_headers, other_team_slug),
            (other_team_slug, other_registry_headers, team_slug),
        ):
            expect_status(
                f"{api_base}/registry/authz",
                204,
                headers=registry_authz_headers(
                    own_headers, repo_path=f"/v2/{own_slug}/demo/manifests/latest"
                ),
            )
            expect_status(
                f"{api_base}/registry/authz",
                403,
                headers=registry_authz_headers(
                    own_headers, repo_path=f"/v2/{foreign_slug}/demo/manifests/latest"
                ),
            )

    ctx.registry_basic_headers = registry_basic_headers
