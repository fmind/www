"""Route handler assembly over immutable startup snapshots and rendered pages."""

from collections.abc import Callable, Mapping
from dataclasses import dataclass
from pathlib import Path
from urllib.parse import quote

from litestar import route
from litestar.concurrency import sync_to_thread
from litestar.handlers import HTTPRouteHandler
from litestar.params import FromPath
from litestar.response import Redirect, Response
from litestar.types import ASGIApp

from www.agent_discovery import AGENT_LINKS, prefers_markdown
from www.assets import STYLESHEET_PATH, ApplicationAssets, StaticResponse
from www.connect import CONNECT_URL, LINKEDIN_URL
from www.data import METADATA
from www.models import NEWS_FEED_PATH, Article, PageMetadata, SitePage
from www.news import NewsEdition
from www.pages import article_index_metadata
from www.publications import article_index_data
from www.rendering import PageTemplate, Renderer
from www.search import SearchIndex
from www.snapshots import (
    DAY_CACHE,
    HOUR_CACHE,
    NO_CACHE,
    READ_METHODS,
    SKIP_COMPRESSION_OPT,
    AppRequest,
    Publications,
    Snapshot,
    has_encoded_slash,
    markdown_response,
    redirect,
    redirect_keeping_query,
    request_nonce,
    request_path,
    security_policy,
    snapshot_response,
    static_response,
)
from www.static import static_asset_response


@dataclass(frozen=True, slots=True)
class PageCatalog:
    """Pre-built page metadata, structured data, and lookup maps for HTML routes."""

    home_page: PageMetadata
    home_context: dict[str, object]
    articles_structured_data: str
    connect_page: PageMetadata
    scan_page: PageMetadata
    not_found_page: PageMetadata
    agents_page: PageMetadata
    privacy_page: PageMetadata
    site_index_page: PageMetadata
    site_pages: tuple[SitePage, ...]
    site_pages_by_slug: Mapping[str, SitePage]
    site_metadata_by_slug: Mapping[str, PageMetadata]
    site_views: Mapping[str, tuple[PageTemplate, Callable[[AppRequest], object]]]
    news_page: PageMetadata
    news_context: dict[str, object]
    editions_by_slug: Mapping[str, NewsEdition]
    edition_metadata_by_slug: Mapping[str, PageMetadata]
    edition_neighbours: Mapping[str, tuple[NewsEdition | None, NewsEdition | None]]
    article_metadata_by_slug: Mapping[str, PageMetadata]


@dataclass(frozen=True, slots=True)
class AppBundle:
    """Read-only state shared by all HTTP route handlers."""

    assets: ApplicationAssets
    publications: Publications
    pages: PageCatalog
    renderer: Renderer
    page_articles: tuple[Article, ...]
    routable_articles: Mapping[str, Article]
    page_search: SearchIndex
    static_root_dir: Path


def render_page(
    bundle: AppBundle,
    request: AppRequest,
    template: PageTemplate,
    page: PageMetadata,
    context: dict[str, object] | None = None,
    *,
    status_code: int = 200,
) -> Response[str]:
    html = bundle.renderer.render(template, page=page, nonce=request_nonce(request), context=context)
    return Response(html, headers={"cache-control": NO_CACHE}, media_type="text/html", status_code=status_code)


def render_not_found(bundle: AppBundle, request: AppRequest) -> Response[str]:
    return render_page(bundle, request, PageTemplate.NOT_FOUND, bundle.pages.not_found_page, status_code=404)


