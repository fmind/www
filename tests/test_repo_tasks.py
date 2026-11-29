"""Behavior tests for repository task helpers."""

from pathlib import Path

import pytest

from scripts import repo_tasks


def test_format_python_runs_import_sort_then_format(monkeypatch: pytest.MonkeyPatch) -> None:
    calls: list[list[str]] = []

    def fake_run(command: list[str]) -> int:
        calls.append(list(command))
        return 0

    monkeypatch.setattr(repo_tasks, "_run", fake_run)
    assert repo_tasks.main(["format-python", "src/www/tags.py"]) == 0
    assert calls == [
        ["uv", "run", "--locked", "ruff", "check", "--select=I", "--fix", "--force-exclude", "--", "src/www/tags.py"],
        ["uv", "run", "--locked", "ruff", "format", "--force-exclude", "--", "src/www/tags.py"],
    ]


def test_format_python_stops_when_import_sort_fails(monkeypatch: pytest.MonkeyPatch) -> None:
    calls: list[list[str]] = []

    def fake_run(command: list[str]) -> int:
        calls.append(list(command))
        return 2

    monkeypatch.setattr(repo_tasks, "_run", fake_run)
    assert repo_tasks.main(["format-python"]) == 2
    assert len(calls) == 1


def test_format_tofu_defaults_to_infra_or_uses_explicit_files(monkeypatch: pytest.MonkeyPatch) -> None:
    calls: list[list[str]] = []
    monkeypatch.setattr(repo_tasks, "_run", lambda cmd: calls.append(list(cmd)) or 0)

    assert repo_tasks.main(["format-tofu"]) == 0
    assert repo_tasks.main(["format-tofu", "infra/main.tf"]) == 0
    assert calls == [
        ["tofu", "fmt", "-recursive", "--", "infra"],
        ["tofu", "fmt", "-recursive", "--", "infra/main.tf"],
    ]


def test_check_vale_skips_when_config_missing_and_runs_when_present(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch, capsys: pytest.CaptureFixture[str]
) -> None:
    calls: list[list[str]] = []
    monkeypatch.setattr(repo_tasks, "_run", lambda cmd: calls.append(list(cmd)) or 0)
    monkeypatch.setenv("XDG_CONFIG_HOME", str(tmp_path))
    monkeypatch.setattr(repo_tasks.shutil, "which", lambda _name: "/usr/bin/vale")

    assert repo_tasks.main(["check-vale"]) == 0
    assert "skipping" in capsys.readouterr().out
    assert calls == []

    config = tmp_path / "vale" / ".vale.ini"
    config.parent.mkdir()
    config.write_text("", encoding="utf-8")
    assert repo_tasks.main(["check-vale", "AGENTS.md"]) == 0
    assert calls == [["vale", "--no-global", "--config", str(config), "--output=line", "--", "AGENTS.md"]]
