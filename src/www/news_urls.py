"""News URL canonicalization and duplicate-link normalization."""

from urllib.parse import ParseResult, parse_qsl, unquote, urlencode, urlparse, urlunparse

_STRIP_PARAMS = frozenset(
    {
        "_bhlid",
        "_ga",
        "_gl",
        "_hsenc",
        "_hsmi",
        "dclid",
        "fbclid",
        "feature",
        "gbraid",
        "gclid",
        "guccounter",
        "guce_referrer",
        "guce_referrer_sig",
        "igshid",
        "is",
        "li_fat_id",
        "lipi",
        "mkt_tok",
        "msclkid",
        "rb_clickid",
        "rcm",
        "ref",
        "s_kwcid",
        "share_id",
        "si",
        "spm",
        "srsltid",
        "taid",
        "trackingid",
        "trk",
        "trkinfo",
        "ttclid",
        "twclid",
        "vero_id",
        "wbraid",
        "wickedid",
        "yclid",
    }
)
# X share links append s= and t= trackers; elsewhere t= or s= can name a topic or a timestamp, so keep them.
_X_STRIP_PARAMS = frozenset({"s", "t"})
# Blogger links append m=0 or m=1 to force a layout skin on *.blogspot.com and *.googleblog.com.
_BLOGGER_SUFFIXES = (".blogspot.com", ".googleblog.com")
_STRIP_PREFIXES = ("utm_", "ref_", "mc_", "hsa_", "gad_", "mtm_", "pk_", "oly_")
_YOUTUBE_HOSTS = frozenset({"youtu.be", "youtube.com", "www.youtube.com", "m.youtube.com"})


class NewsError(ValueError):
    """A news edition cannot be accepted into the immutable startup collection."""


def _parse_public_url(raw_url: str) -> tuple[ParseResult, str, str]:
    cleaned = raw_url.strip()
    if any(ord(char) <= 0x20 or ord(char) == 0x7F for char in cleaned):
        raise NewsError(f"unsupported or invalid URL {raw_url!r}")
    try:
        parsed = urlparse(cleaned)
        port = parsed.port
    except ValueError as error:
        raise NewsError(f"unsupported or invalid URL {raw_url!r}") from error
    if parsed.scheme not in ("http", "https") or not parsed.netloc or not parsed.hostname:
        raise NewsError(f"unsupported or invalid URL {raw_url!r}")
    if "@" in parsed.netloc:
        raise NewsError(f"URL {raw_url!r} carries credentials; share the public link")
    hostname = parsed.hostname.lower().removeprefix("mobile.").rstrip(".")
    if not hostname:
        raise NewsError(f"unsupported or invalid URL {raw_url!r}")
    if hostname in ("twitter.com", "www.twitter.com", "www.x.com"):
        hostname = "x.com"
    elif hostname in ("www.arxiv.org", "export.arxiv.org"):
        hostname = "arxiv.org"
    host = f"[{hostname}]" if ":" in hostname else hostname
    netloc = f"{host}:{port}" if port is not None and port not in (80, 443) else host
    return parsed, hostname, netloc


def _youtube_video_id(hostname: str, path: str, query: str) -> str:
    if hostname == "youtu.be":
        return unquote(path.strip("/").split("/")[0])
    if path.startswith(("/live/", "/shorts/", "/embed/")):
        parts = [part for part in path.split("/") if part]
        return unquote(parts[1]) if len(parts) > 1 else ""
    return dict(parse_qsl(query)).get("v", "")


def canonicalize_url(raw_url: str) -> str:
    """Normalize a URL for duplicate detection: standard hosts, no trackers, no fragment or trailing slash."""
    parsed, hostname, netloc = _parse_public_url(raw_url)
    path = parsed.path
    if hostname in _YOUTUBE_HOSTS and netloc == hostname:
        if video := _youtube_video_id(hostname, path, parsed.query):
            return f"https://www.youtube.com/watch?{urlencode({'v': video})}"
        hostname = "www.youtube.com"
        netloc = hostname
    if (
        hostname == "arxiv.org"
        and netloc == hostname
        and path.startswith(("/pdf/", "/html/"))
        and (paper := path.removeprefix("/pdf/").removeprefix("/html/").removesuffix(".pdf").strip("/"))
    ):
        return f"https://arxiv.org/abs/{paper}"
    strip = _STRIP_PARAMS | _X_STRIP_PARAMS if hostname == "x.com" else _STRIP_PARAMS
    blogger = hostname in ("blogspot.com", "googleblog.com") or hostname.endswith(_BLOGGER_SUFFIXES)
    query = [
        (key, value)
        for key, value in parse_qsl(parsed.query, keep_blank_values=True)
        if key.lower() not in strip
        and not key.lower().startswith(_STRIP_PREFIXES)
        and not (blogger and key.lower() == "m" and value in ("0", "1"))
    ]
    return urlunparse(("https", netloc, path.rstrip("/"), parsed.params, urlencode(query), ""))