def build_infrastructure_routes(
    bundle: AppBundle, get_server_card: Callable[[], Snapshot | None]
) -> list[HTTPRouteHandler]:
    """Static files, stylesheet, health probe, security policy, and MCP server card."""

    @route("/static/{asset_path:path}", http_method=READ_METHODS, opt=SKIP_COMPRESSION_OPT)
    async def static_asset(asset_path: FromPath[str], request: AppRequest) -> ASGIApp:
        return await static_asset_response(asset_path, request, bundle.assets, bundle.static_root_dir)

    @route(["/banner.png", "/logo.png", "/portrait.jpg"], http_method=READ_METHODS, opt=SKIP_COMPRESSION_OPT)
    async def branding_asset(request: AppRequest) -> ASGIApp:
        return await static_asset_response(request.scope["path"], request, bundle.assets, bundle.static_root_dir)

    # The router does not backtrack from /static/{asset_path} to the catch-all, so the bare
    # directory needs its own miss; without it Litestar answers with a JSON 404.
    @route("/static", http_method=READ_METHODS, sync_to_thread=False)
    def static_root() -> Response[bytes]:
        return static_response(b"404 page not found\n", "text/plain; charset=utf-8", NO_CACHE, status_code=404)

    @route(STYLESHEET_PATH, http_method=READ_METHODS, sync_to_thread=False, opt=SKIP_COMPRESSION_OPT)
    def stylesheet(request: AppRequest) -> Response[bytes]:
        # Only the current content-addressed URL is immutable; any other version revalidates.
        immutable = request.query_params.getall("v", []) == [bundle.assets.stylesheet_digest]
        cache_control = "public, max-age=31536000, immutable" if immutable else DAY_CACHE
        return snapshot_response(
            request, bundle.publications.stylesheet, "text/css; charset=utf-8", cache_control, precompressed=True
        )

    # Cloud Run reserves some paths ending in "z"; keep one portable probe URL.
    @route("/health", http_method=READ_METHODS, sync_to_thread=False)
    def health() -> Response[bytes]:
        return static_response(b'{"status":"ok"}', "application/json; charset=utf-8", "no-store")

    @route(list(bundle.assets.root_files), http_method=READ_METHODS, sync_to_thread=False, opt=SKIP_COMPRESSION_OPT)
    def root_file(request: AppRequest) -> Response[bytes]:
        path = request.scope["path"]
        response: StaticResponse = bundle.assets.root_files[path]
        return snapshot_response(
            request, bundle.publications.root_files[path], response.content_type, DAY_CACHE, precompressed=True
        )

    @route(["/security.txt", "/.well-known/security.txt"], http_method=READ_METHODS, sync_to_thread=False)
    def handle_security_policy() -> Response[bytes]:
        return static_response(security_policy(), "text/plain; charset=utf-8", DAY_CACHE)

    @route(
        ["/mcp/server-card", "/.well-known/mcp/server-card.json"],
        http_method=READ_METHODS,
        sync_to_thread=False,
        opt=SKIP_COMPRESSION_OPT,
    )
    def mcp_server_card(request: AppRequest) -> Response[bytes]:
        card = get_server_card()
        if card is None:
            raise RuntimeError("MCP discovery requires application startup")
        return snapshot_response(
            request,
            card,
            "application/mcp-server-card+json; charset=utf-8",
            HOUR_CACHE,
            cors=True,
            precompressed=True,
        )

    return [
        static_asset,
        branding_asset,
        stylesheet,
        static_root,
        health,
        root_file,
        handle_security_policy,
        mcp_server_card,
    ]


def _serve_news_edition(
    bundle: AppBundle, slug: str, request: AppRequest
) -> Redirect | Response[bytes] | Response[str]:
    if request_path(request).endswith("/") and not has_encoded_slash(request):
        edition = bundle.pages.editions_by_slug.get(slug)
        if edition is None:
            return render_not_found(bundle, request)
        if prefers_markdown(request.headers.get("accept", "")):
            return markdown_response(
                request, bundle.publications.news_markdown[slug], edition.url, negotiated=True, noindex=True
            )
        older, newer = bundle.pages.edition_neighbours[slug]
        response = render_page(
            bundle,
            request,
            PageTemplate.NEWS_EDITION,
            bundle.pages.edition_metadata_by_slug[slug],
            {"edition": edition, "older": older, "newer": newer, "news_feed_path": NEWS_FEED_PATH},
        )
        response.headers["vary"] = "Accept"
        response.headers["link"] = f'<{edition.markdown_path()}>; rel="alternate"; type="text/markdown"'
        return response
    if slug.endswith(".md"):
        edition = bundle.pages.editions_by_slug.get(slug.removesuffix(".md"))
        if edition is None:
            return render_not_found(bundle, request)
        if has_encoded_slash(request):
            return redirect(edition.markdown_path())
        return markdown_response(
            request, bundle.publications.news_markdown[edition.slug], edition.url, negotiated=False, noindex=True
        )
    return redirect(f"/news/{quote(slug, safe='')}/")


