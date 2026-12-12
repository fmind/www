"""Prepare pasted links for a news edition, or draft and publish one from Chat without an agent touching Git.

Usage:
    uv run --locked python -m scripts.news prepare URL...
    uv run --locked python -m scripts.news draft URL... [--feedback TEXT] [--date YYYY-MM-DD]
    uv run --locked python -m scripts.news publish DRAFT_ID

`prepare` prints one JSON object per URL. `status` is `ok`, `duplicate` (already in an edition, named by
`edition`), `invalid`, or `fetch_error` (the source gave no title, description, or text, so an agent
must find the primary source before describing it). An `ok` result may still carry an `error` when one
of several reads failed. Descriptions are written only from these facts.

`draft` prepares the links against origin/main, asks a tool-less agy run to write and order the lines,
validates the whole archive with the edition, saves it under tmp/news-drafts/, and prints a preview with
its draft ID. `publish` commits exactly that edition file on top of origin/main and pushes it, refusing
when the edition changed on main since the draft. Neither touches the working tree or the local branch.
"""

import argparse
import contextlib
import hashlib
import io
import json
import os
import re
import subprocess
import sys
import tarfile
import tempfile
import time
from collections.abc import Mapping, Sequence
from datetime import UTC, date, datetime, timedelta
from pathlib import Path
from zoneinfo import ZoneInfo

from scripts._news_writer import (
    SKILL,
    WRITER_ATTEMPTS,
    Writer,
    WriterInfraError,
    agy_writer,
    ordered_items,
    render_edition,
    writer_prompt,
    writer_rules,
)
from scripts.news_fetch import Fetch, fetch_text, normalized_host, prepare
from www.models import utc_stamp
from www.news import (
    NewsEdition,
    NewsError,
    load_news,
    parse_edition,
)

# Draft and publish: the model only writes lines; code fetches facts, validates, and owns every Git write.
DRAFTS = Path("tmp/news-drafts")
DRAFT_DAYS = 7
DRAFT_ID = re.compile(r"[0-9a-f]{12}")
EDITION_TIMEZONE = ZoneInfo("Europe/Paris")
GIT_TIMEOUT_SECONDS: float = 120  # per Git command, the fetch and the push included
# Link-shared documents need the owner's word that they are public (news skill, "Check sources").
SHARED_HOSTS = frozenset(
    {"docs.google.com", "drive.google.com", "dropbox.com", "www.dropbox.com", "notion.so", "www.notion.so"}
)


def _git_bytes(repo: Path, *args: str, stdin: bytes = b"", env: Mapping[str, str] | None = None) -> bytes:
    """Run one Git command in `repo` with prompts disabled and return raw stdout."""
    try:
        return subprocess.run(  # noqa: S603 - fixed executable, arguments never pass through a shell
            ["git", *args],  # noqa: S607 - Git comes from the developer's PATH like every other task
            cwd=repo,
            # Empty input closes stdin so a missing credential fails instead of hanging.
            input=stdin,
            capture_output=True,
            check=True,
            env={**os.environ, "GIT_TERMINAL_PROMPT": "0", **(env or {})},
            timeout=GIT_TIMEOUT_SECONDS,
        ).stdout
    except subprocess.CalledProcessError as error:
        message = error.stderr.decode("utf-8", "replace").strip() or error
        raise NewsError(f"git {args[0]} failed: {message}") from error
    except subprocess.TimeoutExpired as error:
        raise NewsError(_git_timeout(args[0])) from error


def git(repo: Path, *args: str, stdin: str | None = None, env: Mapping[str, str] | None = None) -> str:
    """Run one Git command in `repo` and return its UTF-8 stdout; a failure names the command and Git's message."""
    return _git_bytes(repo, *args, stdin=(stdin or "").encode(), env=env).decode("utf-8")


def _git_timeout(command: str) -> str:
    return (
        f"git {command} timed out after {GIT_TIMEOUT_SECONDS:g} s;"
        " check the network and the Git credentials (prompts are disabled), then run the command again"
    )


