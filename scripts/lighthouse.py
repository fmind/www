"""Run the strict Lighthouse portfolio qualification matrix with pinned Playwright Chromium."""

import argparse
import contextlib
import json
import os
import re
import shutil
import signal
import subprocess
import sys
import time
from collections.abc import Callable, Generator, Mapping, Sequence
from dataclasses import dataclass
from pathlib import Path
from statistics import median
from typing import Any
from urllib.error import URLError
from urllib.parse import urljoin, urlparse
from urllib.request import urlopen

LIGHTHOUSE_VERSION = "13.5.0"
AUDIT_TIMEOUT_SECONDS = 150.0
MAX_AUDIT_ATTEMPTS = 2
PERFORMANCE_RUNS = 3
PROCESS_OUTPUT_LIMIT = 64 * 1024
FAILURE_DETAIL_LIMIT = 2 * 1024
LOCAL_PORT = 8098
LOCAL_BASE_URL = f"http://127.0.0.1:{LOCAL_PORT}"
CATEGORIES = ("performance", "accessibility", "best-practices", "seo", "agentic-browsing")
FORM_FACTORS = ("desktop", "mobile")
REPOSITORY_ROOT = Path(__file__).resolve().parent.parent
TMP_ROOT = REPOSITORY_ROOT / "tmp"
OUTPUT_DIRECTORY = TMP_ROOT / "lighthouse"
PORTFOLIO_PATHS = (
    "/",
    "/connect",
    "/privacy",
    "/agents",
    "/articles/",
    "/news/",
    "/sites/",
    "/sites/llm-self-hosting/",
    "/sites/mcp-context-cost/",
)

_ANSI_RE = re.compile(r"\x1b\[[0-?]*[ -/]*[@-~]")
_LOC_RE = re.compile(r"<loc>\s*([^<\s]+)\s*</loc>")


@dataclass(frozen=True, slots=True)
class ProcessResult:
    code: int | None
    stdout: str
    stderr: str
    timed_out: bool = False


@dataclass(frozen=True, slots=True)
class Toolchain:
    lighthouse_version: str
    playwright_version: str
    chromium_path: str


@dataclass(frozen=True, slots=True)
class AuditSpec:
    index: int
    path: str
    url: str
    form_factor: str
    artifact: str


type ProcessRunner = Callable[[Sequence[str], Mapping[str, str] | None, float], ProcessResult]


def normalize_base_url(value: str) -> str:
    """Validate that `value` is a bare http(s) origin without credentials, path, query, or fragment."""
    parsed = urlparse(value)
    if parsed.scheme not in {"http", "https"} or not parsed.netloc:
        raise ValueError(f"invalid base URL {value!r}: must be an http or https origin")
    if parsed.username or parsed.password:
        raise ValueError("base URL must not contain credentials")
    if parsed.path not in {"", "/"} or parsed.query or parsed.fragment:
        raise ValueError("base URL must be an origin without a path, query, or fragment")
    return f"{parsed.scheme}://{parsed.netloc}"


def resolve_artifact_directory(output_directory: Path) -> Path:
    resolved = (REPOSITORY_ROOT / output_directory).resolve()
    if not resolved.is_relative_to(TMP_ROOT.resolve()) or resolved == TMP_ROOT.resolve():
        raise ValueError("artifact directory must resolve inside this repository's ignored tmp/ directory")
    return resolved


def prepare_artifact_directories(output_directory: Path = OUTPUT_DIRECTORY) -> tuple[Path, Path]:
    resolved = resolve_artifact_directory(output_directory)
    reports = resolved / "reports"
    shutil.rmtree(reports, ignore_errors=True)
    reports.mkdir(parents=True, exist_ok=True)
    return resolved, reports


def _terminate_process_group(pid: int, grace_seconds: float) -> None:
    with contextlib.suppress(ProcessLookupError):
        os.killpg(pid, signal.SIGTERM)
    deadline = time.monotonic() + grace_seconds
    while time.monotonic() < deadline:
        try:
            os.killpg(pid, 0)
        except ProcessLookupError:
            return
        time.sleep(0.05)
    with contextlib.suppress(ProcessLookupError):
        os.killpg(pid, signal.SIGKILL)


