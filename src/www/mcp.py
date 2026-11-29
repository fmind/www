"""Read-only Model Context Protocol portfolio server and discovery card."""

import json
from collections.abc import Mapping, Sequence
from importlib.metadata import version
from typing import Any, cast, override
from urllib.parse import urlsplit

from mcp.server.caching import CACHEABLE_METHODS, CacheableMethod, CacheHint
from mcp.server.mcpserver import MCPServer
from mcp.server.mcpserver.context import Context
from mcp.server.mcpserver.exceptions import ToolError
from mcp.server.transport_security import TransportSecurityMiddleware, TransportSecuritySettings
from mcp.shared.exceptions import MCPError
from mcp_types import INVALID_PARAMS, CallToolResult, GetPromptResult, Icon, InputRequiredResult, Prompt, Tool
from mcp_types.version import LATEST_MODERN_VERSION
from starlette.applications import Starlette
from starlette.middleware import Middleware
from starlette.requests import Request
from starlette.responses import Response
from starlette.routing import Route
from starlette.types import ASGIApp, Receive, Scope, Send

from www.config import Environment
from www.data import METADATA
from www.mcp_models import (
    AUDIENCE_LIMIT as AUDIENCE_LIMIT,
)
from www.mcp_models import (
    BRIEF_LIMIT as BRIEF_LIMIT,
)
from www.mcp_models import (
    DEFAULT_SEARCH_RESULTS as DEFAULT_SEARCH_RESULTS,
)
from www.mcp_models import (
    MAXIMUM_SEARCH_RESULTS as MAXIMUM_SEARCH_RESULTS,
)
from www.mcp_models import (
    MCP_PROFILE_URI as MCP_PROFILE_URI,
)
from www.mcp_models import (
    TAG_LIMIT as TAG_LIMIT,
)
from www.mcp_models import (
    ArticleResult as ArticleResult,
)
from www.mcp_models import (
    CertificationsResult as CertificationsResult,
)
from www.mcp_models import (
    ExperienceResult as ExperienceResult,
)
from www.mcp_models import (
    NewsResult as NewsResult,
)
from www.mcp_models import (
    ProfileResult as ProfileResult,
)
from www.mcp_models import (
    ProjectsResult as ProjectsResult,
)
from www.mcp_models import (
    PublicationsResult as PublicationsResult,
)
from www.mcp_models import (
    SearchArticlesResult as SearchArticlesResult,
)
from www.mcp_models import (
    SearchNewsResult as SearchNewsResult,
)
from www.mcp_models import (
    ServicesResult as ServicesResult,
)
from www.mcp_tools import (
    register_article_tools,
    register_calculator_tools,
    register_news_tools,
    register_portfolio_tools,
    register_prompts_and_resources,
)
from www.models import Article, ArticleSummary
from www.news import NewsEdition, render_news_markdown
from www.publications import article_sections
from www.search import SearchIndex

# The card advertises the newest stateless revision the installed SDK serves.
MCP_PROTOCOL_VERSION = LATEST_MODERN_VERSION
MCP_CACHE_TTL_MS = 3_600_000

_TITLE = f"{METADATA.name} ({METADATA.alternate_name}) — {METADATA.job_title} Portfolio"
_WEBSITE_URL = f"{METADATA.site_url}/"
_ICON_URL = f"{METADATA.site_url}/static/img/favicons/icon-192.png"
_DESCRIPTION = f"{METADATA.description} Read-only access to the public profile, services, articles, news, and sites."
_ICONS = [Icon(src=_ICON_URL, mime_type="image/png", sizes=["192x192"])]
_CACHE_HINTS = {
    cast(CacheableMethod, method): CacheHint(ttl_ms=MCP_CACHE_TTL_MS, scope="public") for method in CACHEABLE_METHODS
}

_PROMPT_ARGUMENT_TITLES = {
    ("assess_fit", "brief"): "Role or project brief",
    ("brief_me", "audience"): "Audience",
}
_PROMPT_RESULT_DESCRIPTIONS = {
    "assess_fit": "A structured, evidence-based fit assessment using the portfolio tools.",
    "brief_me": "An audience-specific briefing grounded in the full portfolio.",
}


