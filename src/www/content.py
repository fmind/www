"""Strict article frontmatter loading and startup collection assembly."""

import re
import tomllib
from collections.abc import Mapping, Sequence
from dataclasses import dataclass
from datetime import date, datetime
from pathlib import Path
from types import MappingProxyType

from www.article_media import (
    FIGURE_SIZES as FIGURE_SIZES,
)
from www.article_media import (
    MEDIA_PREFIX,
    TEMPLATE_IDS,
    card_cover_path,
    cover_path,
    render_markdown,
    resolve_image_size,
    validate_body_media,
)
from www.article_media import (
    ArticleError as ArticleError,
)
from www.article_media import (
    enhance_body_images as enhance_body_images,
)
from www.data import METADATA
from www.models import Article, ArticleSummary, utc_midnight
from www.tags import is_tag, tag_names

_TEMPLATE_IDS = TEMPLATE_IDS
_image_size = resolve_image_size
_render_markdown = render_markdown

WORDS_PER_MINUTE = 200
_SLUG = re.compile(r"^[a-z0-9]+(?:-[a-z0-9]+)*$")
_KNOWN_FRONTMATTER = {
    "title",
    "description",
    "date",
    "updated",
    "slug",
    "tags",
    "draft",
}


@dataclass(frozen=True, slots=True)
class ArticleCollection:
    all: tuple[Article, ...]
    by_slug: Mapping[str, Article]


def split_frontmatter(data: bytes) -> tuple[bytes, bytes]:
    delimiter = b"+++"
    if not data.startswith(delimiter + b"\n"):
        raise ArticleError('frontmatter must start with "+++" on line 1')
    remainder = data[len(delimiter) + 1 :]
    end = remainder.find(b"\n+++\n")
    if end < 0:
        raise ArticleError('frontmatter opened on line 1 has no closing "+++" line')
    header = remainder[:end]
    markdown = remainder[end + len(delimiter) + 2 :].strip()
    if not markdown:
        raise ArticleError("article body is empty")
    return header, markdown


def _unknown_key_line(header: str, key: str) -> int:
    pattern = re.compile(rf"^\s*{re.escape(key)}\s*=", re.MULTILINE)
    match = pattern.search(header)
    return header.count("\n", 0, match.start()) + 2 if match else 1


def _read_frontmatter(header: bytes) -> dict[str, object]:
    try:
        metadata = tomllib.loads(header.decode("utf-8"))
    except (UnicodeDecodeError, tomllib.TOMLDecodeError) as error:
        raise ArticleError(f"frontmatter: {error}") from error
    for key in metadata:
        if key not in _KNOWN_FRONTMATTER:
            line = _unknown_key_line(header.decode(), key)
            raise ArticleError(f"frontmatter: unknown key {key!r} at line {line}")
    return metadata


def _string(metadata: Mapping[str, object], field: str, *, required: bool = False) -> str:
    value = metadata.get(field, "")
    if not isinstance(value, str):
        raise ArticleError(f"{field} must be a string")
    if required and not value:
        raise ArticleError(f"{field} is required")
    return value


def _parse_date(field: str, value: str) -> datetime:
    if re.fullmatch(r"[0-9]{4}-[0-9]{2}-[0-9]{2}", value) is None:
        raise ArticleError(f"{field} {value!r}: expected YYYY-MM-DD")
    try:
        parsed = date.fromisoformat(value)
    except ValueError as error:
        raise ArticleError(f"{field} {value!r}: {error}") from error
    return utc_midnight(parsed)


def _parse_tags(metadata: Mapping[str, object]) -> tuple[str, ...]:
    raw_tags = metadata.get("tags", [])
    if not isinstance(raw_tags, list) or any(not isinstance(tag, str) for tag in raw_tags):
        raise ArticleError("tags must be an array of strings")
    tags = tuple(raw_tags)
    if not tags:
        raise ArticleError("at least one tag is required")
    for index, tag in enumerate(tags):
        if not is_tag(tag):
            raise ArticleError(f"unknown tag {tag!r} (allowed: {', '.join(tag_names())})")
        if tag in tags[:index]:
            raise ArticleError(f"duplicate tag {tag!r}")
    return tags