def run_process(
    command: Sequence[str],
    env: Mapping[str, str] | None = None,
    timeout: float = 30.0,
    *,
    kill_grace: float = 5.0,
) -> ProcessResult:
    """Run one command in its own POSIX session so timeouts also kill Chromium descendants."""
    process = subprocess.Popen(  # noqa: S603 - fixed executable argv, never shell=True
        list(command),
        cwd=REPOSITORY_ROOT,
        env=dict(os.environ) if env is None else dict(env),
        stdin=subprocess.DEVNULL,
        stdout=subprocess.PIPE,
        stderr=subprocess.PIPE,
        text=True,
        start_new_session=True,
    )
    try:
        stdout, stderr = process.communicate(timeout=timeout)
        return ProcessResult(
            code=process.returncode,
            stdout=stdout[-PROCESS_OUTPUT_LIMIT:],
            stderr=stderr[-PROCESS_OUTPUT_LIMIT:],
        )
    except subprocess.TimeoutExpired:
        _terminate_process_group(process.pid, kill_grace)
        stdout, stderr = process.communicate()
        return ProcessResult(
            code=process.returncode,
            stdout=stdout[-PROCESS_OUTPUT_LIMIT:],
            stderr=stderr[-PROCESS_OUTPUT_LIMIT:],
            timed_out=True,
        )


def process_failure(label: str, result: ProcessResult) -> str:
    ending = "timed out" if result.timed_out else f"exited with code {result.code}"
    output = _ANSI_RE.sub("", result.stderr.strip() or result.stdout.strip())
    detail = f"…{output[-FAILURE_DETAIL_LIMIT:]}" if len(output) > FAILURE_DETAIL_LIMIT else output
    return f"{label} {ending}: {detail}" if detail else f"{label} {ending}"


def discover_toolchain(runner: ProcessRunner = run_process) -> Toolchain:
    lh = runner(("lighthouse", "--version"), None, 30.0)
    if lh.code != 0:
        raise RuntimeError(process_failure("lighthouse --version", lh))
    lh_version = lh.stdout.strip()
    if lh_version != LIGHTHOUSE_VERSION:
        raise RuntimeError(f"Lighthouse {LIGHTHOUSE_VERSION} is required, got {lh_version!r}")

    where = runner(("mise", "where", "npm:playwright"), None, 30.0)
    if where.code != 0:
        raise RuntimeError(process_failure("mise where npm:playwright", where))
    pw_root = Path(where.stdout.strip())
    if not pw_root.is_absolute() or "\n" in where.stdout.strip():
        raise RuntimeError(f"invalid Playwright path from mise: {where.stdout.strip()!r}")

    pkg = json.loads((pw_root / "node_modules" / "playwright" / "package.json").read_text(encoding="utf-8"))
    pw_version = pkg.get("version")
    if not isinstance(pw_version, str):
        raise RuntimeError("Playwright package version is missing")

    node_env = {**os.environ, "NODE_PATH": str(pw_root / "node_modules")}
    chrome_probe = runner(
        ("node", "-e", 'console.log(require("playwright").chromium.executablePath())'),
        node_env,
        30.0,
    )
    if chrome_probe.code != 0:
        raise RuntimeError(process_failure("resolve Playwright Chromium", chrome_probe))
    chromium_path = chrome_probe.stdout.strip()
    if not Path(chromium_path).is_absolute() or not os.access(chromium_path, os.X_OK):
        raise RuntimeError("pinned Playwright Chromium is not installed; run `mise run install:browser`")
    return Toolchain(lighthouse_version=lh_version, playwright_version=pw_version, chromium_path=chromium_path)


