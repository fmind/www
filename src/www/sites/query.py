"""Query-parameter primitives, bounded parsers, pilot IDs, and URL serialization."""

from collections.abc import Callable, Mapping, Sequence
from dataclasses import replace
from decimal import Decimal
from hashlib import sha256
from math import isfinite
from re import fullmatch
from typing import Any
from urllib.parse import urlencode

from .data import DEMAND_PRESETS
from .models import DemandPreset, HostingInputs

type QueryValue = str | Sequence[str]
type Query = Mapping[str, QueryValue]

# DEFAULT_HOSTING_INPUTS describes this workload; unmatched presets and token mixes fall back to it.
DEFAULT_PRESET = next(preset for preset in DEMAND_PRESETS if preset.id == "small-team")


def first_value(query: Query, key: str) -> str | None:
    """Read one query value; repeated keys keep their first value."""
    raw = query.get(key)
    if raw is None:
        return None
    if isinstance(raw, str):
        return raw
    return raw[0] if raw else None


def _format_bound(value: float) -> str:
    # Grouped plain digits, never exponent notation, so bounds read like the form's numbers.
    return format(Decimal(repr(value)).normalize(), ",f")


# Validation messages name the visible form label first and the query key second,
# so both website readers and MCP callers can find the field.
_FIELD_LABELS: dict[str, str] = {
    "api-mode": "API pricing mode",
    "billing": "Pricing plan",
    "cache-prefix": "Shared prefix tokens",
    "cache-requests": "Calls per cache group",
    "concurrency": "Target simultaneous requests",
    "days": "Active days per month",
    "duty": "Fleet running time (%)",
    "input-tokens": "Input tokens per request",
    "measured-complete": "Measured p95 completion",
    "measured-concurrency": "Pilot simultaneous requests",
    "measured-first": "Measured p95 first token",
    "model": "Model",
    "node": "GPU / TPU node",
    "overhead": "Runtime memory reserve (%)",
    "preset": "Workload",
    "quant": "Checkpoint precision",
    "replicas": "Serving replicas",
    "requests": "Calls per active day",
    "target-complete": "Target p95 completion",
    "target-first": "Target p95 first token",
    "throughput": "Assumed output tokens/s per replica",
    "tokens": "Output tokens per request",
    "utilization": "Usable share of throughput (%)",
    "window": "Usage window (hours/active day)",
}


def field_label(key: str) -> str:
    label = _FIELD_LABELS.get(key)
    return f"{label} ({key})" if label else key


def parse_choice(
    query: Query,
    key: str,
    fallback: str,
    allowed: frozenset[str],
    validation: list[str],
) -> str:
    raw = first_value(query, key)
    if raw is None or raw == "":
        return fallback
    if raw in allowed:
        return raw
    validation.append(f"{field_label(key)} was not recognized; the default was used")
    return fallback


def parse_bounded_float(
    query: Query,
    key: str,
    fallback: float,
    minimum: float,
    maximum: float,
    validation: list[str],
) -> float:
    raw = first_value(query, key)
    if raw is None or raw == "":
        return fallback
    try:
        # float() also accepts underscores, non-ASCII digits, and inf/nan spellings.
        if len(raw) > 128 or fullmatch(r"[+-]?(?:[0-9]+(?:\.[0-9]*)?|\.[0-9]+)(?:[eE][+-]?[0-9]+)?", raw) is None:
            raise ValueError
        value = float(raw)
    except ValueError:
        value = float("nan")
    if not isfinite(value) or value < minimum or value > maximum:
        validation.append(
            f"{field_label(key)} must be between {_format_bound(minimum)} and {_format_bound(maximum)}; the default was used",
        )
        return fallback
    return value


def parse_bounded_int(
    query: Query,
    key: str,
    fallback: int,
    minimum: int,
    maximum: int,
    validation: list[str],
) -> int:
    raw = first_value(query, key)
    if raw is None or raw == "":
        return fallback
    try:
        # Accept only integer syntax, never decimal-valued floats such as 2.0.
        if len(raw) > 128 or fullmatch(r"[+-]?[0-9]+", raw) is None:
            raise ValueError
        value = int(raw, 10)
    except ValueError:
        value = minimum - 1
    if value < minimum or value > maximum:
        validation.append(
            f"{field_label(key)} must be a whole number between {minimum:,} and {maximum:,}; the default was used",
        )
        return fallback
    return value


# (attribute, query key, parser, minimum, maximum); each parser takes the current value as its fallback.
type BoundedField = tuple[str, str, Callable[[Query, str, Any, Any, Any, list[str]], float], float, float]

