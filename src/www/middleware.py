"""Security, request logging, and privacy-preserving analytics middleware."""

import asyncio
import re
import secrets
from dataclasses import dataclass
from time import perf_counter
from typing import Any, Protocol
from urllib.parse import parse_qs, quote, urlsplit

from litestar.datastructures import Headers, MutableScopeHeaders
from litestar.types import ASGIApp, Message, Receive, Scope, Send

from www.config import Config, Environment
from www.data import METADATA
from www.log import CLOUD_TRACE_LOG_KEY, CURRENT_CLOUD_TRACE

CANONICAL_TARGET = METADATA.site_url
CANONICAL_HOST = (urlsplit(METADATA.site_url).hostname or "").lower()
CANONICAL_APEX = CANONICAL_HOST.removeprefix("www.")
MTA_STS_HOST = f"mta-sts.{CANONICAL_APEX}"
ANALYTICS_LOG_NAME = "analytics_pageview"
_MTA_STS_PATH = "/.well-known/mta-sts.txt"
# RFC 8461 MTA-STS policy for Google Workspace MX (enforced).
_MTA_STS_POLICY = b"version: STSv1\nmode: enforce\nmx: smtp.google.com\nmax_age: 604800\n"

_BOT_TOKENS = (
    "bot",
    "crawler",
    "spider",
    "slurp",
    "bingpreview",
    "facebookexternalhit",
    "linkedinbot",
    # Search and platform crawlers or monitors whose names omit "bot".
    "googleother",
    "google-inspectiontool",
    "google-extended",
    "google-read-aloud",
    "googlestackdrivermonitoring",
    # AI assistants fetching on a user's behalf, which omit "bot" from their names.
    "chatgpt-user",
    "claude-user",
    "claude-web",
    "mistralai-user",
    "perplexity-user",
    "meta-externalagent",
    "meta-externalfetcher",
    # Automation and HTTP libraries rather than people.
    "headlesschrome",
    "chrome-lighthouse",
    "playwright",
    "curl/",
    "wget/",
    "python-requests",
    "python-httpx",
    "python-urllib",
    "aiohttp/",
    "go-http-client",
    "node-fetch",
    "undici",
    "axios/",
    "okhttp/",
    # Link-preview fetchers.
    "preview",
    "whatsapp/",
)

_SILENT_PATHS = frozenset(
    {
        "/health",
        "/favicon.ico",
        "/styles.css",
        "/robots.txt",
        "/sitemap.xml",
        "/llms.txt",
        "/humans.txt",
        "/security.txt",
        "/.well-known/security.txt",
    }
)
_PUBLIC_MEDIA_PATHS = frozenset({"/favicon.ico", "/logo.png", "/banner.png", "/portrait.jpg"})
_CROSS_ORIGIN_MEDIA_STATUSES = frozenset({200, 206, 304})
_SAFE_METHODS = frozenset({"GET", "HEAD", "OPTIONS"})
_SAME_ORIGIN_FETCH_SITES = frozenset({"", "same-origin", "none"})
_MCP_PATHS = frozenset({"/mcp", "/mcp/"})
_REPEATED_SLASHES = re.compile(r"/{2,}")
_LEADING_SLASHES = re.compile(r"^/+")
_REFERER_SCHEMES = frozenset({"http", "https", "android-app"})
_DNS_LABEL = re.compile(r"[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?")
_MAX_REFERER_LENGTH = 2048
_MAX_LOG_PATH_LENGTH = 512
_TRACEPARENT = re.compile(r"00-([0-9a-f]{32})-[0-9a-f]{16}-[0-9a-f]{2}")
_CLOUD_TRACE_CONTEXT = re.compile(r"([0-9a-f]{32})/[0-9]{1,20}(?:;o=[0-9])?")
_NULL_TRACE_ID = "0" * 32


class Logger(Protocol):
    """The small structured-logging surface the request boundary needs."""

    def info(self, event: str, **values: Any) -> Any: ...

    def error(self, event: str, **values: Any) -> Any: ...


def analytics_path(request_path: str, status: int) -> str:
    """Discard attacker-controlled error paths while retaining their outcome."""
    if status >= 500:
        return "/500"
    if status >= 400:
        return "/404"
    return request_path