def _fetch_text(url: str) -> str:
    with urlopen(url, timeout=30.0) as response:  # noqa: S310 - scheme validated as http/https by normalize_base_url
        if response.status >= 400:
            raise RuntimeError(f"sitemap returned HTTP {response.status}")
        return bytes(response.read()).decode("utf-8")


def require_sitemap_paths(base_url: str, fetcher: Callable[[str], str] = _fetch_text) -> None:
    try:
        xml = fetcher(f"{base_url}/sitemap.xml")
    except (OSError, URLError) as error:
        raise RuntimeError(f"could not fetch sitemap: {error}") from error
    listed = {urlparse(match.group(1)).path for match in _LOC_RE.finditer(xml)}
    for pathname in PORTFOLIO_PATHS:
        if pathname not in listed:
            raise RuntimeError(f"required path is missing from sitemap: {pathname}")


def _path_key(pathname: str) -> str:
    if pathname == "/":
        return "home"
    return re.sub(r"[^a-zA-Z0-9]+", "-", pathname.strip("/")).lower()


def build_audit_plan(base_url: str) -> list[AuditSpec]:
    audits: list[AuditSpec] = []
    for pathname in PORTFOLIO_PATHS:
        for form_factor in FORM_FACTORS:
            index = len(audits) + 1
            audits.append(
                AuditSpec(
                    index=index,
                    path=pathname,
                    url=urljoin(f"{base_url}/", pathname.lstrip("/")),
                    form_factor=form_factor,
                    artifact=f"reports/{index:03d}-{_path_key(pathname)}-{form_factor}.json",
                )
            )
    return audits


def _write_text_atomic(path: Path, contents: str) -> None:
    temporary = path.with_name(f"{path.name}.tmp")
    temporary.write_text(contents, encoding="utf-8")
    temporary.replace(path)


def inspect_report(report: object, audit: AuditSpec, base_url: str) -> tuple[list[str], dict[str, float | None]]:
    errors: list[str] = []
    scores: dict[str, float | None] = {}
    if not isinstance(report, dict):
        return ["Lighthouse output is not a JSON object"], scores
    if report.get("lighthouseVersion") != LIGHTHOUSE_VERSION:
        errors.append(f"report Lighthouse version is {report.get('lighthouseVersion')!r}")
    if runtime_error := report.get("runtimeError"):
        errors.append(f"Lighthouse runtime error: {json.dumps(runtime_error)}")

    expected = urlparse(audit.url)
    origin = urlparse(base_url)
    requested = urlparse(report["requestedUrl"]) if isinstance(report.get("requestedUrl"), str) else None
    raw_final = report.get("finalDisplayedUrl") or report.get("finalUrl")
    final = urlparse(raw_final) if isinstance(raw_final, str) else None
    if requested is None or requested.geturl() != expected.geturl():
        errors.append(f"report requested URL does not match {expected.geturl()}")
    if (
        final is None
        or (final.scheme, final.netloc) != (origin.scheme, origin.netloc)
        or final.path != expected.path
        or final.query != expected.query
        or final.fragment
    ):
        errors.append(f"report final URL escaped or changed the audited page: {raw_final or 'missing'}")

    categories = report.get("categories")
    if not isinstance(categories, dict):
        errors.append("report categories are missing or invalid")
        return errors, scores
    errors.extend(f"unexpected category: {name}" for name in categories if name not in CATEGORIES)
    for name in CATEGORIES:
        if name not in categories:
            errors.append(f"expected category is missing: {name}")
            continue
        entry = categories[name]
        raw_score = entry.get("score") if isinstance(entry, dict) else None
        score = float(raw_score) if isinstance(raw_score, (int, float)) and not isinstance(raw_score, bool) else None
        scores[name] = score
        if score != 1.0:
            errors.append(f"{name} score is {score!r}, expected 1")
    return errors, scores


