"""Audit Git diffs for test weakening and verify branch coverage on changed lines."""

import argparse
import os
import re
import subprocess
import sys
from collections.abc import Sequence
from pathlib import Path

_PY_WEAKENING = re.compile(r"pragma:\s*no cover|#\s*(?:type|ty):\s*ignore\b")
_TEST_WEAKENING = re.compile(r"(?:\.|@)skip(?:if|If|Unless)?\b|\bxfail\b|mark\.wip\b|#\s*noqa\b")
_TOML_WEAKENING = re.compile(
    r"\b(?:fail_under|filterwarnings|deselect|omit|exclude_also)\b|ty-baseline\.json|--update-baseline"
)
_ASSERT_LINE = re.compile(r"^\s*assert\b")
_MATCH_ARG = re.compile(r"\bmatch=")


def pick_base(explicit: str = "") -> str:
    """Resolve the comparison Git ref from CLI arg, GitHub Actions base, origin/main, or HEAD."""
    if candidate := explicit.strip():
        return candidate
    if gh_base := os.environ.get("GITHUB_BASE_REF", "").strip():
        return f"origin/{gh_base}"
    probe = subprocess.run(
        ["git", "rev-parse", "--verify", "--quiet", "origin/main"],  # noqa: S607 - git from PATH
        stdout=subprocess.DEVNULL,
        stderr=subprocess.DEVNULL,
        check=False,
    )
    return "origin/main" if probe.returncode == 0 else "HEAD"


def resolve_diff_ref(base: str) -> str:
    """Return the merge-base between `base` and HEAD, falling back to `base`."""
    probe = subprocess.run(  # noqa: S603 - fixed git invocation
        ["git", "merge-base", base, "HEAD"],  # noqa: S607 - git from PATH
        capture_output=True,
        text=True,
        check=False,
    )
    merge_base = probe.stdout.strip()
    return merge_base if probe.returncode == 0 and merge_base else base


def _check_added_line(cur_file: str, body: str, counts: dict[str, list[int]], hits: list[str]) -> None:
    if cur_file.startswith("tests/"):
        stat = counts.setdefault(cur_file, [0, 0, 0, 0])
        stat[1] += bool(_ASSERT_LINE.search(body))
        stat[3] += bool(_MATCH_ARG.search(body))
    if cur_file == "pyproject.toml":
        if _TOML_WEAKENING.search(body):
            hits.append(f"{cur_file}: +{body.strip()}")
    elif _PY_WEAKENING.search(body) or (cur_file.startswith("tests/") and _TEST_WEAKENING.search(body)):
        hits.append(f"{cur_file}: +{body.strip()}")


def audit_diff(diff: str) -> list[str]:
    """Inspect a unified diff (-U0) for suppressed checks, weakened configs, or net assertion drops."""
    hits: list[str] = []
    counts: dict[str, list[int]] = {}
    cur_old, cur_file, in_hunk = "", "", False
    for line in diff.splitlines():
        if line.startswith("diff --git "):
            cur_old, cur_file, in_hunk = "", "", False
        elif not in_hunk and line.startswith("--- "):
            cur_old = line[6:] if line.startswith("--- a/") else ""
        elif not in_hunk and line.startswith("+++ "):
            cur_file = cur_old if line == "+++ /dev/null" else (line[6:] if line.startswith("+++ b/") else line[4:])
        elif line.startswith("@@ "):
            in_hunk = True
        elif in_hunk and line.startswith("-") and cur_file.startswith("tests/"):
            stat = counts.setdefault(cur_file, [0, 0, 0, 0])
            stat[0] += bool(_ASSERT_LINE.search(line[1:]))
            stat[2] += bool(_MATCH_ARG.search(line[1:]))
        elif in_hunk and line.startswith("+"):
            _check_added_line(cur_file, line[1:], counts, hits)
    for path, (rem_a, add_a, rem_m, add_m) in counts.items():
        if rem_a > add_a:
            hits.append(f"{path}: net assert drop ({rem_a} removed, {add_a} added)")
        if rem_m > add_m:
            hits.append(f"{path}: net match= drop ({rem_m} removed, {add_m} added)")
    return hits