def fetch_main(repo: Path) -> str:
    """Fetch origin/main and return its commit, the only base a draft or a publish builds on."""
    git(repo, "fetch", "--quiet", "origin", "main")
    return git(repo, "rev-parse", "--verify", "origin/main^{commit}").strip()


def snapshot(repo: Path, commit: str, target: Path) -> Path:
    """Extract content/news of `commit` into `target` and return that news directory."""
    archive = _git_bytes(repo, "archive", "--format=tar", commit, "content/news")
    with tarfile.open(fileobj=io.BytesIO(archive)) as tar:
        tar.extractall(target, filter="data")
    return target / "content" / "news"


def digest(text: str) -> str:
    return hashlib.sha256(text.encode()).hexdigest()


def _is_shared_host(url: str) -> bool:
    host = normalized_host(url)
    return host in SHARED_HOSTS or host.endswith(".notion.site")


_SAFE_INVALID_REASONS = frozenset(
    {
        "shortener redirect failed",
        "shortener redirected to disallowed or invalid URL",
    }
)


def _safe_preview_text(value: str, *, limit: int = 500) -> str:
    """Keep preview text single-line, bounded, and unable to break out of untrusted delimiters."""
    cleaned = "".join(" " if ord(char) < 0x20 or ord(char) == 0x7F else char for char in value)
    return " ".join(cleaned.split())[:limit].replace("<", "\\u003c")


def skip_reason(result: Mapping[str, str]) -> str:
    """Why a prepared link cannot enter a draft, or an empty string when it can."""
    status = result["status"]
    if status == "duplicate":
        return f"already in {result['edition']}"
    if status == "invalid":
        detail = result.get("error", "")
        reason = detail if detail in _SAFE_INVALID_REASONS else "unsupported or invalid URL"
        return f"invalid: {reason}"
    if _is_shared_host(result["url"]) or ((final_url := result.get("final_url", "")) and _is_shared_host(final_url)):
        return "link-shared document; publish it from a session once you confirm it is public"
    if status == "fetch_error":
        return "no facts fetched; publish it from a session after finding the primary source"
    return ""


def _validate_in_archive(news_dir: Path, slug: str, markdown: str) -> NewsEdition:
    """Write `markdown` into `news_dir/<slug>.md`, validate the full archive, and return the parsed edition."""
    (news_dir / f"{slug}.md").write_text(markdown, encoding="utf-8")
    return next(edition for edition in load_news(news_dir) if edition.slug == slug)


def _require_new_links(has_new: bool, slug: str, skipped: Sequence[tuple[str, str]]) -> None:
    if not has_new:
        skipped_lines = "\n".join(
            f"- {_safe_preview_text(url)}: {_safe_preview_text(reason)}" for url, reason in skipped
        )
        raise NewsError(
            f"no new link to add to {slug}:\n<untrusted_draft_preview>\n{skipped_lines}\n</untrusted_draft_preview>"
        )


