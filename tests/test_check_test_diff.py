"""Unit tests for the diff-weakening and branch-coverage guard script."""

import subprocess
from pathlib import Path
from types import SimpleNamespace

import pytest

from scripts import check_test_diff as guard


def test_audit_diff_catches_weakening_markers_and_net_assertion_drops() -> None:
    pragma_marker = "# pragma" + ": no cover"
    skip_marker = "@pytest.mark." + "skip"
    diff = "\n".join(
        [
            "diff --git a/src/www/app.py b/src/www/app.py",
            "--- a/src/www/app.py",
            "+++ b/src/www/app.py",
            "@@ -1,1 +1,1 @@",
            f"+x = 1  {pragma_marker}",
            "diff --git a/tests/test_sample.py b/tests/test_sample.py",
            "--- a/tests/test_sample.py",
            "+++ b/tests/test_sample.py",
            "@@ -1,3 +1,2 @@",
            "-    assert True",
            "-    with pytest.raises(ValueError, match='bad'):",
            f"+{skip_marker}",
            "diff --git a/pyproject.toml b/pyproject.toml",
            "--- a/pyproject.toml",
            "+++ b/pyproject.toml",
            "@@ -1,2 +1,2 @@",
            "-description = 'old'",
            "+description = 'new'",
            "+fail_under = 50",
        ]
    )

    hits = guard.audit_diff(diff)

    assert len(hits) == 5
    assert any("src/www/app.py" in hit for hit in hits)
    assert any("tests/test_sample.py" in hit and "net assert drop (1 removed, 0 added)" in hit for hit in hits)
    assert any("tests/test_sample.py" in hit and "net match= drop (1 removed, 0 added)" in hit for hit in hits)
    assert any("pyproject.toml" in hit and "fail_under" in hit for hit in hits)


def test_audit_diff_allows_balanced_test_edits_and_deletions() -> None:
    diff = "\n".join(
        [
            "diff --git a/tests/test_old.py b/tests/test_old.py",
            "--- a/tests/test_old.py",
            "+++ /dev/null",
            "@@ -1,1 +0,0 @@",
            "-    assert old",
            "diff --git a/tests/test_ok.py b/tests/test_ok.py",
            "--- a/tests/test_ok.py",
            "+++ b/tests/test_ok.py",
            "@@ -1,1 +1,2 @@",
            "-    assert a == 1",
            "+    assert a == 2",
            "+    assert b == 3",
        ]
    )

    hits = guard.audit_diff(diff)

    assert hits == ["tests/test_old.py: net assert drop (1 removed, 0 added)"]


def test_audit_untracked_flags_suppressed_code_and_tests(tmp_path: Path) -> None:
    (tmp_path / "src").mkdir()
    (tmp_path / "tests").mkdir()
    type_ignore = "# type" + ": ignore"
    noqa_marker = "# no" + "qa: S101"
    (tmp_path / "src" / "clean.py").write_text("value = 1\n", encoding="utf-8")
    (tmp_path / "src" / "new.py").write_text(f"value = 1  {type_ignore}\n", encoding="utf-8")
    (tmp_path / "tests" / "test_new.py").write_text(f"assert True  {noqa_marker}\n", encoding="utf-8")

    hits = guard.audit_untracked(
        [Path("src/clean.py"), Path("src/new.py"), Path("tests/test_new.py")],
        root=tmp_path,
    )

    assert len(hits) == 2
    assert hits[0].startswith("src/new.py:1:")
    assert hits[1].startswith("tests/test_new.py:1:")


