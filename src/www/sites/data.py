"""GKE hardware pricing, quantization options, demand presets, and re-exported catalogs."""

from .catalog_apis import API_BASELINES as API_BASELINES
from .catalog_apis import MODEL_SNAPSHOT as MODEL_SNAPSHOT
from .catalog_models import FRONTIER_MODELS as FRONTIER_MODELS
from .models import (
    APIMode,
    BillingPlan,
    DemandPreset,
    GKENodePool,
    HostingInputs,
    NodePrice,
    Quantization,
)

# These immutable source snapshots preserve the published typography verbatim.
# ruff: noqa: RUF001

GKE_SOURCE_URL = "https://cloud.google.com/kubernetes-engine/pricing"
FLEX_START_SOURCE_URL = "https://docs.cloud.google.com/kubernetes-engine/docs/concepts/dws"
PRICE_SOURCE_URL = "https://cloud.google.com/products/compute/pricing/accelerator-optimized"
TPU_PRICE_SOURCE_URL = "https://cloud.google.com/tpu/pricing"

# Full-machine USD prices, including attached GPUs and bundled host resources.
# Resource CUD columns are used explicitly; flexible CUDs are not GPU CUDs.
# DWS Flex-start rates come from the same tables; G2 publishes none.
GKE_NODE_POOLS = (
    GKENodePool(
        "g2-standard-12",
        "G2 · 1× L4 · 24 GB",
        "1× NVIDIA L4",
        1,
        24,
        (
            NodePrice(BillingPlan.ON_DEMAND, "On-demand", 1.000416348),
            NodePrice(BillingPlan.CUD_1Y, "1-year resource CUD", 0.630262303),
            NodePrice(BillingPlan.CUD_3Y, "3-year resource CUD", 0.450187356),
        ),
        "48 GiB host RAM. Small-model inference; validate checkpoint loading, runtime support, and KV cache.",
    ),
    GKENodePool(
        "g4-standard-48",
        "G4 · 1× RTX PRO 6000 · 96 GB",
        "1× NVIDIA RTX PRO 6000 Blackwell Server Edition",
        1,
        96,
        (
            NodePrice(BillingPlan.ON_DEMAND, "On-demand", 4.49993),
            NodePrice(BillingPlan.CUD_1Y, "1-year resource CUD", 3.105),
            NodePrice(BillingPlan.CUD_3Y, "3-year resource CUD", 1.97945),
            NodePrice(BillingPlan.FLEX, "DWS Flex-start", 2.25),
        ),
        "180 GiB host RAM. GCP Server Edition; verify GKE version, drivers, regional quota, and capacity.",
    ),
    GKENodePool(
        "a2-ultra-1g",
        "A2 Ultra · 1× A100 · 80 GB",
        "1× NVIDIA A100 80GB",
        1,
        80,
        (
            NodePrice(BillingPlan.ON_DEMAND, "On-demand", 5.06879789),
            NodePrice(BillingPlan.CUD_1Y, "1-year resource CUD", 4.199690411),
            NodePrice(BillingPlan.CUD_3Y, "3-year resource CUD", 3.499997559),
            NodePrice(BillingPlan.FLEX, "DWS Flex-start", 2.4),
        ),
        "Best used for models that fit on one node; inter-node serving needs separate validation.",
    ),
    GKENodePool(
        "ct6e-standard-8t",
        "CT6e · 8× TPU v6e · 256 GB",
        "8× Google Cloud TPU v6e Trillium",
        8,
        256,
        (
            NodePrice(BillingPlan.ON_DEMAND, "On-demand", 21.6),
            NodePrice(BillingPlan.CUD_1Y, "1-year resource CUD", 15.12),
            NodePrice(BillingPlan.CUD_3Y, "3-year resource CUD", 9.76),
            NodePrice(BillingPlan.FLEX, "DWS Flex-start", 10.8),
        ),
        "2×4 Trillium host (8 × $2.70/chip-hour on-demand, $1.35 Flex-start in us-east1); multi-host slices need LeaderWorkerSet and 16-bit BF16 weights.",
        multi_host=True,
    ),
    GKENodePool(
        "a3-high",
        "A3 High · 8× H100 · 640 GB",
        "8× NVIDIA H100",
        8,
        640,
        (
            NodePrice(BillingPlan.ON_DEMAND, "On-demand", 88.490000119),
            NodePrice(BillingPlan.CUD_1Y, "1-year resource CUD", 61.383674231),
            NodePrice(BillingPlan.CUD_3Y, "3-year resource CUD", 38.864383195),
            NodePrice(BillingPlan.FLEX, "DWS Flex-start", 38.32),
        ),
        "Validate regional stock, quota, and multi-host networking.",
        multi_host=True,
    ),
    GKENodePool(
        "tpu7x-standard-4t",
        "TPU7x · 4× Ironwood · 768 GB",
        "4× Google Cloud TPU7x Ironwood",
        4,
        768,
        (
            NodePrice(BillingPlan.ON_DEMAND, "On-demand", 48.0),
            NodePrice(BillingPlan.CUD_1Y, "1-year resource CUD", 33.6),
            NodePrice(BillingPlan.CUD_3Y, "3-year resource CUD", 21.6),
            NodePrice(BillingPlan.FLEX, "DWS Flex-start", 24.0),
        ),
        "2×2×1 Ironwood host (4 × $12.00/chip-hour on-demand, $6.00 Flex-start in us-central1); supports FP8/BF16 and multi-host LeaderWorkerSet slices.",
        multi_host=True,
    ),
    GKENodePool(
        "a3-ultra",
        "A3 Ultra · 8× H200 · 1,128 GB",
        "8× NVIDIA H200",
        8,
        1128,
        (
            NodePrice(BillingPlan.ON_DEMAND, "On-demand", 84.806908493),
            NodePrice(BillingPlan.CUD_1Y, "1-year resource CUD", 58.471933151),
            NodePrice(BillingPlan.CUD_3Y, "3-year resource CUD", 37.208420822),
            NodePrice(BillingPlan.FLEX, "DWS Flex-start", 42.4),
        ),
        "Validate regional stock, quota, and RDMA topology.",
        multi_host=True,
    ),
    GKENodePool(
        "a4",
        "A4 · 8× B200 · 1,440 GB",
        "8× NVIDIA B200",
        8,
        1440,
        (
            NodePrice(BillingPlan.FLEX, "DWS Flex-start", 64.44),
            NodePrice(BillingPlan.CUD_1Y, "1-year resource CUD", 88.9272),
            NodePrice(BillingPlan.CUD_3Y, "3-year resource CUD", 56.7072),
        ),
        "No on-demand list rate. Flex-start suits queued jobs; continuous serving needs reserved capacity.",
        multi_host=True,
    ),
)