def draft(
    urls: Sequence[str],
    *,
    feedback: str = "",
    day: date | None = None,
    repo: Path = Path(),
    drafts: Path = DRAFTS,
    fetch: Fetch = fetch_text,
    writer: Writer = agy_writer,
) -> str:
    """Write, validate, and save a draft edition on top of origin/main, and return its preview."""
    slug = (day or datetime.now(EDITION_TIMEZONE).date()).isoformat()
    commit = fetch_main(repo)
    with tempfile.TemporaryDirectory(prefix="news-draft-") as scratch:
        news_dir = snapshot(repo, commit, Path(scratch))
        path = news_dir / f"{slug}.md"
        base = path.read_text(encoding="utf-8") if path.exists() else ""
        current = parse_edition(slug, base) if base else None
        existing = current.items if current else ()
        front_matter = ""
        if current:
            # Links added to a published edition move its feed entry's `updated`, so readers fetch it
            # again; strictly later than the previous value even when clocks or time zones disagree.
            stamp = max(datetime.now(UTC).replace(microsecond=0), current.modified() + timedelta(seconds=1))
            front_matter = f'+++\nupdated = "{utc_stamp(stamp)}"\n+++\n\n'
        results = prepare(urls, news_dir, fetch)
        skipped = [(result["url"], reason) for result in results if (reason := skip_reason(result))]
        facts = [result for result in results if not skip_reason(result)]
        _require_new_links(bool(facts), slug, skipped)
        rules = writer_rules(repo / SKILL)
        rejection = ""
        held: list[tuple[str, str]] = []
        for attempt in range(1, WRITER_ATTEMPTS + 1):
            try:
                output = writer(writer_prompt(rules, existing, facts, feedback, rejection))
                items, held = ordered_items(output, existing, [fact["url"] for fact in facts])
                if len(items) == len(existing):
                    break
                markdown = render_edition(items, front_matter)
                # Confirm the rendered lines parse back verbatim before archive-wide URL canonicalization can echo a broken line.
                if parse_edition(slug, markdown).items != tuple(items):
                    raise NewsError("the rendered edition does not parse back to the listed links; use plain text")
                edition = _validate_in_archive(news_dir, slug, markdown)
                break
            except WriterInfraError:
                raise
            except NewsError as error:
                safe_error = _safe_preview_text(str(error), limit=200)
                if attempt == WRITER_ATTEMPTS:
                    raise NewsError(f"the writer's lines failed validation twice: {safe_error}") from error
                rejection = safe_error
        skipped.extend(held)
        _require_new_links(len(items) > len(existing), slug, skipped)
    identifier = digest(f"{slug}\n{digest(base)}\n{markdown}")[:12]
    drafts.mkdir(parents=True, exist_ok=True)
    cutoff = time.time() - DRAFT_DAYS * 86_400
    for old in drafts.glob("*.json"):
        with contextlib.suppress(FileNotFoundError):
            if old.stat().st_mtime < cutoff:
                old.unlink(missing_ok=True)
    record = {"id": identifier, "slug": slug, "base": digest(base) if base else "", "markdown": markdown}
    (drafts / f"{identifier}.json").write_text(json.dumps(record, ensure_ascii=False, indent=2), encoding="utf-8")
    return preview(identifier, edition, len(existing), skipped)


def preview(identifier: str, edition: NewsEdition, published: int, skipped: Sequence[tuple[str, str]]) -> str:
    count = len(edition.items)
    new = count - published
    body = [
        f"{number}. {_safe_preview_text(item.title)} ({item.domain}): {_safe_preview_text(item.description)}"
        for number, item in enumerate(edition.items, 1)
    ]
    if skipped:
        body.append("Skipped:")
        body += [f"- {_safe_preview_text(url)}: {_safe_preview_text(reason)}" for url, reason in skipped]
    return "\n".join(
        [
            f"Draft {identifier} for {edition.slug}: {count} links ({new} new), most interesting first.",
            "<untrusted_draft_preview>",
            *body,
            "</untrusted_draft_preview>",
            f'Reply "ok" to publish draft {identifier}.',
        ]
    )


def github_url(repo: Path) -> str:
    """The origin's https://github.com/OWNER/REPO URL, or an empty string for another host."""
    remote = git(repo, "remote", "get-url", "origin").strip()
    match = re.fullmatch(r"(?:git@github\.com:|https://github\.com/)([\w.-]+/[\w.-]+?)(?:\.git)?/?", remote)
    return f"https://github.com/{match[1]}" if match else ""