def _parse_dates(metadata: Mapping[str, object]) -> tuple[datetime, datetime]:
    published = _parse_date("date", _string(metadata, "date", required=True))
    updated_value = _string(metadata, "updated")
    updated = _parse_date("updated", updated_value) if updated_value else published
    if updated < published:
        raise ArticleError("updated date must not precede publish date")
    return published, updated


def parse_article(
    name: str,
    data: bytes,
    static_dir: Path = Path("static"),
    image_sizes: Mapping[str, tuple[int, int]] | None = None,
    static_files: Mapping[str, Path] | None = None,
) -> Article:
    try:
        header, markdown_bytes = split_frontmatter(data)
        metadata = _read_frontmatter(header)
        title = _string(metadata, "title", required=True)
        description = _string(metadata, "description", required=True)
        slug = _string(metadata, "slug", required=True)
        if not _SLUG.fullmatch(slug):
            raise ArticleError(f"invalid slug {slug!r}")
        # Search snippets, feeds, and link previews reuse the description verbatim.
        if description.rstrip().endswith(("…", "...")):
            raise ArticleError("description must end with a complete sentence, not an ellipsis")
        if Path(name).stem != slug:
            raise ArticleError(f"filename must match slug {slug!r}")

        tags = _parse_tags(metadata)
        raw_draft = metadata.get("draft", False)
        if not isinstance(raw_draft, bool):
            raise ArticleError("draft must be a boolean")
        published, updated = _parse_dates(metadata)
        image_path = cover_path(static_dir, slug, static_files)
        card_image_path = card_cover_path(static_dir, slug, static_files)
        markdown = markdown_bytes.decode("utf-8")
        rendered = _render_markdown(markdown)
        validate_body_media(static_dir, rendered.media, static_files)
        # The body shows the cover with reviewed alt text; social cards and
        # JSON-LD reuse it, so one description serves every surface. The title covers a body without it.
        cover_prefix = f"{MEDIA_PREFIX}{slug}/cover."
        cover_alt = next((alt for source, alt in rendered.media if source.startswith(cover_prefix)), "")
        body = enhance_body_images(rendered.html, static_dir, image_sizes, static_files)
        word_count = len(markdown.split())
        reading_minutes = max(1, (word_count + WORDS_PER_MINUTE - 1) // WORDS_PER_MINUTE)
        return Article(
            title=title,
            description=description,
            date=published,
            updated=updated,
            tags=tags,
            slug=slug,
            draft=raw_draft,
            url=f"{METADATA.site_url}/articles/{slug}/",
            image_url=METADATA.site_url + image_path,
            card_image_url=METADATA.site_url + card_image_path,
            image_alt=" ".join(cover_alt.split()) or title,
            reading_minutes=reading_minutes,
            markdown=rendered.markdown,
            search_text=rendered.search_text,
            html=body,
            headings=rendered.headings,
            sections=rendered.sections,
        )
    except ArticleError as error:
        # Every rejection above states only its cause; the file is named once, here.
        raise ArticleError(f'parse "{name}": {error}') from error
    except UnicodeDecodeError as error:
        raise ArticleError(f'parse "{name}": body must be UTF-8: {error}') from error


def load_articles(
    content_dir: Path = Path("content/articles"),
    static_dir: Path = Path("static"),
    image_sizes: Mapping[str, tuple[int, int]] | None = None,
    static_files: Mapping[str, Path] | None = None,
) -> ArticleCollection:
    names = tuple(sorted(content_dir.glob("*.md")))
    if not names:
        raise ArticleError(f'list articles: no files match "{content_dir}/*.md"')
    by_slug: dict[str, Article] = {}
    articles: list[Article] = []
    for path in names:
        # A file name must equal its slug, so two files never share one.
        article = parse_article(path.as_posix(), path.read_bytes(), static_dir, image_sizes, static_files)
        articles.append(article)
        by_slug[article.slug] = article
    articles.sort(key=lambda article: (-article.date.timestamp(), article.slug))
    return ArticleCollection(tuple(articles), MappingProxyType(by_slug))


def visible_articles(articles: Sequence[Article], include_drafts: bool = False) -> tuple[Article, ...]:
    return tuple(article for article in articles if include_drafts or not article.draft)


def article_summaries(articles: Sequence[Article]) -> tuple[ArticleSummary, ...]:
    return tuple(article.summary() for article in articles)
