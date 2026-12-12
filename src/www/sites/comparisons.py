"""API baselines, sensitivity matrix, latency copy, and decision labels for the hosting calculator."""

from dataclasses import replace

from .capacity import find_model, find_node_pool, find_quantization
from .data import DEMAND_PRESETS
from .economics import (
    api_monthly_cost,
    api_request_issue,
    estimate_hosting,
    hosting_verdict,
    pilot_measurements_complete,
)
from .formatting import format_decimal, format_usd2
from .models import (
    APIBaseline,
    APIComparison,
    APIMode,
    FrontierModel,
    GKENodePool,
    HostingEstimate,
    HostingInputs,
    SensitivityCell,
    SensitivityRow,
)
from .query import demand_preset, hosting_url, pilot_configuration_id, without_pilot_evidence

# Source-faithful UI copy intentionally uses multiplication signs.
# ruff: noqa: RUF001


def api_mode_note(inputs: HostingInputs, baseline: APIBaseline) -> str:
    if inputs.api_mode is APIMode.BATCH:
        if baseline.batch_multiplier == 1.0:
            return (
                "Batch: same rate as Standard (no batch discount on this model). "
                "Asynchronous jobs, up to 24 hours; unsuitable for live chat. No cache discount combined here."
            )
        return (
            "Batch: 50% off input and output. Asynchronous jobs, up to 24 hours; "
            "unsuitable for live chat. No cache discount combined here."
        )
    if inputs.api_mode is APIMode.CACHED:
        if not (baseline.cache_minimum <= inputs.cache_prefix_tokens <= inputs.input_tokens_request):
            return (
                "Standard rates applied: caching needs at least "
                f"{format_decimal(baseline.cache_minimum, 0)} shared prefix tokens, "
                "within the request's input budget."
            )
        if baseline.cache_storage_per_million_hour > 0:
            return (
                f"Explicit cache: {format_usd2(baseline.cache_read_per_million)}/M "
                f"cached input + {format_usd2(baseline.cache_storage_per_million_hour)}/M "
                f"token-hours stored; {baseline.cache_retention} is charged for every group. "
                "Implicit cache hits are not assumed."
            )
        if baseline.cache_write_per_million == baseline.input_per_million:
            return (
                f"Implicit cache: {format_usd2(baseline.cache_write_per_million)}/M standard input "
                f"on the first call, {format_usd2(baseline.cache_read_per_million)}/M on prefix hits "
                f"({baseline.cache_retention})."
            )
        return (
            f"Cache: {format_usd2(baseline.cache_write_per_million)}/M prefix tokens "
            f"on the first call, {format_usd2(baseline.cache_read_per_million)}/M on "
            f"reuse. Calls must share an exact prefix while it stays cached ({baseline.cache_retention})."
        )
    return "Standard uncached text rates. Immediate requests; no batch or cache discount assumed."


def compare_apis(
    inputs: HostingInputs,
    estimate: HostingEstimate,
    baselines: tuple[APIBaseline, ...],
) -> tuple[APIComparison, ...]:
    rows: list[APIComparison] = []
    for baseline in baselines:
        monthly, overhead = api_monthly_cost(inputs, baseline, estimate.requests_month)
        # Cache groups make the bill piecewise linear; find the first whole request.
        low, high = 0, 1
        while api_monthly_cost(inputs, baseline, high)[0] < estimate.total_monthly_usd:
            high *= 2
        while low + 1 < high:
            middle = low + (high - low) // 2
            if api_monthly_cost(inputs, baseline, middle)[0] >= estimate.total_monthly_usd:
                high = middle
            else:
                low = middle
        rows.append(
            APIComparison(
                baseline=baseline,
                monthly_usd=monthly,
                cache_overhead_usd=overhead,
                per_thousand_requests_usd=monthly / estimate.requests_month * 1000,
                break_even_requests=float(high),
                break_even_fits=(
                    not estimate.compatibility_issue
                    and not estimate.context_issue
                    and estimate.topology_confirmed
                    and high * inputs.output_tokens_request <= estimate.capacity_tokens_month
                    and high <= estimate.capacity_requests_day * inputs.active_days
                ),
                mode_note=api_mode_note(inputs, baseline),
                request_issue=api_request_issue(inputs, baseline),
            ),
        )
    return tuple(rows)


