"""Offline contract tests for the Python Lighthouse qualification harness."""

import contextlib
import json
import os
import subprocess
import sys
from collections.abc import Generator, Mapping, Sequence
from pathlib import Path
from types import SimpleNamespace

import pytest

from scripts import lighthouse as lh


def _report(
    url: str,
    *,
    scores: Mapping[str, float | None] | None = None,
    version: str = lh.LIGHTHOUSE_VERSION,
    runtime_error: dict[str, str] | None = None,
    final_url: str | None = None,
    extra_categories: Mapping[str, dict[str, object]] | None = None,
) -> dict[str, object]:
    merged: dict[str, float | None] = dict.fromkeys(lh.CATEGORIES, 1.0)
    if scores:
        merged.update(scores)
    categories: dict[str, dict[str, object]] = {cat: {"score": score} for cat, score in merged.items()}
    if extra_categories:
        categories.update(extra_categories)
    payload: dict[str, object] = {
        "lighthouseVersion": version,
        "requestedUrl": url,
        "finalDisplayedUrl": final_url or url,
        "categories": categories,
    }
    if runtime_error:
        payload["runtimeError"] = runtime_error
    return payload


def _toolchain(tmp_path: Path) -> lh.Toolchain:
    chrome = tmp_path / "chromium"
    chrome.write_text("#!/bin/sh\n", encoding="utf-8")
    chrome.chmod(0o755)
    return lh.Toolchain(
        lighthouse_version=lh.LIGHTHOUSE_VERSION, playwright_version="1.65.1", chromium_path=str(chrome)
    )


def test_normalize_base_url_enforces_bare_http_origin() -> None:
    assert lh.normalize_base_url("https://www.fmind.dev/") == "https://www.fmind.dev"
    assert lh.normalize_base_url("http://127.0.0.1:8098") == "http://127.0.0.1:8098"
    for bad in (
        "ftp://www.fmind.dev",
        "https://user" + ":pass" + "@www.fmind.dev",
        "https://www.fmind.dev/articles/",
        "https://www.fmind.dev/?a=1",
        "https://www.fmind.dev/#top",
        "not-a-url",
    ):
        with pytest.raises(ValueError, match="base URL"):
            lh.normalize_base_url(bad)


def test_prepare_artifact_directories_confines_to_tmp_and_clears_stale_reports() -> None:
    with pytest.raises(ValueError, match="ignored tmp/"):
        lh.prepare_artifact_directories(Path("static/lighthouse"))
    with pytest.raises(ValueError, match="ignored tmp/"):
        lh.prepare_artifact_directories(Path("tmp"))

    out_dir = Path("tmp/lighthouse-test-clean")
    resolved, reports = lh.prepare_artifact_directories(out_dir)
    stale = reports / "001-stale.json"
    stale.write_text("{}", encoding="utf-8")
    _, reports_again = lh.prepare_artifact_directories(out_dir)
    assert reports_again == reports
    assert not stale.exists()
    lh.shutil.rmtree(resolved, ignore_errors=True)


def test_require_sitemap_paths_and_build_audit_plan() -> None:
    base = "http://127.0.0.1:8098"
    xml = "\n".join(f"<loc>https://www.fmind.dev{path}</loc>" for path in lh.PORTFOLIO_PATHS)
    lh.require_sitemap_paths(base, fetcher=lambda _url: f"<urlset>{xml}</urlset>")

    with pytest.raises(RuntimeError, match="missing from sitemap"):
        lh.require_sitemap_paths(base, fetcher=lambda _url: "<urlset><loc>https://www.fmind.dev/</loc></urlset>")

    def boom(_url: str) -> str:
        raise OSError("connection refused")

    with pytest.raises(RuntimeError, match="could not fetch sitemap"):
        lh.require_sitemap_paths(base, fetcher=boom)

    plan = lh.build_audit_plan(base)
    assert len(plan) == len(lh.PORTFOLIO_PATHS) * 2
    assert plan[0].path == "/"
    assert plan[0].form_factor == "desktop"
    assert plan[0].artifact == "reports/001-home-desktop.json"
    assert plan[-1].path == "/sites/mcp-context-cost/"
    assert plan[-1].form_factor == "mobile"