def analytics_dimension(value: str) -> str:
    """Accept only short campaign tokens, never arbitrary query text."""
    if len(value) > 128:
        return ""
    allowed = frozenset("._~+-")
    return (
        value
        if all(character.isascii() and (character.isalnum() or character in allowed) for character in value)
        else ""
    )


def referer_host(referer: str) -> str:
    """Reduce a web or Android-app referrer to a bounded, IP-free DNS hostname."""
    if len(referer) > _MAX_REFERER_LENGTH:
        return ""
    try:
        parsed = urlsplit(referer)
        if parsed.scheme.lower() not in _REFERER_SCHEMES:
            return ""
        host = (parsed.hostname or "").rstrip(".").lower()
    except ValueError:
        return ""
    if not 1 <= len(host) <= 253 or "." not in host:
        return ""
    labels = host.split(".")
    if labels[-1].isdigit() or not all(_DNS_LABEL.fullmatch(label) for label in labels):
        return ""
    return host


def sanitize_uri_bytes(raw: bytes) -> str:
    """Keep visible URI ASCII and percent-encode control, whitespace, or non-ASCII bytes."""
    return "".join(chr(byte) if 0x21 <= byte <= 0x7E else f"%{byte:02X}" for byte in raw)


def log_path(path: str) -> str:
    """Bound request paths and escape control characters before logging."""
    bounded = path[:_MAX_LOG_PATH_LENGTH]
    if all(0x20 <= ord(character) < 0x7F or ord(character) >= 0xA0 for character in bounded):
        return bounded
    return "".join(
        character
        if (0x20 <= ord(character) < 0x7F or ord(character) >= 0xA0)
        else "".join(f"%{byte:02X}" for byte in character.encode("utf-8"))
        for character in bounded
    )


def is_bot(user_agent: str) -> bool:
    """Classify common crawler user agents without retaining the raw value."""
    normalized = user_agent.strip().lower()
    # Browsers always identify themselves; an empty user agent is a script.
    return not normalized or any(token in normalized for token in _BOT_TOKENS)


def request_trace_id(headers: Headers) -> str:
    """Return the request's W3C or Cloud Run trace ID, or "" when neither header is well formed.

    Clients can set both headers, so accept only an exact, non-zero 32-digit lowercase hex ID.
    """
    for name, pattern in (("traceparent", _TRACEPARENT), ("x-cloud-trace-context", _CLOUD_TRACE_CONTEXT)):
        match = pattern.fullmatch(headers.get(name, ""))
        if match and match[1] != _NULL_TRACE_ID:
            return match[1]
    return ""


def trace_fields(cloud_trace: str = "") -> dict[str, str]:
    """Return the Cloud Logging request trace correlation field when present."""
    return {CLOUD_TRACE_LOG_KEY: cloud_trace} if cloud_trace else {}


def _vary_accept_encoding(headers: MutableScopeHeaders) -> None:
    vary = headers.get("vary", "")
    if "accept-encoding" not in {item.strip().lower() for item in vary.split(",")}:
        headers.extend_header_value("vary", "Accept-Encoding")


# Google Analytics 4 after consent: gtag.js, its beacons and pixels (Google's CSP guide, without Google signals).
GA_SCRIPTS = "https://*.googletagmanager.com"
GA_IMAGES = "https://*.google-analytics.com https://*.googletagmanager.com"
GA_CONNECT = "https://*.google-analytics.com https://*.analytics.google.com https://*.googletagmanager.com"


