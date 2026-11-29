"""Collect bounded website analytics using gcloud and free BigQuery partition reads."""

import argparse
import http.client
import json
import os
import ssl
import subprocess
import sys
from collections.abc import Callable, Mapping, Sequence
from dataclasses import dataclass
from datetime import UTC, date, datetime, timedelta
from decimal import Decimal, InvalidOperation
from typing import IO, Any
from urllib.error import HTTPError
from urllib.parse import urlencode
from urllib.request import HTTPRedirectHandler, HTTPSHandler, ProxyHandler, Request, build_opener
from zoneinfo import ZoneInfo, ZoneInfoNotFoundError

from pydantic import BaseModel, Field, ValidationError

from scripts._analytics_report import (
    BURST_PER_HOUR as BURST_PER_HOUR,
)
from scripts._analytics_report import (
    BURST_PER_MINUTE as BURST_PER_MINUTE,
)
from scripts._analytics_report import (
    EVENT as EVENT,
)
from scripts._analytics_report import (
    PROJECT as PROJECT,
)
from scripts._analytics_report import (
    SAME_SITE_HOSTS as SAME_SITE_HOSTS,
)
from scripts._analytics_report import (
    TABLE as TABLE,
)
from scripts._analytics_report import (
    Event as Event,
)
from scripts._analytics_report import (
    boundary as boundary,
)
from scripts._analytics_report import (
    breakdown as breakdown,
)
from scripts._analytics_report import (
    burst_indexes as burst_indexes,
)
from scripts._analytics_report import (
    human_events as human_events,
)
from scripts._analytics_report import (
    partitions as partitions,
)
from scripts._analytics_report import (
    summarize as summarize,
)

ENDPOINT = f"https://bigquery.googleapis.com/bigquery/v2/projects/{PROJECT}/datasets/website_analytics/tables/run_googleapis_com_stderr"
PAYLOAD_FIELDS = ("msg", "path", "status", "bot", "referer", "utm_source", "utm_medium", "utm_campaign")
SELECTION = ",".join(("timestamp", "insertId", *(f"jsonPayload.{name}" for name in PAYLOAD_FIELDS)))
MAX_DAYS = 90
# The caps bound one run of two adjacent MAX_DAYS windows, not the retained table: 181 UTC day partitions at
# ~22,000 rows (late 2026 days averaged 19,000 and peaked at 40,000), ~750 JSON bytes and ~200 kept bytes per row.
MAX_ROWS = 4_000_000
MAX_BYTES = 3 * 1024**3
MAX_PAGES = 1_000


class AnalyticsError(RuntimeError):
    """Evidence could not be collected completely and safely."""


class _NoRedirectHandler(HTTPRedirectHandler):
    """Refuse HTTP redirects so live GCP OAuth2 Bearer tokens are never forwarded."""

    def redirect_request(
        self,
        req: Request,
        fp: IO[bytes],
        code: int,
        msg: str,
        headers: http.client.HTTPMessage,
        newurl: str,
    ) -> None:
        del req, msg, headers, newurl
        fp.close()
        raise AnalyticsError(f"BigQuery returned unexpected HTTP {code} redirect; no report produced.")


def _tls_context() -> ssl.SSLContext:
    context = ssl.create_default_context()
    context.minimum_version = ssl.TLSVersion.TLSv1_2
    return context


# Disable ambient proxies and redirects so workstation OAuth2 credentials talk only to BigQuery over TLS 1.2+.
_OPENER = build_opener(ProxyHandler({}), _NoRedirectHandler(), HTTPSHandler(context=_tls_context()))


def urlopen(request: Request, *, timeout: float) -> Any:
    """Send one direct, redirect-free HTTPS request through the hardened opener."""
    return _OPENER.open(request, timeout=timeout)


class SchemaField(BaseModel):
    """Projected BigQuery field, in the server's response order."""

    name: str
    type: str
    fields: list[SchemaField] = Field(default_factory=list)


class Schema(BaseModel):
    fields: list[SchemaField]


class Metadata(BaseModel):
    """Table or partition metadata; a decorated partition reports only its own rows and changes."""

    table_schema: Schema = Field(alias="schema")
    num_rows: str = Field(alias="numRows")
    last_modified_time: str = Field(alias="lastModifiedTime")


class Cell(BaseModel):
    v: str | Row | None


class Row(BaseModel):
    f: list[Cell]


class Page(BaseModel):
    rows: list[Row] = Field(default_factory=list)
    total_rows: str = Field(alias="totalRows")
    page_token: str = Field(default="", alias="pageToken")