def test_inspect_report_validates_version_urls_and_exact_categories() -> None:
    base = "http://127.0.0.1:8098"
    audit = lh.build_audit_plan(base)[0]
    errors, scores = lh.inspect_report(_report(audit.url), audit, base)
    assert errors == []
    assert all(score == 1.0 for score in scores.values())

    bad_errors, _ = lh.inspect_report("not-json-object", audit, base)
    assert bad_errors == ["Lighthouse output is not a JSON object"]

    drifted = _report(
        audit.url,
        version="12.0.0",
        runtime_error={"code": "ERRORED_DOCUMENT_REQUEST"},
        final_url="https://other.example/",
        scores={"seo": 0.9},
        extra_categories={"pwa": {"score": 1.0}},
    )
    drifted_errors, _ = lh.inspect_report(drifted, audit, base)
    assert any("version" in err for err in drifted_errors)
    assert any("runtime error" in err for err in drifted_errors)
    assert any("escaped" in err for err in drifted_errors)
    assert any("unexpected category: pwa" in err for err in drifted_errors)
    assert any("seo score" in err for err in drifted_errors)


def test_run_audit_retries_no_navstart_and_judges_performance_median(tmp_path: Path) -> None:
    base = "http://127.0.0.1:8098"
    audit = lh.build_audit_plan(base)[0]
    (tmp_path / "reports").mkdir()
    tc = _toolchain(tmp_path)

    def make_runner(payloads: list[dict[str, object]]) -> lh.ProcessRunner:
        queue = list(payloads)

        def fake_runner(
            cmd: Sequence[str],
            _env: Mapping[str, str] | None,
            _timeout: float,
        ) -> lh.ProcessResult:
            out_arg = next(arg for arg in cmd if arg.startswith("--output-path="))
            Path(out_arg.removeprefix("--output-path=")).write_text(json.dumps(queue.pop(0)), encoding="utf-8")
            return lh.ProcessResult(code=0, stdout="", stderr="")

        return fake_runner

    # NO_NAVSTART retries once and succeeds.
    retried = lh.run_audit(
        audit,
        base,
        tmp_path,
        tc,
        make_runner([_report(audit.url, runtime_error={"code": "NO_NAVSTART"}), _report(audit.url)]),
    )
    assert retried["passed"] is True

    # Performance-only miss passes when 3-run median is 1.0.
    median_pass = lh.run_audit(
        audit,
        base,
        tmp_path,
        tc,
        make_runner([_report(audit.url, scores={"performance": 0.96}), _report(audit.url), _report(audit.url)]),
    )
    assert median_pass["passed"] is True
    assert median_pass["performanceMedian"] == 1.0
    assert (tmp_path / "reports/001-home-desktop-performance-run-3.json").is_file()

    # Performance-only miss fails when median stays below 1.0.
    median_fail = lh.run_audit(
        audit,
        base,
        tmp_path,
        tc,
        make_runner(
            [
                _report(audit.url, scores={"performance": 0.94}),
                _report(audit.url, scores={"performance": 0.98}),
                _report(audit.url),
            ]
        ),
    )
    assert median_fail["passed"] is False
    assert any("performance median is 0.98" in err for err in median_fail["errors"])

    # Rerun that misses another category invalidates the median.
    mixed_fail = lh.run_audit(
        audit,
        base,
        tmp_path,
        tc,
        make_runner(
            [
                _report(audit.url, scores={"performance": 0.95}),
                _report(audit.url, scores={"accessibility": 0.9}),
                _report(audit.url),
            ]
        ),
    )
    assert mixed_fail["passed"] is False
    assert any("have no valid median" in err for err in mixed_fail["errors"])


