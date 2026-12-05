"""HTTP snapshot, compression, redirect, and request-target helpers for Litestar routes."""

import gzip
import hashlib
from collections.abc import Mapping
from dataclasses import dataclass
from datetime import UTC, datetime, timedelta
from io import BytesIO
from re import fullmatch
from typing import Any, Literal

from litestar import Request, route
from litestar.config.compression import CompressionConfig
from litestar.enums import HttpMethod
from litestar.handlers import HTTPRouteHandler
from litestar.middleware.compression.brotli_facade import BrotliCompression
from litestar.response import Redirect, Response

from www.agent_discovery import AGENT_LINKS, AGENT_SKILL_PATH
from www.data import METADATA
from www.middleware import sanitize_uri_bytes
from www.models import NEWS_FEED_PATH, Article, utc_stamp
from www.ranges import etag_matches

DAY_CACHE = "public, max-age=86400, must-revalidate"
HOUR_CACHE = "public, max-age=3600, must-revalidate"
HOUR_CACHE_WITHOUT_REVALIDATION = "public, max-age=3600"
NO_CACHE = "no-cache"
# Static ETags and byte ranges describe the on-disk representation. Compressing
# it afterward invalidates both contracts. The page stylesheet is served from
# memory at /styles.css with a weak ETag, so it still benefits from Brotli.
# The MCP endpoint answers single JSON bodies (json_response=True, no subscriptions/listen),
# so it compresses like other responses.
_COMPRESSION_EXCLUDE = r"^/(?:static/|(?:(?:logo|banner)\.png|portrait\.jpg)$)"
SKIP_COMPRESSION_OPT = {"skip_compression": True}
_PRECOMPRESS_MIN_BYTES = 500
# Lower dynamic compression levels (default gzip=9, brotli=5) avoid stalling the
# single asyncio event loop on 1-vCPU Cloud Run; immutable snapshot routes serve
# pre-compressed bytes directly and opt out of per-request compression.
COMPRESSION_CONFIG = CompressionConfig(
    backend="brotli",
    brotli_quality=4,
    gzip_compress_level=4,
    exclude=_COMPRESSION_EXCLUDE,
    exclude_opt_key="skip_compression",
)
READ_METHODS = (HttpMethod.GET, HttpMethod.HEAD)

# A plain alias, not a `type` statement: Litestar 2.25+ must resolve handler
# `request` annotations to Request at runtime to accept the reserved kwarg.
AppRequest = Request[Any, Any, Any]


def static_response(
    body: bytes,
    content_type: str,
    cache_control: str,
    *,
    cors: bool = False,
    status_code: int = 200,
    extra_headers: dict[str, str] | None = None,
) -> Response[bytes]:
    headers = {
        "cache-control": cache_control,
        "content-type": content_type,
        **(extra_headers or {}),
    }
    if cors:
        headers["access-control-allow-origin"] = "*"
    return Response(body, headers=headers, status_code=status_code)


def _compress_brotli(body: bytes) -> bytes:
    buffer = BytesIO()
    facade = BrotliCompression(buffer, "br", COMPRESSION_CONFIG)
    facade.write(body)
    facade.close()
    return buffer.getvalue()


def _preferred_encoding(accept_encoding: str) -> Literal["br", "gzip", ""]:
    """Select the highest-priority supported encoding per RFC 9110 §12.5.3."""
    if not accept_encoding:
        return ""
    qualities: dict[str, float] = {}
    wildcard: float | None = None
    for raw_entry in accept_encoding.lower().split(","):
        coding, *params = (part.strip() for part in raw_entry.split(";"))
        if not coding:
            continue
        quality = 1.0
        valid = True
        for param in params:
            key, sep, value = param.partition("=")
            if sep and key.strip() == "q":
                raw_q = value.strip()
                if fullmatch(r"(?:0(?:\.[0-9]{0,3})?|1(?:\.0{0,3})?)", raw_q) is None:
                    valid = False
                    break
                quality = float(raw_q)
        if not valid:
            continue
        if coding == "*":
            wildcard = quality
        elif coding in ("br", "gzip"):
            qualities[coding] = max(qualities.get(coding, 0.0), quality)
    br_q = qualities.get("br", wildcard or 0.0)
    gzip_q = qualities.get("gzip", wildcard or 0.0)
    if br_q > 0.0 and br_q >= gzip_q:
        return "br"
    if gzip_q > 0.0:
        return "gzip"
    return ""


