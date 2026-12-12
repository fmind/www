"""LLM self-hosting calculator: input parsing, formulas, view models, and formatting, tested without HTTP."""

from dataclasses import replace
from datetime import UTC, datetime
from math import isclose
from urllib.parse import parse_qs, urlparse, urlsplit

import pytest

import www.sites.calculator as calculator
import www.sites.capacity as capacity
import www.sites.catalog_apis as catalog_apis
from tests.llm_hosting_support import NOW, view
from www.sites.agent import compare_hosting
from www.sites.calculator import build_llm_self_hosting_view
from www.sites.capacity import configuration_issue, find_node_pool, find_quantization, replicas_for_demand
from www.sites.catalog_apis import current_api_baselines
from www.sites.data import (
    API_BASELINES,
    DEFAULT_HOSTING_INPUTS,
    DEMAND_PRESETS,
    FRONTIER_MODELS,
    GKE_NODE_POOLS,
    QUANTIZATIONS,
)
from www.sites.economics import api_monthly_cost, estimate_hosting
from www.sites.formatting import (
    format_budget,
    format_count,
    format_decimal,
    format_employee_equivalent,
    format_number,
    format_usd,
    format_usd2,
    hosting_decision_copy,
    hosting_decision_title,
)
from www.sites.inputs import parse_inputs
from www.sites.models import APIRates, BillingPlan, CostFrame, FrontierModel
from www.sites.query import hosting_url, scenario_parameters

# Fleet sizing, billing plans, demand presets, and input validation.


def test_estimate_uses_whole_nodes_and_compute_plus_cluster_cost() -> None:
    model = next(model for model in FRONTIER_MODELS if model.id == "muse-glimmer-30b")
    node = next(node for node in GKE_NODE_POOLS if node.id == "a2-ultra-1g")
    quantization = next(item for item in QUANTIZATIONS if item.id == "fp16")
    inputs = replace(
        DEFAULT_HOSTING_INPUTS,
        replicas=2,
        duty_cycle_percent=50,
        memory_overhead_pct=25,
        tokens_per_second=10,
        target_utilization=50,
        output_tokens_request=1000,
    )

    estimate = estimate_hosting(model, node, quantization, inputs)

    assert estimate.required_memory_gb == pytest.approx(59.553253376 * 1.25)
    assert estimate.nodes_per_replica == 1
    assert estimate.total_nodes == 2
    assert estimate.total_gpus == 2
    assert estimate.total_monthly_usd == pytest.approx(
        2 * node.price(inputs.billing_plan).hourly_usd * 730 * 0.5 + 0.1 * 730,
    )
    assert estimate.capacity_tokens_month == 10 * 2 * 0.5 * 730 * 60 * 60 * 0.5


def test_invalid_required_query_values_fall_back_independently() -> None:
    result = view({"model": "unknown", "replicas": "0", "throughput": "NaN"})

    assert result.inputs.model_id == DEFAULT_HOSTING_INPUTS.model_id
    assert result.inputs.replicas == DEFAULT_HOSTING_INPUTS.replicas
    assert result.inputs.tokens_per_second == DEFAULT_HOSTING_INPUTS.tokens_per_second
    assert result.validation == (
        "Model (model) was not recognized; the default was used",
        "Serving replicas (replicas) must be a whole number between 1 and 100,000; the default was used",
        "Assumed output tokens/s per replica (throughput) must be between 0.1 and 1,000,000; the default was used",
    )


@pytest.mark.parametrize("preset", DEMAND_PRESETS, ids=lambda preset: preset.id)
def test_demand_presets_preserve_fleet_and_replace_demand(preset) -> None:
    result = view(
        {
            "preset": preset.id,
            "replicas": "3",
            "quant": "fp16",
            "requests": "999",
        },
    )

    assert result.inputs.replicas == 3
    assert result.inputs.quantization_id == "fp16"
    assert result.estimate.requests_month == preset.requests_per_day * preset.active_days
    assert result.inputs.input_tokens_request == preset.input_tokens
    assert result.inputs.output_tokens_request == preset.output_tokens
    assert result.demand_label == preset.name


def test_manual_demand_remains_custom() -> None:
    result = view({"requests": "7", "days": "2"})

    assert result.demand_label == "Custom demand"
    assert result.estimate.requests_month == 14


def test_api_baselines_charge_both_token_directions_at_actual_demand() -> None:
    result = view({"preset": "small-team"})

    assert [row.monthly_usd for row in result.apis] == pytest.approx(
        [46.2, 82.5, 165, 330, 440, 83.6, 11, 220, 440, 880, 11, 110, 220, 880]
    )
    assert result.estimate.demand_fits
    assert result.estimate.output_tokens_month == 13_200_000
    assert result.estimate.input_tokens_month == 44_000_000

    pipeline = view({"preset": "document-pipeline"})
    assert pipeline.apis[0].monthly_usd == pytest.approx(109.5)
    assert pipeline.estimate.total_monthly_usd == result.estimate.total_monthly_usd


def test_capacity_shortfall_and_unreachable_break_even() -> None:
    overloaded = view({"preset": "service", "throughput": "0.1"})
    assert not overloaded.estimate.demand_fits
    assert overloaded.estimate.demand_capacity_pct > 100
    assert all(not row.break_even_fits for row in overloaded.apis)

    fast = view({"preset": "service", "throughput": "10000"})
    assert fast.estimate.demand_fits
    assert fast.apis[0].break_even_fits
    assert fast.estimate.total_monthly_usd == overloaded.estimate.total_monthly_usd
    assert fast.apis[0].monthly_usd == overloaded.apis[0].monthly_usd

    row = fast.apis[0]
    price = row.per_thousand_requests_usd / 1000
    assert row.break_even_requests * price >= fast.estimate.total_monthly_usd
    assert (row.break_even_requests - 1) * price < fast.estimate.total_monthly_usd


def test_astra_long_context_pricing_boundary_is_provider_specific() -> None:
    short = view({"input-tokens": "272000"})
    long = view({"input-tokens": "272001"})
    short_by_name = {row.baseline.name: row.baseline for row in short.apis}
    long_by_name = {row.baseline.name: row.baseline for row in long.apis}

    assert (short_by_name["GPT-6.2 Astra"].input_per_million, short_by_name["GPT-6.2 Astra"].output_per_million) == (
        8,
        40,
    )
    assert (long_by_name["GPT-6.2 Astra"].input_per_million, long_by_name["GPT-6.2 Astra"].output_per_million) == (
        16,
        60,
    )
    assert (short_by_name["GPT-6.2 Sol"].input_per_million, long_by_name["GPT-6.2 Sol"].input_per_million) == (2, 4)
    assert (short_by_name["GPT-6.1 Terra"].input_per_million, long_by_name["GPT-6.1 Terra"].input_per_million) == (1, 2)
    assert (short_by_name["GPT-6 Luna"].input_per_million, long_by_name["GPT-6 Luna"].input_per_million) == (0.1, 0.2)
    assert long_by_name["Gemini 3.8 Flash"].input_per_million == short_by_name["Gemini 3.8 Flash"].input_per_million
    assert long_by_name["Claude Sonnet 5.5"].input_per_million == short_by_name["Claude Sonnet 5.5"].input_per_million


@pytest.mark.parametrize("key", ["requests", "days", "input-tokens", "tokens", "duty"])
@pytest.mark.parametrize("invalid", ["0", "-1", "NaN", "+Inf", "1e99", "oops"])
def test_demand_input_validation(key: str, invalid: str) -> None:
    result = view({key: invalid})

    assert len(result.validation) == 1
    assert result.inputs == DEFAULT_HOSTING_INPUTS


def test_unknown_preset_keeps_validated_manual_demand() -> None:
    result = view({"preset": "missing", "requests": "7"})

    assert result.validation == ("Workload (preset) was not recognized; the validated demand inputs were kept",)
    assert result.inputs.requests_per_day == 7


def test_checkpoint_precision_changes_memory_and_whole_nodes_determine_cost() -> None:
    small = view()
    by_format = {row.quantization.id: row.estimate for row in small.precisions}
    assert by_format["fp8"].weight_memory_gb == pytest.approx(39.7)
    assert by_format["fp16"].weight_memory_gb == pytest.approx(72.7)
    assert by_format["fp8"].total_monthly_usd == by_format["fp16"].total_monthly_usd
    large = view({"model": "muse-spark-open", "node": "a4", "quant": "nvfp4", "billing": "cud-1y"})
    by_format = {row.quantization.id: row.estimate for row in large.precisions}
    assert by_format["nvfp4"].total_gpus < by_format["fp16"].total_gpus
    assert by_format["nvfp4"].total_monthly_usd < by_format["fp16"].total_monthly_usd


def test_view_compares_all_catalog_models_in_deterministic_order() -> None:
    result = view({"model": "muse-glimmer-30b", "node": "a2-ultra-1g", "quant": "fp16"})
    assert len(result.models) == len(result.comparison) == 12
    assert tuple(row.model for row in result.comparison) == FRONTIER_MODELS
    assert result.estimate.nodes_per_replica == 1
    assert len(API_BASELINES) == 14
    assert isclose(result.estimate.weight_memory_gb, 59.553253376)


def test_query_mapping_uses_first_repeated_value() -> None:
    result = build_llm_self_hosting_view({"replicas": ["2", "8"]}, now=NOW)

    assert result.inputs.replicas == 2


@pytest.mark.parametrize(
    ("query", "automatic"),
    [
        ({}, True),
        ({"window": "auto"}, True),
        # Parsed query strings carry lists; the window picker must read them like every other field.
        ({"window": ["auto"]}, True),
        ({"window": ["auto", "8"]}, True),
        ({"window": "8"}, False),
        ({"window": ["8", "auto"]}, False),
    ],
)
def test_window_picker_follows_the_first_window_value(query: dict[str, str | list[str]], automatic: bool) -> None:
    result = build_llm_self_hosting_view({"preset": "service", **query}, now=NOW)

    assert result.window_is_auto == automatic
    assert result.inputs.demand_window_hours == (24 if automatic else 8)


def test_current_api_baselines_returns_immutable_date_adjusted_snapshots() -> None:
    adjusted = current_api_baselines(datetime(2027, 1, 1, tzinfo=UTC))
    flash_before = next(row for row in API_BASELINES if row.name == "Gemini 3.8 Flash")
    flash_after = next(row for row in adjusted if row.name == "Gemini 3.8 Flash")

    assert flash_after.input_per_million == flash_before.input_per_million * 2
    assert flash_before.input_per_million == 0.75


def test_compare_hosting_skips_html_only_plots_and_sensitivity(monkeypatch: pytest.MonkeyPatch) -> None:
    def forbidden(*_args: object, **_kwargs: object) -> object:
        raise AssertionError("HTML-only view helper must not run for MCP compare_hosting")

    monkeypatch.setattr(calculator, "hosting_cost_plot", forbidden)
    monkeypatch.setattr(calculator, "hosting_sensitivity", forbidden)
    result = compare_hosting({})
    assert result.inputs.model_id == DEFAULT_HOSTING_INPUTS.model_id
    assert result.apis
    assert result.model_comparisons


def test_template_decision_helpers_preserve_capacity_before_cost() -> None:
    overloaded = view({"preset": "service", "throughput": "0.1"})
    api_first = view()
    hosting_candidate = view(
        {
            "requests": "1000000",
            "days": "30",
            "input-tokens": "1000",
            "tokens": "300",
            "throughput": "10000",
            "window": "24",
        }
    )

    assert hosting_decision_title(overloaded) == "This fleet cannot cover the modeled demand"
    assert "monthly average cannot establish peak-time capacity" in hosting_decision_copy(overloaded)
    assert hosting_decision_title(api_first) == "Start with an API on cost grounds"
    assert "Claude Haiku 5.5" in hosting_decision_copy(api_first)
    assert hosting_decision_title(hosting_candidate) == "Self-hosting has a cost case to test"


