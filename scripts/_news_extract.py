"""Source-specific HTML, JSON, and Atom extractors for daily news curation."""

import base64
import html
import json
import re
from collections.abc import Callable, Iterator, Sequence
from typing import Any
from urllib.parse import quote, urlparse
from xml.etree import ElementTree

EXCERPT_LIMIT = 1500
AISTUDIO_MANIFEST = "https://www.gstatic.com/aistudio-static/editorial/pages/_manifest.json"
AISTUDIO_PAGES = "https://www.gstatic.com/aistudio-static/editorial/pages"

type Fetch = Callable[[str], tuple[str, str]]

# The lookahead ends the tag name, so custom elements such as <nav-menu> or <main-content> do not match.
_BOILERPLATE = re.compile(r"<(script|style|noscript|nav|header|footer|aside|svg|form)(?=[\s/>])[^<>]*>", re.IGNORECASE)
_SCOPE = re.compile(r"<(article|main)(?=[\s/>])[^<>]*>", re.IGNORECASE)
_TITLE = re.compile(r"<(title)(?=[\s>])[^<>]*>", re.IGNORECASE)
_PARAGRAPH = re.compile(r"<(p)(?=[\s>])[^<>]*>", re.IGNORECASE)
_EDITORIAL_KEYS = frozenset({"headline", "subhead", "body", "text", "description"})


def normalized_host(url: str) -> str:
    """Return a lowercase hostname without trailing FQDN dot or port."""
    return (urlparse(url).hostname or "").rstrip(".").lower()


def _json_object(body: str) -> dict[str, Any]:
    """Parse an API body that must be a JSON object, so a list or null fails as a fetch error."""
    data = json.loads(body)
    if not isinstance(data, dict):
        raise ValueError(f"expected a JSON object, got {type(data).__name__}")
    return data


def _clean(value: str) -> str:
    return re.sub(r"\s+", " ", html.unescape(value)).strip()


def first_match(patterns: Sequence[str], text: str) -> str:
    for pattern in patterns:
        if match := re.search(pattern, text, re.IGNORECASE | re.DOTALL):
            value = _clean(next((group for group in match.groups() if group), ""))
            if value:
                return value
    return ""


def meta_patterns(name: str) -> tuple[str, str]:
    attribute = "property" if name.startswith("og:") else "name"
    escaped = re.escape(name)
    return (
        rf"<meta\b[^>]{'{0,2048}'}?{attribute}=[\"']{escaped}[\"'][^>]{'{0,2048}'}?content=(?:\"([^\"]+)\"|'([^']+)')",
        rf"<meta\b[^>]{'{0,2048}'}?content=(?:\"([^\"]+)\"|'([^']+)')[^>]{'{0,2048}'}?{attribute}=[\"']{escaped}[\"']",
    )


def _minutes(seconds: int) -> str:
    minutes = max(1, round(seconds / 60))
    hours, rest = divmod(minutes, 60)
    if not hours:
        return f"{minutes}m"
    return f"{hours}h {rest}m" if rest else f"{hours}h"


def _youtube(url: str, fetch: Fetch) -> dict[str, str]:
    _, oembed = fetch(f"https://www.youtube.com/oembed?url={quote(url, safe='')}&format=json")
    data = _json_object(oembed)
    facts = {"title": _clean(data.get("title", ""))}
    try:
        _, page = fetch(url)
        if seconds := re.search(r'"lengthSeconds":"(\d+)"', page):
            facts["duration"] = _minutes(int(seconds[1]))
        if short := re.search(r'"shortDescription":"((?:[^"\\]|\\.)*)"', page):
            text = _clean(json.loads(f'"{short[1]}"'))
            facts["description"] = text[:600]
            facts["excerpt"] = text[:EXCERPT_LIMIT]
    except (OSError, ValueError) as error:
        facts["error"] = f"watch page: {type(error).__name__}: {error}"
    return facts


def _x(url: str, fetch: Fetch) -> dict[str, str]:
    _, oembed = fetch(f"https://publish.twitter.com/oembed?url={quote(url, safe='')}")
    data = _json_object(oembed)
    author = _clean(data.get("author_name", ""))
    text = _clean(re.sub(r"<[^<>]+>", " ", data.get("html", "")))
    return {"title": f"{author} on X" if author else "X post", "description": text[:600], "excerpt": text}