@dataclass(frozen=True, slots=True)
class Snapshot:
    """An immutable startup body with its validator and optional pre-compressed representations."""

    body: bytes
    etag: str
    brotli: bytes | None = None
    gzip: bytes | None = None

    @classmethod
    def of(cls, body: bytes, *, etag: str | None = None, precompress: bool = False) -> Snapshot:
        # Weak: compression may re-encode the body, but the content is identical.
        validator = etag or f'W/"{hashlib.sha256(body).hexdigest()}"'
        if precompress and len(body) >= _PRECOMPRESS_MIN_BYTES:
            return cls(
                body,
                validator,
                brotli=_compress_brotli(body),
                gzip=gzip.compress(body, compresslevel=4),
            )
        return cls(body, validator)


def snapshot_response(
    request: AppRequest,
    snapshot: Snapshot,
    content_type: str,
    cache_control: str,
    *,
    cors: bool = False,
    extra_headers: dict[str, str] | None = None,
    precompressed: bool = False,
) -> Response[bytes]:
    """Serve a snapshot, or a 304 that keeps the 200's validator, cache, Vary, and CORS fields."""
    headers = {**(extra_headers or {}), "etag": snapshot.etag}
    if etag_matches(request.headers.get("if-none-match", ""), snapshot.etag):
        headers["cache-control"] = cache_control
        if cors:
            headers["access-control-allow-origin"] = "*"
        return Response(b"", headers=headers, status_code=304)
    body = snapshot.body
    if precompressed and (snapshot.brotli is not None or snapshot.gzip is not None):
        encoding = _preferred_encoding(request.headers.get("accept-encoding", ""))
        if encoding == "br" and snapshot.brotli is not None:
            body = snapshot.brotli
            headers["content-encoding"] = "br"
        elif encoding == "gzip" and snapshot.gzip is not None:
            body = snapshot.gzip
            headers["content-encoding"] = "gzip"
    return static_response(body, content_type, cache_control, cors=cors, extra_headers=headers)


def snapshot_route(
    path: str,
    snapshot: Snapshot,
    content_type: str,
    cache_control: str = HOUR_CACHE,
    *,
    cors: bool = False,
    extra_headers: dict[str, str] | None = None,
) -> HTTPRouteHandler:
    """Route one startup snapshot; these routes differ only by their arguments."""

    @route(path, http_method=READ_METHODS, sync_to_thread=False, opt=SKIP_COMPRESSION_OPT)
    def handle_snapshot(request: AppRequest) -> Response[bytes]:
        return snapshot_response(
            request,
            snapshot,
            content_type,
            cache_control,
            cors=cors,
            extra_headers=extra_headers,
            precompressed=True,
        )

    return handle_snapshot


def markdown_response(
    request: AppRequest, snapshot: Snapshot, canonical_url: str, *, negotiated: bool, noindex: bool = False
) -> Response[bytes]:
    """Serve a Markdown representation that credits its canonical HTML page."""
    headers = {"link": f'<{canonical_url}>; rel="canonical"'}
    if negotiated:
        headers["vary"] = "Accept"
    if noindex:
        headers["x-robots-tag"] = "noindex"
    return snapshot_response(
        request, snapshot, "text/markdown; charset=utf-8", HOUR_CACHE, cors=True, extra_headers=headers
    )


def redirect(path: str) -> Redirect:
    return Redirect(path, status_code=301)


def raw_query(request: AppRequest) -> str:
    return sanitize_uri_bytes(request.scope.get("query_string") or b"")


def redirect_keeping_query(request: AppRequest, path: str) -> Redirect:
    query = raw_query(request)
    return redirect(path + (f"?{query}" if query else ""))


def request_nonce(request: AppRequest) -> str:
    return request.scope["state"]["csp_nonce"]


def request_path(request: AppRequest) -> str:
    # Routing strips trailing slashes. SiteMiddleware keeps the decoded public
    # path, so an encoded slash (/agents%2F) redirects like a literal one.
    return request.scope["state"]["request_path"]


def has_encoded_slash(request: AppRequest) -> bool:
    """Detect %2F in the raw request target so canonical slash routes redirect instead of serving."""
    raw = request.scope.get("raw_path") or b""
    return b"%2f" in raw.split(b"?", 1)[0].lower()


