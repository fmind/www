"""Docker command runner, image/container parsers, and read-only runtime probe for image smoke tests."""

import json
import os
import re
import signal
import subprocess
from collections.abc import Callable, Generator, Sequence
from contextlib import contextmanager
from dataclasses import dataclass
from pathlib import Path
from tempfile import TemporaryFile
from typing import Protocol

# This is a repository qualification command, so resolve its artifact from the
# task working directory rather than from an editable-install source path. mise.toml
# sets IMAGE_ARCHIVE for build:image and check:image; this default only serves runs
# outside mise.
IMAGE_ARCHIVE = Path("tmp/www-image.tar")
# Mirrors the mise `IMAGE_PLATFORM` default; local archives follow the host override.
_DEFAULT_IMAGE_PLATFORM = "linux/amd64"
_IMAGE_PLATFORM = re.compile(r"linux/(amd64|arm64)\Z")
CONTAINER_PORT = 8080
EXPECTED_UID = 65532
HEALTH_TIMEOUT_SECONDS = 120
COMMAND_OUTPUT_LIMIT = 16 * 1024
# Image IDs and repository digests share the same SHA-256 form.
_IMAGE_DIGEST = re.compile(r"sha256:[0-9a-f]{64}\Z")
_IMAGE_REFERENCE_CHARS = re.compile(r"[A-Za-z0-9][A-Za-z0-9_./:@-]*\Z")
_CONTAINER_ID = re.compile(r"[0-9a-f]{12,64}\Z")
_READ_ONLY_FILE_PROBE = """\
import errno
import importlib.util
import os
import stat
from pathlib import Path

for root in (Path("/usr"), Path("/python")):
    if not root.exists():
        continue
    for path in root.rglob("*"):
        if not path.is_symlink() and path.is_file() and path.stat().st_mode & (stat.S_ISUID | stat.S_ISGID):
            raise SystemExit(4)

if Path("/bin/sh").exists():
    raise SystemExit(5)

spec = importlib.util.find_spec("www.app")
app_path = Path(spec.origin) if spec and spec.origin else Path("/missing-app")
paths = (
    app_path,
    next(Path("/app/content/articles").glob("*.md"), Path("/missing-content")),
    Path("/app/static/dist/styles.css"),
)
for path in paths:
    if not path.is_file():
        raise SystemExit(2)
    try:
        descriptor = os.open(path, os.O_WRONLY | os.O_APPEND)
    except OSError as error:
        if error.errno in {errno.EACCES, errno.EPERM, errno.EROFS}:
            continue
        raise
    os.close(descriptor)
    raise SystemExit(3)
"""


class SmokeError(RuntimeError):
    """A safe, user-facing image qualification failure."""


class TerminationRequestedError(SmokeError):
    """A termination signal received while a container may be running."""

    def __init__(self, signal_number: int) -> None:
        self.signal_number = signal_number
        super().__init__(f"received {signal.Signals(signal_number).name}")


@dataclass(frozen=True, slots=True)
class CommandResult:
    """Bounded output from one argument-vector process invocation."""

    returncode: int
    output: str


class Runner(Protocol):
    """Narrow command seam used by Docker-free unit tests."""

    def run(self, arguments: Sequence[str], *, timeout: float, check: bool = True) -> CommandResult: ...