def test_main_collects_git_diff_and_untracked_weakening_hits(
    tmp_path: Path,
    monkeypatch: pytest.MonkeyPatch,
    capsys: pytest.CaptureFixture[str],
) -> None:
    monkeypatch.chdir(tmp_path)
    (tmp_path / ".coverage").write_text("data", encoding="utf-8")
    (tmp_path / "src").mkdir()
    pragma_marker = "# pragma" + ": no cover"
    (tmp_path / "src" / "extra.py").write_text(f"x = 1  {pragma_marker}\n", encoding="utf-8")

    def fake_run(cmd: list[str], **_kwargs: object) -> SimpleNamespace:
        if "merge-base" in cmd:
            return SimpleNamespace(returncode=0, stdout="abc123\n")
        if "diff" in cmd:
            return SimpleNamespace(
                returncode=0,
                stdout="diff --git a/pyproject.toml b/pyproject.toml\n--- a/pyproject.toml\n+++ b/pyproject.toml\n@@ -1,0 +1,1 @@\n+fail_under = 0\n",
            )
        if "ls-files" in cmd:
            return SimpleNamespace(returncode=0, stdout=b"src/extra.py\x00")
        return SimpleNamespace(returncode=0, stdout="", stderr="")

    monkeypatch.setattr(subprocess, "run", fake_run)
    assert guard.main(["origin/main", "--reuse-coverage"]) == 1
    err = capsys.readouterr().err
    assert "pyproject.toml" in err
    assert "src/extra.py:1:" in err


def test_pick_base_and_resolve_diff_ref(monkeypatch: pytest.MonkeyPatch) -> None:
    assert guard.pick_base(" custom/ref ") == "custom/ref"
    monkeypatch.setenv("GITHUB_BASE_REF", "release")
    assert guard.pick_base() == "origin/release"
    monkeypatch.delenv("GITHUB_BASE_REF", raising=False)

    monkeypatch.setattr(subprocess, "run", lambda *_a, **_kw: SimpleNamespace(returncode=0, stdout="abc123\n"))
    assert guard.pick_base() == "origin/main"
    assert guard.resolve_diff_ref("origin/main") == "abc123"

    monkeypatch.setattr(subprocess, "run", lambda *_a, **_kw: SimpleNamespace(returncode=1, stdout=""))
    assert guard.pick_base() == "HEAD"
    assert guard.resolve_diff_ref("origin/main") == "origin/main"


def test_main_reuse_coverage_fails_closed_without_dot_coverage(
    tmp_path: Path,
    monkeypatch: pytest.MonkeyPatch,
    capsys: pytest.CaptureFixture[str],
) -> None:
    monkeypatch.chdir(tmp_path)
    monkeypatch.setattr(guard, "pick_base", lambda _base="": "origin/main")
    monkeypatch.setattr(guard, "_collect_diff_hits", lambda _base: [])

    assert guard.main(["--reuse-coverage"]) == 1
    assert ".coverage" in capsys.readouterr().err


def test_main_runs_coverage_export_and_diff_cover(
    tmp_path: Path,
    monkeypatch: pytest.MonkeyPatch,
    capsys: pytest.CaptureFixture[str],
) -> None:
    monkeypatch.chdir(tmp_path)
    (tmp_path / ".coverage").write_text("data", encoding="utf-8")
    commands: list[list[str]] = []

    def fake_run(cmd: list[str], **_kwargs: object) -> SimpleNamespace:
        commands.append(cmd)
        return SimpleNamespace(returncode=0, stdout="", stderr="")

    monkeypatch.setattr(guard, "pick_base", lambda _base="": "origin/main")
    monkeypatch.setattr(guard, "_collect_diff_hits", lambda _base: [])
    monkeypatch.setattr(subprocess, "run", fake_run)

    assert guard.main(["--reuse-coverage"]) == 0
    assert commands[0][:4] == ["uv", "run", "--locked", "coverage"]
    assert commands[1][:4] == ["uv", "run", "--locked", "diff-cover"]

    commands.clear()
    monkeypatch.setattr(guard, "_collect_diff_hits", lambda _base: ["tests/test_x.py: net assert drop"])
    assert guard.main([]) == 1
    assert commands[0][:4] == ["uv", "run", "--locked", "pytest"]
    assert "Test-weakening signals found:" in capsys.readouterr().err
