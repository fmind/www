"""SSRF-hardened HTTPS fetcher and batch preparation for daily news curation."""

import http.client
import ipaddress
import re
import socket
import ssl
import time
import urllib.request
import zlib
from collections.abc import Sequence
from concurrent.futures import ThreadPoolExecutor
from pathlib import Path
from typing import IO
from urllib.parse import urlparse

from scripts._news_extract import (
    AISTUDIO_MANIFEST as AISTUDIO_MANIFEST,
)
from scripts._news_extract import (
    AISTUDIO_PAGES as AISTUDIO_PAGES,
)
from scripts._news_extract import (
    EXCERPT_LIMIT as EXCERPT_LIMIT,
)
from scripts._news_extract import (
    Fetch as Fetch,
)
from scripts._news_extract import (
    extract_source_facts,
    first_match,
    meta_patterns,
)
from scripts._news_extract import (
    normalized_host as normalized_host,
)
from www.news import canonicalize_url, load_news

MAX_BYTES = 1_200_000
TIMEOUT_SECONDS = 8.0  # per socket operation
DEADLINE_SECONDS = 20.0  # per source read, redirects included
WORKERS = 8
SHORTENERS = frozenset({"t.co", "bit.ly", "tinyurl.com", "lnkd.in", "buff.ly"})
USER_AGENT = "Mozilla/5.0 (compatible; fmind-news; +https://www.fmind.dev/news/)"
ACCEPT_HEADER = "text/html,application/xhtml+xml,application/xml;q=0.9,application/json;q=0.8,*/*;q=0.7"
_GZIP_MAGIC = b"\x1f\x8b"

# Kept on this module for unit tests that import helpers or spy on `re.compile`.
_RE_MODULE = re
_first = first_match
_meta = meta_patterns


def _validate_https_url(url: str, *, context: str = "refusing") -> None:
    """Require plain HTTPS on the default port with no embedded credentials."""
    parsed = urlparse(url)
    if parsed.scheme != "https":
        raise ValueError(f"{context} non-HTTPS {url}")
    if parsed.port not in (None, 443):
        raise ValueError(f"{context} non-443 port in {url}")
    if parsed.username is not None or parsed.password is not None:
        raise ValueError(f"{context} URL credentials in {url}")


class _DeadlineRequest(urllib.request.Request):
    """HTTPS request carrying an end-to-end monotonic deadline across redirect hops."""

    def __init__(self, url: str, *, headers: dict[str, str], deadline: float) -> None:
        super().__init__(url, headers=headers)
        self.deadline = deadline


class HttpsOnlyRedirect(urllib.request.HTTPRedirectHandler):
    """Refuse redirects off HTTPS/443, with credentials, or past the request deadline."""

    max_redirections = 3

    def redirect_request(
        self,
        req: urllib.request.Request,
        fp: IO[bytes],
        code: int,
        msg: str,
        headers: http.client.HTTPMessage,
        newurl: str,
    ) -> urllib.request.Request | None:
        deadline = req.deadline if isinstance(req, _DeadlineRequest) else None
        if deadline is not None and time.monotonic() > deadline:
            fp.close()
            raise TimeoutError(f"{req.full_url}: read exceeded {DEADLINE_SECONDS:g} s")
        try:
            _validate_https_url(newurl, context=f"{req.full_url} redirected to")
        except ValueError:
            fp.close()
            raise
        next_req = super().redirect_request(req, fp, code, msg, headers, newurl)
        if next_req is not None and deadline is not None:
            return _DeadlineRequest(next_req.full_url, headers=dict(next_req.header_items()), deadline=deadline)
        return next_req


def _tls_context() -> ssl.SSLContext:
    context = ssl.create_default_context()
    context.minimum_version = ssl.TLSVersion.TLSv1_2
    return context


_TLS_CONTEXT = _tls_context()
# RFC 6052 Well-Known Prefix embeds arbitrary IPv4 addresses (including loopback and
# cloud metadata) inside IPv6; Python's ipaddress marks 64:ff9b::/96 as global.
_RFC6052_NAT64 = ipaddress.IPv6Network("64:ff9b::/96")


class PublicHTTPSConnection(http.client.HTTPSConnection):
    """Connect only to globally routable unicast IPs, binding socket and TLS SNI without re-resolving DNS."""

    def connect(self) -> None:
        infos = socket.getaddrinfo(self.host, self.port, type=socket.SOCK_STREAM)
        if not infos:
            raise OSError(f"{self.host}: no address found")
        for _, _, _, _, sockaddr in infos:
            address = ipaddress.ip_address(sockaddr[0])
            effective = (
                address.ipv4_mapped if isinstance(address, ipaddress.IPv6Address) and address.ipv4_mapped else address
            )
            if (
                not effective.is_global
                or effective.is_multicast
                or (isinstance(address, ipaddress.IPv6Address) and address in _RFC6052_NAT64)
            ):
                raise ValueError(f"refusing non-global address {address} for {self.host}")
        last_error: OSError | None = None
        for family, socktype, proto, _, sockaddr in infos:
            raw: socket.socket | None = None
            try:
                raw = socket.socket(family, socktype, proto)
                if isinstance(self.timeout, int | float):
                    raw.settimeout(self.timeout)
                raw.connect(sockaddr)
                self.sock = _TLS_CONTEXT.wrap_socket(raw, server_hostname=self.host)
                return
            except OSError as error:
                if raw is not None:
                    raw.close()
                last_error = error
            except BaseException:
                if raw is not None:
                    raw.close()
                raise
        if last_error is not None:
            raise last_error


