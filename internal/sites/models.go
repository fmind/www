package sites

// APIMode selects the managed API pricing mode.
type APIMode string

const (
	// APIModeStandard bills uncached standard rates.
	APIModeStandard APIMode = "standard"
	// APIModeBatch bills asynchronous batch API rates.
	APIModeBatch APIMode = "batch"
	// APIModeCached bills prompt-cached prefix rates.
	APIModeCached APIMode = "cached"
)

// BillingPlan selects a GKE machine billing commitment.
type BillingPlan string

const (
	// BillingOnDemand bills hourly on-demand rates.
	BillingOnDemand BillingPlan = "on-demand"
	// BillingCUD1Y bills a 1-year resource commitment.
	BillingCUD1Y BillingPlan = "cud-1y"
	// BillingCUD3Y bills a 3-year resource commitment.
	BillingCUD3Y BillingPlan = "cud-3y"
	// BillingFlex bills DWS Flex-start queued capacity.
	BillingFlex BillingPlan = "flex"
)

// AllBillingPlans lists supported billing plans in canonical order.
var AllBillingPlans = []BillingPlan{BillingOnDemand, BillingCUD1Y, BillingCUD3Y, BillingFlex}

// NodePrice is one published hourly price for a node pool.
type NodePrice struct {
	Plan      BillingPlan `json:"plan"`
	Label     string      `json:"label"`
	HourlyUSD float64     `json:"hourly_usd"`
}

// Committed reports whether the plan bills idle hours.
func (p NodePrice) Committed() bool {
	return p.Plan == BillingCUD1Y || p.Plan == BillingCUD3Y
}

// FrontierModel describes one open-weight model catalog entry.
type FrontierModel struct {
	ID                     string              `json:"id"`
	Name                   string              `json:"name"`
	Creator                string              `json:"creator"`
	ParametersB            float64             `json:"parameters_b"`
	ActiveParameters       float64             `json:"active_parameters"`
	ContextTokens          int                 `json:"context_tokens"`
	License                string              `json:"license"`
	LicenseClass           string              `json:"license_class"`
	WeightsURL             string              `json:"weights_url"`
	DefaultQuantization    string              `json:"default_quantization"`
	SupportedQuantizations []string            `json:"supported_quantizations"`
	RequiredNodeIDs        []string            `json:"required_node_ids"`
	NodeContextLimits      map[string]int      `json:"node_context_limits"`
	CheckpointMemory       map[string]float64  `json:"checkpoint_memory"`
	NodeMinimums           map[string]int      `json:"node_minimums"`
	CheckpointURLs         [][2]string         `json:"checkpoint_urls"`
	RecipeURL              string              `json:"recipe_url"`
	QuantizationNodeIDs    []QuantizationNodes `json:"quantization_node_ids"`
}

// QuantizationNodes maps one precision ID to its validated node pool IDs.
type QuantizationNodes struct {
	Quantization string   `json:"quantization"`
	NodeIDs      []string `json:"node_ids"`
}

// GKENodePool describes one GPU or Cloud TPU machine pool.
type GKENodePool struct {
	ID                      string            `json:"id"`
	Name                    string            `json:"name"`
	GPU                     string            `json:"gpu"`
	GPUCount                int               `json:"gpu_count"`
	VRAMGB                  float64           `json:"vram_gb"`
	Prices                  []NodePrice       `json:"prices"`
	Operational             string            `json:"operational"`
	MultiHost               bool              `json:"multi_host"`
	ChipFamily              string            `json:"-"`
	SliceRule               string            `json:"-"`
	MaxPodNodes             int               `json:"-"`
	MaxPodMessage           string            `json:"-"`
	AllowedQuantizations    []string          `json:"-"`
	QuantizationRestriction string            `json:"-"`
	PrecisionIssues         map[string]string `json:"-"`
	SupportsNVFP4           bool              `json:"-"`
}

// Chip returns the node's accelerator family ("TPU" or "GPU").
func (n GKENodePool) Chip() string {
	if n.ChipFamily != "" {
		return n.ChipFamily
	}
	return "GPU"
}

// Price returns the published NodePrice for plan.
func (n GKENodePool) Price(plan BillingPlan) (NodePrice, bool) {
	for _, p := range n.Prices {
		if p.Plan == plan {
			return p, true
		}
	}
	return NodePrice{}, false
}

// Quantization describes a supported weight precision format.
type Quantization struct {
	ID            string  `json:"id"`
	Name          string  `json:"name"`
	BytesPerParam float64 `json:"bytes_per_param"`
	Guidance      string  `json:"guidance"`
}

// DemandPreset describes a representative workload profile.
type DemandPreset struct {
	ID             string  `json:"id"`
	Name           string  `json:"name"`
	Description    string  `json:"description"`
	RequestsPerDay float64 `json:"requests_per_day"`
	ActiveDays     int     `json:"active_days"`
	InputTokens    int     `json:"input_tokens"`
	OutputTokens   int     `json:"output_tokens"`
	WindowHours    float64 `json:"window_hours"`
	Scheduled      bool    `json:"scheduled"`
	APIMode        APIMode `json:"api_mode"`
}