QUANTIZATIONS = (
    Quantization(
        "fp8",
        "FP8 · native W8A8 kernels",
        1,
        "Native FP8 W8A8 needs Ada, Hopper, or Blackwell GPUs, or Cloud TPU7x Ironwood. A100 and TPU v6e Trillium are excluded; software fallbacks are not modeled.",
    ),
    Quantization(
        "fp16",
        "16-bit · BF16/FP16 reference",
        2,
        "Full weight memory as a precision reference. Expanding quantized weights cannot recover lost quality.",
    ),
    Quantization(
        "nvfp4",
        "NVFP4 · checkpoint-specific kernels",
        0.5625,
        "Official NVFP4 checkpoint. Includes a conservative allowance for block scales; requires native Blackwell hardware in this catalog.",
    ),
    Quantization(
        "mxfp4",
        "MXFP4 · checkpoint-specific",
        0.53125,
        "MXFP4 weights with block scales; hardware and runtime restrictions belong to the exact model recipe.",
    ),
    Quantization(
        "mixed-nvfp4",
        "Mixed NVFP4/MXFP8 · quantization-aware checkpoint",
        0.625,
        "Official quantization-aware checkpoint: NVFP4 experts and MXFP8 dense layers. Blackwell runs FP4 natively; Hopper uses the recipe's Marlin kernels.",
    ),
)

DEMAND_PRESETS = (
    DemandPreset(
        "small-team",
        "Team assistant",
        "1,000 calls/day (= 5 calls/day for 200 employees) · 22 workdays, 2,000 input / 600 output tokens each.",
        1000,
        22,
        2000,
        600,
        window_hours=8,
    ),
    DemandPreset(
        "document-pipeline",
        "Batch pipeline",
        "1,000 queued jobs/day (= 5 jobs/day for 200 employees) · 30 days in an 8h window, 8,000 input / 500 output tokens.",
        1000,
        30,
        8000,
        500,
        window_hours=8,
        scheduled=True,
        api_mode=APIMode.BATCH,
    ),
    DemandPreset(
        "department",
        "Enterprise & agents",
        "10,000 calls/day (= 5 calls/day for 2,000 employees) · 22 workdays, 4,000 input / 1,000 output tokens each.",
        10_000,
        22,
        4000,
        1000,
        window_hours=8,
    ),
    DemandPreset(
        "service",
        "High-volume service",
        "100,000 calls/day (= 5 calls/day for 20,000 employees, or live customer traffic) · 30 days, 1,000 input / 300 output tokens.",
        100_000,
        30,
        1000,
        300,
    ),
)

DEFAULT_HOSTING_INPUTS = HostingInputs(
    model_id="qwen3-8-27b",
    node_pool_id="g4-standard-48",
    quantization_id="fp16",
    replicas=1,
    duty_cycle_percent=100,
    memory_overhead_pct=25,
    tokens_per_second=100,
    target_utilization=65,
    output_tokens_request=600,
    input_tokens_request=2000,
    requests_per_day=1000,
    active_days=22,
    demand_window_hours=8,
    api_mode=APIMode.STANDARD,
    cache_prefix_tokens=1024,
    cache_requests=20,
    concurrency=8,
    target_first_token=2,
    target_completion=30,
    measured_concurrency=0,
    measured_first_token=0,
    measured_completion=0,
)