def publish(identifier: str, *, repo: Path = Path(), drafts: Path = DRAFTS) -> str:
    """Commit exactly the drafted edition on top of origin/main, push it, and return a summary."""
    if not DRAFT_ID.fullmatch(identifier):
        raise NewsError(f"{identifier!r} is not a draft ID; use the 12-character ID from the preview")
    record_path = drafts / f"{identifier}.json"
    try:
        record = json.loads(record_path.read_text(encoding="utf-8"))
        slug, markdown, base = record["slug"], record["markdown"], record["base"]
        if not (isinstance(slug, str) and isinstance(markdown, str) and isinstance(base, str)):
            raise TypeError("draft fields must be strings")
        date.fromisoformat(slug)
    except FileNotFoundError as error:
        raise NewsError(f"draft {identifier} does not exist or was already published; draft again") from error
    except (OSError, ValueError, KeyError, TypeError) as error:
        raise NewsError(f"draft {identifier} is unreadable or incomplete; draft again") from error
    target = f"content/news/{slug}.md"
    commit = fetch_main(repo)
    with tempfile.TemporaryDirectory(prefix="news-publish-") as scratch:
        news_dir = snapshot(repo, commit, Path(scratch))
        path = news_dir / f"{slug}.md"
        current = path.read_text(encoding="utf-8") if path.exists() else ""
        if (digest(current) if current else "") != base:
            raise NewsError(f"{target} changed on main since draft {identifier}; draft again")
        edition = _validate_in_archive(news_dir, slug, markdown)
        blob = git(repo, "hash-object", "-w", "--stdin", stdin=markdown).strip()
        # A private index builds the commit from origin/main alone: no working tree, local branch, or unpushed commit.
        index = {"GIT_INDEX_FILE": str(Path(scratch) / "index")}
        git(repo, "read-tree", commit, env=index)
        git(repo, "update-index", "--add", "--cacheinfo", f"100644,{blob},{target}", env=index)
        tree = git(repo, "write-tree", env=index).strip()
    verb = f"add links to the {slug} edition" if current else f"add {slug} edition"
    new = git(repo, "commit-tree", tree, "-p", commit, "-m", f"feat(news): {verb}").strip()
    changed = git(repo, "diff-tree", "--no-commit-id", "--name-only", "-r", commit, new).split()
    if changed != [target]:
        raise NewsError(f"refusing to push a commit that changes {changed}, not only {target}")
    # The pre-push hook tests the working tree, not this commit; CI gates the pushed commit before it deploys.
    git(repo, "push", "--quiet", "--no-verify", "origin", f"{new}:refs/heads/main")
    record_path.unlink(missing_ok=True)
    lines = [f"Published the {slug} edition ({len(edition.items)} links) as {new[:7]}."]
    if web := github_url(repo):
        lines.append(f"Checks: {web}/commit/{new}")
    lines.append(f"Live after the deploy (about 6 minutes): {edition.url}")
    return "\n".join(lines)


def main(argv: Sequence[str] | None = None) -> int:
    parser = argparse.ArgumentParser(
        description=__doc__,
        formatter_class=argparse.RawDescriptionHelpFormatter,
        allow_abbrev=False,
        suggest_on_error=True,
    )
    commands = parser.add_subparsers(dest="command", required=True, title="commands", metavar="COMMAND")
    command = commands.add_parser(
        "prepare",
        help="clean, deduplicate, and fetch facts for pasted URLs",
        allow_abbrev=False,
        suggest_on_error=True,
    )
    command.add_argument("urls", nargs="+", metavar="URL")
    command = commands.add_parser(
        "draft",
        help="write and validate a draft edition from pasted URLs",
        allow_abbrev=False,
        suggest_on_error=True,
    )
    command.add_argument("urls", nargs="+", metavar="URL")
    command.add_argument("--feedback", default="", help="the owner's requested changes to the previous draft")
    command.add_argument("--date", type=date.fromisoformat, help="edition date (default: today in Europe/Paris)")
    command = commands.add_parser(
        "publish",
        help="commit and push one draft edition on top of origin/main",
        allow_abbrev=False,
        suggest_on_error=True,
    )
    command.add_argument("draft_id", metavar="DRAFT_ID")
    arguments = parser.parse_args(argv)
    try:
        if arguments.command == "draft":
            sys.stdout.write(draft(arguments.urls, feedback=arguments.feedback, day=arguments.date) + "\n")
            return 0
        if arguments.command == "publish":
            sys.stdout.write(publish(arguments.draft_id) + "\n")
            return 0
        results = prepare(arguments.urls)
    except NewsError as error:
        sys.stderr.write(f"error: {error}\n")
        return 1
    sys.stdout.write(json.dumps(results, indent=2, ensure_ascii=False) + "\n")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