def test_page_decision_and_own_sensitivity_cell_share_one_verdict() -> None:
    queries = (
        {"model": "kimi-k3-1-pro", "node": "g4-standard-48"},
        {"model": "gemma-4-31b", "input-tokens": "900000"},
        {"model": "kimi-k3-1-pro"},
        {"preset": "service", "throughput": "0.1"},
        {"tokens": "200000", "requests": "1"},
        {},
        {
            "requests": "1000000",
            "days": "30",
            "input-tokens": "1000",
            "tokens": "300",
            "throughput": "10000",
            "window": "24",
        },
    )
    pairs = set()
    for query in queries:
        result = view(query)
        # The middle cell is the visitor's own demand and speed.
        pairs.add((hosting_decision_title(result), result.sensitivity[1].cells[1].verdict))

    assert pairs == {
        ("This configuration is not supported", "Unsupported configuration"),
        ("The request exceeds this model's context limit", "Exceeds model context"),
        ("Confirm this multi-host configuration with a pilot", "Needs a multi-host pilot"),
        ("This fleet cannot cover the modeled demand", "Fleet too small"),
        ("No managed API baseline accepts this request", "No API accepts this request"),
        ("Start with an API on cost grounds", "API costs less"),
        ("Self-hosting has a cost case to test", "Fleet has a cost case"),
    }


def test_template_quantity_helper_pluralizes() -> None:
    assert format_count(1, "node") == "1 node"
    assert format_count(2, "GPU") == "2 GPUs"


@pytest.mark.parametrize("node", GKE_NODE_POOLS, ids=lambda node: node.id)
def test_every_published_billing_plan_charges_whole_nodes_and_keeps_idle_commitments(node) -> None:
    # The default model has no TPU recipe; Gemma 4 is verified on both Cloud TPU families.
    model = {"model": "gemma-4-26b-a4b"} if node.chip == "TPU" else {}
    for price in node.prices:
        full = view(model | {"node": node.id, "billing": price.plan.value, "replicas": "2"})
        partial = view(model | {"node": node.id, "billing": price.plan.value, "replicas": "2", "duty": "25"})
        assert bool(full.validation) == (node.id in ("g2-standard-12", "a2-ultra-1g") or price.plan.value == "flex")
        assert full.selected_price == price
        assert full.estimate.compute_monthly_usd == pytest.approx(full.estimate.total_nodes * price.hourly_usd * 730)
        assert partial.estimate.compute_monthly_usd == pytest.approx(
            full.estimate.compute_monthly_usd * (1 if price.committed else 0.25),
        )
        assert partial.estimate.capacity_tokens_month == full.estimate.capacity_tokens_month / 4
        assert partial.estimate.total_monthly_usd == pytest.approx(
            partial.estimate.compute_monthly_usd + 73,
        )


@pytest.mark.parametrize(
    ("node", "hourly", "one_year", "three_year", "vram"),
    [
        ("g2-standard-12", 1.000416348, 0.630262303, 0.450187356, 24),
        ("g4-standard-48", 4.49993, 3.105, 1.97945, 96),
    ],
)
def test_small_gpu_prices_use_resource_cuds_and_gpu_memory(node, hourly, one_year, three_year, vram) -> None:
    for plan, rate in (("on-demand", hourly), ("cud-1y", one_year), ("cud-3y", three_year)):
        # Qwen3.5 4B has a verified 16-bit checkpoint that fits one L4 or RTX PRO 6000.
        result = view({"model": "qwen3-5-4b", "node": node, "billing": plan, "quant": "fp16"})
        assert not result.validation
        assert result.selected_node.vram_gb == vram
        assert result.estimate.compute_monthly_usd == pytest.approx(rate * 730 * result.estimate.total_nodes)


@pytest.mark.parametrize(("node", "billing"), [("g2-standard-12", "flex"), ("a3-high", "unknown")])
def test_unsupported_billing_is_visible_and_uses_a_published_rate(node: str, billing: str) -> None:
    result = view({"node": node, "billing": billing})
    assert "billing" in result.validation[0]
    assert result.selected_price in result.selected_node.prices


def test_unsupported_billing_falls_back_to_a_plan_the_scenario_can_use() -> None:
    # A4 lists Flex-start first, but interactive serving rejects it.
    result = view({"model": "glm-5-3", "node": "a4", "billing": "on-demand"})
    assert result.selected_price.label == "1-year resource CUD"
    assert result.validation == (
        f"{result.selected_node.name} does not offer the on-demand billing plan; 1-year resource CUD was used",
    )
    assert not result.estimate.compatibility_issue


def test_unpublished_rate_is_rejected_by_calculation_boundary() -> None:
    from www.sites.models import BillingPlan

    node = next(node for node in GKE_NODE_POOLS if node.id == "a4")
    with pytest.raises(ValueError, match="does not offer on-demand"):
        node.price(BillingPlan.ON_DEMAND)


@pytest.mark.parametrize(("legacy", "billing"), [("a4-cud-3y", "cud-3y"), ("a4-flex", "flex")])
def test_old_a4_links_preserve_their_billing_plan(legacy: str, billing: str) -> None:
    result = view({"node": legacy})
    assert bool(result.validation) == (billing == "flex")
    assert result.inputs.node_pool_id == "a4"
    assert result.inputs.billing_plan.value == billing
    overridden = view({"node": legacy, "billing": "cud-1y"})
    assert overridden.inputs.billing_plan.value == "cud-1y"


@pytest.mark.parametrize("model", FRONTIER_MODELS, ids=lambda model: model.id)
def test_automatic_setup_uses_native_checkpoint_and_a_compatible_topology(model) -> None:
    result = build_llm_self_hosting_view({"model": model.id}, now=NOW)
    assert result.inputs.mode == "simple"
    # The default checkpoint is kept unless no machine with an on-demand rate can serve it.
    default_served = any(
        not configuration_issue(
            replace(result.inputs, quantization_id=model.default_quantization, node_pool_id=node.id)
        )
        for node in GKE_NODE_POOLS
        if any(price.plan is BillingPlan.ON_DEMAND for price in node.prices)
    )
    assert (result.selected_quant.id == model.default_quantization) == default_served
    assert result.selected_quant.id in model.supported_quantizations
    assert not result.validation
    assert not result.estimate.compatibility_issue
    assert result.selected_node.vram_gb * result.estimate.nodes_per_replica >= result.estimate.required_memory_gb
    assert result.estimate.nodes_per_replica == 1 or result.selected_node.multi_host


# API delivery modes, price freshness, scenario links, cost charts, and formatting.


def test_api_modes_include_warmup_and_storage() -> None:
    batch = view({"api-mode": "batch"})
    assert [row.monthly_usd for row in batch.apis] == pytest.approx(
        [23.1, 41.25, 82.5, 165, 220, 83.6, 5.5, 110, 220, 440, 5.5, 55, 110, 440]
    )
    ergo_batch = next(row for row in batch.apis if row.baseline.name == "Amazon Ergo 1.0")
    assert "no batch discount" in ergo_batch.mode_note

    cached = view(
        {
            "api-mode": "cached",
            "cache-prefix": "4096",
            "input-tokens": "6000",
            "tokens": "500",
            "requests": "20",
            "days": "1",
        },
    )
    assert [row.monthly_usd for row in cached.apis] == pytest.approx(
        [
            0.03922293333333333,
            0.07237466666666667,
            0.1441008,
            0.2882016,
            0.3842688,
            0.07553472,
            0.01009824,
            0.1941824,
            0.3883648,
            0.7611648,
            0.01009824,
            0.0970912,
            0.1941824,
            0.7767296,
        ],
    )
    for baseline in current_api_baselines(NOW, cached.inputs.input_tokens_request):
        _, one_group = api_monthly_cost(cached.inputs, baseline, 20)
        _, partial_group = api_monthly_cost(cached.inputs, baseline, 21)
        assert partial_group == one_group * 2

    fallback = view({"api-mode": "cached"})
    assert fallback.apis[0].monthly_usd == pytest.approx(46.2)
    assert "Standard rates applied" in fallback.apis[0].mode_note
    sonnet_fallback = next(row for row in fallback.apis if row.baseline.name == "Claude Sonnet 5.5")
    assert sonnet_fallback.monthly_usd < 220

    invalid_prefix = view({"api-mode": "cached", "cache-prefix": "9999"})
    sonnet_invalid = next(row for row in invalid_prefix.apis if row.baseline.name == "Claude Sonnet 5.5")
    assert sonnet_invalid.monthly_usd == 220


def test_cached_break_even_is_first_whole_request() -> None:
    result = view({"api-mode": "cached", "cache-prefix": "4096", "input-tokens": "6000"})

    for row in result.apis:
        before, _ = api_monthly_cost(result.inputs, row.baseline, row.break_even_requests - 1)
        at, _ = api_monthly_cost(result.inputs, row.baseline, row.break_even_requests)
        assert before < result.estimate.total_monthly_usd <= at


def test_price_expiry_and_review_are_visible() -> None:
    before = build_llm_self_hosting_view(
        now=datetime(2026, 12, 31, 23, 59, tzinfo=UTC),
    )
    after = build_llm_self_hosting_view(
        now=datetime(2027, 1, 1, tzinfo=UTC),
    )
    overdue = build_llm_self_hosting_view(
        now=datetime(2027, 1, 13, tzinfo=UTC),
    )

    assert after.apis[1].monthly_usd == before.apis[1].monthly_usd * 2
    assert after.apis[0].monthly_usd == before.apis[0].monthly_usd
    assert overdue.apis[1].needs_review
    assert "overdue" in overdue.apis[1].freshness
    assert not view().apis[1].needs_review


def test_scenario_links_preserve_every_assumption() -> None:
    result = view(
        {
            "api-mode": "cached",
            "overhead": "12.5",
            "measured-first": "1.3",
            "cache-requests": "7",
        },
    )

    for raw in (hosting_url(result.inputs), result.cost_plot.frames[result.cost_plot.selected].url):
        round_trip = view(parse_qs(urlparse(raw).query))
        assert round_trip.inputs == result.inputs
        assert not round_trip.validation

    for row_index, row in enumerate(result.sensitivity):
        for column_index, cell in enumerate(row.cells):
            candidate = view(parse_qs(urlparse(cell.url).query))
            assert candidate.inputs == cell.inputs
            assert not candidate.validation
            if row_index == column_index == 1:
                assert candidate.inputs == result.inputs


def frame_daily_requests(frame: CostFrame) -> float:
    """Daily requests that a slider frame's scenario link applies."""
    return float(parse_qs(urlparse(frame.url).query)["requests"][0])


def test_cost_explorer_frames_use_billing_and_capacity() -> None:
    result = view()
    current = result.cost_plot.frames[result.cost_plot.selected]
    assert frame_daily_requests(current) * result.inputs.active_days == result.estimate.requests_month
    assert "$82.50" in current.summary
    assert result.cost_plot.capacity_x
    assert len(result.cost_plot.break_evens) == len(API_BASELINES)

    previous = 0.0
    for frame in result.cost_plot.frames:
        assert frame_daily_requests(frame) > previous
        assert "NaN" not in frame.x
        previous = frame_daily_requests(frame)

    extreme = view({"requests": "10000000", "days": "31", "throughput": "0.1"})
    selected = extreme.cost_plot.frames[extreme.cost_plot.selected]
    assert frame_daily_requests(selected) == 10_000_000
    assert "310,000,000 requests/month" in selected.label
    assert "beyond" in selected.summary


@pytest.mark.parametrize(
    "query",
    [
        None,
        {"days": "1"},
        {"requests": "651.4", "days": "31"},
        {"api-mode": "cached", "input-tokens": "6000", "cache-prefix": "4096"},
        {"requests": "10000000", "node": "a4", "billing": "cud-3y", "model": "kimi-k3-1-pro"},
    ],
)
def test_cost_chart_has_round_labels_and_workloads_with_exact_costs(query) -> None:
    result = view(query)
    for tick in (*result.cost_plot.x_ticks, *result.cost_plot.y_ticks):
        assert "." not in tick.label
    assert len(result.cost_plot.x_ticks) <= 5
    assert len(result.cost_plot.y_ticks) <= 5
    for index, frame in enumerate(result.cost_plot.frames):
        daily = frame_daily_requests(frame)
        if index != result.cost_plot.selected:
            assert daily.is_integer()
            assert str(int(daily)).rstrip("0") in {"1", "2", "5"}
        assert 1 <= daily <= 10_000_000
        assert f"{format_number(daily)} {'request' if daily == 1 else 'requests'}/day" in frame.label
        for api in result.apis:
            cost = api_monthly_cost(result.inputs, api.baseline, daily * result.inputs.active_days)[0]
            assert f"{api.baseline.name} {format_usd2(cost)}" in frame.summary
        assert 130 <= float(frame.x) <= 720
    current = result.cost_plot.frames[result.cost_plot.selected]
    assert view(parse_qs(urlparse(current.url).query)).inputs == result.inputs
    for line in result.cost_plot.lines:
        for point in line.points.split():
            x, y = map(float, point.split(","))
            assert 130 <= x <= 720
            assert 40 <= y <= 300