def _run_once(
    audit: AuditSpec,
    artifact: str,
    base_url: str,
    output_dir: Path,
    toolchain: Toolchain,
    runner: ProcessRunner,
) -> dict[str, Any]:
    report_path = output_dir / artifact
    temp_path = report_path.with_name(f"{report_path.name}.tmp")
    args = [
        "lighthouse",
        audit.url,
        "--output=json",
        f"--output-path={temp_path}",
        f"--only-categories={','.join(CATEGORIES)}",
        "--chrome-flags=--headless=new",
        "--no-enable-error-reporting",
        "--disable-full-page-screenshot",
        "--locale=en-US",
        "--max-wait-for-load=45000",
    ]
    if audit.form_factor == "desktop":
        args.append("--preset=desktop")
    env = {**os.environ, "CHROME_PATH": toolchain.chromium_path, "FORCE_COLOR": "0", "NO_COLOR": "1"}

    last_run: dict[str, Any] = {}
    for _ in range(MAX_AUDIT_ATTEMPTS):
        report_path.unlink(missing_ok=True)
        temp_path.unlink(missing_ok=True)
        try:
            proc = runner(args, env, AUDIT_TIMEOUT_SECONDS)
        except OSError as error:
            return {
                "passed": False,
                "scores": {},
                "errors": [f"could not execute Lighthouse: {error}"],
                "artifact": None,
            }
        exec_errors = [] if proc.code == 0 else [process_failure("lighthouse", proc)]
        try:
            report = json.loads(temp_path.read_text(encoding="utf-8"))
            temp_path.replace(report_path)
        except (OSError, json.JSONDecodeError) as error:
            temp_path.unlink(missing_ok=True)
            return {
                "passed": False,
                "scores": {},
                "errors": [*exec_errors, f"Lighthouse did not produce valid JSON: {error}"],
                "artifact": None,
            }
        inspected_errors, scores = inspect_report(report, audit, base_url)
        errors = [*exec_errors, *inspected_errors]
        last_run = {"passed": not errors, "scores": scores, "errors": errors, "artifact": artifact}
        runtime_err = report.get("runtimeError") if isinstance(report, dict) else None
        if last_run["passed"] or not (isinstance(runtime_err, dict) and runtime_err.get("code") == "NO_NAVSTART"):
            return last_run
    return last_run


def _is_performance_only_miss(run: Mapping[str, Any]) -> bool:
    scores = run["scores"]
    perf = scores.get("performance")
    return (
        len(run["errors"]) == 1
        and isinstance(perf, float)
        and perf < 1.0
        and all(scores.get(cat) == 1.0 for cat in CATEGORIES if cat != "performance")
    )


def run_audit(
    audit: AuditSpec,
    base_url: str,
    output_dir: Path,
    toolchain: Toolchain,
    runner: ProcessRunner = run_process,
) -> dict[str, Any]:
    base_fields = {
        "index": audit.index,
        "path": audit.path,
        "url": audit.url,
        "formFactor": audit.form_factor,
    }
    first = _run_once(audit, audit.artifact, base_url, output_dir, toolchain, runner)
    if first["passed"] or not _is_performance_only_miss(first):
        return {**base_fields, **first}

    runs = [first]
    for run_num in range(2, PERFORMANCE_RUNS + 1):
        artifact = audit.artifact.removesuffix(".json") + f"-performance-run-{run_num}.json"
        runs.append(_run_once(audit, artifact, base_url, output_dir, toolchain, runner))

    perf_runs = [{"artifact": r["artifact"], "score": r["scores"].get("performance")} for r in runs]
    perf_scores = [r["score"] for r in perf_runs]
    invalid = [
        f"performance run {offset}: {err}"
        for offset, run in enumerate(runs, 1)
        if not (run["passed"] or _is_performance_only_miss(run))
        for err in run["errors"]
    ]
    perf_median = float(median(perf_scores)) if not invalid else None
    if invalid:
        errors = [f"performance runs {perf_scores} have no valid median", *invalid]
    elif perf_median != 1.0:
        errors = [f"performance median is {perf_median} over runs {perf_scores}, expected 1"]
    else:
        errors = []
    return {
        **base_fields,
        "passed": not errors,
        "scores": {
            **first["scores"],
            "performance": perf_median if perf_median is not None else first["scores"]["performance"],
        },
        "errors": errors,
        "artifact": first["artifact"],
        "performanceRuns": perf_runs,
        "performanceMedian": perf_median,
    }


