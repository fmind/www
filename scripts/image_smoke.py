"""Smoke-test the already-built production image archive through Docker."""

import argparse
import asyncio
import http.client
import json
import os
import secrets
import signal
import sys
import time
from collections.abc import Generator, Sequence
from contextlib import contextmanager
from dataclasses import dataclass
from functools import partial
from pathlib import Path
from types import FrameType
from typing import NoReturn, override

import anyio
import httpx2
from anyio import to_thread
from mcp import ClientSession
from mcp.client.streamable_http import streamable_http_client
from mcp_types import Implementation, TextContent, TextResourceContents

from scripts._image_docker import (
    COMMAND_OUTPUT_LIMIT as COMMAND_OUTPUT_LIMIT,
)
from scripts._image_docker import (
    CONTAINER_PORT as CONTAINER_PORT,
)
from scripts._image_docker import (
    EXPECTED_UID as EXPECTED_UID,
)
from scripts._image_docker import (
    HEALTH_TIMEOUT_SECONDS as HEALTH_TIMEOUT_SECONDS,
)
from scripts._image_docker import (
    IMAGE_ARCHIVE as IMAGE_ARCHIVE,
)
from scripts._image_docker import (
    CommandResult as CommandResult,
)
from scripts._image_docker import (
    Runner as Runner,
)
from scripts._image_docker import (
    SmokeError as SmokeError,
)
from scripts._image_docker import (
    SubprocessRunner as SubprocessRunner,
)
from scripts._image_docker import (
    TerminationRequestedError as TerminationRequestedError,
)
from scripts._image_docker import (
    assert_runtime_read_only as assert_runtime_read_only,
)
from scripts._image_docker import (
    container_guard as container_guard,
)
from scripts._image_docker import (
    container_is_running as _container_is_running,
)
from scripts._image_docker import (
    image_platform as image_platform,
)
from scripts._image_docker import (
    parse_configured_user as parse_configured_user,
)
from scripts._image_docker import (
    parse_container_id as parse_container_id,
)
from scripts._image_docker import (
    parse_image_id as parse_image_id,
)
from scripts._image_docker import (
    parse_loaded_reference as parse_loaded_reference,
)
from scripts._image_docker import (
    parse_published_port as parse_published_port,
)
from scripts._image_docker import (
    resolve_image_id as resolve_image_id,
)
from scripts._image_docker import (
    validate_image_reference as validate_image_reference,
)
from scripts._image_docker import (
    wait_for_health as wait_for_health,
)
from www.mcp import MCP_PROFILE_URI, MCP_PROTOCOL_VERSION

RESPONSE_BODY_LIMIT = 2 * 1024 * 1024
HOMEPAGE_TITLE_PREFIX = "<title>Médéric Hurier (Fmind)".encode()
_EXPECTED_MCP_TOOLS = frozenset(("get_profile", "search_articles"))
_EXPECTED_MCP_PROMPTS = frozenset(("assess_fit", "brief_me"))
_MCP_SEARCH_QUERY = "kubeflow"
_MCP_FIT_BRIEF = "Secure an enterprise agent platform"


@dataclass(frozen=True, slots=True)
class HTTPResponse:
    status: int
    headers: dict[str, str]
    body: bytes


def _request(
    port: int, method: str, path: str, *, body: bytes | None = None, headers: dict[str, str] | None = None
) -> HTTPResponse:
    connection = http.client.HTTPConnection("127.0.0.1", port, timeout=5)
    try:
        connection.request(method, path, body=body, headers=headers or {})
        response = connection.getresponse()
        response_body = response.read(RESPONSE_BODY_LIMIT + 1)
        if len(response_body) > RESPONSE_BODY_LIMIT:
            raise SmokeError(f"{path} response exceeded {RESPONSE_BODY_LIMIT} bytes")
        return HTTPResponse(
            status=response.status,
            headers={name.lower(): value for name, value in response.getheaders()},
            body=response_body,
        )
    except (http.client.HTTPException, OSError) as error:
        raise SmokeError(f"{path} request failed ({type(error).__name__})") from error
    finally:
        connection.close()


def _expect_ok(response: HTTPResponse, path: str) -> None:
    if response.status != http.client.OK:
        raise SmokeError(f"{path} returned HTTP {response.status}, expected 200")


class _LocalTransport(httpx2.AsyncBaseTransport):
    """Give the SDK the same bounded, loopback-only HTTP boundary as page probes."""

    def __init__(self, port: int) -> None:
        self.port = port

    @override
    async def handle_async_request(self, request: httpx2.Request) -> httpx2.Response:
        # Cancellation must return control to the container guard immediately.
        # asyncio's executor shutdown otherwise waits for a stalled socket before
        # cleanup can terminate the peer and release that connection.
        response = await to_thread.run_sync(
            partial(
                _request,
                self.port,
                request.method,
                request.url.raw_path.decode("ascii"),
                body=await request.aread(),
                headers=dict(request.headers),
            ),
            abandon_on_cancel=True,
        )
        return httpx2.Response(response.status, headers=response.headers, content=response.body, request=request)


