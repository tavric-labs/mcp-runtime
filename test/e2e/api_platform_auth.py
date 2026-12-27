"""Auth edge cases, admin login, signup, user API keys and registry credentials."""
from api_platform_http import (
    bearer_headers,
)


def run(ctx):
    check = ctx.check
    request = ctx.http.request
    expect_status = ctx.http.expect_status
    expect_json = ctx.http.expect_json
    api_base = ctx.api_base
    suffix = ctx.suffix
    test_user_password = ctx.test_user_password
    platform_admin_email = ctx.platform_admin_email
    platform_admin_password = ctx.platform_admin_password

    expect_status(
        f"{api_base}/auth/login",
        401,
        method="POST",
        body={"email": f"missing-{suffix}@mcpruntime.org", "password": "wrong-password"},
    )
    oidc_status, _, oidc_body = request(f"{api_base}/auth/oidc", method="POST", body={})
    check(
        oidc_status in (400, 503),
        "POST /api/auth/oidc reached edge path",
        f"unexpected /api/auth/oidc status {oidc_status}: {oidc_body}",
    )
    expect_status(
        f"{api_base}/auth/signup",
        400,
        method="POST",
        body={
            "email": f"bad-role-{suffix}@mcpruntime.org",
            "password": test_user_password,
            "role": "root",
        },
    )
    expect_status(
        f"{api_base}/auth/signup",
        403,
        method="POST",
        body={
            "email": f"admin-denied-{suffix}@mcpruntime.org",
            "password": test_user_password,
            "role": "admin",
        },
    )

    admin_login = expect_json(
        f"{api_base}/auth/login",
        method="POST",
        body={"email": platform_admin_email, "password": platform_admin_password},
    )
    admin_token = admin_login.get("access_token", "")
    check(
        bool(admin_token),
        "platform admin login returned access token",
        f"admin login response: {admin_login}",
    )
    admin_headers = bearer_headers(admin_token)
    admin_me = expect_json(f"{api_base}/auth/me", headers=admin_headers)
    check(
        admin_me.get("principal", {}).get("role") == "admin",
        "GET /api/auth/me returned admin principal",
        f"admin me response: {admin_me}",
    )

    signup_email = f"e2e-api-user-{suffix}@mcpruntime.org"
    signup = expect_json(
        f"{api_base}/auth/signup",
        status=201,
        method="POST",
        body={"email": signup_email, "password": test_user_password},
    )
    user_token = signup.get("access_token", "")
    user = signup.get("user", {})
    user_id = user.get("id", "")
    user_namespace = user.get("namespace", "")
    check(
        bool(user_token and user_id),
        "POST /api/auth/signup created user token and id",
        f"signup response: {signup}",
    )
    user_headers = bearer_headers(user_token)
    user_me = expect_json(f"{api_base}/auth/me", headers=user_headers)
    check(
        user_me.get("principal", {}).get("email") == signup_email,
        "GET /api/auth/me returned signup user",
        f"user me response: {user_me}",
    )

    expect_json(f"{api_base}/user/api-keys", headers=user_headers)
    created_user_key = expect_json(
        f"{api_base}/user/api-keys",
        status=201,
        method="POST",
        headers=user_headers,
        body={"name": f"e2e-key-{suffix}"},
    )
    user_key_id = created_user_key.get("key", {}).get("id", "")
    user_api_key = created_user_key.get("api_key", "")
    check(
        bool(user_key_id and user_api_key),
        "POST /api/user/api-keys created one-time key",
        f"user key response: {created_user_key}",
    )
    user_key_headers = {"x-api-key": user_api_key}
    user_key_me = expect_json(f"{api_base}/auth/me", headers=user_key_headers)
    check(
        user_key_me.get("principal", {}).get("email") == signup_email,
        "user API key authenticated /api/auth/me",
        f"user key me response: {user_key_me}",
    )

    expect_json(f"{api_base}/user/registry-credentials", headers=user_headers)
    created_credential = expect_json(
        f"{api_base}/user/registry-credentials",
        status=201,
        method="POST",
        headers=user_headers,
        body={"name": f"e2e-registry-{suffix}"},
    )
    credential_id = created_credential.get("credential", {}).get("id", "")
    registry_username = created_credential.get("username", "")
    registry_password = created_credential.get("password", "")
    check(
        bool(credential_id and registry_username and registry_password),
        "POST /api/user/registry-credentials returned credential",
        f"registry credential response: {created_credential}",
    )

    ctx.admin_headers = admin_headers
    ctx.signup_email = signup_email
    ctx.user_id = user_id
    ctx.user_namespace = user_namespace
    ctx.user_headers = user_headers
    ctx.user_key_id = user_key_id
    ctx.user_key_headers = user_key_headers
    ctx.credential_id = credential_id
    ctx.registry_username = registry_username
    ctx.registry_password = registry_password