def test_run_process_kills_child_process_group_on_timeout(tmp_path: Path) -> None:
    pid_file = tmp_path / "grandchild.pid"
    script = (
        f"import subprocess, time, pathlib; "
        f"p = subprocess.Popen([r'{sys.executable}', '-c', 'import time; time.sleep(30)']); "
        f"pathlib.Path(r'{pid_file}').write_text(str(p.pid)); "
        f"time.sleep(30)"
    )
    result = lh.run_process((sys.executable, "-c", script), timeout=0.4, kill_grace=0.5)
    assert result.timed_out is True
    if pid_file.exists():
        grandchild_pid = int(pid_file.read_text(encoding="utf-8"))
        with pytest.raises(ProcessLookupError):
            os.kill(grandchild_pid, 0)


def test_discover_toolchain_and_summary_rendering(tmp_path: Path) -> None:
    pw_root = tmp_path / "pw"
    pkg_dir = pw_root / "node_modules" / "playwright"
    pkg_dir.mkdir(parents=True)
    (pkg_dir / "package.json").write_text(json.dumps({"version": "1.65.1"}), encoding="utf-8")
    chrome = tmp_path / "chrome"
    chrome.write_text("#!/bin/sh\n", encoding="utf-8")
    chrome.chmod(0o755)

    def fake_runner(cmd: Sequence[str], _env: Mapping[str, str] | None, _timeout: float) -> lh.ProcessResult:
        if cmd[0] == "lighthouse":
            return lh.ProcessResult(code=0, stdout=f"{lh.LIGHTHOUSE_VERSION}\n", stderr="")
        if cmd[0] == "mise":
            return lh.ProcessResult(code=0, stdout=f"{pw_root}\n", stderr="")
        return lh.ProcessResult(code=0, stdout=f"{chrome}\n", stderr="")

    tc = lh.discover_toolchain(fake_runner)
    assert tc.lighthouse_version == lh.LIGHTHOUSE_VERSION
    assert tc.playwright_version == "1.65.1"

    manifest = {
        "baseUrl": "https://www.fmind.dev",
        "lighthouseVersion": lh.LIGHTHOUSE_VERSION,
        "playwrightVersion": "1.65.1",
        "chromiumPath": str(chrome),
        "audits": [{"index": 1}],
    }
    summary = lh.summarize(
        manifest,
        [
            {
                "index": 1,
                "path": "/",
                "formFactor": "desktop",
                "passed": False,
                "artifact": "reports/001.json",
                "scores": dict.fromkeys(lh.CATEGORIES, 1.0),
                "errors": ["boom"],
                "performanceMedian": 0.9,
                "performanceRuns": [{"artifact": "reports/001.json", "score": 0.9}],
            }
        ],
        "failed",
    )
    rendered = lh.render_summary(summary)
    assert "## Performance medians" in rendered
    assert "## Failures" in rendered
    assert "boom" in rendered
    assert "exited with code 1" in lh.process_failure(
        "lighthouse", lh.ProcessResult(code=1, stdout="", stderr="\x1b[31merr\x1b[0m")
    )
    assert "timed out" in lh.process_failure(
        "lighthouse", lh.ProcessResult(code=None, stdout="", stderr="", timed_out=True)
    )


def test_run_process_returns_stdout_for_normal_command() -> None:
    result = lh.run_process((sys.executable, "-c", "print('hello')"), timeout=10.0)
    assert result.code == 0
    assert result.stdout.strip() == "hello"
    assert result.timed_out is False