def _github(url: str, fetch: Fetch) -> dict[str, str]:
    parts = [part for part in urlparse(url).path.split("/") if part]
    if len(parts) != 2:
        return _page(url, fetch)
    owner, repo = parts[0], parts[1]
    try:
        _, body = fetch(f"https://api.github.com/repos/{quote(owner)}/{quote(repo)}")
    except OSError:
        # Also the answer for site pages shaped like a repository, such as /blog/x or /topics/x: the API has no such repo.
        return _page(url, fetch)
    data = _json_object(body)
    description = _clean(data.get("description") or "")
    result = {"title": _clean(data.get("full_name") or "") or f"{owner}/{repo}", "description": description}
    try:
        # The API finds the README whatever its name or format (README.md, readme.rst, docs/README.md).
        _, body = fetch(f"https://api.github.com/repos/{quote(owner)}/{quote(repo)}/readme")
        readme = base64.b64decode(json.loads(body)["content"]).decode("utf-8", errors="replace")
    except (OSError, ValueError, KeyError, TypeError) as error:
        result["error"] = f"README: {type(error).__name__}: {error}"
        readme = ""
    readme = re.sub(r"```.*?```", " ", readme, flags=re.DOTALL)
    readme = re.sub(r"!\[[^\]]*\]\([^)]*\)", " ", readme)
    readme = re.sub(r"\[([^\]]+)\]\([^)]*\)", r"\1", readme)
    readme_text = _clean(re.sub(r"<[^<>]+>", " ", readme))
    if not description and not readme_text:
        return result
    facts = [
        f"License: {spdx}."
        for spdx in [(data.get("license") or {}).get("spdx_id")]
        if spdx not in (None, "NOASSERTION")
    ]
    if topics := data.get("topics"):
        facts.append(f"Topics: {', '.join(topics[:8])}.")
    if readme_text:
        facts.append(readme_text)
    return result | {"excerpt": _clean(" ".join(facts))}


def _arxiv(url: str, fetch: Fetch) -> dict[str, str]:
    paper = urlparse(url).path.split("/abs/")[-1].strip("/")
    _, body = fetch(f"https://export.arxiv.org/api/query?id_list={quote(paper)}")
    folded = body.lower()
    if "<!doctype" in folded or "<!entity" in folded:
        raise ValueError("arXiv response contains disallowed XML declarations")
    namespace = {"a": "http://www.w3.org/2005/Atom"}
    entry = ElementTree.fromstring(body).find("a:entry", namespace)  # noqa: S314 - DTD/ENTITY rejected above
    if entry is None:
        return {}
    summary = _clean(entry.findtext("a:summary", default="", namespaces=namespace))
    return {
        "title": _clean(entry.findtext("a:title", default="", namespaces=namespace)),
        "description": summary[:600],
        "excerpt": summary,
    }


def _blocks(text: str, opener: re.Pattern[str]) -> Iterator[tuple[re.Match[str], re.Match[str]]]:
    """Yield non-overlapping (opener, first closer) pairs, as `<(tag)...>.*?</\\1>` would, in linear time.

    That regex rescans to the end for every unclosed opener, which is quadratic. Here an opener without a closer
    marks its tag as unclosed, so each tag's closer searches cover disjoint spans of the page.
    """
    position, unclosed = 0, set[str]()
    for start in opener.finditer(text):
        tag = start[1].lower()
        if start.start() < position or tag in unclosed:
            continue
        if (end := re.compile(rf"</{tag}\s*>", re.IGNORECASE).search(text, start.end())) is None:
            unclosed.add(tag)
            continue
        position = end.end()
        yield start, end