class SubprocessRunner:
    """Run commands without a shell while retaining only a bounded output tail."""

    def run(self, arguments: Sequence[str], *, timeout: float, check: bool = True) -> CommandResult:
        if not arguments:
            raise ValueError("command arguments must not be empty")
        label = " ".join(arguments[:2])
        with TemporaryFile() as output:
            process = subprocess.Popen(  # noqa: S603 - every caller supplies fixed Docker argv.
                tuple(arguments),
                stdin=subprocess.DEVNULL,
                stdout=output,
                stderr=subprocess.STDOUT,
                shell=False,
            )
            try:
                returncode = process.wait(timeout=timeout)
            except subprocess.TimeoutExpired as error:
                _terminate_process(process)
                raise SmokeError(f"{label} timed out after {timeout:g} seconds") from error
            except BaseException:
                _terminate_process(process)
                raise

            size = output.tell()
            output.seek(max(0, size - COMMAND_OUTPUT_LIMIT))
            bounded_output = output.read(COMMAND_OUTPUT_LIMIT).decode("utf-8", errors="replace")

        if check and returncode != 0:
            # Docker diagnostics may echo credentials from a misconfigured host;
            # keep the public failure bounded to the command and exit status.
            raise SmokeError(f"{label} failed with exit code {returncode}")
        return CommandResult(returncode=returncode, output=bounded_output)


def _terminate_process(process: subprocess.Popen[bytes]) -> None:
    if process.poll() is not None:
        return
    process.terminate()
    try:
        process.wait(timeout=3)
    except subprocess.TimeoutExpired:
        process.kill()
        process.wait(timeout=3)


def parse_loaded_reference(output: str) -> str:
    """Extract exactly one image reference reported by `docker image load`."""
    prefixes = ("Loaded image: ", "Loaded image ID: ")
    references = {
        line.removeprefix(prefix).strip()
        for line in output.splitlines()
        for prefix in prefixes
        if line.startswith(prefix)
    }
    if not references:
        raise SmokeError("docker image load did not report a loaded image reference")
    if len(references) != 1:
        raise SmokeError("docker image load reported multiple image references")
    reference = references.pop()
    if not reference or len(reference) > 512 or any(character.isspace() for character in reference):
        raise SmokeError("docker image load reported an invalid image reference")
    return reference


def validate_image_reference(reference: str) -> None:
    """Ensure the target image reference is safe and well-formed."""
    if not reference or len(reference) > 512 or any(character.isspace() for character in reference):
        raise SmokeError("invalid image reference")
    if not _IMAGE_REFERENCE_CHARS.fullmatch(reference):
        raise SmokeError(f"image reference contains invalid characters: {reference!r}")
    if "@" in reference:
        repository, _, digest = reference.rpartition("@")
        if not repository or not _IMAGE_DIGEST.fullmatch(digest):
            raise SmokeError(f"invalid image digest: {digest}")


def image_platform() -> str:
    """Read the Docker platform shared with the mise image tasks, rejecting anything but Linux amd64/arm64."""
    platform = os.environ.get("IMAGE_PLATFORM") or _DEFAULT_IMAGE_PLATFORM
    if not _IMAGE_PLATFORM.fullmatch(platform):
        raise SmokeError(f"IMAGE_PLATFORM must be linux/amd64 or linux/arm64, got {platform!r}")
    return platform


def _is_archive_target(target: str | Path | None) -> bool:
    if target is None:
        return True
    path = Path(target)
    return path.suffix == ".tar" or path.is_file()


def resolve_image_id(runner: Runner, target: str | Path | None = None) -> str:
    """Resolve the immutable Docker image ID from an archive or remote reference."""
    if _is_archive_target(target):
        archive_path = Path(target if target is not None else os.environ.get("IMAGE_ARCHIVE") or IMAGE_ARCHIVE)
        if archive_path.is_symlink() or not archive_path.is_file():
            raise SmokeError(f"{archive_path} is missing; run mise run check:image first")
        load = runner.run(("docker", "image", "load", "--input", os.fspath(archive_path)), timeout=120)
        reference = parse_loaded_reference(load.output)
        return parse_image_id(
            runner.run(("docker", "image", "inspect", "--format", "{{.Id}}", reference), timeout=30).output
        )

    image_reference = str(target).strip()
    validate_image_reference(image_reference)
    runner.run(("docker", "pull", "--platform", image_platform(), image_reference), timeout=180)
    return parse_image_id(
        runner.run(("docker", "image", "inspect", "--format", "{{.Id}}", image_reference), timeout=30).output
    )


