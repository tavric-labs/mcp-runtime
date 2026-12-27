"""Deployments, admin views and the gateway dashboard."""
from api_platform_http import (
    quote_segment,
)


def run(ctx):
    check = ctx.check
    expect_json = ctx.http.expect_json
    expect_json_retry = ctx.http.expect_json_retry
    api_base = ctx.api_base
    gateway_api_base = ctx.gateway_api_base
    suffix = ctx.suffix
    admin_key_headers = ctx.admin_key_headers
    admin_headers = ctx.admin_headers
    team_namespace = ctx.team_namespace

    deployment_name = f"e2e-api-deploy-{suffix}"
    expect_json(
        f"{api_base}/deployments?namespace={quote_segment(team_namespace)}",
        headers=admin_headers,
    )
    deployment = expect_json_retry(
        f"{api_base}/deployments",
        method="POST",
        headers=admin_headers,
        body={
            "name": deployment_name,
            "namespace": team_namespace,
            "image": "docker.io/library/nginx:1.27-alpine",
            "port": 8080,
            "replicas": 1,
        },
    )
    check(
        deployment.get("deployment", {}).get("name") == deployment_name,
        "POST /api/deployments created deployment",
        f"deployment response: {deployment}",
    )
    expect_json(
        f"{api_base}/admin/deployments?namespace={quote_segment(team_namespace)}",
        headers=admin_headers,
    )
    expect_json(
        f"{api_base}/deployments/{quote_segment(team_namespace)}/{quote_segment(deployment_name)}",
        method="DELETE",
        headers=admin_headers,
    )

    admin_namespaces = expect_json(f"{api_base}/admin/namespaces", headers=admin_headers)
    check(
        "namespaces" in admin_namespaces,
        "GET /api/admin/namespaces returned namespaces",
        f"admin namespaces response: {admin_namespaces}",
    )
    admin_audit = expect_json(f"{api_base}/admin/audit?limit=5", headers=admin_headers)
    check(
        "audit_logs" in admin_audit,
        "GET /api/admin/audit returned audit logs",
        f"admin audit response: {admin_audit}",
    )
    admin_operations = expect_json(
        f"{api_base}/admin/operations?limit=5", headers=admin_headers
    )
    check(
        "audit_logs" in admin_operations and "users" in admin_operations,
        "GET /api/admin/operations returned operations payload",
        f"admin operations response: {admin_operations}",
    )

    gateway_summary = expect_json(
        f"{gateway_api_base}/dashboard/summary", headers=admin_key_headers
    )
    check(
        "total_events" in gateway_summary,
        "gateway /api/dashboard/summary returned summary",
        f"gateway summary response: {gateway_summary}",
    )