// APIRates holds replacement USD per-million-token pricing.
type APIRates struct {
	InputPerMillion            float64 `json:"input_per_million"`
	OutputPerMillion           float64 `json:"output_per_million"`
	CacheReadPerMillion        float64 `json:"cache_read_per_million"`
	CacheWritePerMillion       float64 `json:"cache_write_per_million"`
	CacheStoragePerMillionHour float64 `json:"cache_storage_per_million_hour"`
}

// APIBaseline describes a managed API pricing snapshot row.
type APIBaseline struct {
	Name                       string    `json:"name"`
	InputPerMillion            float64   `json:"input_per_million"`
	OutputPerMillion           float64   `json:"output_per_million"`
	CacheReadPerMillion        float64   `json:"cache_read_per_million"`
	CacheWritePerMillion       float64   `json:"cache_write_per_million"`
	CacheStoragePerMillionHour float64   `json:"cache_storage_per_million_hour"`
	CacheMinimum               float64   `json:"cache_minimum"`
	SourceURL                  string    `json:"source_url"`
	CacheURL                   string    `json:"cache_url"`
	VerifiedOn                 string    `json:"verified_on"`
	ReviewOn                   string    `json:"review_on"`
	ValidThrough               string    `json:"valid_through"`
	Note                       string    `json:"note"`
	InputTokenLimit            int       `json:"input_token_limit"`
	OutputTokenLimit           int       `json:"output_token_limit"`
	ContextTokenLimit          int       `json:"context_token_limit"`
	BatchMultiplier            float64   `json:"batch_multiplier"`
	CacheRetention             string    `json:"cache_retention"`
	LongPromptThreshold        int       `json:"long_prompt_threshold"`
	LongPromptRates            *APIRates `json:"long_prompt_rates"`
	PostValidityRates          *APIRates `json:"post_validity_rates"`
	PostValidityNote           string    `json:"post_validity_note"`
}

// HostingInputs holds validated scenario inputs.
type HostingInputs struct {
	ModelID             string      `json:"model_id"`
	NodePoolID          string      `json:"node_pool_id"`
	QuantizationID      string      `json:"quantization_id"`
	Replicas            int         `json:"replicas"`
	DutyCyclePercent    float64     `json:"duty_cycle_percent"`
	MemoryOverheadPct   float64     `json:"memory_overhead_pct"`
	TokensPerSecond     float64     `json:"tokens_per_second"`
	TargetUtilization   float64     `json:"target_utilization"`
	OutputTokensRequest int         `json:"output_tokens_request"`
	InputTokensRequest  int         `json:"input_tokens_request"`
	RequestsPerDay      float64     `json:"requests_per_day"`
	ActiveDays          int         `json:"active_days"`
	DemandWindowHours   float64     `json:"demand_window_hours"`
	APIMode             APIMode     `json:"api_mode"`
	CachePrefixTokens   int         `json:"cache_prefix_tokens"`
	CacheRequests       int         `json:"cache_requests"`
	Concurrency         int         `json:"concurrency"`
	TargetFirstToken    float64     `json:"target_first_token"`
	TargetCompletion    float64     `json:"target_completion"`
	MeasuredConcurrency int         `json:"measured_concurrency"`
	MeasuredFirstToken  float64     `json:"measured_first_token"`
	MeasuredCompletion  float64     `json:"measured_completion"`
	BillingPlan         BillingPlan `json:"billing_plan"`
	PilotConfig         string      `json:"pilot_config"`
	Mode                string      `json:"mode"`
}

// HostingEstimate holds derived fleet sizing, cost, and capacity metrics.
type HostingEstimate struct {
	WeightMemoryGB             float64 `json:"weight_memory_gb"`
	RequiredMemoryGB           float64 `json:"required_memory_gb"`
	NodesPerReplica            int     `json:"nodes_per_replica"`
	TotalNodes                 int     `json:"total_nodes"`
	TotalGPUs                  int     `json:"total_gpus"`
	ComputeMonthlyUSD          float64 `json:"compute_monthly_usd"`
	ControlMonthlyUSD          float64 `json:"control_monthly_usd"`
	TotalMonthlyUSD            float64 `json:"total_monthly_usd"`
	CapacityTokensMonth        float64 `json:"capacity_tokens_month"`
	CapacityRequestsDay        float64 `json:"capacity_requests_day"`
	RequestsMonth              float64 `json:"requests_month"`
	InputTokensMonth           float64 `json:"input_tokens_month"`
	OutputTokensMonth          float64 `json:"output_tokens_month"`
	DemandCapacityPct          float64 `json:"demand_capacity_pct"`
	WindowCapacityPct          float64 `json:"window_capacity_pct"`
	RequiredOutputTokensPerSec float64 `json:"required_output_tokens_per_second"`
	UsableOutputTokensPerSec   float64 `json:"usable_output_tokens_per_second"`
	CapacityRequestsMonth      int     `json:"capacity_requests_month"`
	PerThousandRequestsUSD     float64 `json:"per_thousand_requests_usd"`
	DemandFits                 bool    `json:"demand_fits"`
	ContextIssue               string  `json:"context_issue"`
	TopologyConfirmed          bool    `json:"topology_confirmed"`
	Qualified                  bool    `json:"qualified"`
	CompatibilityIssue         string  `json:"compatibility_issue"`
	DailyDemandFits            bool    `json:"daily_demand_fits"`
}

