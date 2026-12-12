"""Bounded agent access to the same calculator used by the website."""

import re
from collections.abc import Mapping
from dataclasses import replace
from datetime import UTC, datetime

from pydantic import BaseModel, ConfigDict

from www.data import METADATA
from www.sites.calculator import compute_hosting_comparison
from www.sites.capacity import MONTHLY_HOURS
from www.sites.data import (
    DEFAULT_HOSTING_INPUTS,
    DEMAND_PRESETS,
    FLEX_START_SOURCE_URL,
    FRONTIER_MODELS,
    GKE_NODE_POOLS,
    GKE_SOURCE_URL,
    MODEL_SNAPSHOT,
    PRICE_SOURCE_URL,
    QUANTIZATIONS,
    TPU_PRICE_SOURCE_URL,
)
from www.sites.inputs import LEGACY_WEB_MODELS, LEGACY_WEB_NODES, parse_inputs
from www.sites.models import (
    APIComparison,
    DemandPreset,
    FrontierModel,
    GKENodePool,
    HostingEstimate,
    HostingInputs,
    Quantization,
)
from www.sites.query import hosting_url, pilot_configuration_id, scenario_parameters

# Strip only web-form fallback clauses ("<reason>; <fallback> was/were used/kept/cleared"),
# preserving semicolon-separated machine lists and guidance clauses in configuration_issue.
_FALLBACK_CLAUSE = re.compile(r"; [^;]+ (?:was|were) (?:used|kept|cleared)$")


# Comparison rows name catalog entries by id: repeating the full model, machine, and
# quantization objects in every row made one default call about 158 KB of agent context.
class ModelRow(BaseModel):
    model_config = ConfigDict(frozen=True)

    model_id: str
    quantization_id: str
    node_id: str
    estimate: HostingEstimate
    decision: str


class PrecisionRow(BaseModel):
    model_config = ConfigDict(frozen=True)

    quantization_id: str
    node_id: str
    estimate: HostingEstimate
    url: str


class AcceleratorRow(BaseModel):
    model_config = ConfigDict(frozen=True)

    family: str
    quantization_id: str
    node_id: str
    estimate: HostingEstimate
    url: str


class HostingResult(BaseModel):
    model_config = ConfigDict(frozen=True)

    scenario_url: str
    parameters: dict[str, str]
    inputs: HostingInputs
    estimate: HostingEstimate
    apis: tuple[APIComparison, ...]
    models: tuple[FrontierModel, ...]
    node_pools: tuple[GKENodePool, ...]
    quantizations: tuple[Quantization, ...]
    presets: tuple[DemandPreset, ...]
    model_comparisons: tuple[ModelRow, ...]
    precision_comparisons: tuple[PrecisionRow, ...]
    accelerator_comparisons: tuple[AcceleratorRow, ...]
    comparison_ready: bool
    validation: tuple[str, ...]
    latency: str
    pilot_configuration: str
    calculated_on: str
    snapshot_date: str
    sources: dict[str, str]
    units: dict[str, str]
    limitations: tuple[str, ...]