def hosting_decision(
    model: FrontierModel,
    node: GKENodePool,
    estimate: HostingEstimate,
) -> str:
    if estimate.compatibility_issue:
        return "Unsupported configuration"
    if estimate.nodes_per_replica > 1:
        return "Validate multi-node serving"
    if model.license_class != "Permissive":
        return "Review commercial terms"
    if estimate.required_memory_gb < node.vram_gb * 0.25:
        return "Right-size the node pool"
    return "Pilot on this topology"


def demand_label(inputs: HostingInputs) -> str:
    if inputs.mode == "simple":
        preset = demand_preset(inputs)
        return preset.name + (" · custom volume" if inputs.requests_per_day != preset.requests_per_day else "")
    # Unlike demand_preset, advanced mode also matches volume and names a custom mix.
    demand = (inputs.requests_per_day, inputs.active_days, inputs.input_tokens_request, inputs.output_tokens_request)
    return next(
        (
            preset.name
            for preset in DEMAND_PRESETS
            if demand == (preset.requests_per_day, preset.active_days, preset.input_tokens, preset.output_tokens)
        ),
        "Custom demand",
    )


def hosting_latency(inputs: HostingInputs) -> tuple[str, str]:
    measurements_complete = pilot_measurements_complete(inputs)
    if measurements_complete and not inputs.pilot_config:
        return (
            "Confirm which configuration produced this pilot",
            "Re-submit the latency measurements to bind them to the current model, hardware, precision, and workload.",
        )
    if not measurements_complete:
        return (
            "Responsiveness is still unproved",
            "Record p95 first-token and completion times at your target concurrency using this configuration.",
        )
    if inputs.measured_first_token > inputs.target_first_token or inputs.measured_completion > inputs.target_completion:
        return (
            "The recorded pilot misses a latency target",
            "Revisit batching, replicas, or model size, then measure again.",
        )
    return (
        "The recorded pilot meets your latency targets",
        "Both p95 measurements meet your targets at the recorded concurrency; production performance remains unproved.",
    )


# hosting_verdict names the first blocker, so a cell's verdict agrees with its qualified styling.
_SENSITIVITY_VERDICTS = {
    "unsupported": "Unsupported configuration",
    "context": "Exceeds model context",
    "topology": "Needs a multi-host pilot",
    "capacity": "Fleet too small",
    "no-api": "No API accepts this request",
    "api-cheaper": "API costs less",
    "fleet-case": "Fleet has a cost case",
}


def hosting_sensitivity(
    inputs: HostingInputs,
    baselines: tuple[APIBaseline, ...],
) -> tuple[SensitivityRow, ...]:
    labels = ("Lower demand · ½×", "Your demand · 1×", "Higher demand · 2×")
    rows: list[SensitivityRow] = []
    for row_index, demand in enumerate((0.5, 1, 2)):
        cells: list[SensitivityCell] = []
        for speed in (0.5, 1, 2):
            scenario = replace(
                inputs,
                mode="advanced",
                requests_per_day=min(10_000_000, max(1, inputs.requests_per_day * demand)),
                tokens_per_second=min(1_000_000, max(0.1, inputs.tokens_per_second * speed)),
            )
            # Unbound measurements stay, as on the page itself; bound ones must match the cell.
            if inputs.pilot_config and pilot_configuration_id(scenario) != inputs.pilot_config:
                scenario = without_pilot_evidence(scenario)
            estimate = estimate_hosting(
                find_model(inputs.model_id),
                find_node_pool(inputs.node_pool_id),
                find_quantization(inputs.quantization_id),
                scenario,
            )
            # Only APIs that accept this request can be the lowest-cost alternative.
            cheapest = min(
                (
                    api_monthly_cost(scenario, baseline, estimate.requests_month)[0]
                    for baseline in baselines
                    if not api_request_issue(scenario, baseline)
                ),
                default=None,
            )
            cells.append(
                SensitivityCell(
                    url=hosting_url(scenario),
                    verdict=_SENSITIVITY_VERDICTS[hosting_verdict(estimate, cheapest)],
                    inputs=scenario,
                    capacity_pct=estimate.demand_capacity_pct,
                    cheapest_api_usd=cheapest,
                    fits=estimate.qualified,
                ),
            )
        rows.append(SensitivityRow(labels[row_index], tuple(cells)))
    return tuple(rows)
