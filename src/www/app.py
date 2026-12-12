"""Litestar application assembly for every human and machine surface."""

from collections.abc import AsyncGenerator, Callable, Generator
from contextlib import asynccontextmanager, contextmanager
from pathlib import Path
from time import perf_counter

from litestar import Litestar, asgi
from litestar.response import Response
from litestar.types import Scope

from www.agent_discovery import public_skill, render_api_catalog
from www.assets import ApplicationAssets, load_application_assets
from www.config import Config, Environment
from www.connect import render_contact_card
from www.content import ArticleCollection, article_summaries, load_articles, visible_articles
from www.data import (
    BADGES,
    BIOGRAPHY,
    EXPERIENCES,
    EXPERTISE,
    LEADERSHIP,
    OPEN_SOURCE,
    SERVICES,
    SITE_PAGES,
    SPECIALIZATIONS,
    YOUTUBE_SERIES,
    get_structured_data,
    markdown_to_html,
)
from www.log import configure_logging
from www.mcp import create_mcp_http_app, create_mcp_server, render_mcp_server_card
from www.middleware import Logger, SiteMiddleware, log_path, trace_fields
from www.models import NEWS_FEED_PATH, Article, ArticleSummary, SitePage
from www.news import (
    NewsEdition,
    adjacent_editions,
    load_news,
    render_news_feed,
    render_news_index_markdown,
    render_news_json,
    render_news_markdown,
    render_news_schema,
    split_news_index,
)
from www.pages import (
    agents_metadata,
    article_index_structured_data,
    article_metadata,
    article_structured_data,
    connect_metadata,
    home_metadata,
    news_edition_metadata,
    news_index_metadata,
    not_found_metadata,
    privacy_metadata,
    scan_metadata,
    site_index_metadata,
    site_page_metadata,
    site_structured_data,
)
from www.publications import (
    article_markdown_index,
    related_article_index,
    render_atom_feed,
    render_home_markdown,
    render_llms_full,
    render_llms_txt,
    render_profile_json,
    render_profile_schema,
    render_sitemap,
)
from www.rendering import PageTemplate, Renderer
from www.routes import (
    AppBundle,
    PageCatalog,
    build_article_routes,
    build_infrastructure_routes,
    build_news_routes,
    build_page_and_site_routes,
    render_not_found,
)
from www.search import SearchIndex
from www.sites.calculator import build_llm_self_hosting_view
from www.sites.mcp_context_cost.calculator import view_from_query
from www.snapshots import (
    COMPRESSION_CONFIG,
    NO_CACHE,
    AppRequest,
    Publications,
    Snapshot,
    build_snapshot_routes,
    static_response,
)

# The template and server-owned view of each page registered in data.SITE_PAGES.
_SITE_VIEWS: dict[str, tuple[PageTemplate, Callable[[AppRequest], object]]] = {
    "llm-self-hosting": (
        PageTemplate.LLM_SELF_HOSTING,
        lambda request: build_llm_self_hosting_view(request.query_params),
    ),
    "mcp-context-cost": (
        PageTemplate.MCP_CONTEXT_COST,
        lambda request: view_from_query(request.query_params.dict()),
    ),
}


@contextmanager
def _timed(phases: dict[str, float], name: str) -> Generator[None]:
    """Record one startup phase's wall time in seconds."""
    started = perf_counter()
    try:
        yield
    finally:
        phases[name] = round(perf_counter() - started, 3)


def _build_publications(
    application_assets: ApplicationAssets,
    article_collection: ArticleCollection,
    public_articles: tuple[Article, ...],
    page_articles: tuple[Article, ...],
    summaries: tuple[ArticleSummary, ...],
    editions: tuple[NewsEdition, ...],
) -> Publications:
    markdown_by_slug = article_markdown_index(article_collection.all)
    news_modified = max((edition.modified() for edition in editions), default=None)
    llms = render_llms_txt(public_articles)
    skill_body, skill_index = (Snapshot.of(body, precompress=True) for body in public_skill())
    news_markdown_by_slug = {edition.slug: render_news_markdown(edition) for edition in editions}
    return Publications(
        related=related_article_index(page_articles),
        markdown_by_slug=markdown_by_slug,
        markdown_snapshots={slug: Snapshot.of(text.encode()) for slug, text in markdown_by_slug.items()},
        profile=Snapshot.of(render_profile_json(summaries), precompress=True),
        profile_schema=Snapshot.of(render_profile_schema(), precompress=True),
        feed=Snapshot.of(render_atom_feed(public_articles).encode(), precompress=True),
        sitemap=Snapshot.of(render_sitemap(public_articles, news_modified).encode(), precompress=True),
        llms_index=Snapshot.of(llms.encode(), precompress=True),
        llms_full=Snapshot.of(render_llms_full(llms, public_articles, markdown_by_slug).encode(), precompress=True),
        home_markdown=Snapshot.of(render_home_markdown(summaries)),
        api_catalog=Snapshot.of(render_api_catalog(), precompress=True),
        skill_body=skill_body,
        skill_index=skill_index,
        root_files={
            path: Snapshot.of(response.body, precompress=response.content_type.startswith("text/"))
            for path, response in application_assets.root_files.items()
        },
        news_api=Snapshot.of(render_news_json(editions), precompress=True),
        news_schema=Snapshot.of(render_news_schema(), precompress=True),
        news_index_markdown=Snapshot.of(render_news_index_markdown(editions).encode()),
        news_markdown_by_slug=news_markdown_by_slug,
        news_markdown={slug: Snapshot.of(text.encode()) for slug, text in news_markdown_by_slug.items()},
        news_feed=Snapshot.of(render_news_feed(editions).encode(), precompress=True),
        # Weak: compression may re-encode the body, but the CSS it carries is identical.
        stylesheet=Snapshot.of(
            application_assets.stylesheet.encode(),
            etag=f'W/"{application_assets.stylesheet_digest}"',
            precompress=True,
        ),
        contact_card=Snapshot.of(render_contact_card(), precompress=True),
    )