def build_news_routes(bundle: AppBundle) -> list[HTTPRouteHandler]:
    """News archive index and per-edition HTML/Markdown routes."""

    @route("/news", http_method=READ_METHODS, sync_to_thread=True)
    def news_index(request: AppRequest) -> Redirect | Response[bytes] | Response[str]:
        if not request_path(request).endswith("/") or has_encoded_slash(request):
            return redirect("/news/")
        if prefers_markdown(request.headers.get("accept", "")):
            return markdown_response(
                request, bundle.publications.news_index_markdown, f"{METADATA.site_url}/news/", negotiated=True
            )
        response = render_page(bundle, request, PageTemplate.NEWS, bundle.pages.news_page, bundle.pages.news_context)
        response.headers["vary"] = "Accept"
        response.headers["link"] = (
            f'<{NEWS_FEED_PATH}>; rel="alternate"; type="application/atom+xml", '
            '</api/news>; rel="alternate"; type="application/json"'
        )
        return response

    @route("/news/{slug:str}", http_method=READ_METHODS, sync_to_thread=True)
    def news_edition(slug: FromPath[str], request: AppRequest) -> Redirect | Response[bytes] | Response[str]:
        return _serve_news_edition(bundle, slug, request)

    return [news_index, news_edition]


def _serve_article(bundle: AppBundle, slug: str, request: AppRequest) -> Redirect | Response[bytes] | Response[str]:
    if request_path(request).endswith("/") and not has_encoded_slash(request):
        article = bundle.routable_articles.get(slug)
        if article is None:
            return render_not_found(bundle, request)
        if prefers_markdown(request.headers.get("accept", "")):
            return markdown_response(
                request, bundle.publications.markdown_snapshots[slug], article.url, negotiated=True
            )
        related_sites = tuple(page for page in bundle.pages.site_pages if page.relates_to(article.slug))
        response = render_page(
            bundle,
            request,
            PageTemplate.ARTICLE,
            bundle.pages.article_metadata_by_slug[article.slug],
            {
                "article": article,
                "article_html": article.html,
                "related_articles": bundle.publications.related[article.slug],
                "related_site_pages": related_sites,
            },
        )
        response.headers["vary"] = "Accept"
        response.headers["link"] = f'<{article.markdown_path()}>; rel="alternate"; type="text/markdown"'
        return response
    if slug.endswith(".md"):
        article = bundle.routable_articles.get(slug.removesuffix(".md"))
        if article is None:
            return render_not_found(bundle, request)
        if has_encoded_slash(request):
            return redirect(article.markdown_path())
        # The fixed export is a duplicate representation; search engines credit the article page.
        return markdown_response(
            request, bundle.publications.markdown_snapshots[article.slug], article.url, negotiated=False
        )
    return redirect_keeping_query(request, f"/articles/{quote(slug, safe='')}/")


def build_article_routes(bundle: AppBundle) -> list[HTTPRouteHandler]:
    """Articles index and per-article HTML/Markdown routes."""

    @route("/articles", http_method=READ_METHODS, sync_to_thread=True)
    def articles_index(request: AppRequest) -> Redirect | Response[str]:
        if not request_path(request).endswith("/") or has_encoded_slash(request):
            return redirect_keeping_query(request, "/articles/")
        view = article_index_data(
            bundle.page_articles,
            bundle.page_search,
            request.query_params.get("tag", ""),
            request.query_params.get("q", ""),
        )
        return render_page(
            bundle,
            request,
            PageTemplate.ARTICLES,
            article_index_metadata(view, bundle.pages.articles_structured_data),
            {"view": view},
        )

    @route("/articles/{slug:str}", http_method=READ_METHODS, sync_to_thread=True)
    def article_redirect_or_markdown(
        slug: FromPath[str], request: AppRequest
    ) -> Redirect | Response[bytes] | Response[str]:
        return _serve_article(bundle, slug, request)

    return [articles_index, article_redirect_or_markdown]


