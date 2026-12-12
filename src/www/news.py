"""Daily news editions: strict parsing, URL canonicalization, and the news feed and Markdown exports."""

import html
import json
import re
import tomllib
from collections import Counter
from collections.abc import Sequence
from dataclasses import dataclass, field
from datetime import UTC, date, datetime, timedelta
from pathlib import Path
from typing import Literal
from urllib.parse import urlparse

from pydantic import TypeAdapter

from www.data import METADATA
from www.models import NEWS_FEED_PATH, utc_midnight, utc_stamp
from www.news_urls import NewsError as NewsError
from www.news_urls import canonicalize_url as canonicalize_url
from www.publications import atom_feed_root, xml_document, xml_sub
from www.search import tokenize

FEED_EDITION_LIMIT = 30
# /news/ shows the latest edition in full, the rest of its week as preview cards, and older editions one per line.
RECENT_DAYS = 7
NEWS_TOPICS = "AI agents, Python, security, Google Cloud, and engineering"

# An edition is Markdown: one list line per link, "- [Title](https://...): One-sentence description",
# ordered from most to least interesting.
# A corrected or extended edition starts with front matter: +++, updated = "YYYY-MM-DD" or a UTC
# "YYYY-MM-DDTHH:MM:SSZ" timestamp (scripts.news stamps links added later the same day), +++.
DESCRIPTION_WORD_LIMIT = 30
TITLE_CHAR_LIMIT = 200
_LINE = re.compile(r"^- \[(?P<title>[^\[\]]+)\]\((?P<url>https://\S+?)\): (?P<description>\S.*)$")
# Descriptions are plain prose: the .md export serves them raw, so no Markdown links, autolinks, or HTML.
_DESCRIPTION_MARKUP = re.compile(r"[\[\]<]|://")
# A daily edition is YYYY-MM-DD; a special edition appends a topic, such as 2026-04-23-google-next.
_UPDATED = re.compile(r"\d{4}-\d{2}-\d{2}(?:T\d{2}:\d{2}:\d{2}Z)?")
_SLUG = re.compile(r"^(?P<date>\d{4}-\d{2}-\d{2})(?:-(?P<topic>[a-z0-9]+(?:-[a-z0-9]+)*))?$")

type NewsMedium = Literal["article", "video", "code", "paper", "discussion"]
type NewsCategory = Literal["agents", "security", "models", "cloud", "python", "engineering"]

NEWS_MEDIA: tuple[NewsMedium, ...] = ("article", "video", "code", "paper", "discussion")
NEWS_CATEGORIES: tuple[NewsCategory, ...] = ("agents", "security", "models", "cloud", "python", "engineering")

_VIDEO_HOSTS = frozenset({"youtube.com", "youtu.be", "vimeo.com", "twitch.tv"})
_PAPER_HOSTS = frozenset(
    {
        "arxiv.org",
        "openreview.net",
        "aclanthology.org",
        "dl.acm.org",
        "ieeexplore.ieee.org",
        "biorxiv.org",
        "medrxiv.org",
        "papers.ssrn.com",
        "zenodo.org",
    }
)
_DISCUSSION_HOSTS = frozenset(
    {
        "x.com",
        "twitter.com",
        "reddit.com",
        "news.ycombinator.com",
        "lobste.rs",
        "bsky.app",
        "linkedin.com",
        "threads.net",
    }
)
_CODE_HOSTS = frozenset(
    {"github.com", "gitlab.com", "codeberg.org", "pypi.org", "npmjs.com", "crates.io", "huggingface.co"}
)

