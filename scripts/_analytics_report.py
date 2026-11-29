"""Event model, partition windows, burst filtering, and analytics report aggregation."""

from collections import Counter
from collections.abc import Sequence
from datetime import UTC, date, datetime, time, timedelta
from typing import Annotated, NamedTuple
from urllib.parse import urlsplit
from zoneinfo import ZoneInfo

from pydantic import ConfigDict, Field, TypeAdapter

from www.data import METADATA

PROJECT = "www-fmind-dev"
TABLE = f"{PROJECT}.website_analytics.run_googleapis_com_stderr"
_SITE_HOST = (urlsplit(METADATA.site_url).hostname or "").lower()
SAME_SITE_HOSTS = frozenset((_SITE_HOST, _SITE_HOST.removeprefix("www.")))
# A path logged as non-bot more often than this within one UTC minute or hour is a burst of automation.
BURST_PER_MINUTE = 20
BURST_PER_HOUR = 60


class Event(NamedTuple):
    """Only the allowlisted analytics dimensions enter aggregation.

    A tuple with interned strings keeps a 90-day comparison (millions of rows) to about 200 bytes per event.
    """

    timestamp: datetime
    path: str
    status: Annotated[int, Field(ge=100, le=599)]
    bot: bool | None
    referer: str
    utm_source: str
    utm_medium: str
    utm_campaign: str


EVENT = TypeAdapter(Event, config=ConfigDict(strict=True))


def boundary(day: date, zone: ZoneInfo) -> datetime:
    """Return the UTC instant of a local midnight."""
    return datetime.combine(day, time.min, zone).astimezone(UTC)


def partitions(start: datetime, end: datetime) -> list[date]:
    """Return the UTC day partitions that hold [start, end).

    A local window ending at Paris midnight needs the previous UTC day, never today's partition, which is still
    being written. A window that ends inside today's UTC day reads that partition, and the metadata check rejects
    it while rows still arrive.
    """
    first, last = start.astimezone(UTC).date(), (end - timedelta(microseconds=1)).astimezone(UTC).date()
    return [first + timedelta(days=offset) for offset in range((last - first).days + 1)]