# 'strict-dynamic' trusts only nonce scripts and what they insert (gtag.js after consent),
# so CSP3 browsers ignore the host allowlist that would let any Tag Manager container run;
# 'self' and the host remain the fallback for browsers without 'strict-dynamic'.
# Pages link one same-origin stylesheet; no inline <style> element is authorized.
_CONTENT_SECURITY_POLICY = (
    "; ".join(
        (
            "default-src 'self'",
            "base-uri 'none'",
            "object-src 'none'",
            "frame-ancestors 'none'",
            "form-action 'self'",
            f"script-src 'self' 'nonce-{{nonce}}' 'strict-dynamic' {GA_SCRIPTS}",
            "style-src 'self'",
            f"img-src 'self' data: {GA_IMAGES}",
            "font-src 'self'",
            f"connect-src 'self' {GA_CONNECT}",
        )
    )
    + ";"
)
_SECURITY_HEADERS = {
    "referrer-policy": "strict-origin-when-cross-origin",
    "x-content-type-options": "nosniff",
    "x-frame-options": "DENY",
    "cross-origin-opener-policy": "same-origin-allow-popups",
    "x-permitted-cross-domain-policies": "none",
    "x-xss-protection": "0",
    "permissions-policy": (
        "accelerometer=(), autoplay=(self), camera=(), display-capture=(), encrypted-media=(), fullscreen=(), "
        "geolocation=(), gyroscope=(), magnetometer=(), microphone=(), midi=(), payment=(), sync-xhr=(), usb=()"
    ),
}
_STRICT_TRANSPORT_SECURITY = "max-age=63072000; includeSubDomains; preload"


def _parse_utm_params(raw_query: bytes) -> dict[str, str]:
    if b"utm_" not in raw_query.lower():
        return {}
    try:
        parsed = parse_qs(raw_query.decode("utf-8", "replace"), keep_blank_values=True, max_num_fields=32)
    except ValueError:
        return {}
    return {key: values[0] for key, values in parsed.items() if values}


async def _send_cross_origin_mcp_forbidden(send: Send) -> None:
    # Fetch Metadata takes precedence when a browser explicitly labels a non-safe request cross-origin.
    body = b"cross-origin request detected from Sec-Fetch-Site header\n"
    headers = [(b"content-type", b"text/plain; charset=utf-8"), (b"content-length", str(len(body)).encode())]
    await send({"type": "http.response.start", "status": 403, "headers": headers})
    await send({"type": "http.response.body", "body": body, "more_body": False})


@dataclass(slots=True)
class _ResponseState:
    status: int = 200
    size_bytes: int = 0
    content_type: str = ""
    content_length: str = ""
    started: bool = False
    aborted: bool = False
    finalized: bool = False