_CATEGORY_RULES: tuple[tuple[NewsCategory, re.Pattern[str]], ...] = (
    (
        "agents",
        re.compile(
            r"\b(?:agents?|agentic|mcp|model context protocol|a2a|subagents?|antigravity|claude code|codex|copilot|"
            r"langgraph|pydantic[- ]?ai|adk|tool[- ]?use|agent skills?|openclaw|cowork|cursor|windsurf|"
            r"multi[- ]?agent|agent harness(?:es)?)\b",
            re.IGNORECASE,
        ),
    ),
    (
        "security",
        re.compile(
            r"\b(?:security|secure|securing|vulnerabilit(?:y|ies)|cve-\d+|exploits?|red[- ]?team(?:ing)?|"
            r"prompt injection|sandbox(?:es|ing)?|iam|zero[- ]?day|supply[- ]?chain|breach(?:es)?|malware|"
            r"phishing|ransomware|encrypt(?:ion|ed)?|tls|https|mta-sts|certificate(?:s)?|post[- ]?quantum|"
            r"cryptograph(?:y|ic)|auth(?:entication|orization)?|oauth|rbac|owasp|cisa|cyber(?:security|attack|actors?)?|"
            r"threat(?:s)?|jailbreak(?:s|ing)?|guardrails?|backdoor|credential(?:s)?|secret scanning|gdpr|"
            r"ai act|firewall|siem|soc\b|offensive security|wiz\.io|bleepingcomputer|crowdstrike|ic3\.gov|"
            r"incident response|exfiltrat(?:e|ion))\b",
            re.IGNORECASE,
        ),
    ),
    (
        "models",
        re.compile(
            r"\b(?:llms?|language models?|foundation models?|frontier models?|reasoning models?|world models?|"
            r"open[- ]?weights?|gemini|claude|gpt-?\d|chatgpt|qwen\d*|llama\d*|gemma\d*|mistral|deepseek|kimi|"
            r"glm-?\d|minimax|amazon ergo|muse\b|multimodal|benchmarks?|inference|quantiz(?:ation|ed)|"
            r"fine-?tun(?:e|ing)|rlhf|vllm|tokens?|context window|diffusion|embeddings?|transformers?|"
            r"gpu|gpus|tpu|tpus|nvidia|cuda)\b",
            re.IGNORECASE,
        ),
    ),
    (
        "cloud",
        re.compile(
            r"\b(?:google cloud|gcp|cloud run|gke|bigquery|vertex ai|aws|bedrock|azure|cloudflare|kubernetes|k8s|"
            r"docker|containers?|terraform|opentofu|databricks|snowflake|serverless|google workspace|"
            r"compute engine|data centers?|datacenters?|finops|cloud infrastructure|hyperscalers?|cloud\.google\.com)\b",
            re.IGNORECASE,
        ),
    ),
    (
        "python",
        re.compile(
            r"\b(?:python|pypi|ruff|pydantic|fastapi|litestar|pytorch|polars|duckdb|pytest|pep ?\d+|django|uv\b)\b",
            re.IGNORECASE,
        ),
    ),
    (
        "engineering",
        re.compile(
            r"\b(?:devops|ci/cd|github|git\b|cli\b|terminal|rust\b|golang|typescript|postgres(?:ql)?|sqlite|linux|"
            r"playwright|browser|css\b|html\b|sdks?|open[- ]?source|architecture|observability|telemetry|"
            r"databases?|sql\b|compilers?|ide\b|software engineering|coding|developers?|outage)\b",
            re.IGNORECASE,
        ),
    ),
)


def classify_medium(url: str) -> NewsMedium:
    """Derive a deterministic source medium from the URL host and path without network I/O."""
    parsed = urlparse(url)
    host = (parsed.hostname or "").rstrip(".").lower().removeprefix("www.")
    path = parsed.path.lower()
    if host in _VIDEO_HOSTS or host.endswith(".youtube.com"):
        return "video"
    if host in _PAPER_HOSTS or (host == "huggingface.co" and path.startswith("/papers/")) or path.endswith(".pdf"):
        return "paper"
    if host in _DISCUSSION_HOSTS or host.endswith(".reddit.com") or (host == "github.com" and "/discussions/" in path):
        return "discussion"
    if host == "huggingface.co" and path.startswith("/blog"):
        return "article"
    if host in _CODE_HOSTS:
        return "code"
    return "article"


def classify_categories(title: str, description: str, domain: str) -> tuple[NewsCategory, ...]:
    """Derive deterministic lowercase topic slugs from the item's title, summary, and domain."""
    haystack = f"{title} {description} {domain}"
    return tuple(category for category, pattern in _CATEGORY_RULES if pattern.search(haystack))


@dataclass(frozen=True, slots=True, kw_only=True)
class NewsItemSummary:
    title: str
    url: str
    domain: str
    description: str
    medium: NewsMedium
    categories: tuple[NewsCategory, ...]


@dataclass(frozen=True, slots=True, kw_only=True)
class NewsEditionSummary:
    slug: str
    date: date
    updated: datetime
    title: str
    topic: str
    description: str
    url: str
    markdown_url: str
    items: tuple[NewsItemSummary, ...]