def summarize(manifest: Mapping[str, Any], results: Sequence[Mapping[str, Any]], status: str) -> dict[str, Any]:
    categories: dict[str, dict[str, Any]] = {}
    for cat in CATEGORIES:
        observed = [r["scores"][cat] for r in results if isinstance(r["scores"].get(cat), float)]
        categories[cat] = {
            "observed": len(observed),
            "perfect": sum(score == 1.0 for score in observed),
            "minimum": min(observed) if observed else None,
        }
    failures = [
        {
            "index": r["index"],
            "path": r["path"],
            "formFactor": r["formFactor"],
            "artifact": r["artifact"],
            "errors": r["errors"],
            **({"performanceRuns": r["performanceRuns"]} if "performanceRuns" in r else {}),
        }
        for r in results
        if not r["passed"]
    ]
    reruns = [
        {
            "index": r["index"],
            "path": r["path"],
            "formFactor": r["formFactor"],
            "passed": r["passed"],
            "performanceMedian": r["performanceMedian"],
            "performanceRuns": r["performanceRuns"],
        }
        for r in results
        if "performanceRuns" in r
    ]
    return {
        "schemaVersion": 1,
        "status": status,
        "baseUrl": manifest["baseUrl"],
        "lighthouseVersion": manifest["lighthouseVersion"],
        "playwrightVersion": manifest["playwrightVersion"],
        "chromiumPath": manifest["chromiumPath"],
        "categories": categories,
        "plannedAudits": len(manifest["audits"]),
        "completedAudits": len(results),
        "passedAudits": sum(bool(r["passed"]) for r in results),
        "failedAudits": len(failures),
        "failures": failures,
        "performanceReruns": reruns,
        "results": list(results),
    }


def render_summary(summary: Mapping[str, Any]) -> str:
    lines = [
        "# Lighthouse qualification summary",
        "",
        f"- Status: **{summary['status']}**",
        f"- Base URL: {summary['baseUrl']}",
        f"- Completed: {summary['completedAudits']}/{summary['plannedAudits']}",
        f"- Passed: {summary['passedAudits']}",
        f"- Failed: {summary['failedAudits']}",
        "",
        "| Category | Perfect / observed | Minimum |",
        "| --- | ---: | ---: |",
    ]
    for category, data in summary["categories"].items():
        minimum = "n/a" if data["minimum"] is None else str(data["minimum"])
        lines.append(f"| {category} | {data['perfect']} / {data['observed']} | {minimum} |")
    if summary["performanceReruns"]:
        lines.extend(["", "## Performance medians", ""])
        for audit in summary["performanceReruns"]:
            scores = ", ".join(str(r["score"]) for r in audit["performanceRuns"])
            verdict = "passed" if audit["passed"] else "failed"
            lines.append(
                f"- {audit['index']}: {audit['formFactor']} {audit['path']} - runs {scores}; median {audit['performanceMedian']}; {verdict}"
            )
    if summary["failures"]:
        lines.extend(["", "## Failures", ""])
        for failure in summary["failures"]:
            reason = "; ".join(failure["errors"]).replace("\n", " ").replace("|", "\\|")
            lines.append(f"- {failure['index']}: {failure['formFactor']} {failure['path']} - {reason}")
    return "\n".join(lines) + "\n"


def _write_summary(
    output_dir: Path, manifest: Mapping[str, Any], results: Sequence[Mapping[str, Any]], status: str
) -> dict[str, Any]:
    summary = summarize(manifest, results, status)
    _write_text_atomic(output_dir / "summary.json", json.dumps(summary, indent=2) + "\n")
    _write_text_atomic(output_dir / "summary.md", render_summary(summary))
    return summary