def _build_pages_and_renderer(
    application_assets: ApplicationAssets,
    article_collection: ArticleCollection,
    editions: tuple[NewsEdition, ...],
    site_pages: tuple[SitePage, ...],
) -> tuple[PageCatalog, Renderer]:
    image_sizes = application_assets.image_sizes
    home_structured_data = get_structured_data()
    articles_structured_data = article_index_structured_data(image_sizes)
    site_pages_by_slug = {page.slug: page for page in site_pages}
    if unmatched := sorted(site_pages_by_slug.keys() ^ _SITE_VIEWS.keys()):
        msg = (
            f"data.SITE_PAGES and the site views in app.py must list the same slugs; unmatched: {', '.join(unmatched)}"
        )
        raise RuntimeError(msg)
    site_metadata_by_slug = {
        slug: site_page_metadata(page, site_structured_data(page, image_sizes))
        for slug, page in site_pages_by_slug.items()
    }
    edition_metadata_by_slug = {edition.slug: news_edition_metadata(edition) for edition in editions}
    article_metadata_by_slug = {
        slug: article_metadata(article, article_structured_data(article, image_sizes), image_sizes)
        for slug, article in article_collection.by_slug.items()
    }
    connect_page = connect_metadata(image_sizes)
    scan_page = scan_metadata(image_sizes)
    agents_page = agents_metadata(image_sizes)
    privacy_page = privacy_metadata(image_sizes)
    site_index_page = site_index_metadata(image_sizes)
    news_page = news_index_metadata(image_sizes)
    # Rendering owns the single reviewed trusted-markup boundary for these
    # application-generated fragments.
    biography_html = tuple(markdown_to_html(paragraph) for paragraph in BIOGRAPHY)
    renderer = Renderer(
        application_assets,
        article_html=tuple(article.html for article in article_collection.all),
        biography_html=biography_html,
        structured_data=(
            home_structured_data,
            articles_structured_data,
            site_index_page.structured_data,
            connect_page.structured_data,
            scan_page.structured_data,
            agents_page.structured_data,
            privacy_page.structured_data,
            news_page.structured_data,
            *(page.structured_data for page in edition_metadata_by_slug.values()),
            *(page.structured_data for page in site_metadata_by_slug.values()),
            *(page.structured_data for page in article_metadata_by_slug.values()),
        ),
    )
    pages = PageCatalog(
        home_page=home_metadata(home_structured_data),
        home_context={
            "biography_html": biography_html,
            "expertise": EXPERTISE,
            "experiences": EXPERIENCES,
            "leadership": LEADERSHIP,
            "badges": BADGES,
            "specializations": SPECIALIZATIONS,
            "open_source": OPEN_SOURCE,
            "youtube_series": YOUTUBE_SERIES,
            "services": SERVICES,
        },
        articles_structured_data=articles_structured_data,
        connect_page=connect_page,
        scan_page=scan_page,
        not_found_page=not_found_metadata(),
        agents_page=agents_page,
        privacy_page=privacy_page,
        site_index_page=site_index_page,
        site_pages=site_pages,
        site_pages_by_slug=site_pages_by_slug,
        site_metadata_by_slug=site_metadata_by_slug,
        site_views=_SITE_VIEWS,
        news_page=news_page,
        news_context={"index": split_news_index(editions), "news_feed_path": NEWS_FEED_PATH},
        editions_by_slug={edition.slug: edition for edition in editions},
        edition_metadata_by_slug=edition_metadata_by_slug,
        edition_neighbours=adjacent_editions(editions),
        article_metadata_by_slug=article_metadata_by_slug,
    )
    return pages, renderer


