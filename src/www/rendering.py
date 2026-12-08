"""Strict package-local Jinja rendering for the site's HTML page types."""

import json
import re
from collections.abc import Callable, Mapping, MutableMapping, Sequence
from dataclasses import dataclass, replace
from datetime import UTC, datetime
from enum import StrEnum
from html.parser import HTMLParser
from typing import Any, Final, cast

from jinja2 import Environment, PackageLoader, StrictUndefined, select_autoescape
from markupsafe import Markup

from www.assets import ApplicationAssets
from www.data import METADATA, article_filter_url
from www.models import PageMetadata
from www.sites.formatting import (
    format_budget,
    format_count,
    format_decimal,
    format_employee_equivalent,
    format_input,
    format_number,
    format_usd,
    format_usd2,
    hosting_decision_copy,
    hosting_decision_title,
)


class PageTemplate(StrEnum):
    """Closed page-template vocabulary used by the HTTP application."""

    HOME = "pages/home.html"
    CONNECT = "pages/connect.html"
    SCAN = "pages/scan.html"
    AGENTS = "pages/agents.html"
    PRIVACY = "pages/privacy.html"
    ARTICLES = "pages/articles.html"
    ARTICLE = "pages/article.html"
    NEWS = "pages/news.html"
    NEWS_EDITION = "pages/news-edition.html"
    SITES = "pages/sites.html"
    LLM_SELF_HOSTING = "pages/llm-self-hosting.html"
    MCP_CONTEXT_COST = "pages/mcp-context-cost.html"
    NOT_FOUND = "pages/404.html"


@dataclass(frozen=True, slots=True)
class NavLink:
    """One same-page homepage navigation link."""

    href: str
    label: str


NAV_LINKS: Final = (
    NavLink("/#about", "About"),
    NavLink("/#services", "Services"),
    NavLink("/#work-experience", "Work Experience"),
    NavLink("/#certifications", "Certifications"),
    NavLink("/#projects", "Projects"),
)

_RESERVED_CONTEXT: Final = frozenset(
    {"current_year", "metadata", "nav_links", "nonce", "page", "stylesheet_url"},
)
# SVG animation/foreignObject and nested document/form elements have no place in reviewed Markdown fragments.
_UNSAFE_FRAGMENT_ELEMENTS: Final = frozenset(
    {
        "animate",
        "animatemotion",
        "animatetransform",
        "base",
        "embed",
        "foreignobject",
        "form",
        "iframe",
        "link",
        "meta",
        "object",
        "portal",
        "script",
        "set",
        "style",
    },
)
_UNSAFE_URL_PREFIXES: Final = ("data:", "javascript:", "vbscript:")
_URL_ATTRIBUTES: Final = frozenset({"action", "formaction", "href", "poster", "src", "xlink:href"})
_URL_IGNORED_CHARACTERS = re.compile(r"[\x00-\x20\x7f]+")


_IMAGE_MIME_TYPES: Final = {
    ".gif": "image/gif",
    ".jpeg": "image/jpeg",
    ".jpg": "image/jpeg",
    ".png": "image/png",
    ".webp": "image/webp",
}


def _static_route(url_or_path: str) -> str:
    path = url_or_path.removeprefix(METADATA.site_url).partition("?")[0]
    return path if path.startswith("/") else f"/{path}"


def _static_url_factory(asset_hashes: Mapping[str, str]) -> Callable[[str], str]:
    # Copy even immutable-looking inputs so a renderer can never observe a
    # later caller mutation or another application's asset load.
    hashes = dict(asset_hashes)

    def static_url(path: str) -> str:
        rooted = path if path.startswith("/") else f"/{path}"
        digest = hashes.get(rooted)
        return f"{rooted}?v={digest}" if digest else rooted

    return static_url


def _image_size_factory(image_sizes: Mapping[str, tuple[int, int]]) -> Callable[[str], tuple[int, int] | None]:
    sizes = dict(image_sizes)

    def image_size(url_or_path: str) -> tuple[int, int] | None:
        if not url_or_path:
            return None
        return sizes.get(_static_route(url_or_path))

    return image_size