class _PortfolioMCPServer(MCPServer[None]):
    """Preserve prompt metadata and reject inputs that MCPServer would accept silently."""

    _known_args: dict[str, tuple[str, ...]] | None = None

    @override
    async def list_tools(self) -> list[Tool]:
        # Advertise the closed argument set that call_tool enforces.
        return [
            tool.model_copy(update={"input_schema": {**tool.input_schema, "additionalProperties": False}})
            for tool in await super().list_tools()
        ]

    @override
    async def call_tool(
        self, name: str, arguments: dict[str, Any], context: Context[None, Any] | None = None
    ) -> CallToolResult | InputRequiredResult:
        if self._known_args is None:
            self._known_args = {
                tool.name: tuple(tool.input_schema.get("properties", ())) for tool in await super().list_tools()
            }
        known = self._known_args.get(name)
        if known is None:
            # The spec lists unknown tools, like unknown prompts, as protocol errors
            # (-32602); the SDK would answer with an isError tool result instead.
            raise MCPError(INVALID_PARAMS, f"Unknown tool: {name}")
        # The SDK ignores unknown keys, so a misspelled argument would silently
        # apply its default. Fail like an invalid value: an isError tool result.
        if unknown := sorted(set(arguments) - set(known)):
            expected = ", ".join(known) or "no arguments"
            raise ToolError(f"Unknown argument(s) for {name}: {', '.join(unknown)}; expected: {expected}")
        return await super().call_tool(name, arguments, context)

    @override
    async def list_prompts(self) -> list[Prompt]:
        prompts = await super().list_prompts()
        return [
            prompt.model_copy(
                update={
                    "arguments": [
                        argument.model_copy(
                            update={"title": _PROMPT_ARGUMENT_TITLES.get((prompt.name, argument.name), argument.title)}
                        )
                        for argument in prompt.arguments or []
                    ]
                }
            )
            for prompt in prompts
        ]

    @override
    async def get_prompt(
        self,
        name: str,
        arguments: dict[str, Any] | None = None,
        context: Context[None, Any] | None = None,
    ) -> GetPromptResult | InputRequiredResult:
        try:
            result = await super().get_prompt(name, arguments, context)
        except ValueError as exc:
            # MCPServer reports unknown prompts and missing or extra arguments as
            # ValueError, which the dispatcher logs at ERROR and returns as an
            # internal error. They are caller mistakes: -32602 without an alert.
            raise MCPError(INVALID_PARAMS, str(exc)) from exc
        if isinstance(result, InputRequiredResult):
            return result
        description = _PROMPT_RESULT_DESCRIPTIONS.get(name)
        return result if description is None else result.model_copy(update={"description": description})


def create_mcp_server(
    articles: tuple[ArticleSummary, ...],
    index: SearchIndex,
    publications: tuple[Article, ...],
    markdown_by_slug: Mapping[str, str],
    news: Sequence[NewsEdition],
    *,
    profile_json_bytes: bytes,
    news_markdown_by_slug: Mapping[str, str] | None = None,
) -> MCPServer[None]:
    """Build the immutable portfolio MCP server."""
    summaries_by_slug = {summary.slug: summary for summary in articles}
    article_results = {
        article.slug: ArticleResult(
            article=summaries_by_slug.get(article.slug) or article.summary(),
            canonical_url=article.url,
            markdown=markdown_by_slug[article.slug],
            sections=article_sections(article),
        )
        for article in publications
        if not article.draft
    }
    news_summaries = tuple(edition.summary() for edition in news)
    news_results = {
        edition.slug: NewsResult(
            edition=summary,
            canonical_url=edition.url,
            markdown=(
                news_markdown_by_slug[edition.slug]
                if news_markdown_by_slug and edition.slug in news_markdown_by_slug
                else render_news_markdown(edition)
            ),
        )
        for edition, summary in zip(news, news_summaries, strict=True)
    }
    server: MCPServer[None] = _PortfolioMCPServer(
        name="www",
        title=_TITLE,
        description=_DESCRIPTION,
        instructions=(
            f"Query the portfolio of {METADATA.name} ({METADATA.alternate_name}): {METADATA.headline_primary}. "
            "Explore profile, leadership, work experience, credentials, publications, projects, and services. "
            "Search and read published articles with citations, browse daily curated tech news, or compare LLM hosting and MCP context costs using the calculators."
        ),
        website_url=_WEBSITE_URL,
        icons=_ICONS,
        version=version("www"),
        cache_hints=_CACHE_HINTS,
        # Immutable snapshots never notify; serving subscriptions/listen would let any
        # anonymous POST hold an SSE stream and a request slot until the platform timeout.
        subscriptions=False,
    )
    register_portfolio_tools(server, articles, index)
    register_article_tools(server, article_results)
    register_news_tools(server, news, news_summaries, news_results)
    register_calculator_tools(server)
    register_prompts_and_resources(server, profile_json_bytes.decode())
    return server


