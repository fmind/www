"""Application routing, delivery, and lifecycle integration tests."""

import asyncio
import json
import logging
import re
from collections.abc import Callable, Iterator
from dataclasses import replace
from datetime import UTC, datetime, timedelta
from io import BytesIO
from pathlib import Path
from types import MappingProxyType
from typing import Any

import pytest
from litestar import Litestar
from litestar.testing import TestClient
from litestar.types import HTTPDisconnectEvent, HTTPRequestEvent, Message
from PIL import Image

import www.app as app_module
import www.publications as publications_module
from tests.conftest import LOCAL_BASE_URL, MCP_ACCEPT, MCP_MODERN_PROTOCOL, RecordingLogger, asgi_scope, mcp_post
from www.app import app, create_app
from www.assets import ApplicationAssets
from www.config import Config, Environment
from www.content import ArticleCollection, article_summaries, visible_articles
from www.data import METADATA, OPEN_SOURCE, SAME_AS_PROFILES, SITE_PAGES
from www.middleware import ANALYTICS_LOG_NAME, CLOUD_TRACE_LOG_KEY
from www.rendering import Renderer
from www.search import SearchIndex

type AppClient = TestClient[Any]

MCP_INITIALIZE = {
    "jsonrpc": "2.0",
    "id": 1,
    "method": "initialize",
    "params": {
        "protocolVersion": "2025-11-25",
        "capabilities": {},
        "clientInfo": {"name": "test", "version": "1.0"},
    },
}

FONT_PATHS = (
    "/static/fonts/GoogleSans-Variable.woff2",
    "/static/fonts/GoogleSansCode-Variable.woff2",
)


@pytest.fixture(scope="module")
def client() -> Iterator[AppClient]:
    # Not the shared client: these tests serve the module-level application that production imports.
    with TestClient(app, base_url=LOCAL_BASE_URL) as test_client:
        yield test_client


def json_ld(html: str) -> dict[str, Any]:
    return json.loads(html.split('<script type="application/ld+json">', 1)[1].split("</script>", 1)[0])