@dataclass(frozen=True, slots=True, kw_only=True)
class NewsArchive:
    title: str
    description: str
    url: str
    feed_url: str
    updated: datetime
    editions: tuple[NewsEditionSummary, ...]


_NEWS_ARCHIVE_ADAPTER = TypeAdapter(NewsArchive)


@dataclass(frozen=True, slots=True)
class NewsItem:
    title: str
    url: str
    description: str
    domain: str = field(init=False)
    medium: NewsMedium = field(init=False)
    categories: tuple[NewsCategory, ...] = field(init=False)

    def __post_init__(self) -> None:
        domain = urlparse(self.url).netloc.removeprefix("www.")
        object.__setattr__(self, "domain", domain)
        object.__setattr__(self, "medium", classify_medium(self.url))
        object.__setattr__(self, "categories", classify_categories(self.title, self.description, domain))

    def summary(self) -> NewsItemSummary:
        return NewsItemSummary(
            title=self.title,
            url=self.url,
            domain=self.domain,
            description=self.description,
            medium=self.medium,
            categories=self.categories,
        )


@dataclass(frozen=True, slots=True)
class NewsEdition:
    slug: str
    date: date
    topic: str
    items: tuple[NewsItem, ...]
    source: str
    updated: datetime
    # Search term counts for the edition header, then for each item: tokenized once at load, not on every query.
    search_terms: tuple[Counter[str], tuple[Counter[str], ...]] = field(init=False, repr=False, compare=False)

    def __post_init__(self) -> None:
        header = Counter(tokenize(f"{self.slug} {self.title} {self.topic}"))
        items: list[Counter[str]] = []
        for item in self.items:
            terms: Counter[str] = Counter()
            for text, boost in (
                (item.title, 3),
                (item.domain, 3),
                (item.description, 2),
                (" ".join(item.categories), 2),
                (item.medium, 1),
                (item.url, 1),
            ):
                terms.update({term: count * boost for term, count in Counter(tokenize(text)).items()})
            items.append(terms)
        object.__setattr__(self, "search_terms", (header, tuple(items)))

    @property
    def categories(self) -> tuple[NewsCategory, ...]:
        present = {category for item in self.items for category in item.categories}
        return tuple(category for category in NEWS_CATEGORIES if category in present)

    @property
    def url(self) -> str:
        return f"{METADATA.site_url}/news/{self.slug}/"

    @property
    def path(self) -> str:
        return f"/news/{self.slug}/"

    def markdown_path(self) -> str:
        return f"/news/{self.slug}.md"

    def markdown_url(self) -> str:
        return f"{METADATA.site_url}{self.markdown_path()}"

    def date_label(self) -> str:
        return f"{self.date:%B} {self.date.day}, {self.date.year}"

    @property
    def title(self) -> str:
        return f"{self.topic}: {self.date_label()}" if self.topic else self.date_label()

    @property
    def description(self) -> str:
        count = len(self.items)
        noun = "link" if count == 1 else "links"
        return f"{count} curated {noun} on {NEWS_TOPICS}, selected by {METADATA.name}."

    def published(self) -> datetime:
        return utc_midnight(self.date)

    def modified(self) -> datetime:
        return self.updated

    def summary(self, items: Sequence[NewsItem] | None = None) -> NewsEditionSummary:
        selected = self.items if items is None else items
        return NewsEditionSummary(
            slug=self.slug,
            date=self.date,
            updated=self.updated,
            title=self.title,
            topic=self.topic,
            description=self.description,
            url=self.url,
            markdown_url=self.markdown_url(),
            items=tuple(item.summary() for item in selected),
        )


def _split_front_matter(slug: str, text: str, edition_date: date) -> tuple[datetime, str, int]:
    """Return the update time (the edition date when absent), the Markdown body, and the body's first line."""
    published = utc_midnight(edition_date)
    if not text.startswith("+++\n"):
        return published, text, 1
    end = text.find("\n+++\n", 3)
    if end < 0:
        raise NewsError(f"{slug}: front matter opened on line 1 has no closing '+++' line")
    header = text[4:end]
    usage = 'front matter holds only updated = "YYYY-MM-DD" or "YYYY-MM-DDTHH:MM:SSZ"'
    try:
        metadata = tomllib.loads(header)
    except tomllib.TOMLDecodeError as error:
        raise NewsError(f"{slug}: {usage}: {error}") from error
    value = metadata.get("updated")
    if set(metadata) != {"updated"} or not isinstance(value, str) or not _UPDATED.fullmatch(value):
        raise NewsError(f"{slug}: {usage}")
    try:
        updated = datetime.fromisoformat(value if "T" in value else f"{value}T00:00:00Z")
    except ValueError as error:
        raise NewsError(f"{slug}: updated {value!r} is not a calendar date") from error
    if updated < published:
        raise NewsError(f"{slug}: updated {value} precedes the edition date")
    return updated, text[end + 5 :], header.count("\n") + 4


