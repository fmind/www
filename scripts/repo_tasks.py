"""Small repository task helpers for formatting and optional workstation Vale checks."""

import argparse
import os
import shutil
import subprocess
import sys
from collections.abc import Sequence
from pathlib import Path


def _run(command: Sequence[str]) -> int:
    return subprocess.run(command, check=False).returncode  # noqa: S603 - fixed CLI invocations without a shell


def _format_python(files: Sequence[str]) -> int:
    targets = list(files)
    code = _run(["uv", "run", "--locked", "ruff", "check", "--select=I", "--fix", "--force-exclude", "--", *targets])
    if code:
        return code
    return _run(["uv", "run", "--locked", "ruff", "format", "--force-exclude", "--", *targets])


def _format_tofu(files: Sequence[str]) -> int:
    # Without files, format infra/ (tofu fmt rejects other HCL such as infra/.tflint.hcl).
    targets = list(files) or ["infra"]
    return _run(["tofu", "fmt", "-recursive", "--", *targets])


def _check_vale(files: Sequence[str]) -> int:
    config_root = Path(os.environ.get("XDG_CONFIG_HOME") or Path.home() / ".config")
    config = config_root / "vale" / ".vale.ini"
    if shutil.which("vale") is None or not config.is_file():
        sys.stdout.write(f"check:vale: skipping (requires workstation vale and {config})\n")
        return 0
    targets = list(files) or ["README.md"]
    return _run(["vale", "--no-global", "--config", str(config), "--output=line", "--", *targets])


def main(argv: Sequence[str] | None = None) -> int:
    parser = argparse.ArgumentParser(prog="python -m scripts.repo_tasks", description=__doc__, allow_abbrev=False)
    sub = parser.add_subparsers(dest="command", required=True)
    for name in ("format-python", "format-tofu", "check-vale"):
        cmd = sub.add_parser(name, allow_abbrev=False)
        cmd.add_argument("files", nargs="*")
    args = parser.parse_args(argv)
    if args.command == "format-python":
        return _format_python(args.files)
    if args.command == "format-tofu":
        return _format_tofu(args.files)
    return _check_vale(args.files)


if __name__ == "__main__":
    raise SystemExit(main())
