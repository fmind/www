"""Self-hosting calculator input parsing and scenario normalization."""

from collections.abc import Mapping
from dataclasses import replace

from .capacity import (
    MONTHLY_HOURS,
    automatic_setup,
    configuration_issue,
    find_model,
    find_node_pool,
    replicas_for_demand,
    workload_setup,
)
from .data import (
    DEFAULT_HOSTING_INPUTS,
    DEMAND_PRESETS,
    FRONTIER_MODELS,
    GKE_NODE_POOLS,
    QUANTIZATIONS,
)
from .models import APIMode, BillingPlan, DemandPreset, FrontierModel, HostingInputs
from .query import (
    DEFAULT_PRESET,
    FLEET_FIELDS,
    OPTION_FIELDS,
    field_label,
    parse_bounded_float,
    parse_choice,
    parse_fields,
)
from .query import (
    Query as Query,
)
from .query import (
    QueryValue as QueryValue,
)
from .query import (
    demand_preset as demand_preset,
)
from .query import (
    first_value as first_value,
)
from .query import (
    hosting_url as hosting_url,
)
from .query import (
    pilot_configuration_id as pilot_configuration_id,
)
from .query import (
    scenario_parameters as scenario_parameters,
)
from .query import (
    without_pilot_evidence as without_pilot_evidence,
)

LEGACY_WEB_MODELS: Mapping[str, str] = {"kimi-k3": "kimi-k3-1-pro"}
LEGACY_WEB_NODES: Mapping[str, str] = {"a4-cud-3y": "cud-3y", "a4-flex": "flex"}


def _apply_demand_preset(
    preset_id: str | None,
    inputs: HostingInputs,
    validation: list[str],
) -> HostingInputs:
    if not preset_id:
        return inputs
    for preset in DEMAND_PRESETS:
        if preset.id == preset_id:
            return replace(
                inputs,
                requests_per_day=preset.requests_per_day,
                active_days=preset.active_days,
                input_tokens_request=preset.input_tokens,
                output_tokens_request=preset.output_tokens,
            )
    validation.append(f"{field_label('preset')} was not recognized; the validated demand inputs were kept")
    return inputs


def _normalize_legacy_query(query: Query) -> Query:
    # Previously shared URLs encoded the A4 billing plan in the hardware ID or the superseded Kimi K3 ID.
    legacy_plan = LEGACY_WEB_NODES.get(first_value(query, "node") or "")
    legacy_model = LEGACY_WEB_MODELS.get(first_value(query, "model") or "")
    if not (legacy_plan or legacy_model):
        return query
    updated = dict(query)
    if legacy_plan:
        updated["node"] = "a4"
        if not first_value(updated, "billing"):
            updated["billing"] = legacy_plan
    if legacy_model:
        updated["model"] = legacy_model
    return updated


def _parse_mode_inputs(
    query: Query,
    defaults: HostingInputs,
    preset: DemandPreset,
    mode: str,
    model: FrontierModel,
    validation: list[str],
) -> HostingInputs:
    if mode == "simple":
        # Simple mode ignores advanced fields: the message in parse_inputs covers them, so their values are not parsed.
        window = (
            preset.window_hours
            if first_value(query, "window") == "auto"
            else float(
                parse_choice(query, "window", str(int(preset.window_hours)), frozenset(("24", "8", "1")), validation)
            )
        )
        inputs = replace(
            defaults,
            mode=mode,
            model_id=model.id,
            demand_window_hours=window,
            quantization_id=model.default_quantization,
            api_mode=preset.api_mode,
        )
        inputs = _apply_demand_preset(first_value(query, "preset"), inputs, validation)
        inputs = replace(
            inputs,
            requests_per_day=parse_bounded_float(query, "requests", inputs.requests_per_day, 1, 10_000_000, validation),
            duty_cycle_percent=min(100, inputs.active_days * inputs.demand_window_hours / MONTHLY_HOURS * 100)
            if preset.scheduled
            else 100,
        )
        return replace(inputs, replicas=replicas_for_demand(inputs))

    demand_window_hours = parse_bounded_float(query, "window", defaults.demand_window_hours, 0.1, 24, validation)
    quantization_id = parse_choice(
        query,
        "quant",
        model.default_quantization,
        frozenset(quant.id for quant in QUANTIZATIONS) | {"auto"},
        validation,
    )
    inputs = replace(
        defaults,
        mode=mode,
        model_id=model.id,
        demand_window_hours=demand_window_hours,
        quantization_id=model.default_quantization if quantization_id == "auto" else quantization_id,
        node_pool_id=parse_choice(
            query,
            "node",
            defaults.node_pool_id,
            frozenset(node.id for node in GKE_NODE_POOLS) | {"auto"},
            validation,
        ),
    )
    inputs = parse_fields(query, inputs, FLEET_FIELDS, validation)
    inputs = _apply_demand_preset(first_value(query, "preset"), inputs, validation)
    return _parse_hosting_options(query, inputs, validation)