def parse_edition(slug: str, text: str) -> NewsEdition:
    """Parse one edition file: optional front matter and one link per nonblank line."""
    match = _SLUG.fullmatch(slug)
    if match is None:
        raise NewsError(f"{slug}: file name must be YYYY-MM-DD or YYYY-MM-DD-topic")
    try:
        edition_date = date.fromisoformat(match["date"])
    except ValueError as error:
        raise NewsError(f"{slug}: {match['date']} is not a calendar date") from error
    updated, body, first_line = _split_front_matter(slug, text, edition_date)
    items: list[NewsItem] = []
    for number, raw_line in enumerate(body.splitlines(), first_line):
        stripped = raw_line.strip()
        if not stripped:
            continue
        entry = _LINE.fullmatch(stripped)
        if entry is None:
            raise NewsError(f"{slug}:{number}: expected '- [Title](https://...): Description'")
        title = entry["title"].strip()
        if not title or len(title) > TITLE_CHAR_LIMIT:
            raise NewsError(f"{slug}:{number}: title must be non-empty and at most {TITLE_CHAR_LIMIT} characters")
        description = entry["description"].strip()
        if _DESCRIPTION_MARKUP.search(description):
            raise NewsError(f"{slug}:{number}: description must be plain text, without links, brackets, or HTML")
        if (words := len(description.split())) > DESCRIPTION_WORD_LIMIT:
            raise NewsError(f"{slug}:{number}: description has {words} words; keep it to {DESCRIPTION_WORD_LIMIT}")
        items.append(NewsItem(title, entry["url"], description))
    if not items:
        raise NewsError(f"{slug}: edition has no links")
    topic = (match["topic"] or "").replace("-", " ").title()
    return NewsEdition(
        slug=slug,
        date=edition_date,
        topic=topic,
        items=tuple(items),
        source=body,
        updated=updated,
    )


def load_news(directory: Path = Path("content/news")) -> tuple[NewsEdition, ...]:
    """Load every edition, newest first, and reject a link already published in another edition."""
    try:
        paths = sorted(directory.iterdir())
    except OSError as error:
        raise NewsError(f"{directory}: cannot list editions") from error
    editions = []
    for path in paths:
        if path.suffix != ".md":
            raise NewsError(f"{path}: an edition must be a YYYY-MM-DD.md Markdown file")
        try:
            text = path.read_text(encoding="utf-8")
        except (OSError, UnicodeDecodeError) as error:
            raise NewsError(f"{path}: cannot read edition") from error
        editions.append(parse_edition(path.stem, text))
    seen: dict[str, str] = {}
    for edition in editions:
        for number, item in enumerate(edition.items, 1):
            canonical = canonicalize_url(item.url)
            location = f"{edition.slug}:{number}"
            if canonical in seen:
                raise NewsError(f"{location}: duplicate link {canonical} (already in {seen[canonical]})")
            seen[canonical] = location
    return tuple(sorted(editions, key=lambda edition: (edition.date, edition.slug), reverse=True))


def adjacent_editions(editions: Sequence[NewsEdition]) -> dict[str, tuple[NewsEdition | None, NewsEdition | None]]:
    """Map each slug to its (older, newer) neighbours in a newest-first sequence."""
    return {
        edition.slug: (
            editions[index + 1] if index + 1 < len(editions) else None,
            editions[index - 1] if index > 0 else None,
        )
        for index, edition in enumerate(editions)
    }


@dataclass(frozen=True, slots=True)
class NewsIndex:
    latest: NewsEdition | None
    recent: tuple[NewsEdition, ...]
    archive: tuple[tuple[str, tuple[NewsEdition, ...]], ...]