def test_discover_toolchain_rejects_broken_or_mismatched_tools(tmp_path: Path) -> None:
    pw_root = tmp_path / "pw"
    pkg_dir = pw_root / "node_modules" / "playwright"
    pkg_dir.mkdir(parents=True)
    pkg_json = pkg_dir / "package.json"
    pkg_json.write_text(json.dumps({"version": "1.65.1"}), encoding="utf-8")
    non_exec = tmp_path / "not-exec"
    non_exec.write_text("plain", encoding="utf-8")
    non_exec.chmod(0o644)

    def run_seq(results: Sequence[lh.ProcessResult]) -> lh.ProcessRunner:
        queue = list(results)
        return lambda _cmd, _env, _timeout: queue.pop(0)

    ok_lh = lh.ProcessResult(code=0, stdout=f"{lh.LIGHTHOUSE_VERSION}\n", stderr="")
    ok_where = lh.ProcessResult(code=0, stdout=f"{pw_root}\n", stderr="")

    with pytest.raises(RuntimeError, match="lighthouse --version"):
        lh.discover_toolchain(run_seq([lh.ProcessResult(code=1, stdout="", stderr="missing")]))
    with pytest.raises(RuntimeError, match=f"Lighthouse {lh.LIGHTHOUSE_VERSION}"):
        lh.discover_toolchain(run_seq([lh.ProcessResult(code=0, stdout="12.0.0\n", stderr="")]))
    with pytest.raises(RuntimeError, match="mise where"):
        lh.discover_toolchain(run_seq([ok_lh, lh.ProcessResult(code=1, stdout="", stderr="nope")]))
    with pytest.raises(RuntimeError, match="invalid Playwright path"):
        lh.discover_toolchain(run_seq([ok_lh, lh.ProcessResult(code=0, stdout="relative/path\n", stderr="")]))

    pkg_json.write_text(json.dumps({"version": 123}), encoding="utf-8")
    with pytest.raises(RuntimeError, match="version is missing"):
        lh.discover_toolchain(run_seq([ok_lh, ok_where]))
    pkg_json.write_text(json.dumps({"version": "1.65.1"}), encoding="utf-8")

    with pytest.raises(RuntimeError, match="resolve Playwright Chromium"):
        lh.discover_toolchain(run_seq([ok_lh, ok_where, lh.ProcessResult(code=1, stdout="", stderr="boom")]))
    with pytest.raises(RuntimeError, match="install:browser"):
        lh.discover_toolchain(run_seq([ok_lh, ok_where, lh.ProcessResult(code=0, stdout=f"{non_exec}\n", stderr="")]))