def test_selected_node_describes_hardware_separately_from_billing() -> None:
    result = view({"node": "a2-ultra-1g"})

    assert result.selected_node.name == "A2 Ultra · 1\u00d7 A100 · 80 GB"
    assert result.selected_price.label == "On-demand"
    assert result.selected_node.gpu == "1\u00d7 NVIDIA A100 80GB"


def test_latency_does_not_follow_monthly_capacity() -> None:
    result = view()
    assert result.estimate.demand_fits
    assert result.latency_title == "Responsiveness is still unproved"

    query = {
        "measured-concurrency": "8",
        "measured-first": "1.5",
        "measured-complete": "25",
        "confirm-pilot": view().current_pilot_config,
    }
    assert view(query).latency_title == "The recorded pilot meets your latency targets"
    query["measured-first"] = "3"
    assert view(query).latency_title == "The recorded pilot misses a latency target"
    query["measured-concurrency"] = "7"
    assert view(query).latency_title == "Responsiveness is still unproved"


def test_optional_input_validation_uses_explicit_defaults() -> None:
    result = view(
        {
            "api-mode": "free",
            "cache-requests": "0",
            "measured-first": "NaN",
        },
    )

    assert result.inputs == DEFAULT_HOSTING_INPUTS
    assert result.validation == (
        "API pricing mode (api-mode) was not recognized; the default was used",
        "Calls per cache group (cache-requests) must be a whole number between 1 and 1,000,000; the default was used",
        "Measured p95 first token (measured-first) must be between 0 and 3,600; the default was used",
    )


@pytest.mark.parametrize("invalid", [" 2", "2 ", "1_0", "2.0", "\u0662"])
def test_integer_syntax_boundary(invalid: str) -> None:
    result = view({"replicas": invalid})

    assert result.inputs.replicas == DEFAULT_HOSTING_INPUTS.replicas
    assert len(result.validation) == 1


def test_scenario_url_uses_shortest_round_trip_decimal_without_exponents() -> None:
    # repr(1e-7) is "1e-07"; shared URLs must spell it out.
    result = view({"overhead": "0.0000001"})

    raw = hosting_url(result.inputs)
    assert "overhead=0.0000001" in raw
    assert view(parse_qs(urlparse(raw).query)).inputs == result.inputs


def test_removed_quality_lab_parameters_are_ignored_on_the_page_and_rejected_by_mcp() -> None:
    # Advanced URLs shared before the quality lab was removed carried all of these keys.
    legacy = {"quality": "on", "tasks": "250", "review-rate": "60"} | {
        f"quality-{index}-{name}": value
        for index in range(6)
        for name, value in (("acceptance", "1e-310"), ("calls", "2.5"), ("review", "oops"))
    }
    current = {"requests": "500", "replicas": "2"}

    result = view(current | legacy)

    assert not result.validation
    assert result.inputs == view(current).inputs
    assert not legacy.keys() & scenario_parameters(result.inputs).keys()
    # A removed key alone no longer selects advanced mode, and still reports nothing.
    simple, validation = parse_inputs({"quality": "on", "tasks": "250"})
    assert (simple.mode, validation) == ("simple", ())
    for key, value in legacy.items():
        with pytest.raises(ValueError, match="Unknown calculator parameter"):
            compare_hosting({key: value})
    assert "tasks" not in compare_hosting({}).model_dump()


def test_inconsistent_latency_measurements_are_cleared() -> None:
    result = view({"measured-first": "10", "measured-complete": "5", "measured-concurrency": "8"})

    assert result.validation == (
        "Recorded first-token time cannot exceed completion time; both measurements were cleared",
    )
    assert result.inputs.measured_first_token == 0
    assert result.latency_title == "Responsiveness is still unproved"


@pytest.mark.parametrize(
    ("function", "value", "expected"),
    [
        (format_decimal, (1234.125, 2), "1,234.13"),
        (format_decimal, (-1234.5, 0), "-1,235"),
        (format_number, (2_500_000,), "2.50M"),
        (format_number, (1200,), "1.2k"),
        (format_usd, (1234.5,), "$1,235"),
        (format_usd2, (13.2,), "$13.20"),
    ],
)
def test_template_formatting_helpers(function, value: tuple[float, ...], expected: str) -> None:
    assert function(*value) == expected


# Fractional quantities, API availability, sensitivity verdicts, and number rounding.


QUALIFIED_VERDICTS = {"Fleet has a cost case", "API costs less", "No API accepts this request"}


@pytest.mark.parametrize("parameter", ["days", "tokens", "input-tokens", "cache-prefix"])
def test_whole_quantities_reject_fractions_for_agents(parameter: str) -> None:
    result = view({parameter: "21"})
    assert result.validation == ()
    # Whole quantities are integers end to end: shared URLs never gain a decimal point.
    assert scenario_parameters(result.inputs)[parameter] == "21"
    assert f'"{parameter}":"21"' in compare_hosting({parameter: "21"}).model_dump_json()
    with pytest.raises(ValueError, match=rf"\({parameter}\) must be a whole number"):
        compare_hosting({parameter: "21.5"})


def test_unavailable_apis_are_never_the_lowest_or_plotted() -> None:
    result = view({"tokens": "100000"})
    unavailable = result.apis[:5]
    available = result.apis[5:]
    assert len(unavailable) == 5
    assert all(api.request_issue for api in unavailable)
    assert all(not api.request_issue for api in available)

    for row in result.sensitivity:
        for cell in row.cells:
            requests = cell.inputs.requests_per_day * cell.inputs.active_days
            costs = [api_monthly_cost(cell.inputs, api.baseline, requests)[0] for api in available]
            assert cell.cheapest_api_usd == min(costs)

    plot = result.cost_plot
    assert [(line.series, line.name) for line in plot.lines] == [
        (0, "GKE fleet"),
        *((index, api.baseline.name) for index, api in enumerate(result.apis, start=1) if not api.request_issue),
    ]
    assert plot.unavailable == tuple(f"{api.baseline.name}: {api.request_issue}" for api in unavailable)
    assert all(api.baseline.name not in tick.label for api in unavailable for tick in plot.break_evens)
    assert all(f"{api.baseline.name} unavailable" in frame.summary for api in unavailable for frame in plot.frames)


@pytest.mark.parametrize(
    "query",
    [
        None,
        {"requests": "4000"},
        {"node": "g2-standard-12"},
        {"input-tokens": "256000", "tokens": "1"},
        {"tokens": "200000", "requests": "1"},
    ],
)
def test_sensitivity_verdict_matches_cell_styling(query: dict[str, str] | None) -> None:
    for row in view(query).sensitivity:
        for cell in row.cells:
            assert cell.fits == (cell.verdict in QUALIFIED_VERDICTS), cell.verdict


@pytest.mark.parametrize(
    ("value", "expected"),
    [
        (0.5, "1"),
        (2.5, "3"),
        (999.4, "999"),
        (999.6, "1.0k"),
        (1250, "1.3k"),
        (999_949, "999.9k"),
        (999_960, "1.00M"),
        (999_996_000, "1.00B"),
        (5e15, "5000.00T"),
    ],
)
def test_format_number_rolls_units_and_rounds_like_format_decimal(value: float, expected: str) -> None:
    assert format_number(value) == expected


@pytest.mark.parametrize(
    ("value", "expected"),
    [
        (9.994, "$9.99"),
        (999.4, "$999"),
        (1250, "$1.3k"),
        (999_949, "$999.9k"),
        (999_960, "$1.0M"),
        (15_972_606.15, "$16.0M"),
        (52_104_000, "$52.1M"),
        (999_960_000, "$1.0B"),
        (12_400_000_000, "$12.4B"),
    ],
)
def test_format_budget_rolls_into_millions_and_billions(value: float, expected: str) -> None:
    assert format_budget(value) == expected


def test_slider_labels_use_singular_units() -> None:
    frame = view({"days": "1"}).cost_plot.frames[0]
    assert frame.label.startswith("1 request/day · 1 request/month")


# Context limits, multi-host topology, and pilot evidence binding.


def pilot():
    return view(
        {
            "measured-first": "1",
            "measured-complete": "5",
            "measured-concurrency": "8",
            "confirm-pilot": view().current_pilot_config,
        }
    )


def test_context_budget_is_retained_but_cannot_produce_a_hosting_verdict() -> None:
    result = view({"model": "gemma-4-31b", "input-tokens": "262144", "tokens": "1"})
    assert result.inputs.input_tokens_request == 262144
    assert result.estimate.context_issue
    assert not result.estimate.qualified
    assert result.estimate.context_issue in result.validation
    assert "context" in hosting_decision_title(result).lower()
    assert all(not cell.fits for row in result.sensitivity for cell in row.cells)


def test_context_limit_is_inclusive_of_input_and_output() -> None:
    assert view({"model": "gemma-4-31b", "input-tokens": "261144", "tokens": "1000"}).estimate.qualified
    assert not view({"model": "gemma-4-31b", "input-tokens": "261144", "tokens": "1001"}).estimate.qualified
    assert view(
        {"model": "qwen4-35b-a3b", "input-tokens": "1000000", "tokens": "48576", "requests": "1"}
    ).estimate.qualified
    assert not view(
        {"model": "qwen4-35b-a3b", "input-tokens": "1000000", "tokens": "48577", "requests": "1"}
    ).estimate.qualified


def test_l4_memory_spanning_hosts_requires_a_configuration_pilot() -> None:
    result = view({"node": "g2-standard-12"})
    assert result.estimate.nodes_per_replica == 3
    assert not result.estimate.topology_confirmed
    assert not result.estimate.qualified
    assert "not supported" in hosting_decision_title(result).lower()
    assert not result.comparison_ready
    assert all(not cell.fits for row in result.sensitivity for cell in row.cells)
    confirmed = view(
        {
            "node": "g2-standard-12",
            "confirm-pilot": result.current_pilot_config,
            "measured-first": "1",
            "measured-complete": "5",
            "measured-concurrency": "8",
        }
    )
    assert not confirmed.estimate.topology_confirmed
    assert not confirmed.estimate.qualified
    assert confirmed.estimate.compatibility_issue
    # NVFP4 would fit one L4 by nominal size, but this model released no such checkpoint.
    assert not view({"node": "g2-standard-12", "quant": "nvfp4"}).estimate.qualified


def test_partial_multi_host_pilot_cannot_qualify_the_configuration() -> None:
    unproved = view({"node": "g2-standard-12"})
    partial = view(
        {
            "node": "g2-standard-12",
            "confirm-pilot": unproved.current_pilot_config,
            "measured-first": "1",
        }
    )
    assert partial.inputs.pilot_config == partial.current_pilot_config
    assert not partial.estimate.topology_confirmed
    assert not partial.estimate.qualified
    assert "unproved" in partial.latency_title


@pytest.mark.parametrize("model", ["qwen4-35b-a3b", "kimi-k3-1-pro"])
def test_mcp_comparisons_cannot_borrow_another_configuration_pilot(model: str) -> None:
    parameters = {
        "model": model,
        "node": "a3-ultra",
        "quant": "mxfp4" if model == "kimi-k3-1-pro" else "fp16",
        "requests": "1",
    }
    baseline = compare_hosting(parameters)
    result = compare_hosting(
        {
            **parameters,
            "confirm-pilot": baseline.pilot_configuration,
            "measured-first": "1",
            "measured-complete": "5",
            "measured-concurrency": str(baseline.inputs.concurrency),
        }
    )
    assert not result.validation
    assert result.estimate.topology_confirmed
    for row in result.model_comparisons:
        if row.estimate.nodes_per_replica > 1:
            assert row.estimate.topology_confirmed == (row.model_id == model)
            if row.model_id != model:
                assert not row.estimate.qualified
    for precision in result.precision_comparisons:
        if precision.estimate.nodes_per_replica > 1:
            assert precision.estimate.topology_confirmed == (precision.quantization_id == result.inputs.quantization_id)
            if precision.quantization_id != result.inputs.quantization_id:
                assert not precision.estimate.qualified