class SiteMiddleware:
    """Enforce the HTTP boundary and emit bounded structured request records."""

    def __init__(self, app: ASGIApp, config: Config, logger: Logger) -> None:
        self.app = app
        self.environment = config.environment
        self.project = config.google_cloud_project
        self.logger = logger
        # Fixed for the process: only the CSP nonce is built per response.
        self.security_headers = dict(_SECURITY_HEADERS)
        if self.environment is Environment.PRODUCTION:
            self.security_headers["strict-transport-security"] = _STRICT_TRANSPORT_SECURITY

    def _init_request(self, scope: Scope) -> tuple[str, str, Headers, str, str]:
        state = scope.setdefault("state", {})
        nonce = secrets.token_urlsafe(18)
        state["csp_nonce"] = nonce
        # Litestar routing rewrites scope["path"] (trailing slashes). Preserve the
        # public request path for observability and privacy decisions. This
        # boundary runs before Litestar routing, which collapses repeated
        # slashes: do the same so //mcp or //privacy cannot bypass path policy.
        path = _REPEATED_SLASHES.sub("/", scope.get("path", ""))
        state["request_path"] = path
        request_headers = Headers.from_scope(scope)
        # Correlate operational logs with the Cloud Run request log; analytics never carry it.
        trace_id = request_trace_id(request_headers) if self.project else ""
        cloud_trace = f"projects/{self.project}/traces/{trace_id}" if trace_id else ""
        state["cloud_trace"] = cloud_trace
        host = request_headers.get("host", "").partition(":")[0].rstrip(".").lower()
        return nonce, path, request_headers, cloud_trace, host

    async def _handle_host_boundary(self, scope: Scope, send: Send, nonce: str, host: str) -> bool:
        """Short-circuit dedicated policy and apex-redirect hosts before routing or analytics."""
        if host == MTA_STS_HOST:
            await self._serve_mta_sts(scope, send, nonce)
            return True
        if self.environment is Environment.PRODUCTION and host == CANONICAL_APEX:
            await self._redirect(scope, send, nonce)
            return True
        return False

    async def __call__(self, scope: Scope, receive: Receive, send: Send) -> None:
        if scope["type"] != "http":
            await self.app(scope, receive, send)
            return

        nonce, path, request_headers, cloud_trace, host = self._init_request(scope)
        if await self._handle_host_boundary(scope, send, nonce, host):
            return

        stats = _ResponseState()
        started_at = perf_counter()

        def finalize_logs() -> None:
            if stats.finalized:
                return
            stats.finalized = True
            self._emit_request_logs(
                scope,
                host=host,
                path=path,
                stats=stats,
                request_headers=request_headers,
                started_at=started_at,
                cloud_trace=cloud_trace,
            )

        async def send_wrapper(message: Message) -> None:
            terminal = self._record_response_message(stats, message, path, nonce)
            await send(message)
            if message["type"] == "http.response.start":
                stats.started = True
            # Finalize on the terminal response event so the logged size is complete before returning.
            if terminal:
                finalize_logs()

        if (
            path in _MCP_PATHS
            and scope.get("method", "") not in _SAFE_METHODS
            and request_headers.get("sec-fetch-site", "").strip().lower() not in _SAME_ORIGIN_FETCH_SITES
        ):
            await _send_cross_origin_mcp_forbidden(send_wrapper)
            return

        trace_token = CURRENT_CLOUD_TRACE.set(cloud_trace) if cloud_trace else None
        try:
            await self.app(scope, receive, send_wrapper)
        except BaseException as exc:
            # The server owns exception rendering, but an escaping failure before headers
            # are sent must still be represented honestly in the request log; never overwrite
            # a sent status or emit a phantom /500 analytics pageview on disconnect/cancellation.
            stats.aborted = True
            if not stats.started:
                stats.status = 499 if isinstance(exc, asyncio.CancelledError) else 500
            raise
        finally:
            if trace_token is not None:
                CURRENT_CLOUD_TRACE.reset(trace_token)
            # Also covers a non-conforming ASGI app that returns without a terminal body event.
            finalize_logs()

    def _record_response_message(self, stats: _ResponseState, message: Message, path: str, nonce: str) -> bool:
        if message["type"] == "http.response.start":
            stats.status = message["status"]
            response_headers = MutableScopeHeaders(message)
            cross_origin_resource = "access-control-allow-origin" in response_headers or (
                stats.status in _CROSS_ORIGIN_MEDIA_STATUSES
                and (path in _PUBLIC_MEDIA_PATHS or path.startswith("/static/img/"))
            )
            self._secure(response_headers, nonce, cross_origin_resource=cross_origin_resource)
            if path in _MCP_PATHS:
                # Protocol responses are per request. Prevent intermediaries
                # from storing or transforming JSON-RPC envelopes.
                response_headers["cache-control"] = "no-cache, no-transform"
            stats.content_type = response_headers.get("content-type", "")
            stats.content_length = response_headers.get("content-length", "")
            return False
        if message["type"] == "http.response.body":
            stats.size_bytes += len(message.get("body", b""))
            return not message.get("more_body", False)
        if message["type"] == "http.response.pathsend":
            # The server sends the whole file; its declared length is the body size.
            stats.size_bytes = int(stats.content_length) if stats.content_length.isdecimal() else 0
            return True
        return False

    def _emit_request_logs(
        self,
        scope: Scope,
        *,
        host: str,
        path: str,
        stats: _ResponseState,
        request_headers: Headers,
        started_at: float,
        cloud_trace: str,
    ) -> None:
        # Cloud Run records every production request in run.googleapis.com/requests.
        if (
            self.environment is Environment.DEVELOPMENT
            and not path.startswith("/static/")
            and path not in _SILENT_PATHS
        ):
            log_values: dict[str, object] = {
                "method": scope.get("method", ""),
                "path": log_path(path),
                "status": stats.status,
                "size_bytes": stats.size_bytes,
                "duration_ms": round((perf_counter() - started_at) * 1000, 3),
                **trace_fields(cloud_trace),
            }
            self.logger.info("http request processed", **log_values)
        # HEAD probes (link checkers, unfurlers), non-canonical production hosts, and in-page fetch updates are not pageviews.
        if (
            not stats.aborted
            and (self.environment is not Environment.PRODUCTION or host == CANONICAL_HOST)
            and scope.get("method") == "GET"
            and stats.content_type.lower().startswith("text/html")
            and not 300 <= stats.status < 400
            and request_headers.get("x-requested-with", "").strip().lower() != "fetch"
        ):
            utm = _parse_utm_params(scope.get("query_string", b""))
            self.logger.info(
                ANALYTICS_LOG_NAME,
                path=analytics_path(path, stats.status),
                status=stats.status,
                referer=referer_host(request_headers.get("referer", "")),
                utm_source=analytics_dimension(utm.get("utm_source", "")),
                utm_medium=analytics_dimension(utm.get("utm_medium", "")),
                utm_campaign=analytics_dimension(utm.get("utm_campaign", "")),
                bot=is_bot(request_headers.get("user-agent", "")),
            )

    def _secure(self, headers: MutableScopeHeaders, nonce: str, *, cross_origin_resource: bool = False) -> None:
        headers["content-security-policy"] = _CONTENT_SECURITY_POLICY.format(nonce=nonce)
        for name, value in self.security_headers.items():
            headers[name] = value
        headers["cross-origin-resource-policy"] = "cross-origin" if cross_origin_resource else "same-origin"
        _vary_accept_encoding(headers)

    async def _serve_mta_sts(self, scope: Scope, send: Send, nonce: str) -> None:
        """Isolate mta-sts.<apex> to RFC 8461 policy delivery without mirroring the main site."""
        raw_path = scope.get("raw_path")
        raw_target = raw_path.split(b"?", 1)[0] if isinstance(raw_path, bytes) else b""
        exact_policy_path = scope.get("path") == _MTA_STS_PATH and b"%2f" not in raw_target.lower()
        method = scope.get("method", "GET")
        if exact_policy_path and method in {"GET", "HEAD"}:
            status, body = 200, _MTA_STS_POLICY
            headers = [
                (b"cache-control", b"public, max-age=86400, must-revalidate"),
                (b"content-type", b"text/plain; charset=utf-8"),
                (b"content-length", str(len(body)).encode("ascii")),
            ]
        elif exact_policy_path:
            status, body = 405, b"Method Not Allowed\n"
            headers = [
                (b"allow", b"GET, HEAD"),
                (b"cache-control", b"no-cache"),
                (b"content-type", b"text/plain; charset=utf-8"),
                (b"content-length", str(len(body)).encode("ascii")),
                (b"x-robots-tag", b"noindex"),
            ]
        else:
            status, body = 404, b"404 page not found\n"
            headers = [
                (b"cache-control", b"no-cache"),
                (b"content-type", b"text/plain; charset=utf-8"),
                (b"content-length", str(len(body)).encode("ascii")),
                (b"x-robots-tag", b"noindex"),
            ]
        start: Message = {"type": "http.response.start", "status": status, "headers": headers}
        self._secure(MutableScopeHeaders(start), nonce)
        await send(start)
        await send({"type": "http.response.body", "body": b"" if method == "HEAD" else body, "more_body": False})

    async def _redirect(self, scope: Scope, send: Send, nonce: str) -> None:
        raw_path = scope.get("raw_path")
        raw_target = raw_path.split(b"?", 1)[0] if isinstance(raw_path, bytes) else b""
        if raw_target.startswith(b"/"):
            path = _LEADING_SLASHES.sub("/", sanitize_uri_bytes(raw_target))
        else:
            fallback = scope.get("path") or "/"
            path = (
                quote(_LEADING_SLASHES.sub("/", fallback), safe="/:@!$&'()*+,;=-._~")
                if fallback.startswith("/")
                else "/"
            )
        query = sanitize_uri_bytes(scope.get("query_string") or b"")
        location = CANONICAL_TARGET + path
        if query:
            location += "?" + query
        headers = [(b"location", location.encode("ascii")), (b"content-length", b"0")]
        # 308 keeps the method and body, so an apex POST /mcp is not replayed as a GET.
        status = 301 if scope.get("method", "GET") in {"GET", "HEAD"} else 308
        start: Message = {"type": "http.response.start", "status": status, "headers": headers}
        self._secure(MutableScopeHeaders(start), nonce)
        await send(start)
        await send({"type": "http.response.body", "body": b"", "more_body": False})