def _image_mime_type(url_or_path: str) -> str:
    if not url_or_path:
        return ""
    route = _static_route(url_or_path)
    dot = route.rfind(".")
    return _IMAGE_MIME_TYPES.get(route[dot:].lower(), "") if dot >= 0 else ""


def create_environment(
    asset_hashes: Mapping[str, str],
    image_sizes: Mapping[str, tuple[int, int]] | None = None,
) -> Environment:
    """Create the locked-down Jinja environment shared by page renders."""
    environment = Environment(
        loader=PackageLoader("www", "templates"),
        autoescape=select_autoescape(
            enabled_extensions=("html",),
            default_for_string=True,
            default=True,
        ),
        undefined=StrictUndefined,
        auto_reload=False,
    )
    template_globals = cast(MutableMapping[str, Any], environment.globals)
    template_globals.update(
        {
            "article_filter_url": article_filter_url,
            "format_count": format_count,
            "format_decimal": format_decimal,
            "format_employee_equivalent": format_employee_equivalent,
            "format_input": format_input,
            "format_ungrouped": _format_ungrouped,
            "format_number": format_number,
            "format_budget": format_budget,
            "format_usd": format_usd,
            "format_usd2": format_usd2,
            "hosting_decision_copy": hosting_decision_copy,
            "hosting_decision_title": hosting_decision_title,
            "image_mime_type": _image_mime_type,
            "image_size": _image_size_factory(image_sizes or {}),
            "static_url": _static_url_factory(asset_hashes),
        },
    )
    return environment


def _format_ungrouped(value: float, digits: int) -> str:
    """Format like ``format_decimal`` (half away from zero) without grouping, for SVG attributes."""
    return format_decimal(value, digits).replace(",", "")


class Renderer:
    """Render complete pages while keeping every raw-HTML decision explicit."""

    __slots__ = ("_clock", "_environment", "_html", "_json_ld", "_stylesheet_url")

    def __init__(
        self,
        assets: ApplicationAssets,
        *,
        clock: Callable[[], datetime] | None = None,
        article_html: Sequence[str] = (),
        biography_html: Sequence[str] = (),
        structured_data: Sequence[str] = (),
    ) -> None:
        self._environment = create_environment(assets.hashes, assets.image_sizes)
        self._stylesheet_url = assets.stylesheet_url
        self._clock = clock or _utc_now
        # Only startup-owned values enter these bounded snapshots. Request data
        # still passes validation and can never grow a shared markup cache.
        self._html = {value: _trusted_html(value, "article_html") for value in article_html}
        self._html.update({value: _trusted_html(value, "biography_html") for value in biography_html})
        self._json_ld = {value: _trusted_json_ld(value) for value in structured_data}

    def render(
        self,
        template: PageTemplate,
        *,
        page: PageMetadata,
        nonce: str,
        context: Mapping[str, object] | None = None,
    ) -> str:
        """Render one complete document with request and page-specific context."""
        if not nonce:
            msg = "nonce must not be empty"
            raise ValueError(msg)

        page_context = dict(context or {})
        conflicts = _RESERVED_CONTEXT.intersection(page_context)
        if conflicts:
            msg = f"reserved render context: {', '.join(sorted(conflicts))}"
            raise ValueError(msg)
        _trust_html_context(page_context, self._html)

        # These strings come from validated startup-owned generators. Every
        # audited raw conversion remains confined to this module.
        trusted_page = replace(page, structured_data=_trusted_json_ld(page.structured_data, self._json_ld))
        page_context.update(
            current_year=self._clock().year,
            metadata=METADATA,
            nav_links=NAV_LINKS,
            nonce=nonce,
            page=trusted_page,
            stylesheet_url=self._stylesheet_url,
        )
        return self._environment.get_template(template.value).render(page_context)


def _utc_now() -> datetime:
    return datetime.now(UTC)