def _page(url: str, fetch: Fetch) -> dict[str, str]:
    final_url, page = fetch(url)
    title = first_match(meta_patterns("og:title"), page) or next(
        (cleaned for start, end in _blocks(page, _TITLE) if (cleaned := _clean(page[start.end() : end.start()]))),
        "",
    )
    description = first_match((*meta_patterns("og:description"), *meta_patterns("description")), page)
    parts, position = [], 0
    for start, end in _blocks(page, _BOILERPLATE):
        parts += (page[position : start.start()], " ")
        position = end.end()
    body = "".join((*parts, page[position:]))
    scope = next((body[start.end() : end.start()] for start, end in _blocks(body, _SCOPE)), body)
    paragraphs = " ".join(scope[start.end() : end.start()] for start, end in _blocks(scope, _PARAGRAPH))
    text = _clean(re.sub(r"<[^<>]+>", " ", paragraphs or scope))
    words = len(text.split())
    facts = {"title": title, "description": description, "excerpt": text}
    if final_url and final_url != url:
        facts["final_url"] = final_url
    if words >= 80:
        facts["duration"] = f"{max(1, round(words / 220))}m read"
    return facts


def _collect_editorial_text(node: object, pieces: list[str]) -> None:
    if isinstance(node, dict):
        for key, value in node.items():
            if key in _EDITORIAL_KEYS and isinstance(value, str):
                cleaned = _clean(re.sub(r"<[^<>]+>", " ", value))
                if cleaned:
                    pieces.append(cleaned)
            else:
                _collect_editorial_text(value, pieces)
    elif isinstance(node, list):
        for item in node:
            _collect_editorial_text(item, pieces)


def _aistudio(url: str, fetch: Fetch) -> dict[str, str]:
    path = urlparse(url).path.strip("/")
    if path.startswith("docs"):
        stem = path.removesuffix(".md")
        _, text = fetch(f"https://aistudio.google.com/{stem}.md")
        match = re.search(r"^#[ \t]+([^\n]+?)(?:[ \t]+\{%[^\n]*)?$", text, re.MULTILINE)
        title = _clean(match[1]) if match else ""
        body = _clean(re.sub(r"<[^<>]+>|\{%.*?%\}", " ", text))
        return {"title": title, "description": body[:600], "excerpt": body}
    if not path.startswith("learn/"):
        return _page(url, fetch)
    slug = path.removeprefix("learn/").strip("/")
    _, raw_manifest = fetch(AISTUDIO_MANIFEST)
    pages = _json_object(raw_manifest).get("pages")
    if not isinstance(pages, dict) or not isinstance(meta := pages.get(slug), dict):
        return {}
    facts = {"title": _clean(meta.get("title") or ""), "description": _clean(meta.get("description") or "")}
    if content_id := meta.get("contentId"):
        try:
            _, raw_page = fetch(f"{AISTUDIO_PAGES}/{quote(str(content_id))}.json")
            editorial_page = _json_object(raw_page)
            pieces: list[str] = []
            _collect_editorial_text(editorial_page, pieces)
            facts["excerpt"] = _clean(" ".join(pieces))
        except (OSError, ValueError) as error:
            facts["error"] = f"editorial page: {type(error).__name__}: {error}"
    return facts


def extract_source_facts(url: str, fetch: Fetch) -> dict[str, str]:
    """Collect the title, description, text excerpt, and duration that ground an edition line."""
    host = normalized_host(url)
    reader = _page
    if host == "www.youtube.com":
        reader = _youtube
    elif host == "x.com":
        reader = _x
    elif host == "github.com":
        reader = _github
    elif host == "arxiv.org" and "/abs/" in url:
        reader = _arxiv
    elif host == "aistudio.google.com":
        reader = _aistudio
    result = {"url": url, "title": "", "description": "", "excerpt": "", "duration": ""}
    try:
        result.update(reader(url, fetch))
    except (OSError, ValueError, ElementTree.ParseError) as error:
        result["error"] = f"{type(error).__name__}: {error}"
    except (TypeError, AttributeError, KeyError) as error:
        # An API field of another type, such as a numeric description, fails this link only, not the batch.
        result["error"] = f"{type(error).__name__}: {url} returned a field of an unexpected type: {error}"
    result["excerpt"] = result["excerpt"][:EXCERPT_LIMIT]
    has_facts = bool(result["title"] and (result["description"] or result["excerpt"]))
    return {"status": "ok" if has_facts else "fetch_error", **result}