def test_require_sitemap_paths_default_fetcher_handles_ok_and_error_http_status(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    xml = "<urlset>" + "".join(f"<loc>https://www.fmind.dev{path}</loc>" for path in lh.PORTFOLIO_PATHS) + "</urlset>"

    @contextlib.contextmanager
    def fake_ok(_url: str, *, timeout: float) -> Generator[SimpleNamespace]:
        assert timeout == 30.0
        yield SimpleNamespace(status=200, read=lambda: xml.encode("utf-8"))

    monkeypatch.setattr(lh, "urlopen", fake_ok)
    lh.require_sitemap_paths("http://127.0.0.1:8098")

    @contextlib.contextmanager
    def fake_err(_url: str, *, timeout: float) -> Generator[SimpleNamespace]:
        assert timeout == 30.0
        yield SimpleNamespace(status=503, read=lambda: b"")

    monkeypatch.setattr(lh, "urlopen", fake_err)
    with pytest.raises(RuntimeError, match="HTTP 503"):
        lh.require_sitemap_paths("http://127.0.0.1:8098")


def test_inspect_report_handles_mismatched_request_and_missing_categories() -> None:
    base = "http://127.0.0.1:8098"
    audit = lh.build_audit_plan(base)[1]

    bad_req = _report("http://127.0.0.1:8098/wrong", final_url=audit.url)
    bad_req["categories"] = "invalid"
    errors, scores = lh.inspect_report(bad_req, audit, base)
    assert scores == {}
    assert any("requested URL" in err for err in errors)
    assert any("categories are missing" in err for err in errors)

    partial = _report(audit.url)
    categories = partial["categories"]
    assert isinstance(categories, dict)
    categories.pop("seo")
    missing_errors, partial_scores = lh.inspect_report(partial, audit, base)
    assert "seo" not in partial_scores
    assert any("expected category is missing: seo" in err for err in missing_errors)


def test_run_once_handles_mobile_oserror_corrupt_json_and_repeated_navstart(tmp_path: Path) -> None:
    base = "http://127.0.0.1:8098"
    mobile_audit = lh.build_audit_plan(base)[1]
    assert mobile_audit.form_factor == "mobile"
    (tmp_path / "reports").mkdir()
    tc = _toolchain(tmp_path)
    seen_commands: list[list[str]] = []

    def raise_oserror(cmd: Sequence[str], _env: Mapping[str, str] | None, _timeout: float) -> lh.ProcessResult:
        seen_commands.append(list(cmd))
        raise OSError("ENOENT")

    os_failed = lh.run_audit(mobile_audit, base, tmp_path, tc, raise_oserror)
    assert os_failed["passed"] is False
    assert "--preset=desktop" not in seen_commands[0]
    assert any("could not execute Lighthouse" in err for err in os_failed["errors"])

    def bad_json_runner(cmd: Sequence[str], _env: Mapping[str, str] | None, _timeout: float) -> lh.ProcessResult:
        out_arg = next(arg for arg in cmd if arg.startswith("--output-path="))
        Path(out_arg.removeprefix("--output-path=")).write_text("{broken", encoding="utf-8")
        return lh.ProcessResult(code=1, stdout="", stderr="chrome crashed")

    corrupt = lh.run_audit(mobile_audit, base, tmp_path, tc, bad_json_runner)
    assert corrupt["passed"] is False
    assert any("chrome crashed" in err for err in corrupt["errors"])
    assert any("did not produce valid JSON" in err for err in corrupt["errors"])

    def navstart_twice(cmd: Sequence[str], _env: Mapping[str, str] | None, _timeout: float) -> lh.ProcessResult:
        out_arg = next(arg for arg in cmd if arg.startswith("--output-path="))
        payload = _report(mobile_audit.url, runtime_error={"code": "NO_NAVSTART"})
        Path(out_arg.removeprefix("--output-path=")).write_text(json.dumps(payload), encoding="utf-8")
        return lh.ProcessResult(code=0, stdout="", stderr="")

    exhausted = lh.run_audit(mobile_audit, base, tmp_path, tc, navstart_twice)
    assert exhausted["passed"] is False
    assert any("NO_NAVSTART" in err for err in exhausted["errors"])


def test_main_local_waits_for_health_and_detects_exit_or_timeout(
    monkeypatch: pytest.MonkeyPatch,
    capsys: pytest.CaptureFixture[str],
) -> None:
    terminated: list[int] = []
    seen_urls: list[str] = []
    monkeypatch.setattr(lh, "_terminate_process_group", lambda pid, _grace: terminated.append(pid))
    monkeypatch.setattr(lh.time, "sleep", lambda _secs: None)
    monkeypatch.setattr(lh, "run_matrix", lambda url: seen_urls.append(url) or {})

    class FakeProc:
        def __init__(self, *, exit_code: int | None = None) -> None:
            self.pid = 4242
            self.returncode = exit_code
            self.waited = False

        def poll(self) -> int | None:
            return self.returncode

        def wait(self) -> int:
            self.waited = True
            return 0

    healthy_proc = FakeProc()
    monkeypatch.setattr(subprocess, "Popen", lambda *_a, **_kw: healthy_proc)
    attempts = {"count": 0}

    @contextlib.contextmanager
    def flaky_health(_url: str, *, timeout: float) -> Generator[SimpleNamespace]:
        assert timeout == 2.0
        attempts["count"] += 1
        if attempts["count"] == 1:
            raise OSError("starting")
        yield SimpleNamespace(status=200)

    monkeypatch.setattr(lh, "urlopen", flaky_health)
    assert lh.main(["--local"]) == 0
    assert seen_urls == [lh.LOCAL_BASE_URL]
    assert terminated == [4242]
    assert healthy_proc.waited is True

    crashed_proc = FakeProc(exit_code=2)
    monkeypatch.setattr(subprocess, "Popen", lambda *_a, **_kw: crashed_proc)
    assert lh.main(["--local"]) == 1
    assert "exited prematurely with code 2" in capsys.readouterr().err

    stuck_proc = FakeProc()
    monkeypatch.setattr(subprocess, "Popen", lambda *_a, **_kw: stuck_proc)
    ticks = iter([0.0, 121.0])
    monkeypatch.setattr(lh.time, "monotonic", lambda: next(ticks))
    assert lh.main(["--local"]) == 1
    assert "did not become healthy" in capsys.readouterr().err


def test_run_matrix_and_main_cli_paths(
    tmp_path: Path,
    monkeypatch: pytest.MonkeyPatch,
    capsys: pytest.CaptureFixture[str],
) -> None:
    tc = _toolchain(tmp_path)
    out_dir = Path("tmp/lighthouse-test-matrix")
    monkeypatch.setattr(lh, "discover_toolchain", lambda: tc)
    monkeypatch.setattr(lh, "require_sitemap_paths", lambda _origin: None)
    monkeypatch.setattr(lh, "PORTFOLIO_PATHS", ("/",))

    def pass_audit(
        audit: lh.AuditSpec,
        _base: str,
        _out: Path,
        _tc: lh.Toolchain,
    ) -> dict[str, object]:
        return {
            "index": audit.index,
            "path": audit.path,
            "url": audit.url,
            "formFactor": audit.form_factor,
            "passed": True,
            "scores": dict.fromkeys(lh.CATEGORIES, 1.0),
            "errors": [],
            "artifact": audit.artifact,
        }

    try:
        monkeypatch.setattr(lh, "run_audit", pass_audit)
        summary = lh.run_matrix("http://127.0.0.1:8098", output_directory=out_dir)
        assert summary["status"] == "passed"
        assert summary["passedAudits"] == 2
        resolved = lh.resolve_artifact_directory(out_dir)
        assert (resolved / "plan.json").is_file()
        assert (resolved / "summary.json").is_file()
        assert "## Failures" not in (resolved / "summary.md").read_text(encoding="utf-8")

        def fail_audit(
            audit: lh.AuditSpec,
            _base: str,
            _out: Path,
            _tc: lh.Toolchain,
        ) -> dict[str, object]:
            return {
                "index": audit.index,
                "path": audit.path,
                "url": audit.url,
                "formFactor": audit.form_factor,
                "passed": False,
                "scores": dict.fromkeys(lh.CATEGORIES, 0.9),
                "errors": ["seo score is 0.9"],
                "artifact": audit.artifact,
            }

        monkeypatch.setattr(lh, "run_audit", fail_audit)
        with pytest.raises(RuntimeError, match="failed in 2 audit"):
            lh.run_matrix("http://127.0.0.1:8098", output_directory=out_dir)
        assert "failed 1 desktop /" in capsys.readouterr().err
    finally:
        lh.shutil.rmtree(lh.resolve_artifact_directory(out_dir), ignore_errors=True)

    called_urls: list[str] = []
    monkeypatch.setattr(lh, "run_matrix", lambda url: called_urls.append(url) or {})
    assert lh.main(["--base-url", "https://www.fmind.dev"]) == 0
    assert called_urls == ["https://www.fmind.dev"]

    @contextlib.contextmanager
    def fake_server() -> Generator[str]:
        yield "http://127.0.0.1:8098"

    monkeypatch.setattr(lh, "_local_server", fake_server)
    assert lh.main(["--local"]) == 0
    assert called_urls[-1] == "http://127.0.0.1:8098"

    def fail_matrix(_url: str) -> dict[str, object]:
        raise RuntimeError("strict qualification failed")

    monkeypatch.setattr(lh, "run_matrix", fail_matrix)
    assert lh.main(["--base-url", "https://www.fmind.dev"]) == 1
    assert "strict qualification failed" in capsys.readouterr().err