class _TrustedFragmentParser(HTMLParser):
    """Reject active HTML constructs outside the Markdown renderers' contract."""

    def __init__(self, boundary: str) -> None:
        super().__init__(convert_charrefs=True)
        self._boundary = boundary

    def handle_starttag(self, tag: str, attrs: list[tuple[str, str | None]]) -> None:
        self._validate_element(tag, attrs)

    def handle_startendtag(self, tag: str, attrs: list[tuple[str, str | None]]) -> None:
        self._validate_element(tag, attrs)

    def handle_endtag(self, tag: str) -> None:
        if tag.casefold() in _UNSAFE_FRAGMENT_ELEMENTS:
            self._reject(f"must not contain <{tag.casefold()}> elements")

    def handle_decl(self, decl: str) -> None:
        del decl
        self._reject("must not contain document declarations")

    def handle_pi(self, data: str) -> None:
        del data
        self._reject("must not contain processing instructions")

    def _validate_element(self, tag: str, attrs: list[tuple[str, str | None]]) -> None:
        if tag.casefold() in _UNSAFE_FRAGMENT_ELEMENTS:
            self._reject(f"must not contain <{tag.casefold()}> elements")
        for name, value in attrs:
            normalized_name = name.casefold()
            if normalized_name.startswith("on") or normalized_name in {"ping", "srcdoc", "style"}:
                self._reject(f"contains unsafe attribute {name!r}")
            if value is None:
                continue
            if normalized_name in _URL_ATTRIBUTES and _unsafe_url(value):
                self._reject(f"contains unsafe URL in {name!r}")
            if normalized_name == "srcset" and any(
                _unsafe_url(part.strip().split(" ", 1)[0]) for part in value.split(",")
            ):
                self._reject("contains unsafe URL in 'srcset'")

    def _reject(self, reason: str) -> None:
        msg = f"{self._boundary} {reason}"
        raise ValueError(msg)


def _unsafe_url(value: str) -> bool:
    normalized = _URL_IGNORED_CHARACTERS.sub("", value).casefold()
    return normalized.startswith(_UNSAFE_URL_PREFIXES)


def _trusted_html(value: object, boundary: str, known: Mapping[str, Markup] | None = None) -> Markup:
    if type(value) is not str:
        msg = f"{boundary} must be a string"
        raise TypeError(msg)
    if known is not None and value in known:
        return known[value]
    parser = _TrustedFragmentParser(boundary)
    parser.feed(value)
    parser.close()
    return Markup(value)  # noqa: S704


def _trust_html_context(context: MutableMapping[str, object], known: Mapping[str, Markup]) -> None:
    article_html = context.get("article_html")
    if article_html is not None:
        context["article_html"] = _trusted_html(article_html, "article_html", known)

    biography_html = context.get("biography_html")
    if biography_html is None:
        return
    if isinstance(biography_html, (str, bytes)) or not isinstance(biography_html, Sequence):
        msg = "biography_html must be a sequence of strings"
        raise TypeError(msg)
    if any(type(item) is not str for item in biography_html):
        msg = "biography_html items must be strings"
        raise TypeError(msg)
    context["biography_html"] = tuple(_trusted_html(item, "biography_html", known) for item in biography_html)


def _trusted_json_ld(value: object, known: Mapping[str, Markup] | None = None) -> Markup:
    if type(value) is not str:
        msg = "structured_data must be a string"
        raise TypeError(msg)
    if known is not None and value in known:
        return known[value]
    if value == "":
        # Pages without a graph (such as 404) omit the script element entirely.
        return Markup()
    try:
        json.loads(value)
    except json.JSONDecodeError as error:
        msg = "structured_data must be valid JSON"
        raise ValueError(msg) from error
    # Valid JSON can hold "<" only inside strings, where the \u003c escape is
    # equivalent. With no "<" left, no "</script" or "<!--<script" sequence can
    # end the element early or swallow the page. HTML escaping would instead
    # turn JSON quotes into entities.
    return Markup(value.replace("<", "\\u003c"))  # noqa: S704