def burst_indexes(events: Sequence[Event]) -> set[int]:
    """Indexes of non-bot events whose path exceeds the per-minute or per-hour burst rate."""
    minutes: Counter[tuple[str, int]] = Counter()
    hours: Counter[tuple[str, int]] = Counter()
    for event in events:
        second = int(event.timestamp.timestamp())
        minutes[event.path, second // 60] += 1
        hours[event.path, second // 3600] += 1
    return {
        index
        for index, event in enumerate(events)
        if minutes[event.path, int(event.timestamp.timestamp()) // 60] > BURST_PER_MINUTE
        or hours[event.path, int(event.timestamp.timestamp()) // 3600] > BURST_PER_HOUR
    }


def human_events(events: Sequence[Event]) -> tuple[list[Event], list[Event]]:
    """Split non-bot events into human events and rate-burst automation."""
    flagged = [event for event in events if event.bot is False]
    automated = burst_indexes(flagged)
    humans = [event for index, event in enumerate(flagged) if index not in automated]
    bursts = [flagged[index] for index in sorted(automated)]
    return humans, bursts


def _breakdown_window(
    events: Sequence[Event],
    humans: Sequence[Event],
    bursts: Sequence[Event],
    views: Sequence[Event],
    start: date,
    days: int,
    zone: ZoneInfo,
) -> dict[str, object]:
    """Aggregate one pre-classified calendar window with explicit denominators."""
    daily = Counter(event.timestamp.astimezone(zone).date().isoformat() for event in views)
    event_days = {event.timestamp.astimezone(zone).date() for event in events}
    referrers: Counter[str] = Counter()
    campaigns: Counter[tuple[str, str, str]] = Counter()
    for event in views:
        host = event.referer.lower()
        referrers["same-site" if host in SAME_SITE_HOSTS else host or "direct / unknown"] += 1
        if event.utm_source or event.utm_medium or event.utm_campaign:
            campaigns[(event.utm_source, event.utm_medium, event.utm_campaign)] += 1
    bots = sum(event.bot is True for event in events)
    return {
        "html_events": len(events),
        "successful_non_bot_views": len(views),
        "daily_average": round(len(views) / days, 2),
        "bot_events": bots,
        "bot_share_percent": round(100 * bots / len(events), 2) if events else None,
        "burst_events": len(bursts),
        "burst_paths": dict(Counter(event.path for event in bursts).most_common(5)),
        "unknown_bot_events": sum(event.bot is None for event in events),
        "html_4xx": sum(400 <= event.status < 500 for event in events),
        "non_bot_4xx": sum(400 <= event.status < 500 for event in humans),
        "daily_views": {
            (start + timedelta(days=i)).isoformat(): daily[(start + timedelta(days=i)).isoformat()] for i in range(days)
        },
        "zero_event_dates": [
            (start + timedelta(days=i)).isoformat() for i in range(days) if start + timedelta(days=i) not in event_days
        ],
        "top_pages": dict(Counter(event.path for event in views).most_common(10)),
        "referrers": dict(referrers.most_common(10)),
        "tagged_views": sum(campaigns.values()),
        "campaigns": [
            {"source": source, "medium": medium, "campaign": campaign, "views": count}
            for (source, medium, campaign), count in campaigns.most_common(10)
        ],
    }


def breakdown(events: Sequence[Event], start: date, days: int, zone: ZoneInfo) -> dict[str, object]:
    """Aggregate one complete calendar window with explicit denominators."""
    humans, bursts = human_events(events)
    views = [event for event in humans if 200 <= event.status < 300]
    return _breakdown_window(events, humans, bursts, views, start, days, zone)


def summarize(
    events: Sequence[Event], *, end: date, days: int, zone: ZoneInfo, duplicates: int = 0
) -> dict[str, object]:
    """Compare adjacent complete local-date windows; do not assume human identity."""
    start = end - timedelta(days=days)
    previous_start = start - timedelta(days=days)
    current = [event for event in events if boundary(start, zone) <= event.timestamp < boundary(end, zone)]
    previous = [event for event in events if boundary(previous_start, zone) <= event.timestamp < boundary(start, zone)]
    current_humans, current_bursts = human_events(current)
    previous_humans, previous_bursts = human_events(previous)
    current_views = [event for event in current_humans if 200 <= event.status < 300]
    previous_views = [event for event in previous_humans if 200 <= event.status < 300]
    current_pages = Counter(event.path for event in current_views)
    previous_pages = Counter(event.path for event in previous_views)
    paths = sorted(
        current_pages.keys() | previous_pages.keys(),
        key=lambda path: (-abs(current_pages[path] - previous_pages[path]), path),
    )
    changes = [
        {
            "path": path,
            "current": current_pages[path],
            "previous": previous_pages[path],
            "change": current_pages[path] - previous_pages[path],
        }
        for path in paths[:10]
    ]
    first = min((event.timestamp for event in events), default=None)
    return {
        "source": TABLE,
        "retrieved_at": datetime.now(UTC).isoformat(),
        "timezone": zone.key,
        "start_inclusive": start.isoformat(),
        "end_exclusive": end.isoformat(),
        "previous_start_inclusive": previous_start.isoformat(),
        "retained_events_read": len(events),
        "duplicates_excluded": duplicates,
        "first_retained_event": first.isoformat() if first else None,
        "latest_retained_event": max(event.timestamp for event in events).isoformat() if events else None,
        "history_starts_after_comparison_start": first is None or first > boundary(previous_start, zone),
        "current": _breakdown_window(current, current_humans, current_bursts, current_views, start, days, zone),
        "previous": _breakdown_window(
            previous, previous_humans, previous_bursts, previous_views, previous_start, days, zone
        ),
        "largest_page_changes": changes,
    }