@pytest.mark.parametrize("tokens", ["131073", "1000000"])
def test_api_output_limits_disable_unavailable_comparisons(tokens: str) -> None:
    result = view({"tokens": tokens})
    assert all(api.request_issue for api in result.apis)
    assert not result.comparison_ready
    # Amazon Ergo 1.0 accepts up to 131,072 output tokens, beyond the 128,000 Claude/OpenAI cap.
    ergo_only = view({"tokens": "128001"})
    assert [api.baseline.name for api in ergo_only.apis if not api.request_issue] == ["Amazon Ergo 1.0"]


def test_api_limits_enforce_combined_context_windows() -> None:
    over_limit = view({"input-tokens": "1000000", "tokens": "60000"})
    # Gemini 3.x publishes separate input/output limits; Gemini 4, Bedrock Ergo, Claude, and OpenAI enforce combined windows.
    assert all(not api.request_issue for api in over_limit.apis[:2])
    assert all(api.request_issue for api in over_limit.apis[2:])

    gemini_limit = view({"input-tokens": "983040", "tokens": "65536"})
    assert all(not api.request_issue for api in gemini_limit.apis[:6])
    assert all(
        api.request_issue == "Input plus output exceeds the 1,000,000-token context limit"
        for api in gemini_limit.apis[6:10]
    )
    assert all(api.request_issue == "Input exceeds the 922,000-token limit" for api in gemini_limit.apis[10:])

    # OpenAI GPT-6/6.1/6.2 models cap input at 922,000 tokens inside a 1,050,000-token context window.
    openai_limit = view({"input-tokens": "922000", "tokens": "128000"})
    assert all(not api.request_issue for api in openai_limit.apis[10:])
    openai_over = view({"input-tokens": "922001", "tokens": "1000"})
    assert all(api.request_issue == "Input exceeds the 922,000-token limit" for api in openai_over.apis[10:])


def test_pilot_confirmation_survives_a_shared_url() -> None:
    result = pilot()
    assert "meets your latency targets" in result.latency_title
    assert result.inputs.pilot_config == result.current_pilot_config
    shared = view(parse_qs(urlsplit(hosting_url(result.inputs)).query))
    assert shared.inputs == result.inputs
    assert shared.latency_title == result.latency_title
    assert not shared.validation


def test_precision_alternative_clears_pilot_when_automatic_hardware_changes() -> None:
    parameters = {"model": "qwen4-35b-a3b", "quant": "fp16", "node": "a3-ultra"}
    measured = view(
        parameters
        | {
            "measured-first": "1",
            "measured-complete": "5",
            "measured-concurrency": "8",
            "confirm-pilot": view(parameters).current_pilot_config,
        }
    )
    assert measured.inputs.pilot_config
    alternative = next(row for row in measured.precisions if row.quantization.id == "fp16")
    assert alternative.node.id == "g4-standard-48"
    shared = view(parse_qs(urlsplit(alternative.url).query))
    assert not shared.validation
    assert shared.estimate == alternative.estimate
    assert shared.inputs.measured_first_token == 0
    assert shared.inputs.measured_completion == 0
    assert shared.inputs.measured_concurrency == 0
    assert not shared.inputs.pilot_config


@pytest.mark.parametrize(
    "change",
    [
        {"model": "kimi-k3-1-pro"},
        {"node": "a2-ultra-1g"},
        {"quant": "fp16"},
        {"input-tokens": "4000"},
        {"tokens": "1000"},
        {"replicas": "2"},
        {"throughput": "500"},
        {"overhead": "35"},
        {"concurrency": "16"},
    ],
)
def test_configuration_changes_invalidate_a_previous_pilot(change: dict[str, str]) -> None:
    query = parse_qs(urlsplit(hosting_url(pilot().inputs)).query)
    query.update({key: [value] for key, value in change.items()})
    result = view(query)
    assert result.inputs.measured_first_token == 0
    assert result.inputs.measured_completion == 0
    assert result.inputs.measured_concurrency == 0
    assert not result.inputs.pilot_config
    assert "unproved" in result.latency_title
    assert any("pilot measurements belong to a different serving configuration" in item for item in result.validation)


def test_billing_and_monthly_demand_do_not_invalidate_runtime_measurements() -> None:
    query = parse_qs(urlsplit(hosting_url(pilot().inputs)).query)
    query.update({"billing": ["cud-3y"], "requests": ["2000"], "days": ["30"], "duty": ["25"]})
    result = view(query)
    assert result.inputs.measured_first_token == 1
    assert "meets your latency targets" in result.latency_title
    assert not result.validation


def test_unbound_legacy_measurements_need_explicit_confirmation() -> None:
    result = view({"measured-first": "1", "measured-complete": "5", "measured-concurrency": "8"})
    assert result.inputs.measured_first_token == 1
    assert "confirm" in result.latency_title.lower()
    assert not result.inputs.pilot_config


def test_sensitivity_links_clear_stale_measurements_before_serializing() -> None:
    result = pilot()
    for row in result.sensitivity:
        for cell in row.cells:
            replay = view(parse_qs(urlsplit(cell.url).query))
            assert not replay.validation
            assert replay.inputs == cell.inputs
            assert bool(cell.inputs.pilot_config) == (cell.inputs.tokens_per_second == result.inputs.tokens_per_second)


def test_stale_confirmation_cannot_rebind_old_measurements_to_new_hardware() -> None:
    result = view(
        {
            "node": "a2-ultra-1g",
            "confirm-pilot": view().current_pilot_config,
            "measured-first": "1",
            "measured-complete": "5",
            "measured-concurrency": "8",
        }
    )
    # The measurements stay for a fresh confirmation but never bind to the new hardware.
    assert not result.inputs.pilot_config
    assert result.inputs.measured_first_token == 1
    assert "confirm" in result.latency_title.lower()
    assert any("check recorded latency again" in item for item in result.validation)


def test_measurements_entered_with_a_concurrency_change_survive_until_confirmed() -> None:
    query = {
        "mode": "advanced",
        "concurrency": "16",
        "measured-concurrency": "16",
        "measured-first": "1",
        "measured-complete": "10",
        "confirm-pilot": view().current_pilot_config,
    }
    pending = view(query)
    assert (pending.inputs.measured_concurrency, pending.inputs.measured_first_token) == (16, 1)
    assert pending.inputs.measured_completion == 10
    assert not pending.inputs.pilot_config

    confirmed = view({**query, "confirm-pilot": pending.current_pilot_config})
    assert confirmed.inputs.pilot_config == pending.current_pilot_config
    assert not confirmed.validation


def test_invalid_pilot_reference_is_not_reflected_into_the_page() -> None:
    result = view({"pilot": "untrusted-value", "measured-first": "1"})
    assert not result.inputs.pilot_config
    assert all("untrusted-value" not in item for item in result.validation)


@pytest.mark.parametrize("mode", ["simple", "advanced"])
def test_query_text_is_never_reflected_into_validation_messages(mode: str) -> None:
    marker = "untrusted<text>"
    # An explicit machine once echoed an unknown billing plan in its availability message.
    result = build_llm_self_hosting_view({"mode": mode, "node": "a3-high", "billing": marker}, now=NOW)
    assert "Pricing plan (billing) was not recognized; the default was used" in result.validation
    assert result.selected_price in result.selected_node.prices
    keys = scenario_parameters(DEFAULT_HOSTING_INPUTS).keys() | {"preset", "pilot", "confirm-pilot", "platform"}
    for key in keys:
        for machine in ({}, {"node": "a3-high"}, {"node": "auto"}):
            messages = build_llm_self_hosting_view({"mode": mode, **machine, key: marker}, now=NOW).validation
            assert all(marker not in message for message in messages), (key, messages)


# Simple mode, automatic fleets, and source-backed compatibility and pricing boundaries.
# These call the calculator directly: its default mode and the real clock unless `now` is given.


@pytest.mark.parametrize(
    ("preset", "requests", "input_tokens", "output_tokens"),
    [
        ("small-team", 22_000, 44_000_000, 13_200_000),
        ("document-pipeline", 30_000, 240_000_000, 15_000_000),
        ("department", 220_000, 880_000_000, 220_000_000),
        ("service", 3_000_000, 3_000_000_000, 900_000_000),
    ],
)
def test_automated_presets_count_every_model_call(preset, requests, input_tokens, output_tokens) -> None:
    result = build_llm_self_hosting_view({"preset": preset})
    assert not result.validation
    assert result.estimate.requests_month == requests
    assert result.estimate.input_tokens_month == input_tokens
    assert result.estimate.output_tokens_month == output_tokens
    assert build_llm_self_hosting_view(parse_qs(urlsplit(hosting_url(result.inputs)).query)).inputs == result.inputs


def test_operations_budget_is_removed_from_costs_and_agent_parameters() -> None:
    original = build_llm_self_hosting_view({})
    legacy = build_llm_self_hosting_view({"platform": "5000"})
    assert legacy.validation == ("Operations budget is no longer included; totals cover GPU compute and the GKE fee",)
    assert legacy.estimate.total_monthly_usd == original.estimate.total_monthly_usd
    assert legacy.estimate.total_monthly_usd == pytest.approx(
        legacy.estimate.compute_monthly_usd + legacy.estimate.control_monthly_usd
    )
    serialized = compare_hosting({}).model_dump()
    assert "platform_monthly_usd" not in serialized["inputs"]
    assert "platform_monthly_usd" not in serialized["estimate"]
    assert "platform" not in serialized["parameters"]
    with pytest.raises(ValueError, match="Unknown calculator parameter"):
        compare_hosting({"platform": "5000"})


def test_simple_usage_window_sizes_capacity_without_inflating_volume_or_api_bills() -> None:
    steady = build_llm_self_hosting_view(
        {"mode": "simple", "preset": "document-pipeline", "requests": "7500", "window": "24"}
    )
    workday = build_llm_self_hosting_view(
        {"mode": "simple", "preset": "document-pipeline", "requests": "7500", "window": "8"}
    )
    peak = build_llm_self_hosting_view(
        {"mode": "simple", "preset": "document-pipeline", "requests": "7500", "window": "1"}
    )
    assert steady.estimate.qualified
    assert [result.inputs.replicas for result in (steady, workday, peak)] == [1, 3, 17]
    for concentrated in (workday, peak):
        assert not concentrated.validation
        assert concentrated.estimate.demand_fits
        assert concentrated.estimate.daily_demand_fits
        assert concentrated.estimate.qualified
        assert concentrated.estimate.requests_month == steady.estimate.requests_month
        assert concentrated.estimate.compute_monthly_usd == pytest.approx(
            steady.estimate.compute_monthly_usd
            * concentrated.inputs.replicas
            * concentrated.inputs.demand_window_hours
            / 24
        )
        assert [row.monthly_usd for row in concentrated.apis] == [row.monthly_usd for row in steady.apis]
    assert workday.estimate.capacity_requests_day == pytest.approx(steady.estimate.capacity_requests_day)
    assert peak.estimate.capacity_requests_day == pytest.approx(steady.estimate.capacity_requests_day / 24 * 17)
    assert peak.estimate.required_output_tokens_per_second == pytest.approx(7500 * 500 / 3600)
    assert peak.estimate.usable_output_tokens_per_second == 1105
    assert peak.estimate.capacity_requests_month == 238680
    expanded = build_llm_self_hosting_view({"mode": "advanced", "preset": "department", "window": "8", "replicas": "6"})
    assert expanded.estimate.qualified
    assert expanded.estimate.compute_monthly_usd == pytest.approx(6 * expanded.selected_price.hourly_usd * 730)
    fixed_peak = build_llm_self_hosting_view({"mode": "advanced", "preset": "document-pipeline", "window": "1"})
    frame = fixed_peak.cost_plot.frames[fixed_peak.cost_plot.selected]
    assert "beyond this fleet's capacity" in frame.summary
    assert any(row.break_even_fits for row in peak.apis)


