"""Minimal Flask app for the MCP Runtime landing page.

Documentation lives at docs.mcpruntime.org (deployed separately from /docs in
the repo). Articles live at articles.mcpruntime.org (deployed separately).
"""

import os

from flask import Flask, Response, redirect, render_template, request, url_for

app = Flask(__name__)


def _canonical_site_base() -> str:
    """Trusted site origin; prefer MCP_WEBSITE_BASE_URL in production."""
    u = (os.environ.get("MCP_WEBSITE_BASE_URL") or "").strip().rstrip("/")
    if u:
        return u
    return url_for("home", _external=True).rstrip("/")


DOCS_URL = (os.environ.get("MCP_DOCS_URL") or "https://docs.mcpruntime.org/").rstrip("/") + "/"
PLATFORM_URL = (os.environ.get("MCP_PLATFORM_URL") or "https://platform.mcpruntime.org/").rstrip("/") + "/"
ARTICLES_URL = (os.environ.get("MCP_ARTICLES_URL") or "https://articles.mcpruntime.org/").rstrip("/") + "/"
GITHUB_URL = "https://github.com/mcp-runtime/mcp-runtime"


@app.context_processor
def _inject_globals():
    def canonical_og_url():
        path = request.path or "/"
        if path != "/" and not path.startswith("/"):
            path = "/" + path
        return _canonical_site_base() + (path if path != "/" else "/")

    return {
        "canonical_og_url": canonical_og_url,
        "docs_url": DOCS_URL,
        "platform_url": PLATFORM_URL,
        "articles_url": ARTICLES_URL,
        "github_url": GITHUB_URL,
    }


CONTENT_SECURITY_POLICY = (
    "default-src 'self'; "
    "img-src 'self' data:; "
    "style-src 'self' 'unsafe-inline' https://fonts.googleapis.com; "
    "script-src 'self' 'unsafe-inline'; "
    "connect-src 'self'; "
    "font-src 'self' https://fonts.gstatic.com; "
    "object-src 'none'; "
    "base-uri 'self'; "
    "frame-ancestors 'none'"
)

STATIC_CACHE_CONTROL = "public, max-age=3600, must-revalidate"


SITE_DESCRIPTION = "Deploy, govern, and broker MCP servers using a Kubernetes-native control plane."


def _structured_data() -> dict:
    """schema.org description of the product for the homepage (JSON-LD)."""
    return {
        "@context": "https://schema.org",
        "@type": "SoftwareApplication",
        "name": "MCP Runtime",
        "url": _canonical_site_base() + "/",
        "description": SITE_DESCRIPTION,
        "applicationCategory": "DeveloperApplication",
        "operatingSystem": "Kubernetes",
        "license": "https://www.apache.org/licenses/LICENSE-2.0",
        "sameAs": [GITHUB_URL],
        "softwareHelp": {"@type": "CreativeWork", "url": DOCS_URL},
        "offers": {"@type": "Offer", "price": "0", "priceCurrency": "USD"},
    }


@app.route("/")
def home():
    return render_template("index.html", structured_data=_structured_data())


@app.route("/llms.txt")
def llms_txt():
    """Entry point for agents that start at the main domain.

    The documentation site publishes the full index; this file points to it.
    """
    body = (
        "# MCP Runtime\n"
        "\n"
        f"> {SITE_DESCRIPTION} Open source (Apache 2.0), self-hosted, alpha.\n"
        "\n"
        "## Docs\n"
        "\n"
        f"- [Documentation index for agents]({DOCS_URL}llms.txt): every documentation page with a one-line summary\n"
        f"- [Documentation]({DOCS_URL})\n"
        f"- [Start here]({DOCS_URL}start-here/): choose a hosted, self-hosted or contributor path\n"
        f"- [CLI reference]({DOCS_URL}cli-reference/)\n"
        f"- [API reference]({DOCS_URL}api-reference/)\n"
        "\n"
        "## Source and preview\n"
        "\n"
        f"- [GitHub]({GITHUB_URL}): source, releases and issues\n"
        f"- [Public preview]({PLATFORM_URL})\n"
        f"- [Articles]({ARTICLES_URL})\n"
    )
    return Response(body, mimetype="text/plain")


@app.route("/docs")
@app.route("/docs/")
@app.route("/docs/<path:_subpath>")
def docs_redirect(_subpath: str = ""):
    """Redirect any /docs* path to the external docs site."""
    suffix = _subpath.lstrip("/") if _subpath else ""
    target = DOCS_URL + suffix
    return redirect(target, code=302)


@app.route("/robots.txt")
def robots_txt():
    body = (
        "User-agent: *\n"
        "Allow: /\n"
        f"Sitemap: {url_for('sitemap_xml', _external=True)}\n"
    )
    return Response(body, mimetype="text/plain")


@app.route("/sitemap.xml")
def sitemap_xml():
    base = _canonical_site_base()
    body = (
        '<?xml version="1.0" encoding="UTF-8"?>\n'
        '<urlset xmlns="http://www.sitemaps.org/schemas/sitemap/0.9">\n'
        f"  <url><loc>{base}/</loc></url>\n"
        "</urlset>\n"
    )
    return Response(body, mimetype="application/xml")


@app.after_request
def apply_response_headers(response):
    response.headers.setdefault("Content-Security-Policy", CONTENT_SECURITY_POLICY)
    response.headers.setdefault("X-Content-Type-Options", "nosniff")
    response.headers.setdefault("X-Frame-Options", "DENY")
    response.headers.setdefault("Referrer-Policy", "strict-origin-when-cross-origin")
    response.headers.setdefault("Permissions-Policy", "interest-cohort=()")

    if response.status_code < 400 and (request.path or "").startswith("/static/"):
        response.headers["Cache-Control"] = STATIC_CACHE_CONTROL
    return response


if __name__ == "__main__":
    app.run(host="0.0.0.0", port=8080)