def security_policy() -> bytes:
    # RFC 9116 section 2.5.5 recommends an expiry less than a year ahead.
    timestamp = utc_stamp(datetime.now(UTC) + timedelta(days=364))
    body = "\n".join(
        (
            f"# Security contact information for {METADATA.site_url.removeprefix('https://')} ({METADATA.name})",
            "# Spec: https://www.rfc-editor.org/rfc/rfc9116",
            "",
            f"Contact: mailto:{METADATA.email}",
            f"Expires: {timestamp}",
            "Preferred-Languages: en,fr",
            f"Canonical: {METADATA.site_url}/.well-known/security.txt",
            f"Canonical: {METADATA.site_url}/security.txt",
            "",
        )
    )
    return body.encode()


def mta_sts_policy() -> bytes:
    # RFC 8461 MTA-STS policy for Google Workspace MX (testing mode before enforce).
    return b"version: STSv1\nmode: testing\nmx: smtp.google.com\nmax_age: 86400\n"


@dataclass(frozen=True, slots=True)
class Publications:
    """Immutable pre-rendered feeds, schemas, Markdown exports, and static snapshots."""

    related: Mapping[str, tuple[Article, ...]]
    markdown_by_slug: Mapping[str, str]
    markdown_snapshots: Mapping[str, Snapshot]
    profile: Snapshot
    profile_schema: Snapshot
    feed: Snapshot
    sitemap: Snapshot
    llms_index: Snapshot
    llms_full: Snapshot
    home_markdown: Snapshot
    api_catalog: Snapshot
    skill_body: Snapshot
    skill_index: Snapshot
    root_files: Mapping[str, Snapshot]
    news_api: Snapshot
    news_schema: Snapshot
    news_index_markdown: Snapshot
    news_markdown_by_slug: Mapping[str, str]
    news_markdown: Mapping[str, Snapshot]
    news_feed: Snapshot
    stylesheet: Snapshot
    contact_card: Snapshot


def build_snapshot_routes(publications: Publications) -> list[HTTPRouteHandler]:
    """Pre-compressed machine-readable feeds, JSON APIs, schemas, and discovery assets."""
    json_type = "application/json; charset=utf-8"
    schema_type = "application/schema+json; charset=utf-8"
    text_type = "text/plain; charset=utf-8"
    atom_type = "application/atom+xml; charset=utf-8"
    return [
        snapshot_route(
            "/api/profile",
            publications.profile,
            json_type,
            HOUR_CACHE_WITHOUT_REVALIDATION,
            cors=True,
            extra_headers={"link": '</api/profile/schema.json>; rel="describedby"; type="application/schema+json"'},
        ),
        snapshot_route("/api/profile/schema.json", publications.profile_schema, schema_type, cors=True),
        snapshot_route(
            "/api/news",
            publications.news_api,
            json_type,
            cors=True,
            extra_headers={"link": '</api/news/schema.json>; rel="describedby"; type="application/schema+json"'},
        ),
        snapshot_route("/api/news/schema.json", publications.news_schema, schema_type, cors=True),
        snapshot_route("/llms.txt", publications.llms_index, text_type, cors=True),
        # Agents read the bulk export; search engines should index the individual articles instead.
        snapshot_route(
            "/llms-full.txt", publications.llms_full, text_type, cors=True, extra_headers={"x-robots-tag": "noindex"}
        ),
        snapshot_route("/sitemap.xml", publications.sitemap, "application/xml; charset=utf-8"),
        snapshot_route("/articles/feed.xml", publications.feed, atom_type),
        snapshot_route(NEWS_FEED_PATH, publications.news_feed, atom_type),
        snapshot_route(
            "/.well-known/api-catalog",
            publications.api_catalog,
            'application/linkset+json; profile="https://www.rfc-editor.org/info/rfc9727"; charset=utf-8',
            cors=True,
            extra_headers={"link": AGENT_LINKS},
        ),
        snapshot_route("/.well-known/agent-skills/index.json", publications.skill_index, json_type, cors=True),
        snapshot_route(AGENT_SKILL_PATH, publications.skill_body, "text/markdown; charset=utf-8", cors=True),
        snapshot_route(
            "/connect.vcf",
            publications.contact_card,
            "text/vcard; charset=utf-8",
            NO_CACHE,
            extra_headers={"content-disposition": 'attachment; filename="mederic-hurier.vcf"'},
        ),
    ]