def test_startup_renders_article_markdown_once_for_all_public_consumers(
    snapshots: tuple[ApplicationAssets, ArticleCollection],
    make_app: Callable[..., Litestar],
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    _, collection = snapshots
    rendered: list[str] = []
    original = publications_module.render_article_markdown

    def render(article):
        rendered.append(article.slug)
        return original(article)

    monkeypatch.setattr(publications_module, "render_article_markdown", render)
    with TestClient(make_app(), base_url=LOCAL_BASE_URL) as client:
        article = next(item for item in collection.all if not item.draft)
        markdown = client.get(article.markdown_path()).text
        assert markdown in client.get("/llms-full.txt").text
        result = mcp_post(client, "tools/call", {"name": "get_article", "arguments": {"slug": article.slug}}).json()
        assert result["result"]["structuredContent"]["markdown"] == markdown
    assert sorted(rendered) == sorted(item.slug for item in collection.all)


@pytest.mark.parametrize("method", ["GET", "HEAD"])
@pytest.mark.parametrize("weak", [True, False])
def test_stylesheet_revalidation_accepts_weak_and_strong_etags(client: AppClient, method: str, weak: bool) -> None:
    first = client.get("/styles.css")
    etag = first.headers["etag"]
    validator = etag if weak else etag.removeprefix("W/")
    response = client.request(method, "/styles.css", headers={"if-none-match": f'"stale", {validator}'})
    assert response.status_code == 304
    assert response.content == b""
    assert response.headers["etag"] == etag
    assert client.get("/styles.css", headers={"if-none-match": 'W/"stale"'}).status_code == 200


def test_human_pages_render_complete_no_cache_documents(client: AppClient) -> None:
    cases = {
        "/": ("Médéric Hurier", 200),
        "/connect": ("Connect on LinkedIn", 200),
        "/privacy": ("Aggregate visit statistics", 200),
        "/scan": ("Médéric Hurier", 200),
        "/articles/": ("Articles", 200),
        "/articles/?q=agents": ("Articles", 200),
        "/articles/?tag=Agent": ("Articles", 200),
        "/agents": ("For AI agents", 200),
        "/articles/the-affordable-ai-agents/": ("The Affordable AI Agents", 200),
        "/sites/": ("LLM self-hosting on GKE", 200),
        "/sites/llm-self-hosting/?requests=234&replicas=2": ("2 nodes · 2 GPUs", 200),
        "/healthz": ("Page not found", 404),
        "/does-not-exist": ("Page not found", 404),
        "/articles/the-affordable-ai-agents/extra/": ("Page not found", 404),
    }

    for path, (marker, status) in cases.items():
        response = client.get(path)
        assert response.status_code == status, path
        assert response.headers["content-type"].startswith("text/html")
        assert response.headers["cache-control"] == "no-cache"
        assert response.text.startswith("<!DOCTYPE html>")
        assert marker in response.text
        assert "</html>" in response.text
        feed_url = f"{METADATA.site_url}/articles/feed.xml"
        discovery = f'<link rel="alternate" type="application/atom+xml" href="{feed_url}" title="Fmind articles"/>'
        assert response.text.count(discovery) == 1, path
        # Feed discovery stays site-wide; the contact cards have no visible feed links.
        if path not in {"/connect", "/scan"}:
            assert 'href="/articles/feed.xml" type="application/atom+xml"' in response.text, path
        if status == 404:
            assert 'content="noindex, follow"' in response.text


def test_article_search_keeps_only_the_articles_matching_the_query(
    client: AppClient, snapshots: tuple[ApplicationAssets, ArticleCollection]
) -> None:
    # The default app runs in development, where the archive also lists drafts.
    articles = visible_articles(snapshots[1].all, include_drafts=True)
    query = "kubernetes"
    matched = {article.slug for article in SearchIndex(articles).search(query)}
    excluded = next(article.slug for article in articles if article.slug not in matched)
    assert matched

    archive = client.get("/articles/").text
    results = client.get("/articles/", params={"q": query}).text
    empty = client.get("/articles/", params={"q": "zzzxqv"}).text

    plural = "" if len(matched) == 1 else "s"
    assert f'{len(matched)} result{plural} for <span class="text-primary">“{query}”</span>' in results
    assert all(f'href="/articles/{slug}/"' in results for slug in matched)
    assert f'href="/articles/{excluded}/"' in archive
    assert f'href="/articles/{excluded}/"' not in results
    assert '0 results for <span class="text-primary">“zzzxqv”</span>' in empty
    assert "No articles match this search." in empty
    assert "No articles match this search." not in results
    assert "results for" not in archive


def test_ai_architect_identity_is_shared_by_public_surfaces(client: AppClient) -> None:
    profile = client.get("/api/profile").json()
    assert profile["metadata"]["job_title"] == "Freelance AI Architect"
    human_socials = client.get("/humans.txt").text.split("/* SOCIAL */\n", 1)[1].split("\n\n", 1)[0]
    assert human_socials.splitlines() == [f"{social.name}: {social.url}" for social in METADATA.socials]
    card = client.get("/connect.vcf").text.replace("\r\n ", "")
    assert "TITLE:Freelance AI Architect" in card
    assert "Role: Freelance AI Architect" in client.get("/humans.txt").text
    for path in ("/connect", "/scan"):
        assert ">Freelance AI Architect</p>" in client.get(path).text
    for path in ("/", "/connect", "/llms.txt", "/connect.vcf", "/humans.txt", "/mcp/server-card"):
        body = client.get(path).text
        assert "AI Architect" in body
        assert "AI Security Architect" not in body
    assert (
        json.loads(Path("server.json").read_text(encoding="utf-8"))["title"] == "Fmind Freelance AI Architect Website"
    )


def test_identity_location_and_services_are_discoverable(client: AppClient) -> None:
    profile = client.get("/api/profile").json()
    assert profile["metadata"]["work_location"] == "Luxembourg"
    for phrase in ("Médéric Hurier", "Fmind", "freelance AI architect", "Luxembourg", "AI agents", "security"):
        assert phrase in profile["metadata"]["description"]
    home = client.get("/").text
    assert "Based in Luxembourg" in home
    graph = json_ld(home)["@graph"]
    person = next(item for item in graph if item["@type"] == "Person")
    assert person["name"] == "Médéric Hurier"
    assert person["alternateName"] == "Fmind"
    assert person["workLocation"]["address"]["addressLocality"] == "Luxembourg"
    for path in ("/llms.txt", "/llms-full.txt"):
        summary = client.get(path).text
        assert "Based in Luxembourg" in summary
        for service in profile["services"]:
            assert service["title"] in summary
            assert service["description"] in summary
            assert service["badge"] in summary
            assert service["cta_url"] in summary


def test_profile_schema_describes_the_public_response(client: AppClient) -> None:
    from jsonschema import Draft202012Validator

    response = client.get("/api/profile")
    assert response.headers["link"] == '</api/profile/schema.json>; rel="describedby"; type="application/schema+json"'
    schema_response = client.get("/api/profile/schema.json")
    assert schema_response.status_code == 200
    assert schema_response.headers["content-type"].startswith("application/schema+json")
    assert schema_response.headers["access-control-allow-origin"] == "*"
    schema = schema_response.json()
    Draft202012Validator.check_schema(schema)
    Draft202012Validator(schema).validate(response.json())
    assert "article_slugs" not in schema["$defs"]["SitePage"]["properties"]
    head = client.head("/api/profile/schema.json")
    assert head.status_code == 200
    assert head.content == b""


def test_calculator_script_is_only_delivered_on_its_page(client: AppClient) -> None:
    for path in ("/", "/connect", "/articles/", "/sites/", "/missing"):
        assert "async function updateScenario" not in client.get(path).text
    for path in ("/sites/llm-self-hosting/", "/sites/mcp-context-cost/"):
        assert "async function updateScenario" in client.get(path).text


def test_canonical_redirects_preserve_only_the_established_queries(client: AppClient) -> None:
    cases = {
        "/connect/?event=conference": "/connect",
        "/scan/?event=conference": "/scan",
        "/articles?tag=Agent": "/articles/?tag=Agent",
        "/articles/the-affordable-ai-agents?q=agent%20cost": ("/articles/the-affordable-ai-agents/?q=agent%20cost"),
        "/sites?requests=234": "/sites/",
        "/sites/llm-self-hosting?requests=234&replicas=2": ("/sites/llm-self-hosting/?requests=234&replicas=2"),
    }

    for path, location in cases.items():
        response = client.get(path, follow_redirects=False)
        assert response.status_code == 301, path
        assert response.headers["location"] == location


def test_legacy_alias_paths_redirect_permanently(client: AppClient) -> None:
    cases = {
        "/contact": "/connect",
        "/contact/": "/connect",
        "/support": "/connect",
        "/support/": "/connect",
        "/about": "/",
        "/about/": "/",
        "/about-us": "/",
        "/about-us/": "/",
    }

    for path, location in cases.items():
        response = client.get(path, follow_redirects=False)
        assert response.status_code == 301, path
        assert response.headers["location"] == location


@pytest.mark.parametrize(("name", "size"), [("logo", (1254, 1254)), ("banner", (2056, 765))])
def test_brand_downloads_serve_full_resolution_pngs(client: AppClient, name: str, size: tuple[int, int]) -> None:
    path = f"/{name}.png"
    response = client.get(path, follow_redirects=False)
    assert response.status_code == 200
    assert response.headers["content-type"] == "image/png"
    assert "content-encoding" not in response.headers
    assert response.headers["x-content-type-options"] == "nosniff"
    assert "must-revalidate" in response.headers["cache-control"]
    assert response.content == Path(f"static/{name}.png").read_bytes()
    with Image.open(BytesIO(response.content)) as downloaded:
        assert downloaded.format == "PNG"
        assert downloaded.size == size
        assert downloaded.mode == "RGBA"

    head = client.head(path)
    assert head.status_code == 200
    assert head.content == b""
    assert head.headers["content-type"] == "image/png"
    assert head.headers["etag"] == response.headers["etag"]
    cached = client.get(path, headers={"if-none-match": response.headers["etag"]})
    assert cached.status_code == 304
    assert cached.content == b""


@pytest.mark.parametrize("path", ["/portrait.jpg", "/static/portrait.jpg"])
def test_portrait_download_serves_sanitized_jpeg(client: AppClient, path: str) -> None:
    response = client.get(path, headers={"accept-encoding": "br, gzip"})
    assert response.status_code == 200
    assert response.headers["content-type"] == "image/jpeg"
    assert "content-encoding" not in response.headers
    assert response.content == Path("static/portrait.jpg").read_bytes()
    with Image.open(BytesIO(response.content)) as portrait:
        assert portrait.format == "JPEG"
        assert not portrait.getexif()
        assert not {"xmp", "photoshop", "comment"}.intersection(portrait.info)

    head = client.head("/portrait.jpg")
    assert head.status_code == 200
    assert head.content == b""
    assert head.headers["content-length"] == str(len(response.content))
    cached = client.get("/portrait.jpg", headers={"if-none-match": response.headers["etag"]})
    assert cached.status_code == 304
    partial = client.get("/portrait.jpg", headers={"range": "bytes=0-99", "accept-encoding": "br, gzip"})
    assert partial.status_code == 206
    assert partial.content == response.content[:100]
    assert "content-encoding" not in partial.headers


def test_branding_uses_small_navigation_asset_and_banner_preview(client: AppClient) -> None:
    home = client.get("/").text
    assert "/static/img/logo.webp?v=" in home
    assert 'property="og:image" content="https://www.fmind.dev/static/img/og-image.jpg"' in home
    assert 'property="og:image:alt" content="Fmind.dev — AI, Agents, Security"' in home
    with Image.open(BytesIO(client.get("/static/img/logo.webp").content)) as logo:
        assert logo.format == "WEBP"
        assert logo.size == (80, 80)
    with Image.open(BytesIO(client.get("/static/img/og-image.jpg").content)) as banner:
        assert banner.format == "JPEG"
        assert banner.size == (1200, 630)
        assert banner.info["progressive"]


def test_connect_actions_and_contact_download(client: AppClient) -> None:
    response = client.get("/connect?next=https://example.org")
    assert '<link rel="canonical" href="https://www.fmind.dev/connect"' in response.text
    assert 'href="https://www.linkedin.com/in/fmind-dev/"' in response.text
    assert 'href="mailto:' not in response.text
    assert "Explore my work" not in response.text
    assert 'href="/connect.vcf"' in response.text
    assert "example.org" not in response.text
    assert "connect-qr.svg" not in response.text
    assert "Go to my website" in response.text
    # The event card keeps only contact actions and access to consent settings.
    assert 'href="/articles/feed.xml"' not in response.text
    assert "feed reader" not in response.text
    assert "data-consent-open hidden>Cookie settings</button>" in response.text
    card = client.get("/connect.vcf")
    assert card.status_code == 200
    assert card.headers["content-type"] == "text/vcard; charset=utf-8"
    assert card.headers["content-disposition"] == 'attachment; filename="mederic-hurier.vcf"'
    assert card.headers["cache-control"] == "no-cache"
    assert card.content.startswith(b"BEGIN:VCARD\r\nVERSION:3.0\r\n")
    assert card.content.endswith(b"END:VCARD\r\n")
    assert f"FN:{METADATA.name}\r\n" in card.text
    assert "N:Hurier;Médéric;;;\r\n" in card.text
    assert f"EMAIL;TYPE=INTERNET,WORK:{METADATA.email}\r\n" in card.text
    assert f"URL:{METADATA.site_url}\r\n" in card.text
    assert "URL:https://www.linkedin.com/in/fmind-dev/\r\n" in card.text
    assert "TEL:" not in card.text
    for path in ("/connect", "/scan", "/connect.vcf", "/static/img/connect-qr.svg"):
        assert client.get(path).status_code == 200
        head = client.head(path)
        assert head.status_code == 200
        assert not head.content
    for path in ("/sitemap.xml", "/llms.txt"):
        assert f"{METADATA.site_url}/connect" in client.get(path).text


def test_scan_shares_the_permanent_contact_destination_without_search_indexing(client: AppClient) -> None:
    response = client.get("/scan?next=https://example.org")
    assert response.status_code == 200
    assert 'content="noindex, follow"' in response.text
    assert 'property="og:url" content="https://www.fmind.dev/scan"' in response.text
    assert "connect-qr.svg" in response.text
    assert 'href="https://www.fmind.dev/connect"' in response.text
    assert "example.org" not in response.text
    assert "Connect on LinkedIn" not in response.text
    assert 'href="/articles/feed.xml"' not in response.text
    assert "data-consent-open hidden>Cookie settings</button>" in response.text
    for path in ("/sitemap.xml", "/llms.txt"):
        assert f"{METADATA.site_url}/scan" not in client.get(path).text


def test_machine_surfaces_keep_content_cache_and_cors_contracts(client: AppClient) -> None:
    cases = (
        ("/health", "application/json; charset=utf-8", "no-store", None, b'{"status":"ok"}'),
        ("/robots.txt", "text/plain; charset=utf-8", "public, max-age=86400, must-revalidate", None, b"User-agent"),
        ("/llms.txt", "text/plain; charset=utf-8", "public, max-age=3600, must-revalidate", "*", b"## Articles"),
        (
            "/llms-full.txt",
            "text/plain; charset=utf-8",
            "public, max-age=3600, must-revalidate",
            "*",
            b"## Full articles",
        ),
        ("/sitemap.xml", "application/xml; charset=utf-8", "public, max-age=3600, must-revalidate", None, b"<urlset"),
        (
            "/articles/feed.xml",
            "application/atom+xml; charset=utf-8",
            "public, max-age=3600, must-revalidate",
            None,
            b"<feed",
        ),
        ("/api/profile", "application/json; charset=utf-8", "public, max-age=3600", "*", b'"metadata"'),
        (
            "/mcp/server-card",
            "application/mcp-server-card+json; charset=utf-8",
            "public, max-age=3600, must-revalidate",
            "*",
            b'"protocolVersion": "2026-07-28"',
        ),
        (
            "/.well-known/mcp/server-card.json",
            "application/mcp-server-card+json; charset=utf-8",
            "public, max-age=3600, must-revalidate",
            "*",
            b'"name": "get_profile"',
        ),
    )

    for path, content_type, cache_control, cors, marker in cases:
        response = client.get(path)
        assert response.status_code == 200, path
        assert response.headers["content-type"] == content_type
        assert response.headers.get("cache-control") == cache_control
        assert response.headers.get("access-control-allow-origin") == cors
        assert marker in response.content


def test_startup_snapshots_revalidate_with_weak_etags(
    client: AppClient,
    snapshots: tuple[ApplicationAssets, ArticleCollection],
) -> None:
    article = visible_articles(snapshots[1].all)[0]
    markdown = {"accept": "text/markdown"}
    cases = (
        ("/llms.txt", {}),
        ("/llms-full.txt", {}),
        ("/sitemap.xml", {}),
        ("/articles/feed.xml", {}),
        ("/robots.txt", {}),
        ("/api/profile", {}),
        ("/api/profile/schema.json", {}),
        ("/api/news", {}),
        ("/api/news/schema.json", {}),
        ("/.well-known/api-catalog", {}),
        ("/.well-known/mcp/server-card.json", {}),
        ("/.well-known/agent-skills/index.json", {}),
        (article.markdown_path(), {}),
        (f"/articles/{article.slug}/", markdown),
        ("/news/", markdown),
        ("/", markdown),
    )

    for path, headers in cases:
        full = client.get(path, headers=headers)
        etag = full.headers["etag"]
        assert etag.startswith('W/"'), path
        revalidated = client.get(path, headers={**headers, "if-none-match": f'"other", {etag}'})
        assert revalidated.status_code == 304, path
        assert revalidated.content == b""
        assert "content-type" not in revalidated.headers
        for name in ("etag", "cache-control", "vary", "access-control-allow-origin", "link"):
            assert revalidated.headers.get(name) == full.headers.get(name), (path, name)
        assert client.get(path, headers={**headers, "if-none-match": 'W/"stale"'}).status_code == 200
        if headers:
            # The HTML variant under the same URL is rendered per request and never matches.
            html = client.get(path, headers={"if-none-match": etag})
            assert html.status_code == 200
            assert html.headers["content-type"].startswith("text/html")


def test_public_social_profiles_match_the_selected_channels(client: AppClient) -> None:
    profile = client.get("/api/profile").json()
    assert {item["name"] for item in profile["metadata"]["socials"]} == {
        "LinkedIn",
        "GitHub",
        "X (Twitter)",
        "YouTube",
    }
    html = client.get("/").text
    graph = json_ld(html)
    person = next(item for item in graph["@graph"] if item["@type"] == "Person")
    channels = {item["url"] for item in profile["metadata"]["socials"]}
    assert set(person["sameAs"]) == channels | set(SAME_AS_PROFILES)
    assert len(person["sameAs"]) == len(set(person["sameAs"]))
    assert not channels & set(SAME_AS_PROFILES)
    # Deleted or dropped profiles must not claim the identity.
    dropped = ("dev.to/", "bsky.app/", "medium.com", "hackernoon.com", "kaggle.com")
    assert not [url for url in person["sameAs"] if any(name in url for name in dropped)]
    card = client.get("/connect.vcf").text.replace("\r\n ", "")
    head, _, tail = html.partition('<script type="application/ld+json">')
    visible = head + tail.partition("</script>")[2]
    for removed in (
        "bsky.app",
        "huggingface.co/fmind",
        "credly.com/users/fmind",
        "fmind.medium.com",
    ):
        assert removed not in card
        assert removed not in visible


def test_expertise_is_consistent_for_people_search_and_agents(client: AppClient) -> None:
    titles = [
        "Agentic Orchestration",
        "Production MLOps",
        "Security-First AI",
        "Technical Strategy",
        "Data Science & ML",
        "Python Development",
    ]
    profile = client.get("/api/profile").json()
    assert [card["title"] for card in profile["expertise"]] == titles
    html = client.get("/").text
    graph = json_ld(html)
    person = next(item for item in graph["@graph"] if item["@type"] == "Person")
    assert person["hasOccupation"]["skills"] == titles
    for path in ("/llms.txt", "/llms-full.txt"):
        context = client.get(path).text
        assert METADATA.headline_primary in context
        assert METADATA.headline_secondary in context
        for title in titles:
            assert f"**{title}**" in context


def test_profile_json_matches_the_go_omission_and_time_contract(
    client: AppClient,
    snapshots: tuple[ApplicationAssets, ArticleCollection],
) -> None:
    response = client.get("/api/profile")
    payload = response.json()
    summaries = article_summaries(visible_articles(snapshots[1].all))

    assert response.content.endswith(b"\n")
    assert len(payload["articles"]) == len(summaries)
    for encoded, article in zip(payload["articles"], summaries, strict=True):
        assert article.updated is not None
        expected: dict[str, object] = {
            "date": article.date.astimezone(UTC).isoformat(timespec="seconds").replace("+00:00", "Z"),
            "updated": article.updated.astimezone(UTC).isoformat(timespec="seconds").replace("+00:00", "Z"),
            "title": article.title,
            "description": article.description,
            "slug": article.slug,
            "url": article.url,
            "image_url": article.image_url,
            "image_alt": article.image_alt,
            "tags": list(article.tags),
            "reading_minutes": article.reading_minutes,
        }
        assert encoded == expected

    assert payload["site_pages"] == [
        {
            "slug": page.slug,
            "title": page.title,
            "description": page.description,
            "audience": page.audience,
            "url": page.url,
        }
        for page in SITE_PAGES
    ]
    assert payload["open_source"] == [
        {
            "title": project.title,
            "href": project.href,
            **({"repo": project.repo} if project.repo else {}),
            "description": project.description,
        }
        for project in OPEN_SOURCE
    ]
    assert all("article_slugs" not in page for page in payload["site_pages"])


def test_article_markdown_is_public_and_unknown_sources_are_noindex(client: AppClient) -> None:
    response = client.get("/articles/the-affordable-ai-agents.md")
    assert response.status_code == 200
    assert response.headers["content-type"] == "text/markdown; charset=utf-8"
    assert response.headers["access-control-allow-origin"] == "*"
    assert response.headers["cache-control"] == "public, max-age=3600, must-revalidate"
    article_page = client.get("/articles/the-affordable-ai-agents/").text
    assert '<meta name="robots" content="index, follow, max-image-preview:large"/>' in article_page
    assert '<meta property="article:published_time" content="' in article_page
    assert '<meta property="article:author" content="https://www.fmind.dev/"/>' in article_page
    assert "article:published_time" not in client.get("/").text
    assert response.text.startswith("# The Affordable AI Agents\n")
    assert "](/static/" not in response.text
    # Search engines credit the HTML article, and only agents need the bulk export.
    assert response.headers["link"] == '<https://www.fmind.dev/articles/the-affordable-ai-agents/>; rel="canonical"'
    negotiated = client.get("/articles/the-affordable-ai-agents/", headers={"accept": "text/markdown"})
    assert negotiated.headers["link"] == '<https://www.fmind.dev/articles/the-affordable-ai-agents/>; rel="canonical"'
    assert SITE_PAGES[0].description in article_page
    assert client.get("/llms-full.txt").headers["x-robots-tag"] == "noindex"
    assert "x-robots-tag" not in client.get("/llms.txt").headers

    missing = client.get("/articles/not-an-article.md")
    assert missing.status_code == 404
    assert missing.headers["cache-control"] == "no-cache"
    assert 'content="noindex, follow"' in missing.text


def test_security_policy_has_a_live_rfc3339_expiry(client: AppClient) -> None:
    for path in ("/security.txt", "/.well-known/security.txt"):
        response = client.get(path)
        expiry = next(
            line.removeprefix("Expires: ") for line in response.text.splitlines() if line.startswith("Expires: ")
        )
        assert response.status_code == 200
        # RFC 9116 section 2.5.5 recommends less than a year ahead.
        assert datetime.now(UTC) < datetime.fromisoformat(expiry) < datetime.now(UTC) + timedelta(days=365)
        assert f"Contact: mailto:{METADATA.email}" in response.text
        assert response.headers["cache-control"] == "public, max-age=86400, must-revalidate"


def test_mta_sts_policy_serves_rfc8461_plaintext(client: AppClient) -> None:
    response = client.get("/.well-known/mta-sts.txt", headers={"host": "mta-sts.fmind.dev"})
    assert response.status_code == 200
    assert response.headers["content-type"] == "text/plain; charset=utf-8"
    assert response.text == "version: STSv1\nmode: enforce\nmx: smtp.google.com\nmax_age: 604800\n"
    assert response.headers["cache-control"] == "public, max-age=86400, must-revalidate"

    head = client.head("/.well-known/mta-sts.txt", headers={"host": "mta-sts.fmind.dev"})
    assert head.status_code == 200
    assert head.content == b""
    assert head.headers["content-length"] == str(len(response.content))

    post = client.post("/.well-known/mta-sts.txt", headers={"host": "mta-sts.fmind.dev"})
    assert post.status_code == 405
    assert post.headers["allow"] == "GET, HEAD"
    assert post.headers["x-robots-tag"] == "noindex"

    for blocked in ("/", "/articles/", "/robots.txt", "/api/profile", "//.well-known/mta-sts.txt"):
        mirror = client.get(blocked, headers={"host": "mta-sts.fmind.dev"}, follow_redirects=False)
        assert mirror.status_code == 404, blocked
        assert mirror.headers["content-type"] == "text/plain; charset=utf-8"
        assert mirror.headers["x-robots-tag"] == "noindex"

    on_www = client.get("/.well-known/mta-sts.txt", headers={"host": "www.fmind.dev"})
    assert on_www.status_code == 404


def test_static_assets_have_content_hash_revalidation_without_download_headers(
    client: AppClient,
    snapshots: tuple[ApplicationAssets, ArticleCollection],
) -> None:
    path = "/static/img/avatar-192.webp"
    response = client.get(path, headers={"accept-encoding": "gzip"})
    etag = f'"{snapshots[0].hashes[path]}"'

    assert response.status_code == 200
    assert response.headers["content-type"] == "image/webp"
    assert response.headers["cache-control"] == "public, max-age=86400, must-revalidate"
    assert response.headers["etag"] == etag
    assert "content-disposition" not in response.headers
    assert "content-encoding" not in response.headers

    revalidated = client.get(path, headers={"if-none-match": f'"old", W/{etag}'})
    assert revalidated.status_code == 304
    assert revalidated.content == b""
    assert revalidated.headers["etag"] == etag

    digest = snapshots[0].hashes[path]
    cache_cases = {
        f"{path}?v={digest}": "public, max-age=31536000, immutable",
        f"{path}?v=wrong": "public, max-age=86400, must-revalidate",
        f"{path}?v=": "public, max-age=86400, must-revalidate",
        f"{path}?v={digest}&v={digest}": "public, max-age=86400, must-revalidate",
    }
    for request_path, cache_control in cache_cases.items():
        assert client.get(request_path).headers["cache-control"] == cache_control, request_path

    ordinary_query = client.get(path + "?xv=1")
    assert ordinary_query.headers["cache-control"] == "public, max-age=86400, must-revalidate"

    # The bare directory is a plain miss in both spellings, not a redirect to one.
    for root_path in ("/static", "/static/"):
        root = client.get(root_path, follow_redirects=False)
        assert root.status_code == 404
        assert root.headers["content-type"] == "text/plain; charset=utf-8"
        assert root.headers["cache-control"] == "no-cache"
        assert root.headers["x-content-type-options"] == "nosniff"

    stylesheet = client.get("/static/dist/styles.css", headers={"accept-encoding": "identity"})
    static_text = client.get("/static/robots.txt", headers={"accept-encoding": "identity"})
    assert stylesheet.headers["content-type"] == "text/css; charset=utf-8"
    assert static_text.headers["content-type"] == "text/plain; charset=utf-8"


def test_static_if_match_is_strong_and_precedes_cache_and_range_conditions(
    client: AppClient,
    snapshots: tuple[ApplicationAssets, ArticleCollection],
) -> None:
    path = "/static/img/avatar-192.webp"
    etag = f'"{snapshots[0].hashes[path]}"'

    exact = client.get(path, headers={"if-match": etag})
    wildcard = client.head(path, headers={"if-match": "*"})
    matching_range = client.get(path, headers={"if-match": etag, "range": "bytes=0-9"})
    matching_list = client.get(
        path,
        headers={"if-match": f'"stale", W/{etag}, {etag}', "range": "bytes=1-2"},
    )
    stale = client.get(path, headers={"if-match": '"stale"'})
    weak = client.head(path, headers={"if-match": f"W/{etag}"})
    stale_list = client.get(path, headers={"if-match": '"stale", "other"'})
    stale_range = client.get(
        path,
        headers={"if-match": '"stale"', "if-none-match": etag, "range": "bytes=0-9"},
    )

    assert exact.status_code == 200
    assert wildcard.status_code == 200
    assert matching_range.status_code == 206
    assert matching_range.content == exact.content[:10]
    assert matching_list.status_code == 206
    assert matching_list.content == exact.content[1:3]
    for response in (stale, weak, stale_list, stale_range):
        assert response.status_code == 412
        assert response.content == b""
        assert response.headers["content-type"] == "text/plain; charset=utf-8"
        assert response.headers["etag"] == etag
        assert "content-range" not in response.headers


@pytest.mark.parametrize("encoding", ["identity", "gzip", "br"])
def test_static_validators_and_ranges_identify_the_same_bytes(client: AppClient, encoding: str) -> None:
    path = "/static/dist/styles.css"
    headers = {"accept-encoding": encoding}
    full = client.get(path, headers=headers)
    partial = client.get(path, headers={**headers, "range": "bytes=0-999", "if-range": full.headers["etag"]})
    head = client.head(path, headers=headers)

    assert full.status_code == head.status_code == 200
    assert partial.status_code == 206
    assert partial.content == full.content[:1000]
    assert partial.headers["content-range"] == f"bytes 0-999/{len(full.content)}"
    for response in (full, partial, head):
        assert "content-encoding" not in response.headers
        assert response.headers["etag"] == full.headers["etag"]
    assert head.headers["content-length"] == str(len(full.content))


@pytest.mark.parametrize(
    "path",
    [
        "/static/%00",
        "/static/fonts/%2e/GoogleSans-Variable.woff2",
        "/static/fonts/%2e%2e/robots.txt",
        "/static/%2e%2e/pyproject.toml",
        "/static/missing.css",
    ],
)
def test_static_unknown_and_noncanonical_paths_are_not_found(client: AppClient, path: str) -> None:
    response = client.get(path)
    # HEAD previously raised inside Litestar and answered 500 in production.
    head = client.head(path)

    for answer in (response, head):
        assert answer.status_code == 404
        assert answer.headers["cache-control"] == "no-cache"
        assert answer.headers["x-content-type-options"] == "nosniff"
    assert head.content == b""
    assert head.headers["content-length"] == response.headers["content-length"] == str(len(response.content))


def test_article_figures_do_not_compete_with_critical_font_and_stylesheet_loads(client: AppClient) -> None:
    response = client.get("/articles/ackgent-rapid-agent-development-on-gcp-with-adk-and-agent-config/")

    assert 'as="image"' not in response.text
    assert 'fetchpriority="high"' not in response.text
    assert '<img decoding="async"' in response.text
    assert 'srcset="/static/img/articles/' in response.text


@pytest.mark.parametrize(
    ("path", "code_font"),
    [
        ("/", False),
        ("/connect", False),
        ("/articles/", False),
        ("/sites/", False),
        ("/scan", True),
        ("/agents", True),
        ("/articles/the-affordable-ai-agents/", False),
        ("/articles/ackgent-rapid-agent-development-on-gcp-with-adk-and-agent-config/", True),
    ],
)
def test_only_pages_with_monospace_text_preload_the_code_font(client: AppClient, path: str, code_font: bool) -> None:
    response = client.get(path)
    assert re.search(
        r'<link rel="preload" href="/static/fonts/GoogleSans-Variable\.woff2\?v=[0-9a-f]{8}"', response.text
    )
    code_preload = r'<link rel="preload" href="/static/fonts/GoogleSansCode-Variable\.woff2\?v=[0-9a-f]{8}"'
    assert bool(re.search(code_preload, response.text)) is code_font


def test_fonts_are_preloaded_and_styled_from_the_same_immutable_url(client: AppClient) -> None:
    page = client.get("/agents").text
    stylesheet_link = re.search(r'href="(/styles\.css\?v=[0-9a-f]{8})"', page)
    assert stylesheet_link
    stylesheet = client.get(stylesheet_link[1]).text

    for path in FONT_PATHS:
        preload = re.search(rf'<link rel="preload" href="({re.escape(path)}\?v=[0-9a-f]{{8}})"', page)
        assert preload, path
        # A preload only helps when the stylesheet requests the identical URL.
        assert f'url("{preload[1]}")' in stylesheet
        assert client.get(preload[1]).headers["cache-control"] == "public, max-age=31536000, immutable"


@pytest.mark.parametrize("path", FONT_PATHS)
def test_required_fonts_have_woff2_content_type_and_revalidate(
    client: AppClient,
    snapshots: tuple[ApplicationAssets, ArticleCollection],
    path: str,
) -> None:
    response = client.get(path)

    assert response.status_code == 200
    assert response.headers["content-type"] == "font/woff2"
    assert response.headers["cache-control"] == "public, max-age=86400, must-revalidate"
    assert response.headers["etag"] == f'"{snapshots[0].hashes[path]}"'
    assert response.content.startswith(b"wOF2")


def test_every_response_has_security_headers_and_text_can_compress(client: AppClient) -> None:
    response = client.get("/llms.txt", headers={"accept-encoding": "gzip"})

    assert response.headers["content-encoding"] == "gzip"
    assert response.headers["vary"] == "Accept-Encoding"
    assert response.headers["x-content-type-options"] == "nosniff"
    assert response.headers["x-frame-options"] == "DENY"
    assert "default-src 'self'" in response.headers["content-security-policy"]
    assert "strict-transport-security" not in response.headers

    for path in ("/health", "/llms.txt", "/static/img/avatar-192.webp", "/does-not-exist"):
        identity = client.get(path, headers={"accept-encoding": "identity"})
        assert identity.headers["vary"] == "Accept-Encoding", path


def test_dynamic_rendering_and_search_run_outside_the_asgi_loop(
    monkeypatch: pytest.MonkeyPatch,
    make_app: Callable[..., Litestar],
) -> None:
    observed_running_loops: list[bool] = []
    original_render = Renderer.render

    def recording_render(self: Renderer, *args: Any, **kwargs: Any) -> str:
        try:
            asyncio.get_running_loop()
        except RuntimeError:
            observed_running_loops.append(False)
        else:
            observed_running_loops.append(True)
        return original_render(self, *args, **kwargs)

    monkeypatch.setattr(Renderer, "render", recording_render)
    threaded_app = make_app(logger=RecordingLogger())

    with TestClient(threaded_app) as test_client:
        for path in ("/", "/articles/?q=agents", "/sites/llm-self-hosting/?requests=234", "/missing"):
            assert test_client.get(path).status_code in {200, 404}

    assert observed_running_loops == [False, False, False, False]


def test_http_boundary_preserves_head_and_unsupported_method_contract(
    make_app: Callable[..., Litestar],
) -> None:
    logger = RecordingLogger()
    production = make_app(
        config=Config(environment=Environment.PRODUCTION),
        logger=logger,
    )

    with TestClient(production, base_url="https://www.fmind.dev") as test_client:
        head = test_client.head("/")
        unsupported = test_client.post("/")

    assert head.status_code == 200
    assert head.content == b""
    assert int(head.headers["content-length"]) > 0
    assert head.headers["strict-transport-security"].startswith("max-age=63072000")
    assert "default-src 'self'" in head.headers["content-security-policy"]

    assert unsupported.status_code == 404
    assert unsupported.headers["content-type"].startswith("text/html")
    assert unsupported.headers["strict-transport-security"].startswith("max-age=63072000")
    assert "Page not found" in unsupported.text
    assert [event for event, _ in logger.records] == ["application startup timed"]


@pytest.mark.parametrize(
    "path",
    [
        "/x",
        "/articles/some-slug/nested",
        "/sites/llm-self-hosting/a/b",
        # The MCP endpoint is one exact path: its neighbours are ordinary site misses.
        "/mcp-context-cost",
        "/mcpx",
        "/mcp.json",
        "/mcp/foo",
        "/mcp/foo/bar",
    ],
)
@pytest.mark.parametrize("method", ["GET", "HEAD", "POST", "DELETE"])
def test_unknown_paths_share_the_html_not_found_page(client: AppClient, path: str, method: str) -> None:
    response = client.request(method, path, headers={"accept-encoding": "br"})

    assert response.status_code == 404, (method, path)
    assert response.headers["content-type"].startswith("text/html")
    assert response.headers["cache-control"] == "no-cache"
    assert "'nonce-" in response.headers["content-security-policy"]
    if method == "HEAD":
        assert response.content == b""
    else:
        assert "Page not found" in response.text
        assert 'content="noindex, follow"' in response.text
    if method in {"GET", "HEAD"}:
        # Route-rendered 404 pages keep Brotli; a 404 exception handler would bypass it.
        assert response.headers["content-encoding"] == "br"


def test_unexpected_failures_are_logged_and_return_a_non_leaking_500(
    monkeypatch: pytest.MonkeyPatch,
    make_app: Callable[..., Litestar],
) -> None:
    def fail_render(*_: object, **__: object) -> str:
        msg = "private render failure"
        raise RuntimeError(msg)

    monkeypatch.setattr(app_module.Renderer, "render", fail_render)
    logger = RecordingLogger()
    failing_app = make_app(logger=logger)

    with TestClient(failing_app, raise_server_exceptions=False) as test_client:
        response = test_client.get("/")

    assert response.status_code == 500
    assert response.content == b"Internal Server Error\n"
    assert "private render failure" not in response.text
    error = next(values for event, values in logger.records if event == "unhandled request failure")
    assert error["path"] == "/"
    assert error["method"] == "GET"
    assert error["error_type"] == "RuntimeError"
    assert isinstance(error["exc_info"], RuntimeError)


def test_unexpected_failure_log_joins_the_cloud_run_request_trace(
    monkeypatch: pytest.MonkeyPatch,
    make_app: Callable[..., Litestar],
) -> None:
    def fail_render(*_: object, **__: object) -> str:
        raise RuntimeError("untraced render failure")

    monkeypatch.setattr(app_module.Renderer, "render", fail_render)
    logger = RecordingLogger()
    failing_app = make_app(
        config=Config(environment=Environment.PRODUCTION, google_cloud_project="example-project"),
        logger=logger,
    )
    trace_id = "4bf92f3577b34da6a3ce929d0e0e4736"

    with TestClient(failing_app, base_url="https://www.fmind.dev", raise_server_exceptions=False) as test_client:
        response = test_client.get("/", headers={"x-cloud-trace-context": f"{trace_id}/1;o=1"})
        assert response.status_code == 500

    expected = f"projects/example-project/traces/{trace_id}"
    assert [event for event, _ in logger.records] == ["application startup timed", "unhandled request failure"]
    error = logger.records[1][1]
    assert error[CLOUD_TRACE_LOG_KEY] == expected


def test_startup_fails_when_a_registered_site_page_has_no_view(
    monkeypatch: pytest.MonkeyPatch, make_app: Callable[..., Litestar]
) -> None:
    orphan = replace(SITE_PAGES[0], slug="orphan-tool", url=f"{METADATA.site_url}/sites/orphan-tool/")
    monkeypatch.setattr(app_module, "SITE_PAGES", (*SITE_PAGES, orphan))

    # Without the startup check the page would be listed on /sites/ and answer 404.
    with pytest.raises(RuntimeError, match="unmatched: orphan-tool"):
        make_app(logger=RecordingLogger())


def test_startup_logs_one_record_with_every_phase_duration(
    snapshots: tuple[ApplicationAssets, ArticleCollection],
) -> None:
    logger = RecordingLogger()
    create_app(assets=snapshots[0], collection=snapshots[1], logger=logger)

    assert [event for event, _ in logger.records] == ["application startup timed"]
    phases = logger.records[0][1]["phase_seconds"]
    assert set(phases) == {"assets", "articles", "news", "search", "publications", "renderer", "mcp", "total"}
    assert all(isinstance(seconds, float) and seconds >= 0 for seconds in phases.values())
    assert phases["total"] >= max(seconds for phase, seconds in phases.items() if phase != "total")


def test_mcp_endpoint_is_stateless_bounded_and_origin_protected(
    client: AppClient,
    make_app: Callable[..., Litestar],
) -> None:
    initialize = MCP_INITIALIZE
    headers = MCP_ACCEPT

    for path in ("/mcp", "/mcp/"):
        response = client.post(path, json=initialize, headers={**headers, "accept-encoding": "gzip"})
        assert response.status_code == 200
        assert response.json()["result"]["serverInfo"]["name"] == "www"
        assert response.json()["result"]["capabilities"] == {
            "prompts": {"listChanged": False},
            "resources": {"listChanged": False, "subscribe": False},
            "tools": {"listChanged": False},
        }
        assert response.headers["cache-control"] == "no-cache, no-transform"
        assert response.headers["vary"] == "Accept-Encoding"
        # Single JSON bodies compress like every other dynamic response.
        assert response.headers["content-encoding"] == "gzip"

    rejected = client.post(
        "/mcp",
        json=initialize,
        headers={**headers, "origin": "https://evil.example"},
    )
    assert rejected.status_code == 403

    # Production redirects the apex to www first, and no test-only host is allowed in production.
    for host in ("fmind.dev", "testserver.local"):
        assert client.post("/mcp", json=initialize, headers={**headers, "host": host}).status_code == 421
    for origin in ("https://fmind.dev", "http://testserver.local"):
        assert client.post("/mcp", json=initialize, headers={**headers, "origin": origin}).status_code == 403

    for fetch_site in ("cross-site", "same-site"):
        rejected = client.post(
            "/mcp",
            json=initialize,
            headers={**headers, "sec-fetch-site": fetch_site},
        )
        assert rejected.status_code == 403
        assert rejected.text == "cross-origin request detected from Sec-Fetch-Site header\n"

    allowed = client.post(
        "/mcp",
        json=initialize,
        headers={**headers, "sec-fetch-site": "same-origin"},
    )
    assert allowed.status_code == 200

    oversized = client.post(
        "/mcp",
        content=b"x" * ((1 << 20) + 1),
        headers={**headers, "content-type": "application/json"},
    )
    assert oversized.status_code == 413

    logger = RecordingLogger()
    logged_app = make_app(logger=logger)
    with TestClient(logged_app, base_url=LOCAL_BASE_URL) as test_client:
        assert test_client.post("/mcp", json=initialize, headers=headers).status_code == 200
    request_log = next(values for event, values in logger.records if event == "http request processed")
    assert request_log["path"] == "/mcp"


def test_mcp_tool_listings_compress_with_brotli(client: AppClient) -> None:
    response = mcp_post(client, "tools/list", {}, protocol="2025-11-25", headers={"accept-encoding": "br"})

    assert response.status_code == 200
    assert response.headers["content-encoding"] == "br"
    assert response.json()["result"]["tools"]


@pytest.mark.parametrize("path", ["/mcp", "/mcp/"])
@pytest.mark.parametrize("method", ["GET", "HEAD", "DELETE", "OPTIONS", "PUT", "PATCH", "TRACE", "PROPFIND"])
def test_mcp_rejects_every_method_but_post(client: AppClient, path: str, method: str) -> None:
    response = client.request(method, path, headers={"accept": "text/event-stream"})
    assert response.status_code == 405
    assert response.headers["allow"] == "POST"
    assert response.headers["cache-control"] == "no-cache, no-transform"
    assert "content-security-policy" in response.headers
    assert response.content if method != "HEAD" else not response.content

    assert client.request(method, path, headers={"origin": "https://evil.example"}).status_code == 403
    assert client.request(method, path, headers={"host": "evil.example"}).status_code == 421


def test_mcp_accepts_the_production_host_and_origin(make_app: Callable[..., Litestar]) -> None:
    production = make_app(
        config=Config(environment=Environment.PRODUCTION),
        logger=RecordingLogger(),
    )

    with TestClient(production, base_url="https://www.fmind.dev") as test_client:
        response = test_client.post(
            "/mcp",
            json=MCP_INITIALIZE,
            headers={**MCP_ACCEPT, "origin": "https://www.fmind.dev", "sec-fetch-site": "same-origin"},
        )

    assert response.status_code == 200
    assert response.json()["result"]["serverInfo"]["name"] == "www"


class _RecordHandler(logging.Handler):
    def __init__(self) -> None:
        super().__init__(logging.DEBUG)
        self.records: list[logging.LogRecord] = []

    def emit(self, record: logging.LogRecord) -> None:
        self.records.append(record)


@pytest.fixture
def mcp_log_records() -> Iterator[list[logging.LogRecord]]:
    # Production sends the "mcp" logger to its own handler without propagation,
    # so capture there; ERROR records from it reach the error-log alert.
    mcp_logger = logging.getLogger("mcp")
    handler = _RecordHandler()
    previous_level = mcp_logger.level
    mcp_logger.addHandler(handler)
    mcp_logger.setLevel(logging.INFO)
    try:
        yield handler.records
    finally:
        mcp_logger.removeHandler(handler)
        mcp_logger.setLevel(previous_level)


@pytest.mark.parametrize("protocol", ["2025-11-25", MCP_MODERN_PROTOCOL])
def test_mcp_caller_mistakes_are_invalid_params_without_error_logs(
    make_app: Callable[[], Litestar], protocol: str, mcp_log_records: list[logging.LogRecord]
) -> None:
    modern = protocol == MCP_MODERN_PROTOCOL

    def call(test_client: AppClient, method: str, params: dict[str, Any]) -> dict[str, Any]:
        response = mcp_post(test_client, method, params, protocol=protocol)
        body = response.json()
        # The modern transport maps protocol errors to HTTP statuses (-32602 is 400).
        assert response.status_code == (400 if modern and "error" in body else 200)
        return body

    with TestClient(make_app(), base_url=LOCAL_BASE_URL) as test_client:
        prompt_errors = [
            call(test_client, "prompts/get", {"name": "assess_fit", "arguments": {}})["error"],
            call(test_client, "prompts/get", {"name": "brief_me", "arguments": {"audience": "x", "extra": "y"}})[
                "error"
            ],
            call(test_client, "prompts/get", {"name": "nope", "arguments": {}})["error"],
        ]
        tool = call(
            test_client,
            "tools/call",
            {"name": "compare_mcp_context_cost", "arguments": {"server": ["memory"], "requests": 5}},
        )["result"]
        unknown_tool = call(test_client, "tools/call", {"name": "nope", "arguments": {}})["error"]

    assert unknown_tool == {"code": -32602, "message": "Unknown tool: nope"}
    assert [error["code"] for error in prompt_errors] == [-32602, -32602, -32602]
    assert "brief" in prompt_errors[0]["message"]
    assert "nope" in prompt_errors[2]["message"]
    assert tool["isError"] is True
    assert "Unknown argument(s) for compare_mcp_context_cost: requests, server" in tool["content"][0]["text"]
    assert [record.getMessage() for record in mcp_log_records if record.levelno >= logging.ERROR] == []


def test_slash_aliases_share_mcp_policy_and_canonical_log_paths(
    make_app: Callable[..., Litestar],
) -> None:
    logger = RecordingLogger()
    production = make_app(
        config=Config(environment=Environment.PRODUCTION),
        logger=logger,
    )

    async def request(method: str, raw_path: bytes, headers: list[tuple[bytes, bytes]]) -> tuple[int, dict[str, str]]:
        # Raw scopes: HTTPX would read //mcp as a protocol-relative URL.
        scope = asgi_scope(method, raw_path, headers=[(b"host", b"www.fmind.dev"), *headers], host="www.fmind.dev")
        body = json.dumps(MCP_INITIALIZE).encode() if method == "POST" else b""
        messages: list[Message] = []
        received = False

        async def receive() -> HTTPRequestEvent | HTTPDisconnectEvent:
            nonlocal received
            if received:
                return {"type": "http.disconnect"}
            received = True
            return {"type": "http.request", "body": body, "more_body": False}

        async def send(message: Message) -> None:
            messages.append(message)

        await production(scope, receive, send)
        start = next(message for message in messages if message["type"] == "http.response.start")
        assert start["type"] == "http.response.start"
        return start["status"], {name.decode(): value.decode("latin-1") for name, value in start["headers"]}

    cross_site = [
        (b"content-type", b"application/json"),
        (b"accept", b"application/json, text/event-stream"),
        (b"origin", b"http://localhost:3000"),
        (b"sec-fetch-site", b"cross-site"),
    ]
    browser = [(b"user-agent", b"Mozilla/5.0 Firefox/140.0")]
    with TestClient(production, base_url="https://www.fmind.dev") as test_client, test_client.portal() as portal:
        for raw_path in (b"//mcp", b"/mcp//", b"///mcp//"):
            status, headers = portal.call(request, "POST", raw_path, cross_site)
            assert (raw_path, status, headers["cache-control"]) == (raw_path, 403, "no-cache, no-transform")
        status, headers = portal.call(request, "GET", b"//mcp/server-card", [])
        assert (status, headers["cache-control"]) == (200, "public, max-age=3600, must-revalidate")

        logger.records.clear()
        for raw_path in (b"//privacy", b"///connect", b"/articles//", f"/{FONT_PATHS[0]}".encode()):
            assert portal.call(request, "GET", raw_path, browser)[0] == 200
        for raw_path, expected_location in (
            (b"/agents%2F", "/agents"),
            (b"/%2Fconnect", "/connect"),
            (b"/articles%2F", "/articles/"),
            (b"/articles/the-affordable-ai-agents%2F", "/articles/the-affordable-ai-agents/"),
            (b"/articles%2Fthe-affordable-ai-agents/", "/articles/the-affordable-ai-agents/"),
            (b"/articles%2Fthe-affordable-ai-agents.md", "/articles/the-affordable-ai-agents.md"),
            (b"/news%2F", "/news/"),
            (b"/sites%2F", "/sites/"),
            (b"/sites/llm-self-hosting%2F", "/sites/llm-self-hosting/"),
        ):
            status, headers = portal.call(request, "GET", raw_path, browser)
            assert (raw_path, status, headers["location"]) == (raw_path, 301, expected_location)

    assert [(event, values["path"]) for event, values in logger.records] == [
        (ANALYTICS_LOG_NAME, "/privacy"),
        (ANALYTICS_LOG_NAME, "/connect"),
        (ANALYTICS_LOG_NAME, "/articles/"),
    ]


@pytest.mark.parametrize("environment", [Environment.PRODUCTION, Environment.DEVELOPMENT])
def test_drafts_never_enter_production_discovery(
    snapshots: tuple[ApplicationAssets, ArticleCollection],
    make_app: Callable[..., Litestar],
    environment: Environment,
) -> None:
    _, collection = snapshots
    draft = replace(collection.all[0], slug="private-draft-probe", title="Private draft probe", draft=True)
    drafted = ArticleCollection((*collection.all, draft), MappingProxyType({**collection.by_slug, draft.slug: draft}))
    application = make_app(config=Config(environment=environment), collection=drafted, logger=RecordingLogger())

    with TestClient(application) as test_client:
        # Machine-readable discovery is public-only in every environment.
        for path in ("/sitemap.xml", "/articles/feed.xml", "/llms.txt", "/llms-full.txt", "/api/profile"):
            assert draft.slug not in test_client.get(path).text, path
        archive = test_client.get("/articles/", params={"q": "Private draft probe"}).text
        # The page is the filtered search, not the full archive that ignores the query.
        assert 'for <span class="text-primary">“Private draft probe”</span>' in archive
        pages = [
            test_client.get(f"/articles/{draft.slug}/"),
            test_client.get(f"/articles/{draft.slug}/", headers={"accept": "text/markdown"}),
            test_client.get(f"/articles/{draft.slug}.md"),
        ]

    if environment is Environment.PRODUCTION:
        assert draft.slug not in archive
        assert [page.status_code for page in pages] == [404, 404, 404]
    else:
        # Development previews drafts on human pages only.
        assert draft.slug in archive
        assert [page.status_code for page in pages] == [200, 200, 200]


def test_google_analytics_id_and_privacy_notice_are_published(client: AppClient) -> None:
    # The browser consent journey covers the banner behavior; this pins the measurement ID it loads.
    assert '"G-Z28QKD99V2"' in client.get("/").text
    privacy = client.get("/privacy").text
    assert "Google Analytics, only with your consent" in privacy
    assert "Google keeps event data for 14 months." in privacy
    assert "Cookie settings" in privacy
    # Operational request logs keep IPs and user agents; the policy must say so.
    assert "Server logs" in privacy
    assert "deleted automatically after 30 days" in privacy


def test_every_page_template_satisfies_the_inline_csp(
    client: AppClient,
    snapshots: tuple[ApplicationAssets, ArticleCollection],
) -> None:
    article = visible_articles(snapshots[1].all)[0]
    # One served path per PageTemplate, so a new inline style or script on any page fails here.
    paths = (
        "/",
        "/connect",
        "/scan",
        "/agents",
        "/privacy",
        "/articles/",
        f"/articles/{article.slug}/",
        "/news/",
        "/news/2026-11-06/",
        "/sites/",
        "/sites/llm-self-hosting/",
        "/sites/mcp-context-cost/",
        "/missing",
    )
    for path in paths:
        response = client.get(path)
        assert response.status_code == (404 if path == "/missing" else 200), path
        nonce = re.search(r"'nonce-([^']+)'", response.headers["content-security-policy"])
        assert nonce is not None, path
        html = response.text
        assert "<style" not in html, path
        assert not re.search(r"\sstyle=", html), path
        for script in re.findall(r"<script\b[^>]*>", html):
            assert 'type="application/ld+json"' in script or f'nonce="{nonce[1]}"' in script, (path, script)


def test_mcp_serves_no_subscription_streams(client: AppClient) -> None:
    # The SDK derives these flags from whether subscriptions/listen is served, so this
    # assertion fails before the listen request below could hold an endless stream.
    discovered = mcp_post(client, "server/discover", {}, protocol=MCP_MODERN_PROTOCOL).json()["result"]["capabilities"]
    assert discovered == {
        "prompts": {"listChanged": False},
        "resources": {"listChanged": False, "subscribe": False},
        "tools": {"listChanged": False},
    }

    listen = mcp_post(
        client, "subscriptions/listen", {"notifications": {"toolsListChanged": True}}, protocol=MCP_MODERN_PROTOCOL
    )
    assert listen.headers["content-type"].startswith("application/json")
    assert listen.json()["error"]["code"] == -32601


@pytest.mark.parametrize("path", ["/mcp/server-card", "/.well-known/mcp/server-card.json", "/connect.vcf"])
def test_mcp_server_cards_compress_like_other_snapshots(client: AppClient, path: str) -> None:
    response = client.get(path, headers={"accept-encoding": "gzip"})

    assert response.status_code == 200
    assert response.headers["content-encoding"] == "gzip"
    assert response.headers["etag"].startswith('W/"')
    assert client.get(path, headers={"if-none-match": response.headers["etag"]}).status_code == 304


@pytest.mark.parametrize(
    ("accept_encoding", "expected"),
    [
        ("br, gzip", "br"),
        ("gzip, br", "br"),
        ("br;q=0, gzip", "gzip"),
        ("gzip;q=1.0, br;q=0.5", "gzip"),
        ("identity", None),
        ("*", "br"),
    ],
)
def test_precompressed_snapshots_respect_accept_encoding_quality(
    client: AppClient, accept_encoding: str, expected: str | None
) -> None:
    response = client.get("/llms-full.txt", headers={"accept-encoding": accept_encoding})

    assert response.status_code == 200
    assert response.headers.get("content-encoding") == expected
    assert "Fmind" in response.text


def test_warm_pages_reuse_startup_validated_json_ld(
    client: AppClient,
    snapshots: tuple[ApplicationAssets, ArticleCollection],
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    # Every indexable page graph is validated once at startup; requests must not parse it again.
    decoded: list[str] = []
    real_loads = json.loads

    def spy(value: str | bytes, *args: Any, **kwargs: Any) -> Any:
        decoded.append(value if isinstance(value, str) else value.decode())
        return real_loads(value, *args, **kwargs)

    monkeypatch.setattr(json, "loads", spy)
    article = visible_articles(snapshots[1].all)[0]
    for path in ("/", "/articles/", f"/articles/{article.slug}/", "/sites/", "/connect", "/agents", "/privacy"):
        assert client.get(path).status_code == 200, path

    assert not [value for value in decoded if '"@context"' in value]


def test_revised_articles_show_the_updated_date_their_metadata_declares(client: AppClient) -> None:
    revised = client.get("/articles/fixing-the-mlops-survey-on-llms-with-chatgpt-api-lessons-learned/").text
    original = client.get("/articles/the-affordable-ai-agents/").text

    # Google asks for a visible, labeled date that matches dateModified.
    assert 'Updated <time datetime="2026-10-31">October 31, 2026</time>' in revised
    assert '"dateModified":"2026-10-31"' in revised
    assert "Updated <time" not in original


def test_article_cards_expose_one_link_and_skip_target_clears_the_header(client: AppClient) -> None:
    archive = client.get("/articles/").text
    article = client.get("/articles/the-affordable-ai-agents/").text

    # Each card's cover repeats its title link, so only the title is announced and focusable.
    covers = re.findall(r'<a href="/articles/[^"]+/" class="block"[^>]*>', archive)
    assert covers
    assert all('tabindex="-1" aria-hidden="true"' in cover for cover in covers)
    assert '<main class="scroll-mt-24 ' in archive
    # The copy status stays in the accessibility tree while empty, so its first message is announced.
    assert re.search(r'id="copy-link-status"[^>]*empty:sr-only', article)


def test_decorative_bounce_stops_on_its_own(client: AppClient) -> None:
    page = client.get("/").text
    stylesheet_link = re.search(r'href="(/styles\.css\?v=[0-9a-f]{8})"', page)
    assert stylesheet_link

    # WCAG 2.2.2: motion must not repeat forever; 2.5 cycles end at the keyframes' resting midpoint.
    assert "--animate-bounce:bounce 1s 2.5" in client.get(stylesheet_link[1]).text


def test_cross_origin_resource_policy_matches_surface_isolation(client: AppClient) -> None:
    for same_origin_path in (
        "/",
        "/styles.css",
        "/static/fonts/GoogleSans-Variable.woff2",
        "/health",
        "/connect.vcf",
        "/robots.txt",
        "/sitemap.xml",
        "/articles/feed.xml",
        "/does-not-exist",
        "/static/img/does-not-exist.webp",
    ):
        response = client.get(same_origin_path)
        assert response.headers["cross-origin-resource-policy"] == "same-origin", same_origin_path

    redirect = client.get("/articles", follow_redirects=False)
    assert redirect.status_code == 301
    assert redirect.headers["cross-origin-resource-policy"] == "same-origin"

    for cross_origin_path in (
        "/api/profile",
        "/llms.txt",
        "/articles/the-affordable-ai-agents.md",
        "/favicon.ico",
        "/logo.png",
        "/static/img/avatar-192.webp",
    ):
        response = client.get(cross_origin_path)
        assert response.status_code == 200, cross_origin_path
        assert response.headers["cross-origin-resource-policy"] == "cross-origin", cross_origin_path
        if cross_origin_path == "/favicon.ico":
            assert "content-encoding" not in response.headers
        not_modified = client.get(cross_origin_path, headers={"if-none-match": response.headers["etag"]})
        assert not_modified.status_code == 304, cross_origin_path
        assert not_modified.headers["cross-origin-resource-policy"] == "cross-origin", cross_origin_path

    partial = client.get("/static/img/avatar-192.webp", headers={"range": "bytes=0-31"})
    assert partial.status_code == 206
    assert partial.headers["cross-origin-resource-policy"] == "cross-origin"


@pytest.mark.anyio
async def test_query_preserving_redirects_encode_control_bytes(client: AppClient) -> None:
    messages: list[Any] = []
    scope = asgi_scope(raw_path=b"/articles", headers=[(b"host", b"www.fmind.dev")])
    scope["query_string"] = b"q=one two\r\nthree"

    async def disconnect() -> Any:
        return {"type": "http.disconnect"}

    async def record(message: Any) -> None:
        messages.append(message)

    await client.app(scope, disconnect, record)

    start = next(message for message in messages if message["type"] == "http.response.start")
    headers = dict(start["headers"])
    assert start["status"] == 301
    assert headers[b"location"] == b"/articles/?q=one%20two%0D%0Athree"