@pytest.mark.parametrize("preset", DEMAND_PRESETS, ids=lambda preset: preset.id)
@pytest.mark.parametrize("window", ["24", "8", "1"])
def test_automatic_fleet_is_minimal_and_survives_mode_and_url_changes(preset, window: str) -> None:
    result = build_llm_self_hosting_view({"preset": preset.id, "window": window})
    assert not result.validation
    assert result.estimate.qualified
    assert result.estimate.window_capacity_pct <= 100
    assert result.estimate.demand_capacity_pct <= 100
    assert build_llm_self_hosting_view(parse_qs(urlsplit(hosting_url(result.inputs)).query)).inputs == result.inputs
    advanced = build_llm_self_hosting_view(parse_qs(urlsplit(result.advanced_url).query))
    assert not advanced.validation
    assert advanced.inputs == replace(result.inputs, mode="advanced")
    assert advanced.estimate == result.estimate
    if result.inputs.replicas > 1:
        smaller = estimate_hosting(
            result.selected_model,
            result.selected_node,
            result.selected_quant,
            replace(result.inputs, replicas=result.inputs.replicas - 1),
        )
        assert not smaller.daily_demand_fits or not smaller.demand_fits


def test_busy_peak_needs_more_than_eight_replicas_and_agent_returns_the_resolved_fleet() -> None:
    result = compare_hosting({"preset": "service", "window": "1"})
    assert result.inputs.replicas == 129
    assert result.estimate.total_nodes == 129
    assert result.comparison_ready


@pytest.mark.parametrize("preset", DEMAND_PRESETS, ids=lambda preset: preset.id)
def test_largest_simple_workload_preserves_its_fleet_in_advanced_mode(preset) -> None:
    result = build_llm_self_hosting_view({"mode": "simple", "preset": preset.id, "requests": "10000000", "window": "1"})
    advanced = build_llm_self_hosting_view(parse_qs(urlsplit(result.advanced_url).query))
    assert not result.validation
    assert not advanced.validation
    assert advanced.inputs == replace(result.inputs, mode="advanced")
    assert advanced.estimate == result.estimate


def test_sizing_also_checks_monthly_capacity_for_a_31_day_workload() -> None:
    inputs = replace(
        DEFAULT_HOSTING_INPUTS,
        requests_per_day=5616,
        active_days=31,
        output_tokens_request=1000,
        demand_window_hours=24,
    )
    assert replicas_for_demand(inputs) == 2


def test_advanced_window_changes_capacity_while_preserving_the_manually_selected_fleet() -> None:
    flat = build_llm_self_hosting_view(
        {"mode": "advanced", "preset": "document-pipeline", "replicas": "1", "window": "24"}
    )
    peak = build_llm_self_hosting_view(
        {"mode": "advanced", "preset": "document-pipeline", "replicas": "1", "window": "1"}
    )
    assert flat.estimate.qualified
    assert not peak.estimate.qualified
    assert peak.inputs.replicas == flat.inputs.replicas == 1
    assert peak.estimate.total_monthly_usd == flat.estimate.total_monthly_usd
    assert peak.estimate.requests_month == flat.estimate.requests_month


@pytest.mark.parametrize("window", ["0", "-1", "25", "nan", "inf"])
def test_invalid_usage_windows_fail_closed(window: str) -> None:
    for mode in ("simple", "advanced"):
        parameters = {"mode": mode, "window": window}
        result = build_llm_self_hosting_view(parameters)
        assert result.validation
        assert result.inputs.demand_window_hours == 8
        with pytest.raises(ValueError, match="Invalid calculator parameters"):
            compare_hosting(parameters)


def test_custom_advanced_window_returns_to_a_supported_simple_choice() -> None:
    advanced = build_llm_self_hosting_view({"mode": "advanced", "window": "2.5"})
    assert not advanced.validation
    assert advanced.inputs.demand_window_hours == 2.5
    simple = build_llm_self_hosting_view(parse_qs(urlsplit(advanced.simple_url).query))
    assert not simple.validation
    assert simple.inputs.demand_window_hours == 24


@pytest.mark.parametrize("model", FRONTIER_MODELS, ids=lambda model: model.id)
@pytest.mark.parametrize("billing", ["on-demand", "cud-1y", "cud-3y"])
def test_every_simple_model_has_a_supported_checkpoint_and_billing_plan(model, billing: str) -> None:
    result = build_llm_self_hosting_view({"model": model.id, "billing": billing})
    assert not result.validation
    assert result.selected_quant.id in model.supported_quantizations
    assert result.estimate.weight_memory_gb == dict(model.checkpoint_memory)[result.selected_quant.id]
    assert not result.estimate.compatibility_issue
    assert result.selected_price.plan == billing
    assert result.estimate.compute_monthly_usd == pytest.approx(
        result.estimate.total_nodes * result.selected_price.hourly_usd * 730
    )


@pytest.mark.parametrize(
    "parameters",
    [
        {"model": "qwen4-35b-a3b", "node": "a2-ultra-1g", "quant": "fp8"},
        {"model": "qwen4-35b-a3b", "node": "g2-standard-12", "quant": "fp16"},
        {"model": "muse-glimmer-30b", "node": "a3-ultra", "quant": "nvfp4"},
        {"model": "muse-glimmer-30b", "node": "g2-standard-12", "quant": "fp16"},
        {"model": "amazon-ergo", "node": "a4", "quant": "mxfp4", "billing": "cud-1y"},
        {"model": "kimi-k3-1-pro", "node": "g4-standard-48", "quant": "mxfp4"},
        {"model": "glm-5-3", "node": "a3-high", "quant": "fp8"},
        {"model": "amazon-ergo", "node": "g4-standard-48", "quant": "mxfp4"},
        {"model": "mistral-large-4", "node": "a4", "quant": "fp8", "billing": "cud-1y"},
        {"model": "mistral-large-4", "node": "a3-high", "quant": "fp8"},
        {"model": "amazon-ergo", "node": "tpu7x-standard-4t", "quant": "mxfp4"},
        {"model": "qwen4-35b-a3b", "node": "ct6e-standard-8t", "quant": "fp16"},
        {"model": "qwen3-5-4b", "node": "tpu7x-standard-4t", "quant": "fp16"},
        {"model": "gemma-4-26b-a4b", "node": "ct6e-standard-8t", "quant": "fp8"},
        {"model": "gemma-4-26b-a4b", "node": "tpu7x-standard-4t", "quant": "nvfp4"},
        {"model": "muse-spark-open", "node": "a3-high", "quant": "fp16"},
    ],
)
def test_unsupported_combinations_cannot_qualify_or_be_overridden_by_a_pilot(parameters) -> None:
    result = build_llm_self_hosting_view(parameters)
    assert result.estimate.compatibility_issue
    assert not result.estimate.qualified
    assert not result.comparison_ready
    with pytest.raises(ValueError, match="Invalid calculator parameters"):
        compare_hosting(parameters)
    recorded = build_llm_self_hosting_view(
        parameters
        | {
            "confirm-pilot": result.current_pilot_config,
            "measured-concurrency": "8",
            "measured-first": "1",
            "measured-complete": "5",
        }
    )
    assert not recorded.estimate.qualified
    assert recorded.estimate.compatibility_issue


def test_native_fp4_sizes_include_mixed_precision_and_scales() -> None:
    glimmer = build_llm_self_hosting_view({"model": "muse-glimmer-30b", "quant": "nvfp4", "node": "auto"})
    assert glimmer.inputs.node_pool_id == "g4-standard-48"
    assert glimmer.estimate.weight_memory_gb == pytest.approx(25.4183064)
    assert not glimmer.validation
    gemma = build_llm_self_hosting_view({"model": "gemma-4-26b-a4b", "quant": "nvfp4", "node": "auto"})
    assert gemma.estimate.weight_memory_gb == pytest.approx(16.417035012)
    assert gemma.inputs.node_pool_id == "g4-standard-48"
    muse = build_llm_self_hosting_view(
        {"model": "muse-spark-open", "quant": "nvfp4", "node": "auto", "billing": "cud-1y"}
    )
    assert muse.estimate.weight_memory_gb == pytest.approx(533.011023472)
    assert muse.inputs.node_pool_id == "a4"
    ergo = build_llm_self_hosting_view({"model": "amazon-ergo"})
    assert (ergo.inputs.node_pool_id, ergo.inputs.quantization_id) == ("a3-ultra", "mxfp4")
    assert ergo.estimate.weight_memory_gb == pytest.approx(625.993710592)
    large = build_llm_self_hosting_view({"model": "mistral-large-4", "billing": "cud-1y"})
    assert (large.inputs.node_pool_id, large.inputs.quantization_id) == ("a4", "nvfp4")
    assert large.estimate.weight_memory_gb == pytest.approx(610.030457408)


def test_mistral_large_4_uses_the_verified_checkpoint_for_each_machine() -> None:
    # NVFP4 is verified only on B200, which has no on-demand rate; on-demand falls back to FP8 on 2x H200.
    on_demand = build_llm_self_hosting_view({"model": "mistral-large-4"})
    assert (on_demand.inputs.node_pool_id, on_demand.inputs.quantization_id) == ("a3-ultra", "fp8")
    assert on_demand.estimate.nodes_per_replica == 2
    assert on_demand.estimate.weight_memory_gb == pytest.approx(1060.548427328)
    assert not on_demand.validation
    explicit = build_llm_self_hosting_view({"mode": "advanced", "model": "mistral-large-4", "quant": "nvfp4"})
    assert "No compatible hardware" in explicit.validation[0]


def test_cloud_tpu_trillium_pricing_bf16_requirement_and_recipe_context_limit() -> None:
    for plan, hourly in (("on-demand", 21.6), ("cud-1y", 15.12), ("cud-3y", 9.76)):
        result = build_llm_self_hosting_view(
            {
                "mode": "advanced",
                "model": "gemma-4-26b-a4b",
                "node": "ct6e-standard-8t",
                "quant": "fp16",
                "billing": plan,
            }
        )
        assert not result.validation
        assert result.estimate.qualified
        assert result.estimate.total_gpus == 8
        assert result.estimate.compute_monthly_usd == pytest.approx(hourly * 730)

    over_context = build_llm_self_hosting_view(
        {
            "mode": "advanced",
            "model": "gemma-4-26b-a4b",
            "node": "ct6e-standard-8t",
            "quant": "fp16",
            "input-tokens": "16000",
            "tokens": "500",
        }
    )
    assert "16,384 context" in over_context.estimate.compatibility_issue
    assert not over_context.estimate.qualified


