package sites

// Source documentation URLs for the LLM self-hosting calculator.
const (
	GKESourceURL       = "https://cloud.google.com/kubernetes-engine/pricing"
	FlexStartSourceURL = "https://docs.cloud.google.com/kubernetes-engine/docs/concepts/dws"
	PriceSourceURL     = "https://cloud.google.com/products/compute/pricing/accelerator-optimized"
	TPUPriceSourceURL  = "https://cloud.google.com/tpu/pricing"
)

// GKENodePools lists published GPU and Cloud TPU full-machine prices.
var GKENodePools = []GKENodePool{
	{
		ID: "g2-standard-12", Name: "G2 · 1× L4 · 24 GB", GPU: "1× NVIDIA L4", GPUCount: 1, VRAMGB: 24,
		Prices: []NodePrice{
			{Plan: BillingOnDemand, Label: "On-demand", HourlyUSD: 1.000416348},
			{Plan: BillingCUD1Y, Label: "1-year resource CUD", HourlyUSD: 0.630262303},
			{Plan: BillingCUD3Y, Label: "3-year resource CUD", HourlyUSD: 0.450187356},
		},
		Operational: "48 GiB host RAM. Small-model inference; validate checkpoint loading, runtime support, and KV cache.",
		ChipFamily:  "GPU",
	},
	{
		ID: "g4-standard-48", Name: "G4 · 1× RTX PRO 6000 · 96 GB", GPU: "1× NVIDIA RTX PRO 6000 Blackwell Server Edition", GPUCount: 1, VRAMGB: 96,
		Prices: []NodePrice{
			{Plan: BillingOnDemand, Label: "On-demand", HourlyUSD: 4.49993},
			{Plan: BillingCUD1Y, Label: "1-year resource CUD", HourlyUSD: 3.105},
			{Plan: BillingCUD3Y, Label: "3-year resource CUD", HourlyUSD: 1.97945},
			{Plan: BillingFlex, Label: "DWS Flex-start", HourlyUSD: 2.25},
		},
		Operational:   "180 GiB host RAM. GCP Server Edition; verify GKE version, drivers, regional quota, and capacity.",
		ChipFamily:    "GPU",
		SupportsNVFP4: true,
	},
	{
		ID: "a2-ultra-1g", Name: "A2 Ultra · 1× A100 · 80 GB", GPU: "1× NVIDIA A100 80GB", GPUCount: 1, VRAMGB: 80,
		Prices: []NodePrice{
			{Plan: BillingOnDemand, Label: "On-demand", HourlyUSD: 5.06879789},
			{Plan: BillingCUD1Y, Label: "1-year resource CUD", HourlyUSD: 4.199690411},
			{Plan: BillingCUD3Y, Label: "3-year resource CUD", HourlyUSD: 3.499997559},
			{Plan: BillingFlex, Label: "DWS Flex-start", HourlyUSD: 2.4},
		},
		Operational:     "Best used for models that fit on one node; inter-node serving needs separate validation.",
		ChipFamily:      "GPU",
		PrecisionIssues: map[string]string{"fp8": "A100 does not support the selected native FP8 W8A8 kernels; choose 16-bit or an Ada/Hopper/Blackwell GPU"},
	},
	{
		ID: "ct6e-standard-8t", Name: "CT6e · 8× TPU v6e · 256 GB", GPU: "8× Google Cloud TPU v6e Trillium", GPUCount: 8, VRAMGB: 256,
		Prices: []NodePrice{
			{Plan: BillingOnDemand, Label: "On-demand", HourlyUSD: 21.6},
			{Plan: BillingCUD1Y, Label: "1-year resource CUD", HourlyUSD: 15.12},
			{Plan: BillingCUD3Y, Label: "3-year resource CUD", HourlyUSD: 9.76},
			{Plan: BillingFlex, Label: "DWS Flex-start", HourlyUSD: 10.8},
		},
		Operational:             "2×4 Trillium host (8 × $2.70/chip-hour on-demand, $1.35 Flex-start in us-east1); multi-host slices need LeaderWorkerSet and 16-bit BF16 weights.",
		MultiHost:               true,
		ChipFamily:              "TPU",
		SliceRule:               "pow2",
		MaxPodNodes:             32,
		MaxPodMessage:           "exceeds the 256-chip Cloud TPU v6e Trillium pod limit",
		AllowedQuantizations:    []string{"fp16"},
		QuantizationRestriction: "Cloud TPU v6e Trillium requires a 16-bit BF16 checkpoint in this catalog; CUDA quantized formats are not supported on Trillium",
	},
	{
		ID: "a3-high", Name: "A3 High · 8× H100 · 640 GB", GPU: "8× NVIDIA H100", GPUCount: 8, VRAMGB: 640,
		Prices: []NodePrice{
			{Plan: BillingOnDemand, Label: "On-demand", HourlyUSD: 88.490000119},
			{Plan: BillingCUD1Y, Label: "1-year resource CUD", HourlyUSD: 61.383674231},
			{Plan: BillingCUD3Y, Label: "3-year resource CUD", HourlyUSD: 38.864383195},
			{Plan: BillingFlex, Label: "DWS Flex-start", HourlyUSD: 38.32},
		},
		Operational: "Validate regional stock, quota, and multi-host networking.",
		MultiHost:   true,
		ChipFamily:  "GPU",
	},
	{
		ID: "tpu7x-standard-4t", Name: "TPU7x · 4× Ironwood · 768 GB", GPU: "4× Google Cloud TPU7x Ironwood", GPUCount: 4, VRAMGB: 768,
		Prices: []NodePrice{
			{Plan: BillingOnDemand, Label: "On-demand", HourlyUSD: 48.0},
			{Plan: BillingCUD1Y, Label: "1-year resource CUD", HourlyUSD: 33.6},
			{Plan: BillingCUD3Y, Label: "3-year resource CUD", HourlyUSD: 21.6},
			{Plan: BillingFlex, Label: "DWS Flex-start", HourlyUSD: 24.0},
		},
		Operational:             "2×2×1 Ironwood host (4 × $12.00/chip-hour on-demand, $6.00 Flex-start in us-central1); supports FP8/BF16 and multi-host LeaderWorkerSet slices.",
		MultiHost:               true,
		ChipFamily:              "TPU",
		SliceRule:               "pow2-or-16x",
		AllowedQuantizations:    []string{"fp8", "fp16"},
		QuantizationRestriction: "Cloud TPU7x Ironwood requires an FP8 or 16-bit BF16 checkpoint in this catalog; CUDA 4-bit formats are not supported on TPU",
	},
	{
		ID: "a3-ultra", Name: "A3 Ultra · 8× H200 · 1,128 GB", GPU: "8× NVIDIA H200", GPUCount: 8, VRAMGB: 1128,
		Prices: []NodePrice{
			{Plan: BillingOnDemand, Label: "On-demand", HourlyUSD: 84.806908493},
			{Plan: BillingCUD1Y, Label: "1-year resource CUD", HourlyUSD: 58.471933151},
			{Plan: BillingCUD3Y, Label: "3-year resource CUD", HourlyUSD: 37.208420822},
			{Plan: BillingFlex, Label: "DWS Flex-start", HourlyUSD: 42.4},
		},
		Operational: "Validate regional stock, quota, and RDMA topology.",
		MultiHost:   true,
		ChipFamily:  "GPU",
	},
	{
		ID: "a4", Name: "A4 · 8× B200 · 1,440 GB", GPU: "8× NVIDIA B200", GPUCount: 8, VRAMGB: 1440,
		Prices: []NodePrice{
			{Plan: BillingFlex, Label: "DWS Flex-start", HourlyUSD: 64.44},
			{Plan: BillingCUD1Y, Label: "1-year resource CUD", HourlyUSD: 88.9272},
			{Plan: BillingCUD3Y, Label: "3-year resource CUD", HourlyUSD: 56.7072},
		},
		Operational:   "No on-demand list rate. Flex-start suits queued jobs; continuous serving needs reserved capacity.",
		MultiHost:     true,
		ChipFamily:    "GPU",
		SupportsNVFP4: true,
	},
}