def gcloud(*arguments: str) -> str:
    """Capture tokens and diagnostics; never echo command output on failure."""
    try:
        result = subprocess.run(  # noqa: S603 - fixed executable, separate argv; no shell.
            ["gcloud", *arguments, "--quiet"],  # noqa: S607 - resolved through the pinned workstation PATH.
            check=True,
            capture_output=True,
            text=True,
            stdin=subprocess.DEVNULL,
            timeout=30,
        )
    except (OSError, subprocess.SubprocessError) as exc:
        raise AnalyticsError("gcloud failed; check the installed CLI and existing account authorization.") from exc
    return result.stdout.strip()


def access_token() -> str:
    """Resolve existing identity without inheriting a different quota project."""
    overrides = (
        "CLOUDSDK_AUTH_ACCESS_TOKEN",
        "CLOUDSDK_AUTH_ACCESS_TOKEN_FILE",
        "CLOUDSDK_AUTH_CREDENTIAL_FILE_OVERRIDE",
        "CLOUDSDK_AUTH_IMPERSONATE_SERVICE_ACCOUNT",
    )
    if any(os.environ.get(name) for name in overrides):
        raise AnalyticsError(
            "Credential override present; review the effective gcloud identity before reading analytics."
        )
    configuration = gcloud("config", "configurations", "list", "--filter=is_active:true", "--format=value(name)")
    if not configuration or "\n" in configuration:
        raise AnalyticsError("Expected one active gcloud configuration.")
    context = [f"--configuration={configuration}", f"--project={PROJECT}", f"--billing-project={PROJECT}"]
    for name in ("auth/impersonate_service_account", "auth/access_token_file", "auth/credential_file_override"):
        if gcloud(*context, "config", "get", name) not in ("", "(unset)"):
            raise AnalyticsError(
                "Credential override configured; review the effective gcloud identity before reading analytics."
            )
    account = gcloud(*context, "config", "get", "account")
    if not account or account == "(unset)":
        raise AnalyticsError("No gcloud account selected; authorize the intended account before retrying.")
    token = gcloud(*context, f"--account={account}", "auth", "print-access-token")
    if not token:
        raise AnalyticsError("gcloud returned no access token.")
    return token


@dataclass(repr=False)
class Reader:
    """GET-only client with fixed destination and bounded in-memory responses."""

    token: str
    downloaded: int = 0

    def __call__(self, suffix: str, parameters: Mapping[str, str]) -> bytes:
        request = Request(  # noqa: S310 - fixed first-party HTTPS endpoint.
            ENDPOINT + suffix + "?" + urlencode(parameters),
            headers={"Authorization": f"Bearer {self.token}", "x-goog-user-project": PROJECT},
            method="GET",
        )
        try:
            with urlopen(request, timeout=30) as response:
                body = response.read(MAX_BYTES - self.downloaded + 1)
        except HTTPError as exc:
            exc.close()
            raise AnalyticsError(
                f"BigQuery HTTP {exc.code}; check table existence and read permissions. No report produced."
            ) from exc
        except (OSError, http.client.HTTPException) as exc:
            # URLError and TimeoutError are OSErrors; a connection reset or an incomplete
            # body can also interrupt the read itself.
            raise AnalyticsError("BigQuery read timed out or failed; no partial report produced.") from exc
        self.downloaded += len(body)
        if self.downloaded > MAX_BYTES:
            raise AnalyticsError(
                f"Analytics exceeds the {MAX_BYTES // 1024**3} GiB read cap; no partial report produced."
            )
        return body


def decode_event(row: Row, fields: Sequence[SchemaField]) -> tuple[Event, str | None]:
    """Decode positional REST values against the projected live schema, returning the event and its insertId."""
    values = {field.name: cell.v for field, cell in zip(fields, row.f, strict=True)}
    payload = values["jsonPayload"]
    payload_fields = next(field.fields for field in fields if field.name == "jsonPayload")
    if not isinstance(payload, Row):
        raise AnalyticsError("Analytics payload missing.")
    dimensions = {field.name: cell.v for field, cell in zip(payload_fields, payload.f, strict=True)}
    if dimensions["msg"] != "analytics_pageview":
        raise AnalyticsError("Unexpected event in the analytics-only table.")
    raw_bot = dimensions["bot"]
    if raw_bot not in ("true", "false", None):
        raise AnalyticsError("Invalid bot flag in analytics data.")
    raw_status, raw_timestamp = dimensions["status"], values["timestamp"]
    if not isinstance(raw_status, str) or not isinstance(raw_timestamp, str):
        raise AnalyticsError("Missing status or timestamp in analytics data.")
    status = Decimal(raw_status)
    if not status.is_finite() or status != status.to_integral_value():
        raise AnalyticsError("Invalid HTTP status in analytics data.")
    # Paths, referrers, and campaigns repeat across rows; interning stores each distinct value once.
    raw = (dimensions[name] for name in ("path", "referer", "utm_source", "utm_medium", "utm_campaign"))
    path, referer, *campaign = (sys.intern(value) if isinstance(value, str) else value for value in raw)
    timestamp = datetime.fromtimestamp(float(raw_timestamp), UTC)
    bot = None if raw_bot is None else raw_bot == "true"
    insert_id = values["insertId"]
    if insert_id is not None and not isinstance(insert_id, str):
        raise AnalyticsError("Invalid insertId in analytics data.")
    return EVENT.validate_python((timestamp, path, int(status), bot, referer, *campaign)), insert_id