def _record_exception(site_logger: Logger, exc: Exception, scope: Scope) -> None:
    if getattr(exc, "status_code", 500) < 500:
        return
    state = scope.get("state", {})
    error_values: dict[str, object] = {
        "method": scope.get("method", ""),
        "path": log_path(str(state.get("request_path", scope.get("path", "")))),
        "error_type": type(exc).__name__,
        "exc_info": exc,
        **trace_fields(state.get("cloud_trace", "")),
    }
    site_logger.error("unhandled request failure", **error_values)


def _internal_server_error(_: AppRequest, __: Exception) -> Response[bytes]:
    return static_response(b"Internal Server Error\n", "text/plain; charset=utf-8", NO_CACHE, status_code=500)


def create_app(
    config: Config | None = None,
    *,
    assets: ApplicationAssets | None = None,
    collection: ArticleCollection | None = None,
    news: tuple[NewsEdition, ...] | None = None,
    logger: Logger | None = None,
) -> Litestar:
    """Build one fail-fast application from immutable startup snapshots."""
    started = perf_counter()
    # Wall seconds per startup phase, logged once so cold starts show where time goes.
    phases: dict[str, float] = {}
    runtime_config = config or Config.load()
    site_logger = logger or configure_logging(runtime_config)
    with _timed(phases, "assets"):
        application_assets = assets or load_application_assets()
    with _timed(phases, "articles"):
        article_collection = collection or load_articles(
            image_sizes=application_assets.image_sizes,
            static_files=application_assets.files or None,
        )
    with _timed(phases, "news"):
        editions = load_news() if news is None else news

    public_articles = visible_articles(article_collection.all)
    page_articles = visible_articles(
        article_collection.all,
        include_drafts=runtime_config.environment is Environment.DEVELOPMENT,
    )
    summaries = article_summaries(public_articles)
    with _timed(phases, "search"):
        public_search = SearchIndex(public_articles)
        # Public pages and MCP can share the immutable index. Only a development
        # preview containing drafts needs a second copy of the full-text counters.
        page_search = public_search if page_articles == public_articles else SearchIndex(page_articles)
    with _timed(phases, "publications"):
        publications = _build_publications(
            application_assets, article_collection, public_articles, page_articles, summaries, editions
        )
    with _timed(phases, "renderer"):
        pages, renderer = _build_pages_and_renderer(application_assets, article_collection, editions, SITE_PAGES)

    bundle = AppBundle(
        assets=application_assets,
        publications=publications,
        pages=pages,
        renderer=renderer,
        page_articles=page_articles,
        # Drafts are routable only in development, exactly like the archive.
        routable_articles={article.slug: article for article in page_articles},
        page_search=page_search,
        static_root_dir=Path("static").resolve(),
    )
    with _timed(phases, "mcp"):
        mcp_server = create_mcp_server(
            summaries,
            public_search,
            public_articles,
            publications.markdown_by_slug,
            editions,
            profile_json_bytes=publications.profile.body,
            news_markdown_by_slug=publications.news_markdown_by_slug,
        )
        mcp_app = create_mcp_http_app(mcp_server, environment=runtime_config.environment)
    # An exact route, not a mount: a mount matches by prefix without a segment
    # boundary, so /mcpx or /mcp/foo would get Starlette's plain-text 404.
    mcp_route = asgi("/mcp", copy_scope=True)(mcp_app)

    server_card_box: list[Snapshot | None] = [None]

    @asynccontextmanager
    async def lifespan(_: Litestar) -> AsyncGenerator[None]:
        server_card_box[0] = Snapshot.of(await render_mcp_server_card(mcp_server), precompress=True)
        async with mcp_app.router.lifespan_context(mcp_app):
            yield

    application = Litestar(
        route_handlers=[
            *build_infrastructure_routes(bundle, lambda: server_card_box[0]),
            *build_snapshot_routes(publications),
            *build_news_routes(bundle),
            *build_article_routes(bundle),
            *build_page_and_site_routes(bundle),
            mcp_route,
        ],
        compression_config=COMPRESSION_CONFIG,
        exception_handlers={
            # Litestar exception handlers are synchronous; keep unsupported methods on the noindex 404 surface.
            405: lambda request, _: render_not_found(bundle, request),
            500: _internal_server_error,
        },
        after_exception=[lambda exc, scope: _record_exception(site_logger, exc, scope)],
        lifespan=[lifespan],
        logging_config=None,
        openapi_config=None,
    )
    # Litestar applies configured middleware only after route resolution. Wrap
    # its full ASGI handler so routing errors and MCP responses receive
    # the same security, analytics, and access-log boundary as normal pages.
    application.asgi_handler = SiteMiddleware(application.asgi_handler, runtime_config, site_logger)
    phases["total"] = round(perf_counter() - started, 3)
    site_logger.info("application startup timed", phase_seconds=phases)
    return application


app = create_app()