def split_news_index(editions: Sequence[NewsEdition]) -> NewsIndex:
    """Split newest-first editions by the latest edition's date, so the page never depends on the clock."""
    if not editions:
        return NewsIndex(None, (), ())
    latest, *rest = editions
    start = latest.date - timedelta(days=RECENT_DAYS - 1)
    recent = tuple(edition for edition in rest if edition.date >= start)
    months: dict[str, list[NewsEdition]] = {}
    for edition in rest[len(recent) :]:
        months.setdefault(f"{edition.date:%B %Y}", []).append(edition)
    return NewsIndex(latest, recent, tuple((month, tuple(group)) for month, group in months.items()))


def _updated_label(value: datetime) -> str:
    """A date for a day-level correction, or the full UTC time for links added later that day."""
    return value.date().isoformat() if value.time() == datetime.min.time() else utc_stamp(value)


def render_news_markdown(edition: NewsEdition) -> str:
    lines = [
        f"# News: {edition.title}",
        "",
        f"> {edition.description}",
        "",
        f"- Author: [{METADATA.name} ({METADATA.alternate_name})]({METADATA.site_url}/)",
        f"- Published: {edition.date.isoformat()}",
        *([f"- Updated: {_updated_label(edition.updated)}"] if edition.updated != edition.published() else []),
        f"- URL: {edition.url}",
        "",
    ]
    return "\n".join(lines) + "\n" + edition.source.strip() + "\n"


def render_news_index_markdown(editions: Sequence[NewsEdition]) -> str:
    lines = [
        f"# News — {METADATA.name} ({METADATA.alternate_name})",
        "",
        f"> Daily curated links on {NEWS_TOPICS}, with one sentence on what changed.",
        "",
        f"- Author: [{METADATA.name} ({METADATA.alternate_name})]({METADATA.site_url}/)",
        f"- Feed: {METADATA.site_url}{NEWS_FEED_PATH}",
        f"- JSON API: {METADATA.site_url}/api/news",
        f"- URL: {METADATA.site_url}/news/",
    ]
    # Like the feed, carry the latest editions in full; the archive grows daily, so older ones are one link each.
    for edition in editions[:FEED_EDITION_LIMIT]:
        lines.extend(
            (
                "",
                f"## [{edition.title}]({edition.url}) ([Markdown]({edition.markdown_url()}))",
                "",
                edition.source.strip(),
            )
        )
    if older := editions[FEED_EDITION_LIMIT:]:
        lines.extend(("", "## Older editions", ""))
        lines.extend(f"- [{edition.title}]({edition.url}) ([Markdown]({edition.markdown_url()}))" for edition in older)
    return "\n".join(lines) + "\n"


def news_archive_snapshot(editions: Sequence[NewsEdition]) -> NewsArchive:
    return NewsArchive(
        title="Fmind news",
        description=f"Daily curated links on {NEWS_TOPICS}, selected by {METADATA.name}.",
        url=f"{METADATA.site_url}/news/",
        feed_url=f"{METADATA.site_url}{NEWS_FEED_PATH}",
        updated=max((edition.modified() for edition in editions), default=datetime(1970, 1, 1, tzinfo=UTC)),
        editions=tuple(edition.summary() for edition in editions),
    )


def render_news_json(editions: Sequence[NewsEdition]) -> bytes:
    """Render the canonical machine-readable news archive with a final newline."""
    return _NEWS_ARCHIVE_ADAPTER.dump_json(news_archive_snapshot(editions), indent=2) + b"\n"


def render_news_schema() -> bytes:
    """Describe the serialized news archive fields using the same model as the API."""
    schema = {
        "$schema": "https://json-schema.org/draft/2020-12/schema",
        "$id": f"{METADATA.site_url}/api/news/schema.json",
        **_NEWS_ARCHIVE_ADAPTER.json_schema(mode="serialization"),
    }
    return (json.dumps(schema, ensure_ascii=False, indent=2) + "\n").encode()


def _matches_filters(
    item: NewsItem,
    *,
    category: NewsCategory | None = None,
    medium: NewsMedium | None = None,
) -> bool:
    return (category is None or category in item.categories) and (medium is None or item.medium == medium)