def validate_schema(metadata: Metadata) -> list[SchemaField]:
    fields = metadata.table_schema.fields
    if {field.name for field in fields} != {"timestamp", "insertId", "jsonPayload"}:
        raise AnalyticsError("Analytics table schema changed.")
    payload = next(field for field in fields if field.name == "jsonPayload")
    if {field.name for field in payload.fields} != set(PAYLOAD_FIELDS):
        raise AnalyticsError("Analytics payload schema changed.")
    return fields


def collect(read: Callable[[str, Mapping[str, str]], bytes], days: Sequence[date]) -> tuple[list[Event], int]:
    """Read whole day partitions with stable metadata; a truncated read is never a sample."""
    parameters: dict[str, str] = {"selectedFields": SELECTION}
    suffixes = [f"${day:%Y%m%d}" for day in days]
    # Size every partition before reading any row, so the cap fails before the download starts.
    initial = [Metadata.model_validate_json(read(suffix, parameters)) for suffix in suffixes]
    schemas = [validate_schema(metadata) for metadata in initial]
    if not 0 <= sum(int(metadata.num_rows) for metadata in initial) <= MAX_ROWS:
        raise AnalyticsError(f"Analytics exceeds the {MAX_ROWS:,} row cap; no partial report produced.")
    events: list[Event] = []
    duplicates = 0
    pages = 0
    for suffix, metadata, fields in zip(suffixes, initial, schemas, strict=True):
        expected = int(metadata.num_rows)
        raw_count = 0
        page_token = ""
        # A duplicate shares its timestamp, hence its partition, so the keys need not outlive it.
        seen: set[tuple[datetime, str]] = set()
        while expected:
            pages += 1
            if pages > MAX_PAGES:
                raise AnalyticsError(f"Analytics exceeds the {MAX_PAGES:,} page cap; no partial report produced.")
            query = {**parameters, "maxResults": "10000", "pageToken": page_token}
            page = Page.model_validate_json(read(f"{suffix}/data", query))
            raw_count += len(page.rows)
            if int(page.total_rows) != expected or raw_count > expected:
                raise AnalyticsError("Analytics table changed during the read; retry once when ingestion is settled.")
            for row in page.rows:
                event, insert_id = decode_event(row, fields)
                if insert_id:
                    key = (event.timestamp, insert_id)
                    if key in seen:
                        duplicates += 1
                        continue
                    seen.add(key)
                events.append(event)
            if not page.page_token:
                break
            if page.page_token == page_token:
                raise AnalyticsError("Repeated analytics page token; no partial report produced.")
            page_token = page.page_token
        after = Metadata.model_validate_json(read(suffix, parameters))
        if raw_count != expected or metadata != after:
            raise AnalyticsError("Analytics read incomplete or table changed; retry once when ingestion is settled.")
    return events, duplicates


def main(argv: Sequence[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description=__doc__, allow_abbrev=False, suggest_on_error=True)
    parser.add_argument("--days", type=int, choices=range(1, MAX_DAYS + 1), default=7, metavar=f"1..{MAX_DAYS}")
    parser.add_argument("--end-date", type=date.fromisoformat, help="Exclusive local date; default: today")
    parser.add_argument("--timezone", default="Europe/Paris")
    args = parser.parse_args(argv)
    try:
        zone = ZoneInfo(args.timezone)
        today = datetime.now(zone).date()
        end = args.end_date or today
        if end > today or end - timedelta(days=2 * args.days) < today - timedelta(days=180):
            raise AnalyticsError("Both complete reporting windows must be within the last 180 days.")
        # Start one microsecond early: where local midnight is UTC midnight, the preceding UTC day is the only
        # evidence that retained history predates the comparison; elsewhere the set of partitions is unchanged.
        first = boundary(end - timedelta(days=2 * args.days), zone) - timedelta(microseconds=1)
        window = partitions(first, boundary(end, zone))
        events, duplicates = collect(Reader(access_token()), window)
        report = summarize(events, end=end, days=args.days, zone=zone, duplicates=duplicates)
    except (
        AnalyticsError,
        ValueError,
        KeyError,
        OverflowError,
        InvalidOperation,
        ValidationError,
        ZoneInfoNotFoundError,
    ) as exc:
        message = (
            str(exc)
            if isinstance(exc, AnalyticsError)
            else f"Invalid analytics schema, date, or timezone ({type(exc).__name__}); no report produced."
        )
        sys.stderr.write(f"website-analytics: {message}\n")
        return 1
    sys.stdout.write(json.dumps(report, indent=2, ensure_ascii=True) + "\n")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