def compare_hosting(parameters: Mapping[str, str]) -> HostingResult:
    """Reject silent input fallback before running the shared web calculator."""
    allowed = scenario_parameters(replace(DEFAULT_HOSTING_INPUTS, mode="advanced")).keys() | {
        "pilot",
        "confirm-pilot",
        "preset",
    }
    if unknown := sorted(parameters.keys() - allowed):
        raise ValueError(
            f"Unknown calculator parameter(s): {', '.join(unknown)}; "
            "use the parameters returned by an empty call or /agents."
        )
    if any(not value or value.strip() != value for value in parameters.values()):
        raise ValueError("Calculator parameter values must be nonempty and have no surrounding whitespace.")
    # The web form resubmits every field with a preset button, so outside simple mode a
    # preset replaces explicit demand. MCP callers must choose one instead of losing values.
    demand = parameters.keys() & {"requests", "days", "input-tokens", "tokens"}
    if "preset" in parameters and parameters.get("mode") != "simple" and demand:
        raise ValueError(
            "preset replaces " + ", ".join(sorted(demand)) + " in advanced mode; send the preset or explicit demand.",
        )
    if parameters.get("model") in LEGACY_WEB_MODELS:
        raise ValueError("Invalid calculator parameters: Model (model) was not recognized")
    if parameters.get("node") in LEGACY_WEB_NODES:
        raise ValueError("Invalid calculator parameters: GPU / TPU node (node) was not recognized")
    parsed, errors = parse_inputs(parameters)
    if errors:
        # Validation messages read "<reason>; <fallback applied by the web form>". MCP
        # rejects instead of falling back, so it reports only the reason.
        reasons = (_FALLBACK_CLAUSE.sub("", error) for error in errors)
        raise ValueError("Invalid calculator parameters: " + "; ".join(reasons))
    pilot_keys = parameters.keys() & {"pilot", "confirm-pilot"}
    if pilot_keys:
        if not any((parsed.measured_concurrency, parsed.measured_first_token, parsed.measured_completion)):
            raise ValueError(
                "Invalid calculator parameters: pilot and confirm-pilot require recorded latency measurements "
                "(measured-concurrency, measured-first, measured-complete)."
            )
        expected_pilot = pilot_configuration_id(parsed)
        if any(parameters[key] != expected_pilot for key in pilot_keys):
            raise ValueError(
                "Invalid calculator parameters: pilot and confirm-pilot must match the current pilot_configuration."
            )
    now = datetime.now(UTC)
    core = compute_hosting_comparison(parsed, now=now)
    return HostingResult(
        scenario_url=METADATA.site_url + hosting_url(core.inputs),
        parameters=scenario_parameters(core.inputs),
        inputs=core.inputs,
        estimate=core.estimate,
        apis=core.apis,
        models=FRONTIER_MODELS,
        node_pools=GKE_NODE_POOLS,
        quantizations=QUANTIZATIONS,
        presets=DEMAND_PRESETS,
        model_comparisons=tuple(
            ModelRow(
                model_id=row.model.id,
                quantization_id=row.quantization.id,
                node_id=row.node.id,
                estimate=row.estimate,
                decision=row.decision,
            )
            for row in core.comparison
        ),
        precision_comparisons=tuple(
            PrecisionRow(quantization_id=row.quantization.id, node_id=row.node.id, estimate=row.estimate, url=row.url)
            for row in core.precisions
        ),
        accelerator_comparisons=tuple(
            AcceleratorRow(
                family=row.family,
                quantization_id=row.quantization.id,
                node_id=row.node.id,
                estimate=row.estimate,
                url=row.url,
            )
            for row in core.accelerators
        ),
        comparison_ready=core.comparison_ready,
        validation=core.validation,
        latency=f"{core.latency_title}. {core.latency_detail}",
        pilot_configuration=core.current_pilot_config,
        calculated_on=now.date().isoformat(),
        snapshot_date=MODEL_SNAPSHOT,
        sources={
            "models": core.model_source_url,
            "gke": GKE_SOURCE_URL,
            "compute": PRICE_SOURCE_URL,
            "tpu": TPU_PRICE_SOURCE_URL,
            "flex_start": FLEX_START_SOURCE_URL,
        },
        units={
            "currency": "USD",
            "month": f"{MONTHLY_HOURS:g} hours",
            "memory": "GB",
            "throughput": "output tokens per second per replica",
            "latency": "seconds (p95)",
            "api_prices": "USD per million tokens unless field states otherwise",
            "break_even_requests": "requests per month",
            "capacity_load": "percent of assumed usable output capacity, not measured GPU utilization",
        },
        limitations=(
            "Planning estimates from a dated snapshot, not live prices or a capacity quote; check linked sources.",
            "Model quality is not equivalent across providers. Throughput is an assumption unless measured.",
            "Memory fit does not prove runtime support, topology, concurrency, or latency; validate with a pilot.",
            "Totals include GPU compute and the GKE fee; additional disks, network, load balancers, licenses, and operations are excluded.",
            "Committed machines are billed for the full term even when idle; regional availability needs a quote.",
            "Pilot inputs are caller-supplied evidence, not measurements performed by this server.",
            "Usage windows constrain average output rate, not bursts or latency. Running hours are scheduled inside active windows; startup needs a pilot.",
            "Simple mode sizes replicas and schedules batch presets; interactive presets stay on 24/7. Batch presets default to queued Flex-start nodes and batch API rates. Advanced mode keeps the fleet fixed. Break-even holds it fixed.",
        ),
    )