class PublicHTTPSHandler(urllib.request.HTTPSHandler):
    """Route HTTPS fetches through PublicHTTPSConnection."""

    def https_open(self, req: urllib.request.Request) -> http.client.HTTPResponse:
        return self.do_open(PublicHTTPSConnection, req, context=_TLS_CONTEXT)


# Disable ambient proxy handlers so HTTPS_PROXY/ALL_PROXY cannot bypass direct IP validation.
OPENER = urllib.request.build_opener(urllib.request.ProxyHandler({}), HttpsOnlyRedirect, PublicHTTPSHandler)


def _decompress(url: str, body: bytes, encoding: str, max_bytes: int) -> bytes:
    """Decompress gzip or deflate HTTP payloads (including truncated streams) within `max_bytes`."""
    kind = encoding.lower().strip()
    if kind in ("gzip", "x-gzip") or body.startswith(_GZIP_MAGIC):
        decompressor = zlib.decompressobj(zlib.MAX_WBITS | 16)
    elif kind == "deflate":
        decompressor = zlib.decompressobj(-zlib.MAX_WBITS)
    else:
        return body
    try:
        return decompressor.decompress(body, max_bytes)
    except zlib.error as error:
        if kind == "deflate":
            try:
                return zlib.decompressobj().decompress(body, max_bytes)
            except zlib.error:
                pass
        raise OSError(f"{url}: {type(error).__name__}: {error}") from error


def fetch_text(url: str, max_bytes: int = MAX_BYTES) -> tuple[str, str]:
    """Return the final URL and decoded body of one bounded, deadline-limited HTTPS read."""
    _validate_https_url(url, context="refusing")
    deadline = time.monotonic() + DEADLINE_SECONDS
    headers = {"User-Agent": USER_AGENT, "Accept": ACCEPT_HEADER, "Accept-Encoding": "gzip, deflate"}
    request = _DeadlineRequest(url, headers=headers, deadline=deadline)
    body = bytearray()
    try:
        with OPENER.open(request, timeout=TIMEOUT_SECONDS) as response:
            # read1 returns as soon as any bytes arrive, so a trickling server meets the deadline check.
            while len(body) < max_bytes and (chunk := response.read1(max_bytes - len(body))):
                body += chunk
                if time.monotonic() > deadline:
                    raise TimeoutError(f"{url}: read exceeded {DEADLINE_SECONDS:g} s")
            final_url = response.geturl() or url
            encoding = getattr(response, "headers", {}).get("Content-Encoding", "")
    except http.client.HTTPException as error:
        # IncompleteRead, BadStatusLine, and LineTooLong are not OSErrors, and urllib does not wrap them.
        raise OSError(f"{url}: {type(error).__name__}: {error}") from error
    decoded = _decompress(url, bytes(body), encoding, max_bytes).decode("utf-8", errors="replace")
    return final_url, decoded


def source_facts(url: str, fetch: Fetch = fetch_text) -> dict[str, str]:
    """Collect the title, description, text excerpt, and duration that ground an edition line."""
    return extract_source_facts(url, fetch)


def prepare(
    urls: Sequence[str], news_dir: Path = Path("content/news"), fetch: Fetch = fetch_text
) -> list[dict[str, str]]:
    """Canonicalize each URL, skip those in any edition (today's included) or repeated, and fetch facts for the rest."""
    published = {canonicalize_url(item.url): edition.slug for edition in load_news(news_dir) for item in edition.items}
    results: list[dict[str, str]] = []
    pending: list[str] = []
    for raw in urls:
        try:
            url = canonicalize_url(raw)
            if normalized_host(url) in SHORTENERS:
                url = canonicalize_url(fetch(url)[0])
        except (OSError, ValueError) as error:
            results.append({"status": "invalid", "url": raw, "error": f"{type(error).__name__}: {error}"})
            continue
        if url in published:
            results.append({"status": "duplicate", "url": url, "edition": published[url]})
        elif url in pending:
            results.append({"status": "duplicate", "url": url, "edition": "this batch"})
        else:
            pending.append(url)
    if pending:
        with ThreadPoolExecutor(max_workers=min(WORKERS, len(pending))) as pool:
            results.extend(pool.map(lambda url: source_facts(url, fetch), pending))
    return results