def _resolve_node_and_plan(
    query: Query,
    defaults: HostingInputs,
    preset: DemandPreset,
    mode: str,
    inputs: HostingInputs,
    validation: list[str],
) -> HostingInputs:
    plans = frozenset(plan.value for plan in BillingPlan)
    if mode == "simple" or first_value(query, "node") in (None, "auto"):
        if mode == "simple":
            # Flex-start only queues jobs, so simple mode offers it to batch workloads alone.
            # `auto` (also a blank or absent plan) takes the workload's default.
            allowed_plans = (plans if preset.api_mode is APIMode.BATCH else plans - {BillingPlan.FLEX.value}) | {"auto"}
            raw_plan = parse_choice(query, "billing", "auto", allowed_plans, validation)
        else:
            raw_plan = parse_choice(query, "billing", "on-demand", plans, validation)
        try:
            if raw_plan == "auto":
                raw_plan, inputs, node = workload_setup(inputs, preset)
            else:
                inputs, node = automatic_setup(
                    inputs, BillingPlan(raw_plan), keep_checkpoint=first_value(query, "quant") not in (None, "", "auto")
                )
        except ValueError as exc:
            validation.append(f"{exc}; select a compatible checkpoint, GPU and billing plan")
            node = find_node_pool(defaults.node_pool_id)
            raw_plan = BillingPlan.ON_DEMAND.value if raw_plan == "auto" else raw_plan
        inputs = replace(inputs, node_pool_id=node.id)
    else:
        # Recognize the plan first: the availability message below names it, and must never echo query text.
        raw_plan = parse_choice(query, "billing", "", plans, validation)

    node = find_node_pool(inputs.node_pool_id)
    available_plans = frozenset(price.plan.value for price in node.prices)
    # Fall back to the first plan this scenario can use; A4 lists Flex-start first,
    # which interactive serving rejects.
    fallback = next(
        (price for price in node.prices if not configuration_issue(replace(inputs, billing_plan=price.plan))),
        node.prices[0],
    )
    plan = fallback.plan.value
    if raw_plan and raw_plan not in available_plans:
        validation.append(f"{node.name} does not offer the {raw_plan} billing plan; {fallback.label} was used")
    elif raw_plan:
        plan = raw_plan
    return replace(inputs, billing_plan=BillingPlan(plan))


def parse_inputs(query: Query) -> tuple[HostingInputs, tuple[str, ...]]:
    validation: list[str] = []
    if "platform" in query:
        validation.append("Operations budget is no longer included; totals cover GPU compute and the GKE fee")
    defaults = DEFAULT_HOSTING_INPUTS
    preset = next((item for item in DEMAND_PRESETS if item.id == first_value(query, "preset")), DEFAULT_PRESET)
    # The removed quality lab's keys (`quality*`, `tasks`, `review-rate`) are read nowhere,
    # so previously shared URLs keep working without a message.
    advanced_keys = (scenario_parameters(defaults).keys() | {"pilot", "confirm-pilot"}) - {
        "model",
        "billing",
        "mode",
        "preset",
        "window",
    }
    mode = parse_choice(
        query,
        "mode",
        "advanced" if query.keys() & advanced_keys else "simple",
        frozenset(("simple", "advanced")),
        validation,
    )
    if mode == "simple" and query.keys() & (advanced_keys - {"requests"}):
        validation.append("Advanced parameters require advanced mode; simple defaults were used")
    query = _normalize_legacy_query(query)
    model = find_model(
        parse_choice(query, "model", defaults.model_id, frozenset(item.id for item in FRONTIER_MODELS), validation)
    )
    inputs = _parse_mode_inputs(query, defaults, preset, mode, model, validation)
    inputs = _resolve_node_and_plan(query, defaults, preset, mode, inputs, validation)
    if issue := configuration_issue(inputs):
        validation.append(issue)
    return _bind_pilot_measurements(query, inputs, validation), tuple(validation)


def _parse_hosting_options(
    query: Query,
    inputs: HostingInputs,
    validation: list[str],
) -> HostingInputs:
    api_mode = parse_choice(
        query,
        "api-mode",
        inputs.api_mode.value,
        frozenset(mode.value for mode in APIMode),
        validation,
    )
    inputs = parse_fields(query, replace(inputs, api_mode=APIMode(api_mode)), OPTION_FIELDS, validation)
    if (
        inputs.measured_first_token > 0
        and inputs.measured_completion > 0
        and inputs.measured_first_token > inputs.measured_completion
    ):
        validation.append(
            "Recorded first-token time cannot exceed completion time; both measurements were cleared",
        )
        inputs = replace(inputs, measured_first_token=0, measured_completion=0)
    return inputs


def _bind_pilot_measurements(
    query: Query,
    inputs: HostingInputs,
    validation: list[str],
) -> HostingInputs:
    current = pilot_configuration_id(inputs)
    saved = first_value(query, "pilot") or ""
    confirmation = first_value(query, "confirm-pilot") or ""
    measurements_present = any(
        (inputs.measured_concurrency, inputs.measured_first_token, inputs.measured_completion),
    )
    if not measurements_present:
        return replace(inputs, pilot_config="")
    if saved == current or confirmation == current:
        return replace(inputs, pilot_config=current)
    if confirmation and not saved:
        # The button carries the configuration rendered before this submit, so a runtime
        # setting changed alongside newly typed measurements. Keep them unbound (they
        # still prove nothing) so the visitor can confirm them without retyping.
        validation.append(
            "The serving configuration changed in the same update as the pilot measurements; "
            "check recorded latency again to confirm them"
        )
        return replace(inputs, pilot_config="")
    if saved:
        validation.append("The pilot measurements belong to a different serving configuration; they were cleared")
        return without_pilot_evidence(inputs)
    return inputs
