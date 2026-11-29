"""Self-hosting calculator."""

from dataclasses import replace
from datetime import UTC, datetime

from .capacity import (
    MONTHLY_HOURS,
    automatic_node,
    automatic_setup,
    configuration_issue,
    find_model,
    find_node_pool,
    find_quantization,
    replicas_for_demand,
)
from .charts import hosting_cost_plot
from .comparisons import (
    compare_apis,
    demand_label,
    hosting_decision,
    hosting_latency,
    hosting_sensitivity,
)
from .data import (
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
from .economics import (
    CLUSTER_HOURLY_USD,
    current_api_baselines,
    estimate_hosting,
    utc_date,
)
from .inputs import (
    Query,
    demand_preset,
    first_value,
    hosting_url,
    parse_inputs,
    pilot_configuration_id,
    scenario_parameters,
    without_pilot_evidence,
)
from .models import (
    AcceleratorComparison,
    APIMode,
    BillingPlan,
    FrontierModel,
    HostingInputs,
    LLMSelfHostingView,
    ModelComparison,
    PlanAlternative,
    PrecisionComparison,
)


def _catalog_comparison(inputs: HostingInputs, model: FrontierModel) -> ModelComparison:
    """Size a catalog model on its own lowest-cost machine, keeping the visitor's plan and workload."""
    scenario = replace(inputs, model_id=model.id, quantization_id=model.default_quantization)
    issue = ""
    try:
        scenario, node = automatic_setup(scenario, inputs.billing_plan)
    except ValueError as exc:
        # No machine offers this plan for any checkpoint; the visitor's node offers it,
        # so the row can still be estimated and is reported as unsupported.
        node = find_node_pool(inputs.node_pool_id)
        issue = str(exc)
    scenario = replace(scenario, node_pool_id=node.id)
    quantization = find_quantization(scenario.quantization_id)
    estimate = estimate_hosting(model, node, quantization, scenario)
    if issue:
        estimate = replace(estimate, compatibility_issue=issue, qualified=False)
    return ModelComparison(
        model=model,
        quantization=quantization,
        node=node,
        estimate=estimate,
        decision=hosting_decision(model, node, estimate),
    )


def _hosting_accelerators(
    inputs: HostingInputs,
    model: FrontierModel,
) -> tuple[AcceleratorComparison, ...]:
    """Compare the lowest-cost compatible GPU and Cloud TPU fleets for this demand."""
    families = (
        ("GPU", tuple(pool for pool in GKE_NODE_POOLS if pool.chip == "GPU")),
        ("Cloud TPU", tuple(pool for pool in GKE_NODE_POOLS if pool.chip == "TPU")),
    )
    # An unsupported precision cannot be sized; start from the model's default checkpoint.
    start = (
        inputs
        if inputs.quantization_id in model.supported_quantizations
        else replace(inputs, quantization_id=model.default_quantization)
    )
    rows: list[AcceleratorComparison] = []
    for family, pools in families:
        chosen_plan = target_plan = inputs.billing_plan
        try:
            candidate, chosen_node = automatic_setup(start, target_plan, pools=pools)
            matched_hardware = True
        except ValueError:
            # Placeholder row: the family's first machine, on a plan it publishes.
            candidate, chosen_node, matched_hardware = start, pools[0], False
            if all(price.plan is not target_plan for price in chosen_node.prices):
                chosen_plan = chosen_node.prices[0].plan
        chosen_quant = find_quantization(candidate.quantization_id)
        scenario = replace(
            inputs,
            mode="advanced",
            node_pool_id=chosen_node.id,
            quantization_id=chosen_quant.id,
            billing_plan=chosen_plan,
        )
        if pilot_configuration_id(scenario) != pilot_configuration_id(inputs):
            scenario = without_pilot_evidence(scenario)
        estimate = estimate_hosting(model, chosen_node, chosen_quant, scenario)
        if not matched_hardware:
            # pools[0] is only a placeholder: report a reason shared by every machine that offers the plan.
            reasons = {
                configuration_issue(
                    replace(start, node_pool_id=pool.id, billing_plan=target_plan),
                    check_workload=False,
                )
                for pool in pools
                if any(price.plan is target_plan for price in pool.prices)
            }
            estimate = replace(
                estimate,
                compatibility_issue=reasons.pop()
                if len(reasons) == 1
                else f"No {family} machine in this catalog has a verified {model.name} configuration for these settings",
                qualified=False,
            )
        rows.append(
            AcceleratorComparison(
                family=family,
                quantization=chosen_quant,
                node=chosen_node,
                estimate=estimate,
                url=hosting_url(scenario),
            )
        )
    return tuple(rows)


def _plan_alternatives(inputs: HostingInputs, model: FrontierModel) -> tuple[PlanAlternative, ...]:
    """Price the simple scenario on every other plan it may use, as selecting that plan would."""
    preset = demand_preset(inputs)
    rows: list[PlanAlternative] = []
    for plan in BillingPlan:
        if plan is inputs.billing_plan or (plan is BillingPlan.FLEX and preset.api_mode is not APIMode.BATCH):
            continue
        try:
            scenario, node = automatic_setup(replace(inputs, quantization_id=model.default_quantization), plan)
        except ValueError:
            continue
        scenario = replace(scenario, node_pool_id=node.id, billing_plan=plan)
        if configuration_issue(scenario):
            continue
        estimate = estimate_hosting(model, node, find_quantization(scenario.quantization_id), scenario)
        rows.append(PlanAlternative(node.price(plan).label, estimate.total_monthly_usd, hosting_url(scenario)))
    return tuple(sorted(rows, key=lambda row: row.monthly_usd))


def build_llm_self_hosting_view(
    query: Query | None = None,
    *,
    now: datetime | None = None,
) -> LLMSelfHostingView:
    query = query or {}
    now = now or datetime.now(UTC)
    inputs, parsed_validation = parse_inputs(query)
    validation = list(parsed_validation)
    model = find_model(inputs.model_id)
    node = find_node_pool(inputs.node_pool_id)
    quantization = find_quantization(inputs.quantization_id)
    estimate = estimate_hosting(model, node, quantization, inputs)
    preset = demand_preset(inputs)
    if estimate.context_issue and estimate.context_issue not in validation:
        validation.append(estimate.context_issue)
    baselines = current_api_baselines(now, inputs)
    review_date = utc_date(now)
    apis = tuple(
        replace(
            comparison,
            needs_review=review_date >= comparison.baseline.review_on,
            freshness=(
                f"Verified {comparison.baseline.verified_on} · review by "
                f"{comparison.baseline.review_on}"
                + (
                    " · review overdue: check the linked price before deciding"
                    if review_date >= comparison.baseline.review_on
                    else ""
                )
            ),
        )
        for comparison in compare_apis(inputs, estimate, baselines)
    )
    latency_title, latency_detail = hosting_latency(inputs)
    current_pilot_config = pilot_configuration_id(inputs)
    precisions = []
    for item in QUANTIZATIONS:
        if item.id not in model.supported_quantizations:
            continue
        scenario = replace(
            inputs,
            mode="advanced",
            quantization_id=item.id,
        )
        try:
            precision_node = automatic_node(scenario, inputs.billing_plan)
        except ValueError:
            precision_node = node
        scenario = replace(scenario, node_pool_id=precision_node.id)
        if pilot_configuration_id(scenario) != current_pilot_config:
            scenario = without_pilot_evidence(scenario)
        precisions.append(
            PrecisionComparison(
                item, estimate_hosting(model, precision_node, item, scenario), precision_node, hosting_url(scenario)
            )
        )
    budgets = []
    for speed in (0.5, 2):
        scenario = replace(inputs, tokens_per_second=inputs.tokens_per_second * speed)
        scenario = replace(scenario, replicas=replicas_for_demand(scenario))
        budgets.append(estimate_hosting(model, node, quantization, scenario).total_monthly_usd)
    return LLMSelfHostingView(
        inputs=inputs,
        models=FRONTIER_MODELS,
        node_pools=GKE_NODE_POOLS,
        quantizations=QUANTIZATIONS,
        selected_model=model,
        selected_node=node,
        selected_price=node.price(inputs.billing_plan),
        selected_quant=quantization,
        estimate=estimate,
        comparison=tuple(_catalog_comparison(inputs, candidate) for candidate in FRONTIER_MODELS),
        validation=tuple(validation),
        snapshot_date=MODEL_SNAPSHOT,
        presets=DEMAND_PRESETS,
        apis=apis,
        precisions=tuple(precisions),
        accelerators=_hosting_accelerators(inputs, model),
        demand_label=demand_label(inputs),
        selected_preset=preset,
        window_is_auto=first_value(query, "window") in (None, "auto"),
        billing_is_auto=first_value(query, "billing") in (None, "", "auto"),
        plan_alternatives=_plan_alternatives(inputs, model) if inputs.mode == "simple" else (),
        flex_start_source_url=FLEX_START_SOURCE_URL,
        custom_requests=inputs.requests_per_day != preset.requests_per_day,
        budget_low_usd=min(budgets),
        budget_high_usd=max(budgets),
        cost_plot=hosting_cost_plot(inputs, estimate, apis),
        sensitivity=hosting_sensitivity(inputs, baselines),
        latency_title=latency_title,
        latency_detail=latency_detail,
        model_source_url=next(
            (url for precision, url in model.checkpoint_urls if precision == quantization.id), model.weights_url
        ),
        gke_source_url=GKE_SOURCE_URL,
        cluster_hourly_usd=CLUSTER_HOURLY_USD,
        monthly_hours=MONTHLY_HOURS,
        price_source_url=PRICE_SOURCE_URL,
        tpu_price_source_url=TPU_PRICE_SOURCE_URL,
        current_pilot_config=current_pilot_config,
        comparison_ready=estimate.qualified and any(not row.request_issue for row in apis),
        form_values=scenario_parameters(replace(inputs, mode="advanced")),
        advanced_url=hosting_url(replace(inputs, mode="advanced")),
        simple_url=hosting_url(
            replace(
                inputs,
                mode="simple",
                # Simple mode offers Flex-start to batch workloads only.
                billing_plan=BillingPlan.ON_DEMAND
                if inputs.billing_plan is BillingPlan.FLEX and preset.api_mode is not APIMode.BATCH
                else inputs.billing_plan,
            )
        ),
    )