def _page_route(
    bundle: AppBundle,
    path: str,
    template: PageTemplate,
    page: PageMetadata,
    context: dict[str, object] | None = None,
) -> HTTPRouteHandler:
    @route(path, http_method=READ_METHODS, sync_to_thread=True)
    def static_page(request: AppRequest) -> Redirect | Response[str]:
        if request_path(request).endswith("/") or has_encoded_slash(request):
            return redirect(path)
        return render_page(bundle, request, template, page, context)

    return static_page


_LEGACY_ALIAS_REDIRECTS: Mapping[str, str] = {
    "/contact": "/connect",
    "/support": "/connect",
    "/about": "/",
    "/about-us": "/",
}


def _redirect_route(path: str, target: str) -> HTTPRouteHandler:
    @route(path, http_method=READ_METHODS, sync_to_thread=False)
    def legacy_redirect() -> Redirect:
        return redirect(target)

    return legacy_redirect


def build_page_and_site_routes(bundle: AppBundle) -> list[HTTPRouteHandler]:
    """Homepage, static informational pages, decision-tool sites, and 404 catch-all."""
    alias_routes = [_redirect_route(path, target) for path, target in _LEGACY_ALIAS_REDIRECTS.items()]
    page_routes = [
        _page_route(bundle, "/agents", PageTemplate.AGENTS, bundle.pages.agents_page),
        _page_route(bundle, "/privacy", PageTemplate.PRIVACY, bundle.pages.privacy_page),
        _page_route(
            bundle, "/connect", PageTemplate.CONNECT, bundle.pages.connect_page, {"linkedin_url": LINKEDIN_URL}
        ),
        _page_route(bundle, "/scan", PageTemplate.SCAN, bundle.pages.scan_page, {"connect_url": CONNECT_URL}),
    ]

    @route("/sites", http_method=READ_METHODS, sync_to_thread=True)
    def sites_index(request: AppRequest) -> Redirect | Response[str]:
        if not request_path(request).endswith("/") or has_encoded_slash(request):
            return redirect("/sites/")
        return render_page(
            bundle,
            request,
            PageTemplate.SITES,
            bundle.pages.site_index_page,
            {"site_pages": bundle.pages.site_pages},
        )

    @route("/sites/{slug:str}", http_method=READ_METHODS, sync_to_thread=True)
    def site_page(slug: FromPath[str], request: AppRequest) -> Redirect | Response[str]:
        if not request_path(request).endswith("/") or has_encoded_slash(request):
            return redirect_keeping_query(request, f"/sites/{quote(slug, safe='')}/")
        if slug not in bundle.pages.site_pages_by_slug:
            return render_not_found(bundle, request)
        template, build_view = bundle.pages.site_views[slug]
        return render_page(
            bundle, request, template, bundle.pages.site_metadata_by_slug[slug], {"view": build_view(request)}
        )

    @route("/", http_method=READ_METHODS, sync_to_thread=True)
    def home(request: AppRequest) -> Response[str] | Response[bytes]:
        if prefers_markdown(request.headers.get("accept", "")):
            return snapshot_response(
                request,
                bundle.publications.home_markdown,
                "text/markdown; charset=utf-8",
                HOUR_CACHE,
                cors=True,
                extra_headers={"vary": "Accept", "link": f'<{METADATA.site_url}/>; rel="canonical", {AGENT_LINKS}'},
            )
        response = render_page(bundle, request, PageTemplate.HOME, bundle.pages.home_page, bundle.pages.home_context)
        response.headers.update({"vary": "Accept", "link": AGENT_LINKS})
        return response

    # Routes, not a 404 exception handler: exception handlers run synchronously
    # on the event loop and skip route compression. The router does not backtrack
    # from /articles/{slug} to /{path}, so nested content paths need their own entry.
    @route(
        [
            "/{path:path}",
            "/articles/{slug:str}/{nested_path:path}",
            "/news/{slug:str}/{nested_path:path}",
            "/sites/{slug:str}/{nested_path:path}",
        ],
        http_method=READ_METHODS,
    )
    async def not_found(request: AppRequest) -> Response[str]:
        # Litestar wraps a multi-path sync handler once per path, so offload explicitly.
        return await sync_to_thread(render_not_found, bundle, request)

    return [*alias_routes, *page_routes, sites_index, site_page, home, not_found]