def test_cloud_tpu_multi_host_slices_and_gpu_vs_tpu_demand_comparison() -> None:
    deepseek = build_llm_self_hosting_view({"model": "deepseek-v4-1-flash", "preset": "department"})
    assert deepseek.selected_node.id == "tpu7x-standard-4t"
    assert deepseek.estimate.nodes_per_replica == 1
    assert deepseek.estimate.qualified
    gpu_row, tpu_row = deepseek.accelerators
    assert (gpu_row.family, gpu_row.node.id) == ("GPU", "a3-ultra")
    assert (tpu_row.family, tpu_row.node.id) == ("Cloud TPU", "tpu7x-standard-4t")
    assert tpu_row.estimate.total_monthly_usd < gpu_row.estimate.total_monthly_usd

    ironwood_slice = build_llm_self_hosting_view(
        {"mode": "advanced", "model": "glm-5-3", "node": "tpu7x-standard-4t", "quant": "fp8", "overhead": "0"}
    )
    assert not ironwood_slice.estimate.compatibility_issue
    assert ironwood_slice.estimate.nodes_per_replica == 2
    assert ironwood_slice.estimate.total_gpus == 8
    assert not ironwood_slice.estimate.topology_confirmed

    # Multi-host Cloud TPU slices round up to valid torus shapes (no 3-host Ironwood or 3/7/9-unit Trillium slices).
    glm_bf16_ironwood = build_llm_self_hosting_view(
        {"mode": "advanced", "model": "glm-5-3", "node": "tpu7x-standard-4t", "quant": "fp16"}
    )
    assert glm_bf16_ironwood.estimate.nodes_per_replica == 4
    assert glm_bf16_ironwood.estimate.total_gpus == 16

    muse_simple = build_llm_self_hosting_view({"model": "muse-spark-open"})
    assert muse_simple.selected_node.id == "a3-ultra"
    assert muse_simple.estimate.nodes_per_replica == 2
    muse_gpu, muse_tpu = muse_simple.accelerators
    assert (muse_gpu.node.id, muse_gpu.estimate.nodes_per_replica) == ("a3-ultra", 2)
    assert (muse_tpu.node.id, muse_tpu.estimate.nodes_per_replica) == ("tpu7x-standard-4t", 4)
    assert muse_gpu.estimate.total_monthly_usd < muse_tpu.estimate.total_monthly_usd

    muse_trillium_zero = build_llm_self_hosting_view(
        {"mode": "advanced", "model": "muse-spark-open", "node": "ct6e-standard-8t", "quant": "fp16", "overhead": "0"}
    )
    assert not muse_trillium_zero.estimate.compatibility_issue
    assert muse_trillium_zero.estimate.nodes_per_replica == 8
    assert muse_trillium_zero.estimate.total_gpus == 64
    assert not muse_trillium_zero.estimate.topology_confirmed

    muse_trillium_default = build_llm_self_hosting_view(
        {"mode": "advanced", "model": "muse-spark-open", "node": "ct6e-standard-8t", "quant": "fp16"}
    )
    assert muse_trillium_default.estimate.nodes_per_replica == 16
    assert muse_trillium_default.estimate.total_gpus == 128

    assert capacity.nodes_for_model(muse_simple.selected_model, muse_trillium_default.selected_node, 256 * 20) == 32
    assert capacity.nodes_for_model(muse_simple.selected_model, muse_tpu.node, 768 * 17) == 32
    over_pod = configuration_issue(replace(muse_trillium_default.inputs, memory_overhead_pct=450))
    assert "exceeds the 256-chip Cloud TPU v6e Trillium pod limit" in over_pod

    for row in build_llm_self_hosting_view({"model": "gemma-4-26b-a4b", "preset": "small-team"}).accelerators:
        assert not row.estimate.compatibility_issue
        replayed = build_llm_self_hosting_view(parse_qs(urlsplit(row.url).query))
        assert not replayed.validation
        assert replayed.estimate == row.estimate

    qwen4_gpu_only = build_llm_self_hosting_view(
        {
            "mode": "advanced",
            "model": "qwen4-35b-a3b",
            "quant": "fp16",
            "input-tokens": "20000",
            "tokens": "500",
        }
    )
    gpu_qwen4, tpu_qwen4 = qwen4_gpu_only.accelerators
    assert (gpu_qwen4.quantization.id, gpu_qwen4.node.id) == ("fp16", "g4-standard-48")
    assert gpu_qwen4.estimate.qualified
    assert "requires one of the verified machines: G4 · " in tpu_qwen4.estimate.compatibility_issue
    assert not tpu_qwen4.estimate.qualified

    flex_batch = build_llm_self_hosting_view(
        {
            "mode": "advanced",
            "model": "deepseek-v4-1-flash",
            "node": "a4",
            "billing": "flex",
            "api-mode": "batch",
        }
    )
    # Both families publish Flex-start rates, so a batch job gets a queued setup on each.
    gpu_flex, tpu_flex = flex_batch.accelerators
    assert (gpu_flex.node.id, tpu_flex.node.id) == ("a3-high", "tpu7x-standard-4t")
    assert gpu_flex.estimate.qualified
    assert tpu_flex.estimate.qualified
    assert tpu_flex.estimate.compute_monthly_usd == pytest.approx(24.0 * 730)


def test_one_off_demand_cannot_borrow_a_whole_month_of_capacity() -> None:
    result = build_llm_self_hosting_view({"requests": "100000", "days": "1", "tokens": "600"})
    assert result.estimate.demand_fits
    assert not result.estimate.daily_demand_fits
    assert not result.estimate.qualified


def test_flex_start_requires_batch_delivery() -> None:
    parameters = {"model": "gemma-4-26b-a4b", "node": "a4", "billing": "flex"}
    assert build_llm_self_hosting_view(parameters).estimate.compatibility_issue
    # The GPU card names the Flex-start blocker, not an unrelated placeholder machine such as G2.
    gpu, tpu = view(parameters).accelerators
    assert gpu.estimate.compatibility_issue.startswith("Flex-start queues bounded jobs")
    assert not gpu.estimate.qualified
    assert tpu.estimate.compatibility_issue.startswith("Flex-start queues bounded jobs")
    assert not tpu.estimate.qualified
    assert not build_llm_self_hosting_view(parameters | {"api-mode": "batch"}).estimate.compatibility_issue
    with pytest.raises(ValueError, match="Flex-start"):
        compare_hosting(parameters)


def test_model_recipe_context_limit_is_hardware_specific() -> None:
    result = build_llm_self_hosting_view({"model": "mistral-large-4", "input-tokens": "300000", "tokens": "1"})
    assert "262,144" in result.estimate.compatibility_issue
    assert not result.estimate.qualified


def test_automatic_hardware_respects_a_solvable_recipe_context_limit() -> None:
    result = build_llm_self_hosting_view(
        {
            "mode": "advanced",
            "model": "glm-5-3",
            "quant": "fp8",
            "node": "auto",
            "billing": "cud-1y",
            "input-tokens": "500000",
            "tokens": "1000",
            "requests": "1",
        }
    )
    assert not result.validation
    assert result.selected_node.id == "a4"
    assert result.estimate.qualified


@pytest.mark.parametrize("mode", ["standard", "batch", "cached"])
def test_haiku_long_prompt_prices_apply_to_the_entire_request(mode: str) -> None:
    short = build_llm_self_hosting_view(
        {"input-tokens": "100000", "tokens": "1000", "api-mode": mode, "cache-prefix": "100000"}
    )
    long = build_llm_self_hosting_view(
        {"input-tokens": "100001", "tokens": "1000", "api-mode": mode, "cache-prefix": "100000"}
    )
    first = next(row for row in short.apis if row.baseline.name == "Claude Haiku 5.5")
    second = next(row for row in long.apis if row.baseline.name == "Claude Haiku 5.5")
    assert first.baseline.input_per_million == 0.1
    assert second.baseline.input_per_million == 0.5
    assert second.baseline.output_per_million == 2.5
    assert second.baseline.cache_read_per_million == 0.05
    assert second.baseline.cache_write_per_million == 0.625
    assert second.monthly_usd > first.monthly_usd * 5


def test_claude_cache_minimum_and_freshness_match_refreshed_sources() -> None:
    result = build_llm_self_hosting_view(
        {"api-mode": "cached", "cache-prefix": "512"}, now=datetime(2026, 10, 12, tzinfo=UTC)
    )
    for row in result.apis:
        assert not row.needs_review
        if row.baseline.name.startswith("Claude"):
            assert row.baseline.cache_minimum == 512
            assert "Standard rates applied" not in row.mode_note


def test_simple_mode_reports_ignored_advanced_values_once() -> None:
    query = {"mode": "simple", "replicas": "0", "duty": "abc", "quant": "bogus", "node": "bogus"}
    inputs, validation = parse_inputs(query)

    # The values are ignored, so only the mode message is reported, not each value's range.
    assert validation == ("Advanced parameters require advanced mode; simple defaults were used",)
    assert inputs == parse_inputs({"mode": "simple"})[0]
    with pytest.raises(ValueError, match=r"^Invalid calculator parameters: Advanced parameters require advanced mode$"):
        compare_hosting(query)


def test_accelerator_chip_names_the_cloud_tpu_family() -> None:
    assert {pool.id for pool in GKE_NODE_POOLS if pool.chip == "TPU"} == {"ct6e-standard-8t", "tpu7x-standard-4t"}
    assert all(pool.chip == "GPU" for pool in GKE_NODE_POOLS if "NVIDIA" in pool.gpu)


@pytest.mark.parametrize("parameters", [{"pilot": "reference"}, {"confirm-pilot": "reference"}])
def test_optional_advanced_flags_select_advanced_mode_and_are_rejected_in_simple_mode(parameters) -> None:
    assert build_llm_self_hosting_view(parameters).inputs.mode == "advanced"
    with pytest.raises(ValueError, match="Advanced parameters require advanced mode"):
        compare_hosting(parameters | {"mode": "simple"})


def test_compare_hosting_rejects_unmeasured_or_mismatched_pilot_tokens() -> None:
    baseline = compare_hosting({"mode": "advanced", "measured-concurrency": "10"})
    valid = baseline.pilot_configuration
    assert valid

    with pytest.raises(ValueError, match="require recorded latency measurements"):
        compare_hosting({"mode": "advanced", "measured-concurrency": "0", "confirm-pilot": "invalid"})
    for bad in (
        {"mode": "advanced", "measured-concurrency": "10", "pilot": valid, "confirm-pilot": "invalid"},
        {"mode": "advanced", "measured-concurrency": "10", "pilot": "invalid", "confirm-pilot": valid},
    ):
        with pytest.raises(ValueError, match="must match the current pilot_configuration"):
            compare_hosting(bad)


def test_daily_capacity_gate_reaches_charts_and_break_even() -> None:
    result = build_llm_self_hosting_view({"requests": "100000", "days": "1", "tokens": "600"})
    assert not result.estimate.daily_demand_fits
    frame = result.cost_plot.frames[result.cost_plot.selected]
    assert "beyond this fleet's capacity" in frame.summary
    for row in result.apis:
        assert row.break_even_fits == (row.break_even_requests <= result.estimate.capacity_requests_day)


def test_invalid_advanced_auto_selection_retains_the_requested_model() -> None:
    parameters = {"mode": "advanced", "model": "amazon-ergo", "quant": "fp8", "node": "auto"}
    result = build_llm_self_hosting_view(parameters)
    assert result.selected_model.id == "amazon-ergo"
    assert result.selected_quant.id == "fp8"
    assert result.estimate.compatibility_issue
    assert not result.estimate.qualified


def test_scheduled_hours_are_not_counted_again_as_daily_downtime() -> None:
    one_off = {"mode": "advanced", "requests": "100", "days": "1", "input-tokens": "4000", "tokens": "1000"}
    job = build_llm_self_hosting_view({**one_off, "duty": "0.5", "window": "1"})
    assert job.estimate.qualified
    assert job.estimate.capacity_tokens_month == pytest.approx(65 * 3.65 * 3600)
    assert job.estimate.capacity_requests_day == pytest.approx(65 * 3600 / 1000)
    assert job.estimate.compute_monthly_usd == pytest.approx(4.49993 * 3.65)
    too_short = build_llm_self_hosting_view({**one_off, "duty": "0.5", "window": "0.1"})
    assert not too_short.estimate.daily_demand_fits
    assert too_short.estimate.demand_fits


def test_workload_defaults_schedule_jobs_and_keep_teams_available() -> None:
    team = build_llm_self_hosting_view()
    assert team.inputs.demand_window_hours == 8
    assert team.inputs.duty_cycle_percent == 100
    job = build_llm_self_hosting_view({"preset": "document-pipeline"})
    assert job.inputs.demand_window_hours == 8
    assert job.inputs.duty_cycle_percent * 730 / 100 == pytest.approx(240)
    assert job.estimate.compute_monthly_usd == pytest.approx(job.selected_price.hourly_usd * 240)
    committed = build_llm_self_hosting_view({"preset": "document-pipeline", "billing": "cud-1y"})
    assert committed.estimate.compute_monthly_usd == pytest.approx(committed.selected_price.hourly_usd * 730)
    assert committed.estimate.capacity_tokens_month == job.estimate.capacity_tokens_month


def test_simple_volume_override_survives_sharing_and_mode_changes() -> None:
    result = build_llm_self_hosting_view({"mode": "simple", "preset": "department", "requests": "123.5"})
    assert result.inputs.requests_per_day == 123.5
    assert result.inputs.active_days == 22
    assert result.estimate.requests_month == 123.5 * 22
    assert result.selected_preset.id == "department"
    assert not result.validation
    shared = build_llm_self_hosting_view(parse_qs(urlsplit(hosting_url(result.inputs)).query))
    assert shared.inputs == result.inputs
    advanced = build_llm_self_hosting_view(parse_qs(urlsplit(result.advanced_url).query))
    assert advanced.inputs == replace(result.inputs, mode="advanced")
    blank = build_llm_self_hosting_view({"mode": "simple", "preset": "department", "requests": ""})
    assert blank.inputs.requests_per_day == 10_000
    invalid = build_llm_self_hosting_view({"mode": "simple", "requests": "NaN"})
    assert len(invalid.validation) == 1
    with pytest.raises(ValueError, match=r"Calls per active day \(requests\) must be"):
        compare_hosting({"mode": "simple", "requests": "NaN"})
    overlong_float = build_llm_self_hosting_view({"mode": "simple", "requests": "9" * 129})
    assert len(overlong_float.validation) == 1
    overlong_int = build_llm_self_hosting_view({"mode": "advanced", "replicas": "9" * 129})
    assert len(overlong_int.validation) == 1
    invalid_simple_billing = build_llm_self_hosting_view({"mode": "simple", "billing": "flex"})
    assert invalid_simple_billing.validation == ("Pricing plan (billing) was not recognized; the default was used",)