# Fleet and demand fields in form order, so validation messages follow the form.
FLEET_FIELDS: tuple[BoundedField, ...] = (
    ("replicas", "replicas", parse_bounded_int, 1, 100_000),
    ("duty_cycle_percent", "duty", parse_bounded_float, 0.1, 100),
    ("memory_overhead_pct", "overhead", parse_bounded_float, 0, 50),
    ("tokens_per_second", "throughput", parse_bounded_float, 0.1, 1_000_000),
    ("target_utilization", "utilization", parse_bounded_float, 1, 95),
    ("output_tokens_request", "tokens", parse_bounded_int, 1, 1_000_000),
    ("input_tokens_request", "input-tokens", parse_bounded_int, 1, 1_000_000),
    ("requests_per_day", "requests", parse_bounded_float, 1, 10_000_000),
    ("active_days", "days", parse_bounded_int, 1, 31),
)
OPTION_FIELDS: tuple[BoundedField, ...] = (
    ("cache_requests", "cache-requests", parse_bounded_int, 1, 1_000_000),
    ("concurrency", "concurrency", parse_bounded_int, 1, 100_000),
    ("measured_concurrency", "measured-concurrency", parse_bounded_int, 0, 100_000),
    ("cache_prefix_tokens", "cache-prefix", parse_bounded_int, 0, 1_000_000),
    ("target_first_token", "target-first", parse_bounded_float, 0.1, 3600),
    ("target_completion", "target-complete", parse_bounded_float, 0.1, 86_400),
    ("measured_first_token", "measured-first", parse_bounded_float, 0, 3600),
    ("measured_completion", "measured-complete", parse_bounded_float, 0, 86_400),
)


def parse_fields(
    query: Query,
    inputs: HostingInputs,
    fields: Sequence[BoundedField],
    validation: list[str],
) -> HostingInputs:
    """Parse bounded fields in order; each falls back to its current value."""
    return replace(
        inputs,
        **{
            attribute: parse(query, key, getattr(inputs, attribute), minimum, maximum, validation)
            for attribute, key, parse, minimum, maximum in fields
        },
    )


def _float_for_url(value: float) -> str:
    if value.is_integer():
        return str(int(value))
    # repr is the shortest round-tripping form; Decimal expands its exponent so
    # shared URLs never carry scientific notation such as 1e-05.
    return format(Decimal(repr(value)), "f")


def pilot_configuration_id(inputs: HostingInputs) -> str:
    """Return a stable identifier for the configuration behind pilot evidence."""
    values = (
        inputs.model_id,
        inputs.node_pool_id,
        inputs.quantization_id,
        str(inputs.replicas),
        _float_for_url(inputs.memory_overhead_pct),
        _float_for_url(inputs.tokens_per_second),
        str(inputs.input_tokens_request),
        str(inputs.output_tokens_request),
        str(inputs.concurrency),
    )
    return "v1-" + sha256("\0".join(values).encode()).hexdigest()[:24]


def without_pilot_evidence(inputs: HostingInputs) -> HostingInputs:
    """Drop pilot measurements that do not belong to this configuration."""
    return replace(inputs, measured_concurrency=0, measured_first_token=0, measured_completion=0, pilot_config="")


def demand_preset(inputs: HostingInputs) -> DemandPreset:
    """Match a workload's token mix and calendar while allowing custom volume."""
    return next(
        (
            preset
            for preset in DEMAND_PRESETS
            if (inputs.active_days, inputs.input_tokens_request, inputs.output_tokens_request)
            == (preset.active_days, preset.input_tokens, preset.output_tokens)
        ),
        DEFAULT_PRESET,
    )


def scenario_parameters(inputs: HostingInputs) -> dict[str, str]:
    """Serialize inputs exactly; URLs, agent parameters, and form values share this."""
    values = {
        "mode": inputs.mode,
        "model": inputs.model_id,
        "node": inputs.node_pool_id,
        "billing": inputs.billing_plan.value,
        "quant": inputs.quantization_id,
        "api-mode": inputs.api_mode.value,
        "replicas": str(inputs.replicas),
        "cache-requests": str(inputs.cache_requests),
        "concurrency": str(inputs.concurrency),
        "measured-concurrency": str(inputs.measured_concurrency),
        "duty": _float_for_url(inputs.duty_cycle_percent),
        "overhead": _float_for_url(inputs.memory_overhead_pct),
        "throughput": _float_for_url(inputs.tokens_per_second),
        "utilization": _float_for_url(inputs.target_utilization),
        "tokens": str(inputs.output_tokens_request),
        "input-tokens": str(inputs.input_tokens_request),
        "requests": _float_for_url(inputs.requests_per_day),
        "days": str(inputs.active_days),
        "window": _float_for_url(inputs.demand_window_hours),
        "cache-prefix": str(inputs.cache_prefix_tokens),
        "target-first": _float_for_url(inputs.target_first_token),
        "target-complete": _float_for_url(inputs.target_completion),
        "measured-first": _float_for_url(inputs.measured_first_token),
        "measured-complete": _float_for_url(inputs.measured_completion),
    }
    if inputs.pilot_config:
        values["pilot"] = inputs.pilot_config
    if inputs.mode == "simple":
        values = {key: value for key, value in values.items() if key in {"mode", "model", "billing", "window"}}
        if inputs.demand_window_hours not in (24, 8, 1):
            values["window"] = "24"
        preset = demand_preset(inputs)
        values["preset"] = preset.id
        if inputs.requests_per_day != preset.requests_per_day:
            values["requests"] = _float_for_url(inputs.requests_per_day)
    return dict(sorted(values.items()))


def hosting_url(inputs: HostingInputs) -> str:
    return "/sites/llm-self-hosting/?" + urlencode(scenario_parameters(inputs))