@contextlib.contextmanager
def _local_server(port: int = LOCAL_PORT) -> Generator[str]:
    base_url = f"http://127.0.0.1:{port}"
    env = {**os.environ, "PORT": str(port), "ENVIRONMENT": "production"}
    process = subprocess.Popen(
        ["uv", "run", "--locked", "--no-dev", "www"],  # noqa: S607 - uv from PATH
        cwd=REPOSITORY_ROOT,
        env=env,
        stdin=subprocess.DEVNULL,
        stdout=subprocess.DEVNULL,
        stderr=subprocess.DEVNULL,
        start_new_session=True,
    )
    try:
        deadline = time.monotonic() + 120.0
        while time.monotonic() < deadline:
            if process.poll() is not None:
                raise RuntimeError(f"local server exited prematurely with code {process.returncode}")
            try:
                with urlopen(f"{base_url}/health", timeout=2.0) as resp:  # noqa: S310 - loopback http health check
                    if resp.status == 200:
                        break
            except OSError:
                time.sleep(0.25)
        else:
            raise RuntimeError(f"local server did not become healthy on {base_url}/health within 120s")
        yield base_url
    finally:
        _terminate_process_group(process.pid, 5.0)
        process.wait()


def run_matrix(base_url: str, *, output_directory: Path = OUTPUT_DIRECTORY) -> dict[str, Any]:
    origin = normalize_base_url(base_url)
    toolchain = discover_toolchain()
    require_sitemap_paths(origin)
    audits = build_audit_plan(origin)
    output_dir, _ = prepare_artifact_directories(output_directory)
    manifest = {
        "schemaVersion": 1,
        "baseUrl": origin,
        "sitemapUrl": f"{origin}/sitemap.xml",
        "lighthouseVersion": toolchain.lighthouse_version,
        "playwrightVersion": toolchain.playwright_version,
        "chromiumPath": toolchain.chromium_path,
        "categories": list(CATEGORIES),
        "portfolioPaths": list(PORTFOLIO_PATHS),
        "audits": [
            {"index": a.index, "path": a.path, "url": a.url, "formFactor": a.form_factor, "artifact": a.artifact}
            for a in audits
        ],
    }
    _write_text_atomic(output_dir / "plan.json", json.dumps(manifest, indent=2) + "\n")
    results: list[dict[str, Any]] = []
    _write_summary(output_dir, manifest, results, "running")
    for audit in audits:
        sys.stdout.write(f"[{audit.index}/{len(audits)}] {audit.form_factor}: {audit.path}\n")
        results.append(run_audit(audit, origin, output_dir, toolchain))
        _write_summary(output_dir, manifest, results, "running")
    failed = any(not r["passed"] for r in results)
    summary = _write_summary(output_dir, manifest, results, "failed" if failed else "passed")
    sys.stdout.write(
        f"Lighthouse qualification {summary['status']}: {summary['passedAudits']}/{summary['plannedAudits']} audits passed.\n"
    )
    if failed:
        for failure in summary["failures"]:
            sys.stderr.write(
                f"lighthouse: failed {failure['index']} {failure['formFactor']} {failure['path']}: {failure['errors']}\n"
            )
        raise RuntimeError(f"strict Lighthouse qualification failed in {summary['failedAudits']} audit(s)")
    return summary


def main(argv: Sequence[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description=__doc__, allow_abbrev=False, suggest_on_error=True)
    group = parser.add_mutually_exclusive_group(required=True)
    group.add_argument("--base-url", help="Candidate origin to audit (http or https without path/query)")
    group.add_argument(
        "--local", action="store_true", help=f"Start a temporary local server on :{LOCAL_PORT} and audit it"
    )
    args = parser.parse_args(argv)
    try:
        if args.local:
            with _local_server() as local_url:
                run_matrix(local_url)
        else:
            run_matrix(args.base_url)
    except (RuntimeError, ValueError) as error:
        sys.stderr.write(f"lighthouse: {error}\n")
        return 1
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