def audit_untracked(paths: Sequence[Path], *, root: Path = Path()) -> list[str]:
    """Scan untracked Python files for test-weakening pragmas or markers."""
    hits: list[str] = []
    for rel in paths:
        rel_str = rel.as_posix()
        text = (root / rel).read_text(encoding="utf-8", errors="replace")
        for index, line in enumerate(text.splitlines(), 1):
            if _PY_WEAKENING.search(line) or (rel_str.startswith("tests/") and _TEST_WEAKENING.search(line)):
                hits.append(f"{rel_str}:{index}: {line.strip()}")
    return hits


def _collect_diff_hits(base: str) -> list[str]:
    diff_ref = resolve_diff_ref(base)
    diff = subprocess.run(  # noqa: S603 - fixed git invocation
        [  # noqa: S607 - git from PATH
            "git",
            "-c",
            "diff.mnemonicprefix=false",
            "-c",
            "diff.noprefix=false",
            "diff",
            "-U0",
            diff_ref,
            "--",
            "*.py",
            "pyproject.toml",
        ],
        capture_output=True,
        text=True,
        check=True,
    ).stdout
    untracked_raw = subprocess.run(
        ["git", "ls-files", "-z", "-o", "--exclude-standard", "--", "*.py"],  # noqa: S607 - git from PATH
        capture_output=True,
        check=True,
    ).stdout
    untracked = [Path(raw.decode("utf-8", errors="replace")) for raw in untracked_raw.split(b"\0") if raw]
    return audit_diff(diff) + audit_untracked(untracked)


def _export_coverage(*, reuse_coverage: bool) -> int:
    Path("tmp").mkdir(exist_ok=True)
    if reuse_coverage:
        if not Path(".coverage").is_file():
            sys.stderr.write("error: --reuse-coverage requires an existing .coverage file from `mise run test`\n")
            return 1
        return subprocess.run(
            ["uv", "run", "--locked", "coverage", "xml", "-o", "tmp/coverage.xml"],  # noqa: S607 - uv from PATH
            check=False,
        ).returncode
    return subprocess.run(
        ["uv", "run", "--locked", "pytest", "--cov", "--cov-report=xml:tmp/coverage.xml"],  # noqa: S607 - uv from PATH
        check=False,
    ).returncode


def main(argv: Sequence[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description=__doc__, allow_abbrev=False, suggest_on_error=True)
    parser.add_argument(
        "base",
        nargs="?",
        default="",
        help="Git base ref (default: origin/$GITHUB_BASE_REF, origin/main, or HEAD)",
    )
    parser.add_argument(
        "--reuse-coverage",
        action="store_true",
        help="Export tmp/coverage.xml from an existing .coverage file instead of re-running pytest",
    )
    args = parser.parse_args(argv)
    base = pick_base(args.base)
    hits = _collect_diff_hits(base)
    fail_under = os.environ.get("DIFF_COVER_FAIL_UNDER", "90")
    cov_gen_rc = _export_coverage(reuse_coverage=args.reuse_coverage)
    cov_rc = (
        0
        if cov_gen_rc
        else subprocess.run(  # noqa: S603 - fixed uv invocation
            [  # noqa: S607 - uv from PATH
                "uv",
                "run",
                "--locked",
                "diff-cover",
                "tmp/coverage.xml",
                "--branch-coverage",
                f"--compare-branch={base}",
                "--include-untracked",
                "--format",
                "markdown:tmp/diff-cover.md",
                f"--fail-under={fail_under}",
            ],
            check=False,
        ).returncode
    )
    if hits:
        sys.stderr.write("Test-weakening signals found:\n" + "\n".join(f"  - {hit}" for hit in hits) + "\n")
    return 1 if (hits or cov_gen_rc or cov_rc) else 0


if __name__ == "__main__":
    raise SystemExit(main())