// APIComparison compares one managed API against the modeled fleet.
type APIComparison struct {
	Baseline               APIBaseline `json:"baseline"`
	MonthlyUSD             float64     `json:"monthly_usd"`
	CacheOverheadUSD       float64     `json:"cache_overhead_usd"`
	PerThousandRequestsUSD float64     `json:"per_thousand_requests_usd"`
	BreakEvenRequests      float64     `json:"break_even_requests"`
	BreakEvenFits          bool        `json:"break_even_fits"`
	ModeNote               string      `json:"mode_note"`
	RequestIssue           string      `json:"request_issue"`
	Freshness              string      `json:"freshness"`
	NeedsReview            bool        `json:"needs_review"`
}

// PrecisionComparison sizes the same model at another precision.
type PrecisionComparison struct {
	Quantization Quantization
	Estimate     HostingEstimate
	Node         GKENodePool
	URL          string
}

// AcceleratorComparison compares the cheapest GPU vs Cloud TPU setup.
type AcceleratorComparison struct {
	Family       string
	Quantization Quantization
	Node         GKENodePool
	Estimate     HostingEstimate
	URL          string
}

// ModelComparison sizes another catalog model on its lowest-cost machine.
type ModelComparison struct {
	Model        FrontierModel
	Quantization Quantization
	Node         GKENodePool
	Estimate     HostingEstimate
	Decision     string
}

// PlotLine represents one SVG polyline in the cost explorer.
type PlotLine struct {
	Name   string
	Points string
	Series int
}

// PlotTick represents one labeled axis or break-even tick.
type PlotTick struct {
	Position string
	Label    string
}

// CostFrame holds one interactive slider step for the cost explorer.
type CostFrame struct {
	X       string
	Label   string
	Summary string
	URL     string
}

// CostPlot carries server-computed SVG coordinates for the cost explorer.
type CostPlot struct {
	CapacityX     string
	CapacityWidth string
	CapacityLabel string
	FleetY        string
	Lines         []PlotLine
	Frames        []CostFrame
	XTicks        []PlotTick
	YTicks        []PlotTick
	BreakEvens    []PlotTick
	Selected      int
	Unavailable   []string
}

// SensitivityCell represents one demand × throughput cell.
type SensitivityCell struct {
	URL            string
	Verdict        string
	Inputs         HostingInputs
	CapacityPct    float64
	CheapestAPIUSD *float64
	Fits           bool
}

// SensitivityRow groups cells for one demand multiplier.
type SensitivityRow struct {
	Label string
	Cells []SensitivityCell
}

// PlanAlternative prices the simple-mode scenario on another billing plan.
type PlanAlternative struct {
	Label      string
	MonthlyUSD float64
	URL        string
}

// LLMSelfHostingView holds every field rendered by the LLM hosting calculator page.
type LLMSelfHostingView struct {
	Inputs                 HostingInputs
	Models                 []FrontierModel
	NodePools              []GKENodePool
	Quantizations          []Quantization
	SelectedModel          FrontierModel
	SelectedNode           GKENodePool
	SelectedPrice          NodePrice
	SelectedQuant          Quantization
	Estimate               HostingEstimate
	Comparison             []ModelComparison
	Validation             []string
	SnapshotDate           string
	Presets                []DemandPreset
	APIs                   []APIComparison
	SortedAPIs             []APIComparison
	AvailableAPIs          []APIComparison
	CacheMinimumsText      string
	CacheRetentionsText    string
	SelectedNodeOffersFlex bool
	DefaultQuantShortName  string
	SelectedQuantShortName string
	BreakEvenBlocker       string
	Precisions             []PrecisionComparison
	Accelerators           []AcceleratorComparison
	DemandLabel            string
	SelectedPreset         DemandPreset
	WindowIsAuto           bool
	BillingIsAuto          bool
	PlanAlternatives       []PlanAlternative
	FlexStartSourceURL     string
	CustomRequests         bool
	BudgetLowUSD           float64
	BudgetHighUSD          float64
	CostPlot               CostPlot
	Sensitivity            []SensitivityRow
	LatencyTitle           string
	LatencyDetail          string
	ModelSourceURL         string
	GKESourceURL           string
	ClusterHourlyUSD       float64
	MonthlyHours           float64
	PriceSourceURL         string
	TPUPriceSourceURL      string
	CurrentPilotConfig     string
	ComparisonReady        bool
	FormValues             map[string]string
	AdvancedURL            string
	SimpleURL              string
}