async def _verify_mcp_discovery(session: ClientSession) -> None:
    discovery = await session.discover()
    if session.protocol_version != MCP_PROTOCOL_VERSION:
        raise SmokeError(f"MCP server/discover did not advertise {MCP_PROTOCOL_VERSION}")
    if session.server_info is None or session.server_info.name != "www":
        raise SmokeError("MCP server/discover returned an unexpected server identity")
    capabilities = discovery.capabilities
    if capabilities.tools is None or capabilities.resources is None or capabilities.prompts is None:
        raise SmokeError("MCP server/discover did not advertise tools, resources, and prompts")
    tools = await session.list_tools()
    if not _EXPECTED_MCP_TOOLS.issubset(tool.name for tool in tools.tools):
        raise SmokeError("MCP tools/list omitted representative portfolio tools")
    resources = await session.list_resources()
    if MCP_PROFILE_URI not in {str(resource.uri) for resource in resources.resources}:
        raise SmokeError("MCP resources/list omitted the portfolio resource")
    prompts = await session.list_prompts()
    if not _EXPECTED_MCP_PROMPTS.issubset(prompt.name for prompt in prompts.prompts):
        raise SmokeError("MCP prompts/list omitted representative portfolio prompts")


async def _verify_mcp_calls(session: ClientSession) -> None:
    search = await session.call_tool("search_articles", {"query": _MCP_SEARCH_QUERY, "limit": 1})
    if search.is_error or not isinstance(search.structured_content, dict):
        raise SmokeError("MCP tools/call did not return a successful structured result")
    if search.structured_content.get("query") != _MCP_SEARCH_QUERY:
        raise SmokeError("MCP tools/call did not return the normalized query")
    articles = search.structured_content.get("articles")
    if not isinstance(articles, list) or not articles:
        raise SmokeError("MCP tools/call did not return a matching article")

    resource = await session.read_resource(MCP_PROFILE_URI)
    if len(resource.contents) != 1 or not isinstance(resource.contents[0], TextResourceContents):
        raise SmokeError("MCP resources/read did not return the portfolio profile")
    content = resource.contents[0]
    if str(content.uri) != MCP_PROFILE_URI or content.mime_type != "application/json":
        raise SmokeError("MCP resources/read did not return the portfolio profile")
    profile = json.loads(content.text)
    if (
        not isinstance(profile, dict)
        or not isinstance(metadata := profile.get("metadata"), dict)
        or metadata.get("alternate_name") != "Fmind"
    ):
        raise SmokeError("MCP resources/read returned an unexpected portfolio profile")

    fit = await session.get_prompt("assess_fit", {"brief": _MCP_FIT_BRIEF})
    if not fit.messages:
        raise SmokeError("MCP prompts/get did not return a grounded fit assessment")
    message = fit.messages[0]
    if (
        message.role != "user"
        or not isinstance(message.content, TextContent)
        or _MCP_FIT_BRIEF not in message.content.text
    ):
        raise SmokeError("MCP prompts/get did not return a grounded fit assessment")


async def _probe_mcp(port: int) -> None:
    # The transport bounds each read and response size; the enclosing deadline
    # also bounds the complete protocol exchange, including SDK retries.
    with anyio.fail_after(30):
        async with (
            httpx2.AsyncClient(transport=_LocalTransport(port), trust_env=False) as client,
            streamable_http_client(f"http://127.0.0.1:{port}/mcp", http_client=client) as streams,
            ClientSession(
                *streams, read_timeout_seconds=5, client_info=Implementation(name="image-smoke", version="1.0")
            ) as session,
        ):
            await _verify_mcp_discovery(session)
            await _verify_mcp_calls(session)


def _probe_modern_mcp(port: int) -> None:
    try:
        asyncio.run(_probe_mcp(port))
    except SmokeError:
        raise
    except Exception as error:
        # SDK task groups can wrap protocol failures. Keep credentials and raw
        # response payloads out of CLI diagnostics while retaining the cause.
        raise SmokeError(f"MCP qualification failed ({type(error).__name__})") from error


def _probe_health(port: int) -> None:
    response = _request(port, "GET", "/health")
    _expect_ok(response, "/health")
    if response.body != b'{"status":"ok"}':
        raise SmokeError("/health returned an unexpected body")