def _filter_news_page(
    editions: Sequence[NewsEdition],
    *,
    category: NewsCategory | None = None,
    medium: NewsMedium | None = None,
    offset: int = 0,
    limit: int | None = None,
) -> tuple[tuple[NewsEditionSummary, ...], int]:
    matched = [
        edition.summary(items)
        for edition in editions
        if (items := tuple(item for item in edition.items if _matches_filters(item, category=category, medium=medium)))
    ]
    window = matched[offset:] if limit is None else matched[offset : offset + limit]
    return tuple(window), len(matched)


def search_news_page(
    editions: Sequence[NewsEdition],
    query: str | None,
    *,
    category: NewsCategory | None = None,
    medium: NewsMedium | None = None,
    offset: int = 0,
    limit: int | None = None,
) -> tuple[tuple[NewsEditionSummary, ...], int]:
    """Search or filter editions by relevance, category, and medium for the requested page."""
    if query is None:
        return _filter_news_page(editions, category=category, medium=medium, offset=offset, limit=limit)
    terms = tuple(dict.fromkeys(tokenize(query)))
    if not terms or not editions:
        return (), 0

    filtered = category is not None or medium is not None
    hits: list[tuple[int, int, NewsEdition, tuple[NewsItem, ...] | None]] = []
    for position, edition in enumerate(editions):
        edition_terms, item_terms = edition.search_terms
        candidates = [
            (item, counts)
            for item, counts in zip(edition.items, item_terms, strict=True)
            if _matches_filters(item, category=category, medium=medium)
        ]
        if not candidates:
            continue
        header_matches = all(term in edition_terms for term in terms)
        matched_items: list[NewsItem] = []
        edition_score = sum(edition_terms[term] * 3 for term in terms) if header_matches else 0
        for item, counts in candidates:
            # An item matches when the edition header and its own text cover every term between them.
            if all(term in edition_terms or term in counts for term in terms):
                matched_items.append(item)
                edition_score += sum(counts[term] for term in terms)
        if header_matches:
            selected = tuple(item for item, _ in candidates) if filtered else None
            hits.append((edition_score, position, edition, selected))
        elif matched_items:
            hits.append((edition_score, position, edition, tuple(matched_items)))
    hits.sort(key=lambda hit: (-hit[0], hit[1]))
    window = hits[offset:] if limit is None else hits[offset : offset + limit]
    return tuple(edition.summary(items) for _, _, edition, items in window), len(hits)


def search_news_editions(
    editions: Sequence[NewsEdition],
    query: str | None = None,
    *,
    category: NewsCategory | None = None,
    medium: NewsMedium | None = None,
) -> tuple[NewsEditionSummary, ...]:
    """Search editions by relevance across headers, link metadata, categories, and medium."""
    results, _ = search_news_page(editions, query, category=category, medium=medium)
    return results


def _edition_html(edition: NewsEdition) -> str:
    entries: list[str] = []
    for item in edition.items:
        attrs = f' data-medium="{item.medium}"'
        if item.categories:
            attrs += f' data-categories="{",".join(item.categories)}"'
        entries.append(
            f'<li{attrs}><a href="{html.escape(item.url)}">{html.escape(item.title)}</a>: '
            f"{html.escape(item.description)}</li>"
        )
    return f"<ul>{''.join(entries)}</ul>"


def render_news_feed(editions: Sequence[NewsEdition]) -> str:
    """One Atom entry per edition, so a busy day never floods a reader with separate link entries."""
    entries = editions[:FEED_EDITION_LIMIT]
    # A correction moves an entry's `updated`, so feed readers fetch it again.
    latest = max((edition.modified() for edition in entries), default=datetime(1970, 1, 1, tzinfo=UTC))
    feed = atom_feed_root(
        "Fmind news",
        "/news/",
        NEWS_FEED_PATH,
        latest,
        subtitle=f"Daily curated links on {NEWS_TOPICS}.",
    )
    for edition in entries:
        entry = xml_sub(feed, "entry")
        xml_sub(entry, "title", f"News: {edition.title}")
        xml_sub(entry, "id", edition.url)
        xml_sub(entry, "published", utc_stamp(edition.published()))
        xml_sub(entry, "updated", utc_stamp(edition.modified()))
        xml_sub(entry, "link", href=edition.url, rel="alternate", type="text/html")
        for category in edition.categories:
            xml_sub(entry, "category", term=category)
        xml_sub(entry, "content", _edition_html(edition), type="html")
        xml_sub(entry, "summary", edition.description, type="text")
    return xml_document(feed)