def test_compact_model_supplies_a_sourced_l4_budget() -> None:
    result = build_llm_self_hosting_view({"model": "qwen3-5-4b"})
    assert not result.validation
    assert result.inputs.node_pool_id == "g2-standard-12"
    assert result.estimate.weight_memory_gb == pytest.approx(9.319737856)
    assert result.estimate.total_monthly_usd == pytest.approx(803.30393404)
    assert result.estimate.qualified


def test_economical_nvfp4_checkpoint_has_a_bounded_context_and_comparable_alternative() -> None:
    result = build_llm_self_hosting_view({"model": "mistral-large-4", "billing": "cud-1y"})
    assert result.inputs.quantization_id == "nvfp4"
    assert result.inputs.node_pool_id == "a4"
    assert result.estimate.total_monthly_usd == pytest.approx(88.9272 * 730 + 73)
    alternative = next(row for row in result.precisions if row.quantization.id == "fp8")
    assert alternative.node.id == "a3-ultra"
    assert alternative.estimate.total_monthly_usd > result.estimate.total_monthly_usd
    shared = build_llm_self_hosting_view(parse_qs(urlsplit(alternative.url).query))
    assert shared.estimate == alternative.estimate
    assert not shared.validation
    with pytest.raises(ValueError, match="262,144 context"):
        compare_hosting(
            {
                "model": "mistral-large-4",
                "quant": "nvfp4",
                "node": "a4",
                "billing": "cud-1y",
                "input-tokens": "262000",
                "tokens": "500",
            }
        )


def test_catalog_entries_are_internally_consistent() -> None:
    node_ids = {node.id for node in GKE_NODE_POOLS}
    quant_ids = {quant.id for quant in QUANTIZATIONS}
    assert len({model.id for model in FRONTIER_MODELS}) == len(FRONTIER_MODELS)
    for model in FRONTIER_MODELS:
        # Every model names its verified hardware; an empty list would allow every machine.
        assert model.required_node_ids, model.id
        assert set(model.required_node_ids) <= node_ids, model.id
        assert model.default_quantization in model.supported_quantizations, model.id
        assert set(model.supported_quantizations) <= quant_ids, model.id
        # Sizes come from the official checkpoint, never parameters x bytes per parameter.
        assert {precision for precision, _ in model.checkpoint_memory} == set(model.supported_quantizations), model.id
        assert {precision for precision, _ in model.checkpoint_urls} <= set(model.supported_quantizations), model.id
        for precision, nodes in model.quantization_node_ids:
            assert precision in model.supported_quantizations, model.id
            assert set(nodes) <= set(model.required_node_ids), model.id
        limited = {node for node, _ in model.node_context_limits} | {node for node, _ in model.node_minimums}
        assert limited <= set(model.required_node_ids), model.id
        assert all(limit <= model.context_tokens for _, limit in model.node_context_limits), model.id


def test_mcp_rejects_a_preset_that_would_replace_explicit_advanced_demand() -> None:
    with pytest.raises(ValueError, match="preset replaces requests, tokens in advanced mode"):
        compare_hosting({"mode": "advanced", "preset": "service", "requests": "500", "tokens": "50"})
    # Simple mode keeps its documented call-volume override, and a preset alone is fine.
    assert compare_hosting({"mode": "simple", "preset": "service", "requests": "500"}).inputs.requests_per_day == 500
    assert compare_hosting({"mode": "advanced", "preset": "service"}).inputs.requests_per_day == 100_000


def test_configuration_issues_name_machines_as_the_page_shows_them() -> None:
    result = build_llm_self_hosting_view({"model": "mistral-large-4"}, now=NOW)
    issue = configuration_issue(replace(result.inputs, quantization_id="nvfp4", node_pool_id="a3-ultra"))
    # Visitors see machine names, never internal ids such as `a4`.
    assert issue == f"The Mistral Large 4 NVFP4 checkpoint is verified only on: {find_node_pool('a4').name}"


def test_catalog_sizes_each_model_on_its_own_automatic_machine() -> None:
    result = view()
    # The visitor's G4 and 16-bit selection no longer blocks models that need other machines.
    assert not any(row.estimate.compatibility_issue for row in result.comparison)
    for row in result.comparison:
        simple = build_llm_self_hosting_view({"model": row.model.id}, now=NOW)
        assert (row.node.id, row.quantization.id) == (simple.selected_node.id, simple.selected_quant.id), row.model.id
    # Mistral Large 4 NVFP4 runs only on A4, which has no on-demand rate: fall back like simple mode.
    mistral = next(row for row in result.comparison if row.model.id == "mistral-large-4")
    assert (mistral.node.id, mistral.quantization.id) == ("a3-ultra", "fp8")
    committed = next(row for row in view({"billing": "cud-1y"}).comparison if row.model.id == "mistral-large-4")
    assert (committed.node.id, committed.quantization.id) == ("a4", "nvfp4")
    # Workload and fleet inputs still apply to every row.
    replicated = view({"replicas": "3"})
    assert all(row.estimate.total_nodes == 3 * row.estimate.nodes_per_replica for row in replicated.comparison)
    # Amazon Ergo fits single-node H200 on MXFP4; Qwen4 35B A3B fits single-GPU G4 on FP8.
    ergo = next(row for row in result.comparison if row.model.id == "amazon-ergo")
    assert (ergo.node.id, ergo.quantization.id, ergo.estimate.nodes_per_replica) == ("a3-ultra", "mxfp4", 1)
    assert not ergo.estimate.compatibility_issue
    # When no checkpoint accepts the request, the row reports the default checkpoint's limit.
    long_context = view({"input-tokens": "300000", "tokens": "1000"})
    mistral_long = next(row for row in long_context.comparison if row.model.id == "mistral-large-4")
    assert mistral_long.decision == "Unsupported configuration"
    assert "limited to 262,144 context tokens" in mistral_long.estimate.compatibility_issue
    # Interactive Flex-start has no machine for any checkpoint; the row says so instead of borrowing one.
    flex = view({"node": "a4", "billing": "flex"})
    blocked = next(row for row in flex.comparison if row.model.id == "amazon-ergo")
    assert blocked.decision == "Unsupported configuration"
    assert blocked.estimate.compatibility_issue == "No compatible hardware for Amazon Ergo under flex"
    assert not blocked.estimate.qualified


def test_automatic_machine_switches_checkpoint_only_when_the_precision_is_unpinned() -> None:
    query = {"model": "mistral-large-4", "node": "auto", "billing": "on-demand"}
    automatic = view(query)
    assert not automatic.validation
    assert automatic.selected_quant.id == "fp8"
    assert automatic.selected_node.id == "a3-ultra"
    # A chosen precision is kept, and its unavailability under on-demand is reported.
    pinned = view({**query, "quant": "nvfp4"})
    assert pinned.selected_quant.id == "nvfp4"
    assert any("No compatible hardware" in issue for issue in pinned.validation)


def test_api_pricing_rules_live_on_the_baseline_data(monkeypatch: pytest.MonkeyPatch) -> None:
    astra = next(row for row in API_BASELINES if row.name == "GPT-6.2 Astra")
    # Renaming a baseline keeps its long-prompt tier; name matching would silently drop it.
    monkeypatch.setattr(catalog_apis, "API_BASELINES", (replace(astra, name="Renamed Astra"),))
    (renamed,) = current_api_baselines(NOW, 272_001)
    assert (renamed.input_per_million, renamed.output_per_million) == (16, 60)
    assert (renamed.cache_read_per_million, renamed.cache_write_per_million) == (0.8, 20)
    (standard,) = current_api_baselines(NOW, 272_000)
    assert standard.input_per_million == 8
    gemini = next(row for row in API_BASELINES if row.valid_through)
    monkeypatch.setattr(catalog_apis, "API_BASELINES", (replace(gemini, name="Renamed Gemini"),))
    (expired,) = current_api_baselines(datetime(2027, 1, 1, tzinfo=UTC))
    assert expired.note == gemini.post_validity_note
    assert expired.cache_storage_per_million_hour == 2 * gemini.cache_storage_per_million_hour
    assert expired.cache_write_per_million == gemini.cache_write_per_million


@pytest.mark.parametrize(
    ("change", "message"),
    [
        ({"valid_through": "2026-12-31"}, "valid_through, post_validity_rates, and post_validity_note"),
        ({"long_prompt_threshold": 100_000}, "long_prompt_threshold and long_prompt_rates"),
        ({"long_prompt_rates": APIRates(1, 2, 0.1, 1.25)}, "long_prompt_threshold and long_prompt_rates"),
        ({"cache_retention": ""}, "cache_retention is required"),
        ({"batch_multiplier": 0.0}, "batch_multiplier must be in"),
    ],
)
def test_half_described_api_pricing_rules_fail_at_construction(change: dict[str, object], message: str) -> None:
    sonnet = next(row for row in API_BASELINES if row.name == "Claude Sonnet 5.5")
    with pytest.raises(ValueError, match=message):
        replace(sonnet, **change)
    gemini = next(row for row in API_BASELINES if row.valid_through)
    with pytest.raises(ValueError, match="long-prompt tiers after valid_through are not modeled"):
        replace(gemini, long_prompt_threshold=200_000, long_prompt_rates=APIRates(1, 2, 0.1, 0))


def test_cache_notes_name_each_baseline_retention_from_data() -> None:
    result = view({"api-mode": "cached", "cache-prefix": "4096", "input-tokens": "8000"})
    for row in result.apis:
        assert row.baseline.cache_retention in row.mode_note, row.baseline.name
    astra = next(row for row in result.apis if row.baseline.name == "GPT-6.2 Astra")
    assert astra.mode_note.endswith("while it stays cached (30-minute minimum retention).")
    # Claude rows no longer borrow Astra's retention sentence.
    assert all("Astra" not in row.mode_note for row in result.apis if row.baseline.name != "GPT-6.2 Astra")


def test_catalog_lookups_fail_instead_of_guessing_a_precision() -> None:
    # Code paths that skip parsing fail instead of silently sizing another precision.
    with pytest.raises(LookupError, match="Unknown checkpoint precision 'fp4'"):
        find_quantization("fp4")
    # Models must list released checkpoints; no default list can claim formats they lack.
    with pytest.raises(TypeError, match="supported_quantizations"):
        FrontierModel("example", "Example", "Example", 1, 1, 1, "MIT", "Permissive", "https://example.com")  # ty: ignore[missing-argument]


def test_agent_comparison_rows_reference_catalog_ids_instead_of_repeating_entries() -> None:
    result = compare_hosting({})
    models = {model.id for model in result.models}
    nodes = {node.id for node in result.node_pools}
    quantizations = {quantization.id for quantization in result.quantizations}
    rows = (*result.model_comparisons, *result.precision_comparisons, *result.accelerator_comparisons)
    assert {row.model_id for row in result.model_comparisons} == models
    assert all(row.node_id in nodes and row.quantization_id in quantizations for row in rows)
    # The empty discovery call stays small enough for agent context (it was 62 KB compact).
    assert len(result.model_dump_json()) < 56_000


# Workload defaults: batch jobs compare queued Flex-start nodes with batch API rates.