def _assert_http_contracts(port: int) -> None:
    homepage = _request(port, "GET", "/")
    _expect_ok(homepage, "/")
    if (
        not homepage.headers.get("content-type", "").startswith("text/html")
        or HOMEPAGE_TITLE_PREFIX not in homepage.body
    ):
        raise SmokeError("homepage did not return the expected HTML")

    # Pages link the in-memory, content-addressed stylesheet; check the exact URL they reference.
    marker = b'<link rel="stylesheet" href="'
    if marker not in homepage.body:
        raise SmokeError("homepage does not link its stylesheet")
    stylesheet_url = homepage.body.split(marker, 1)[1].split(b'"', 1)[0].decode()
    stylesheet = _request(port, "GET", stylesheet_url)
    _expect_ok(stylesheet, stylesheet_url)
    if not stylesheet.headers.get("content-type", "").startswith("text/css") or not stylesheet.body.startswith(
        b"/*! tailwindcss"
    ):
        raise SmokeError("linked stylesheet did not return the expected CSS")
    if "immutable" not in stylesheet.headers.get("cache-control", ""):
        raise SmokeError("linked stylesheet is not cached as an immutable version")

    for path in ("/logo.png", "/banner.png"):
        # Exercise Granian's pathsend extension with compression negotiation;
        # in-process clients do not expose this production ASGI interaction.
        download = _request(port, "GET", path, headers={"Accept-Encoding": "br, gzip"})
        _expect_ok(download, path)
        if (
            download.headers.get("content-type") != "image/png"
            or "content-encoding" in download.headers
            or not download.body.startswith(b"\x89PNG\r\n\x1a\n")
        ):
            raise SmokeError(f"{path} did not return an uncompressed PNG")

    for method in ("GET", "HEAD"):
        stream = _request(port, method, "/mcp", headers={"Accept": "text/event-stream"})
        if stream.status != 405 or stream.headers.get("allow") != "POST":
            raise SmokeError(f"MCP {method} must reject notification streams with 405 and Allow: POST")

    _probe_modern_mcp(port)


@contextmanager
def _termination_handlers() -> Generator[None]:
    def terminate(signal_number: int, _frame: FrameType | None) -> NoReturn:
        raise TerminationRequestedError(signal_number)

    signals = (signal.SIGINT, signal.SIGTERM)
    previous = {item: signal.signal(item, terminate) for item in signals}
    try:
        yield
    finally:
        for item, handler in previous.items():
            signal.signal(item, handler)


def smoke_image(target: str | Path | None = None, *, runner: Runner | None = None) -> None:
    """Load and qualify an image archive or remote reference without rebuilding it."""
    command_runner = SubprocessRunner() if runner is None else runner
    image_id = resolve_image_id(command_runner, target)
    parse_configured_user(
        command_runner.run(
            ("docker", "image", "inspect", "--format", "{{json .Config.User}}", image_id), timeout=30
        ).output
    )

    container_name = f"www-image-smoke-{os.getpid()}-{secrets.token_hex(6)}"
    with container_guard(command_runner, container_name):
        arguments = [
            "docker",
            "container",
            "run",
            "--detach",
            # An explicit platform keeps Docker's host-mismatch warning out of the
            # output that carries the container ID.
            "--platform",
            image_platform(),
            "--name",
            container_name,
            "--publish",
            f"127.0.0.1::{CONTAINER_PORT}",
            "--env",
            "ENVIRONMENT=production",
            "--env",
            f"PORT={CONTAINER_PORT}",
            "--pull",
            "never",
            image_id,
        ]
        parse_container_id(command_runner.run(arguments, timeout=60).output)

        published_port = parse_published_port(
            command_runner.run(
                ("docker", "container", "port", container_name, f"{CONTAINER_PORT}/tcp"), timeout=30
            ).output
        )
        wait_for_health(
            lambda: _probe_health(published_port),
            lambda: _container_is_running(command_runner, container_name),
            timeout_seconds=HEALTH_TIMEOUT_SECONDS,
            interval_seconds=1,
            monotonic=time.monotonic,
            sleep=time.sleep,
        )
        assert_runtime_read_only(command_runner, container_name)
        _assert_http_contracts(published_port)


def main(arguments: Sequence[str] | None = None) -> int:
    parser = argparse.ArgumentParser(
        prog="python -m scripts.image_smoke",
        description=__doc__,
        allow_abbrev=False,
        suggest_on_error=True,
    )
    parser.add_argument("target", nargs="?", default=None, help="OCI archive path or remote image reference")
    try:
        parsed = parser.parse_args(arguments)
    except SystemExit as exit_signal:
        return exit_signal.code if isinstance(exit_signal.code, int) else 1
    try:
        with _termination_handlers():
            smoke_image(parsed.target)
    except TerminationRequestedError as error:
        sys.stderr.write(f"image smoke interrupted: {error}\n")
        return 128 + error.signal_number
    except SmokeError as error:
        sys.stderr.write(f"image smoke failed: {error}\n")
        return 1
    sys.stdout.write("production image runtime smoke passed\n")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