async def render_mcp_server_card(server: MCPServer[None]) -> bytes:
    """Render discovery from the actual registered protocol primitives."""
    tools = await server.list_tools()
    prompts = await server.list_prompts()
    resources = await server.list_resources()
    card = {
        "version": "1.0",
        "protocolVersion": MCP_PROTOCOL_VERSION,
        "serverInfo": {
            "name": "www",
            "title": _TITLE,
            "version": version("www"),
            "websiteUrl": _WEBSITE_URL,
        },
        "description": _DESCRIPTION,
        "iconUrl": _ICON_URL,
        "documentationUrl": f"{METADATA.site_url}/agents",
        "transport": {"type": "streamable-http", "endpoint": f"{METADATA.site_url}/mcp"},
        "capabilities": {
            "tools": {"listChanged": False},
            "resources": {"subscribe": False, "listChanged": False},
            "prompts": {"listChanged": False},
        },
        "instructions": server.instructions or "",
        "resources": [
            resource.model_dump(
                mode="json", by_alias=True, include={"uri", "name", "title", "description", "mime_type"}
            )
            for resource in resources
        ],
        "tools": [tool.model_dump(include={"name", "title", "description"}) for tool in tools],
        "prompts": [prompt.model_dump(include={"name", "title", "description"}) for prompt in prompts],
    }
    return (json.dumps(card, ensure_ascii=False, indent=2) + "\n").encode()


class _PostOnly:
    """Answer every MCP method but POST before the SDK transport sees it.

    The transport omits Allow on DELETE and answers other methods with
    Allow: GET, POST, DELETE, although stateless JSON mode serves neither GET
    nor DELETE.
    """

    def __init__(self, app: ASGIApp, validator: TransportSecurityMiddleware) -> None:
        self._app = app
        self._validator = validator

    async def __call__(self, scope: Scope, receive: Receive, send: Send) -> None:
        if scope["method"] == "POST":
            await self._app(scope, receive, send)
            return
        # Legacy Streamable HTTP explicitly permits 405 when no GET stream is
        # offered. An idle SDK stream otherwise reaches Cloud Run's timeout.
        response = await self._validator.validate_request(Request(scope, receive)) or Response(
            "MCP accepts POST only; notification streams and sessions are not supported.\n",
            status_code=405,
            headers={"Allow": "POST"},
            media_type="text/plain",
        )
        await response(scope, receive, send)


def create_mcp_http_app(server: MCPServer[None], *, environment: Environment = Environment.DEVELOPMENT) -> Starlette:
    """Serve finite MCP requests without opening unused notification streams."""
    # The public host plus loopback for local runs and the image smoke test. The apex
    # is absent on purpose: production redirects it to www before this app sees it.
    public_host = urlsplit(METADATA.site_url).hostname or "www.fmind.dev"
    allowed_origins = [METADATA.site_url]
    if environment is not Environment.PRODUCTION:
        allowed_origins.extend(("http://localhost", "http://localhost:*", "http://127.0.0.1", "http://127.0.0.1:*"))
    security = TransportSecuritySettings(
        allowed_hosts=[
            public_host,
            f"{public_host}:*",
            "localhost",
            "localhost:*",
            "127.0.0.1",
            "127.0.0.1:*",
        ],
        allowed_origins=allowed_origins,
    )
    app = server.streamable_http_app(
        # The site routes the exact public path here without rewriting it.
        streamable_http_path="/mcp",
        json_response=True,
        stateless_http=True,
        max_request_body_size=1 << 20,
        transport_security=security,
    )
    # The SDK route forwards every method to its transport, and Starlette
    # cannot route "every method but POST", so wrap that single route.
    (route,) = app.router.routes
    if not isinstance(route, Route):
        raise TypeError(f"Expected the MCP SDK to serve one Route, got {route!r}")
    guard = Middleware(_PostOnly, validator=TransportSecurityMiddleware(security))
    app.router.routes[0] = Route(route.path, route.endpoint, middleware=[guard])
    return app