def parse_image_id(output: str) -> str:
    """Require one immutable Docker image ID."""
    image_id = output.strip()
    if not _IMAGE_DIGEST.fullmatch(image_id):
        raise SmokeError("docker image inspect did not return a valid image ID")
    return image_id


def parse_configured_user(output: str) -> tuple[int, int]:
    """Require the image's configured numeric UID and GID to be 65532 (distroless nonroot)."""
    expected = f"{EXPECTED_UID}:{EXPECTED_UID}"
    try:
        value = json.loads(output)
    except json.JSONDecodeError as error:
        raise SmokeError(f"image runtime user must be configured as {expected}") from error
    if value != expected:
        raise SmokeError(f"image runtime user must be configured as {expected}")
    return EXPECTED_UID, EXPECTED_UID


def parse_container_id(output: str) -> str:
    """Require the detached container ID without exposing Docker output."""
    container_id = output.strip()
    if not _CONTAINER_ID.fullmatch(container_id):
        raise SmokeError("docker run did not return a valid container ID")
    return container_id


def parse_published_port(output: str) -> int:
    """Require one Docker-assigned TCP port bound only to IPv4 loopback."""
    lines = [line.strip() for line in output.splitlines() if line.strip()]
    if len(lines) != 1:
        raise SmokeError("docker did not report exactly one published port")
    host, separator, raw_port = lines[0].rpartition(":")
    if separator != ":" or host != "127.0.0.1" or not raw_port.isascii() or not raw_port.isdecimal():
        raise SmokeError("docker published port must use 127.0.0.1")
    port = int(raw_port)
    if not 1 <= port <= 65535:
        raise SmokeError("docker published port must be between 1 and 65535")
    return port


@contextmanager
def container_guard(runner: Runner, name: str) -> Generator[None]:
    """Force-remove the uniquely named container on every exit path."""
    body_error: BaseException | None = None
    try:
        yield
    except BaseException as error:
        body_error = error
        raise
    finally:
        try:
            result = runner.run(
                ("docker", "container", "rm", "--force", "--volumes", name),
                timeout=30,
                check=False,
            )
            if result.returncode != 0:
                raise SmokeError("could not remove smoke container")
        except SmokeError as cleanup_error:
            if body_error is None:
                raise
            body_error.add_note(str(cleanup_error))


def wait_for_health(
    probe: Callable[[], None],
    is_running: Callable[[], bool],
    *,
    timeout_seconds: float,
    interval_seconds: float,
    monotonic: Callable[[], float],
    sleep: Callable[[float], None],
) -> None:
    """Poll a health probe until success, container exit, or the fixed deadline."""
    deadline = monotonic() + timeout_seconds
    while True:
        try:
            probe()
            return
        except OSError, SmokeError:
            if not is_running():
                raise SmokeError("container exited before becoming healthy") from None

        remaining = deadline - monotonic()
        if remaining <= 0:
            raise SmokeError(f"container did not become healthy within {timeout_seconds:g} seconds")
        sleep(min(interval_seconds, remaining))


def container_is_running(runner: Runner, name: str) -> bool:
    result = runner.run(
        ("docker", "container", "inspect", "--format", "{{json .State.Running}}", name),
        timeout=10,
        check=False,
    )
    return result.returncode == 0 and result.output.strip() == "true"


def assert_runtime_read_only(runner: Runner, name: str) -> None:
    """Prove immutable application files and the absence of privileged helpers."""
    result = runner.run(
        ("docker", "container", "exec", name, "python", "-c", _READ_ONLY_FILE_PROBE),
        timeout=30,
        check=False,
    )
    if result.returncode == 3:
        raise SmokeError("runtime user can write application code, content, or static assets")
    if result.returncode == 4:
        raise SmokeError("runtime image contains setuid or setgid helpers")
    if result.returncode == 5:
        raise SmokeError("runtime image contains a shell")
    if result.returncode != 0:
        raise SmokeError("runtime write-protection probe failed")