// Quantizations lists supported weight precision formats.
var Quantizations = []Quantization{
	{ID: "fp8", Name: "FP8 · native W8A8 kernels", BytesPerParam: 1, Guidance: "Native FP8 W8A8 needs Ada, Hopper, or Blackwell GPUs, or Cloud TPU7x Ironwood. A100 and TPU v6e Trillium are excluded; software fallbacks are not modeled."},
	{ID: "fp16", Name: "16-bit · BF16/FP16 reference", BytesPerParam: 2, Guidance: "Full weight memory as a precision reference. Expanding quantized weights cannot recover lost quality."},
	{ID: "nvfp4", Name: "NVFP4 · checkpoint-specific kernels", BytesPerParam: 0.5625, Guidance: "Official NVFP4 checkpoint. Includes a conservative allowance for block scales; requires native Blackwell hardware in this catalog."},
	{ID: "mxfp4", Name: "MXFP4 · checkpoint-specific", BytesPerParam: 0.53125, Guidance: "MXFP4 weights with block scales; hardware and runtime restrictions belong to the exact model recipe."},
}

// DemandPresets lists representative workload presets.
var DemandPresets = []DemandPreset{
	{
		ID: "small-team", Name: "Team assistant",
		Description:    "1,000 calls/day (= 5 calls/day for 200 employees) · 22 workdays, 2,000 input / 600 output tokens each.",
		RequestsPerDay: 1000, ActiveDays: 22, InputTokens: 2000, OutputTokens: 600, WindowHours: 8, APIMode: APIModeStandard,
	},
	{
		ID: "document-pipeline", Name: "Batch pipeline",
		Description:    "1,000 queued jobs/day (= 5 jobs/day for 200 employees) · 30 days in an 8h window, 8,000 input / 500 output tokens.",
		RequestsPerDay: 1000, ActiveDays: 30, InputTokens: 8000, OutputTokens: 500, WindowHours: 8, Scheduled: true, APIMode: APIModeBatch,
	},
	{
		ID: "department", Name: "Enterprise & agents",
		Description:    "10,000 calls/day (= 5 calls/day for 2,000 employees) · 22 workdays, 4,000 input / 1,000 output tokens each.",
		RequestsPerDay: 10_000, ActiveDays: 22, InputTokens: 4000, OutputTokens: 1000, WindowHours: 8, APIMode: APIModeStandard,
	},
	{
		ID: "service", Name: "High-volume service",
		Description:    "100,000 calls/day (= 5 calls/day for 20,000 employees, or live customer traffic) · 30 days, 1,000 input / 300 output tokens.",
		RequestsPerDay: 100_000, ActiveDays: 30, InputTokens: 1000, OutputTokens: 300, WindowHours: 24, APIMode: APIModeStandard,
	},
}

// DefaultHostingInputs is the initial calculator configuration.
var DefaultHostingInputs = HostingInputs{
	ModelID:             "qwen4-35b-a3b",
	NodePoolID:          "g4-standard-48",
	QuantizationID:      "fp8",
	Replicas:            1,
	DutyCyclePercent:    100,
	MemoryOverheadPct:   25,
	TokensPerSecond:     100,
	TargetUtilization:   65,
	OutputTokensRequest: 600,
	InputTokensRequest:  2000,
	RequestsPerDay:      1000,
	ActiveDays:          22,
	DemandWindowHours:   8,
	APIMode:             APIModeStandard,
	CachePrefixTokens:   1024,
	CacheRequests:       20,
	Concurrency:         8,
	TargetFirstToken:    2,
	TargetCompletion:    30,
	BillingPlan:         BillingOnDemand,
	Mode:                "advanced",
}