def test_batch_workloads_default_to_flex_start_nodes_and_batch_api_rates() -> None:
    pipeline = build_llm_self_hosting_view({"mode": "simple", "preset": "document-pipeline"}, now=NOW)
    assert not pipeline.validation
    assert pipeline.billing_is_auto
    assert (pipeline.inputs.billing_plan, pipeline.selected_node.id) == (BillingPlan.FLEX, "g4-standard-48")
    # Hand calculation: 30 days x 8 h on one G4 at $2.25 Flex-start, plus the $0.10/hour GKE fee for 730 h.
    assert pipeline.estimate.total_monthly_usd == pytest.approx(30 * 8 * 2.25 + 73)
    # 30,000 calls x (8,000 x $0.10 + 500 x $0.50) per million tokens, at half price in batch mode.
    haiku = next(row for row in pipeline.apis if row.baseline.name == "Claude Haiku 5.5")
    assert haiku.monthly_usd == pytest.approx(30_000 * (8_000 * 0.10 + 500 * 0.50) / 1e6 / 2)
    assert haiku.mode_note.startswith("Batch: 50% off")
    # The shared URL names the resolved plan and reproduces the scenario.
    shared = parse_qs(urlsplit(hosting_url(pipeline.inputs)).query)
    assert shared["billing"] == ["flex"]
    reopened = build_llm_self_hosting_view({key: values[0] for key, values in shared.items()}, now=NOW)
    assert not reopened.validation
    assert not reopened.billing_is_auto
    assert reopened.estimate == pipeline.estimate
    # Agents get the same default, explicitly or by omission.
    assert (
        compare_hosting({"mode": "simple", "preset": "document-pipeline", "billing": "auto"}).parameters["billing"]
        == "flex"
    )


def test_workload_default_takes_the_cheaper_of_flex_start_and_on_demand() -> None:
    # G2 publishes no Flex-start rate and still beats a queued G4 for the 4B model on short daily runs.
    small = build_llm_self_hosting_view(
        {"mode": "simple", "preset": "document-pipeline", "window": "1", "model": "qwen3-5-4b"},
        now=NOW,
    )
    assert (small.inputs.billing_plan, small.selected_node.id) == (BillingPlan.ON_DEMAND, "g2-standard-12")
    assert small.plan_alternatives[0].label == "DWS Flex-start"
    assert small.plan_alternatives[0].monthly_usd > small.estimate.total_monthly_usd
    # Every published Flex-start rate undercuts the same machine's on-demand rate.
    for node in GKE_NODE_POOLS:
        rates = {price.plan: price.hourly_usd for price in node.prices}
        if {BillingPlan.FLEX, BillingPlan.ON_DEMAND} <= rates.keys():
            assert rates[BillingPlan.FLEX] < rates[BillingPlan.ON_DEMAND], node.id


def test_interactive_workloads_keep_on_demand_standard_rates_and_reject_flex_start() -> None:
    team = build_llm_self_hosting_view({"mode": "simple", "preset": "small-team"}, now=NOW)
    assert (team.inputs.billing_plan, team.inputs.api_mode.value) == (BillingPlan.ON_DEMAND, "standard")
    # Other plans are listed lowest first and never repeat the selected one or offer a job queue.
    assert [row.label for row in team.plan_alternatives] == ["3-year resource CUD", "1-year resource CUD"]
    assert [row.monthly_usd for row in team.plan_alternatives] == sorted(
        row.monthly_usd for row in team.plan_alternatives
    )
    assert all("mode=simple" in row.url for row in team.plan_alternatives)
    for interactive in ("department", "service"):
        result = build_llm_self_hosting_view({"mode": "simple", "preset": interactive}, now=NOW)
        assert (result.inputs.billing_plan, result.inputs.api_mode.value) == (BillingPlan.ON_DEMAND, "standard")
    rejected = build_llm_self_hosting_view({"mode": "simple", "preset": "small-team", "billing": "flex"}, now=NOW)
    assert rejected.validation == ("Pricing plan (billing) was not recognized; the default was used",)
    assert rejected.inputs.billing_plan is BillingPlan.ON_DEMAND
    with pytest.raises(ValueError, match="Pricing plan"):
        compare_hosting({"mode": "simple", "preset": "small-team", "billing": "flex"})


def test_an_explicit_plan_overrides_the_workload_default() -> None:
    committed = build_llm_self_hosting_view(
        {"mode": "simple", "preset": "document-pipeline", "billing": "cud-1y"}, now=NOW
    )
    assert not committed.validation
    assert not committed.billing_is_auto
    assert committed.inputs.billing_plan is BillingPlan.CUD_1Y
    # The workload stays a batch job, so the API side keeps batch rates.
    assert committed.inputs.api_mode.value == "batch"
    assert [row.label for row in committed.plan_alternatives] == ["DWS Flex-start", "On-demand", "3-year resource CUD"]
    assert not view().plan_alternatives


def test_plan_defaults_and_alternatives_fail_closed_without_hardware(monkeypatch: pytest.MonkeyPatch) -> None:
    def no_hardware(*_args: object, **_kwargs: object) -> None:
        raise ValueError("No compatible hardware for this test")

    # A plan whose setup is rejected is never listed as an alternative.
    monkeypatch.setattr(calculator, "configuration_issue", lambda *_args, **_kwargs: "blocked")
    assert not build_llm_self_hosting_view({"mode": "simple"}, now=NOW).plan_alternatives
    monkeypatch.undo()
    monkeypatch.setattr(calculator, "automatic_setup", no_hardware)
    assert not build_llm_self_hosting_view({"mode": "simple"}, now=NOW).plan_alternatives
    # When no default plan has a machine, the page says so and prices a published on-demand rate.
    monkeypatch.setattr(capacity, "automatic_setup", no_hardware)
    inputs, validation = parse_inputs({"mode": "simple", "preset": "document-pipeline"})
    assert validation == ("No compatible hardware for this test; select a compatible checkpoint, GPU and billing plan",)
    assert (inputs.billing_plan, inputs.node_pool_id) == (BillingPlan.ON_DEMAND, "g4-standard-48")


@pytest.mark.parametrize(
    ("model", "expected"),
    [
        ("mistral-large-4", "Validate multi-node serving"),
        ("muse-spark-open", "Validate multi-node serving"),
        ("qwen3-8-2-4t-a95b", "Validate multi-node serving"),
        ("kimi-k3-1-pro", "Validate multi-node serving"),
        ("glm-5-3", "Review commercial terms"),
    ],
)
def test_multi_node_topology_takes_precedence_over_commercial_license_decision(model: str, expected: str) -> None:
    row = next(entry for entry in view().comparison if entry.model.id == model)

    assert row.decision == expected


@pytest.mark.parametrize(
    ("requests_per_day", "expected"),
    [
        (1, "= 1 call/day for 1 employee"),
        (2.4, "≈ 2 calls/day for 1 employee"),
        (5, "= 5 calls/day for 1 employee"),
        (234, "≈ 5 calls/day for 47 employees"),
        (1000, "= 5 calls/day for 200 employees"),
        (5000, "= 5 calls/day for 1,000 employees"),
        (10_000, "= 5 calls/day for 2,000 employees"),
        (100_000, "= 5 calls/day for 20,000 employees"),
    ],
)
def test_format_employee_equivalent_anchors_daily_volume(requests_per_day: float, expected: str) -> None:
    assert format_employee_equivalent(requests_per_day) == expected


def test_legacy_kimi_k3_web_url_maps_to_k3_1_pro_while_mcp_rejects_it() -> None:
    web = build_llm_self_hosting_view({"model": "kimi-k3"}, now=NOW)
    assert not web.validation
    assert web.selected_model.id == "kimi-k3-1-pro"
    with pytest.raises(ValueError, match=r"Model \(model\) was not recognized"):
        compare_hosting({"model": "kimi-k3"})


def test_new_frontier_models_select_best_hardware_per_billing_plan() -> None:
    # Gemma 4 31B fits native BF16 on one G4 GPU and on Trillium <=16k, switching to Ironwood above 16k.
    gemma = build_llm_self_hosting_view({"model": "gemma-4-31b"}, now=NOW)
    assert (gemma.selected_node.id, gemma.selected_quant.id) == ("g4-standard-48", "fp16")
    tpu_short = next(row for row in gemma.accelerators if row.family == "Cloud TPU")
    assert (tpu_short.node.id, tpu_short.quantization.id) == ("ct6e-standard-8t", "fp16")
    gemma_long = view({"model": "gemma-4-31b", "input-tokens": "20000", "tokens": "1000"})
    tpu_long = next(row for row in gemma_long.accelerators if row.family == "Cloud TPU")
    assert (tpu_long.node.id, tpu_long.quantization.id) == ("tpu7x-standard-4t", "fp16")

    # Muse Spark Open fits a single A4 host on NVFP4 under commitments/Flex, avoiding multi-host overhead.
    muse_cud = build_llm_self_hosting_view({"model": "muse-spark-open", "billing": "cud-1y"}, now=NOW)
    assert (muse_cud.selected_node.id, muse_cud.selected_quant.id, muse_cud.estimate.nodes_per_replica) == (
        "a4",
        "nvfp4",
        1,
    )
    assert muse_cud.estimate.topology_confirmed
    muse_od = build_llm_self_hosting_view({"model": "muse-spark-open", "billing": "on-demand"}, now=NOW)
    assert (muse_od.selected_node.id, muse_od.selected_quant.id, muse_od.estimate.nodes_per_replica) == (
        "a3-ultra",
        "fp16",
        2,
    )

    # Qwen3.8 2.4T A95B uses 2x A4 NVFP4 on commitments and 4x A3 Ultra FP8 on-demand.
    qwen_cud = build_llm_self_hosting_view({"model": "qwen3-8-2-4t-a95b", "billing": "cud-3y"}, now=NOW)
    assert (qwen_cud.selected_node.id, qwen_cud.selected_quant.id, qwen_cud.estimate.nodes_per_replica) == (
        "a4",
        "nvfp4",
        2,
    )
    qwen_od = build_llm_self_hosting_view({"model": "qwen3-8-2-4t-a95b", "billing": "on-demand"}, now=NOW)
    assert (qwen_od.selected_node.id, qwen_od.selected_quant.id, qwen_od.estimate.nodes_per_replica) == (
        "a3-ultra",
        "fp8",
        4,
    )


def test_provider_api_families_enforce_long_context_cache_and_expiry_rules() -> None:
    # Haiku 5.5 crosses a 5x full-request tier at 100,000 prompt tokens; Fable 5.2 reads cache at 2.5% ($0.20/M).
    haiku_short = next(row for row in view({"input-tokens": "100000"}).apis if row.baseline.name == "Claude Haiku 5.5")
    haiku_long = next(row for row in view({"input-tokens": "100001"}).apis if row.baseline.name == "Claude Haiku 5.5")
    assert (haiku_short.baseline.input_per_million, haiku_long.baseline.input_per_million) == (0.1, 0.5)
    cached = view({"api-mode": "cached", "cache-prefix": "4096", "input-tokens": "8000"})
    by_name = {row.baseline.name: row for row in cached.apis}
    assert by_name["Claude Fable 5.2"].baseline.cache_read_per_million == 0.2
    assert by_name["GPT-6.1 Terra"].baseline.cache_read_per_million == 0.05
    assert by_name["GPT-6.2 Sol"].baseline.cache_read_per_million == 0.1
    assert by_name["GPT-6.2 Astra"].baseline.cache_read_per_million == 0.4
    assert by_name["Amazon Ergo 1.0"].baseline.cache_read_per_million == 0.03
    assert by_name["Gemini 4 Hydrogen"].mode_note.startswith("Implicit cache: $1.50/M standard input on the first call")
    assert by_name["Gemini 4 Neon"].mode_note.startswith("Implicit cache: $3.00/M standard input on the first call")
    assert by_name["Gemini 4 Carbon"].mode_note.startswith("Implicit cache: $4.00/M standard input on the first call")

    # Gemini 3.8 Flash doubles from introductory to standard rates on Jan 1, 2027 while Gemini 4 stays flat.
    dec = {
        row.baseline.name: row
        for row in build_llm_self_hosting_view(now=datetime(2026, 12, 31, 23, 59, tzinfo=UTC)).apis
    }
    jan = {
        row.baseline.name: row for row in build_llm_self_hosting_view(now=datetime(2027, 1, 1, 0, 0, tzinfo=UTC)).apis
    }
    assert jan["Gemini 3.8 Flash"].monthly_usd == pytest.approx(dec["Gemini 3.8 Flash"].monthly_usd * 2)
    assert jan["Gemini 4 Carbon"].monthly_usd == pytest.approx(dec["Gemini 4 Carbon"].monthly_usd)
    # Legacy Qwen3.8 27B web URLs redirect to Qwen4 35B A3B while MCP rejects them.
    legacy = build_llm_self_hosting_view({"model": "qwen3-8-27b"}, now=NOW)
    assert not legacy.validation
    assert legacy.selected_model.id == "qwen4-35b-a3b"
    with pytest.raises(ValueError, match=r"Model \(model\) was not recognized"):
        compare_hosting({"model": "qwen3-8-27b"})
