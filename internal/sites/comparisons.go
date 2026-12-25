package sites

import (
	"fmt"
	"math"
)

// APIModeNote explains the rate rule applied to baseline under inputs.APIMode.
func APIModeNote(inputs HostingInputs, b APIBaseline) string {
	switch inputs.APIMode {
	case APIModeBatch:
		if b.BatchMultiplier == 1.0 {
			return "Batch: same rate as Standard (no batch discount on this model). Asynchronous jobs, up to 24 hours; unsuitable for live chat. No cache discount combined here."
		}
		return "Batch: 50% off input and output. Asynchronous jobs, up to 24 hours; unsuitable for live chat. No cache discount combined here."
	case APIModeCached:
		prefix := float64(inputs.CachePrefixTokens)
		if prefix < b.CacheMinimum || prefix > float64(inputs.InputTokensRequest) {
			return fmt.Sprintf(
				"Standard rates applied: caching needs at least %s shared prefix tokens, within the request's input budget.",
				FormatDecimal(b.CacheMinimum, 0),
			)
		}
		if b.CacheStoragePerMillionHour > 0 {
			return fmt.Sprintf(
				"Explicit cache: %s/M cached input + %s/M token-hours stored; %s is charged for every group. Implicit cache hits are not assumed.",
				FormatUSD2(b.CacheReadPerMillion),
				FormatUSD2(b.CacheStoragePerMillionHour),
				b.CacheRetention,
			)
		}
		if b.CacheWritePerMillion == b.InputPerMillion {
			return fmt.Sprintf(
				"Implicit cache: %s/M standard input on the first call, %s/M on prefix hits (%s).",
				FormatUSD2(b.CacheWritePerMillion),
				FormatUSD2(b.CacheReadPerMillion),
				b.CacheRetention,
			)
		}
		return fmt.Sprintf(
			"Cache: %s/M prefix tokens on the first call, %s/M on reuse. Calls must share an exact prefix while it stays cached (%s).",
			FormatUSD2(b.CacheWritePerMillion),
			FormatUSD2(b.CacheReadPerMillion),
			b.CacheRetention,
		)
	default:
		return "Standard uncached text rates. Immediate requests; no batch or cache discount assumed."
	}
}

func breakEvenRequests(inputs HostingInputs, b APIBaseline, targetUSD float64) float64 {
	if targetUSD <= 0 {
		return 1
	}
	if inputs.APIMode != APIModeCached {
		if unitCost, _ := APIMonthlyCost(inputs, b, 1); unitCost > 0 {
			return max(1, math.Ceil(targetUSD/unitCost))
		}
	}
	low, high := 0.0, 1.0
	for high < 1e300 {
		if cost, _ := APIMonthlyCost(inputs, b, high); cost >= targetUSD {
			break
		}
		high *= 2
	}
	for high-low > 1 {
		mid := math.Floor(low + (high-low)/2)
		if mid <= low || mid >= high {
			break
		}
		if cost, _ := APIMonthlyCost(inputs, b, mid); cost >= targetUSD {
			high = mid
		} else {
			low = mid
		}
	}
	return math.Ceil(high)
}

// CompareAPIs prices every baseline and computes break-even request volumes via binary search.
func CompareAPIs(inputs HostingInputs, est HostingEstimate, baselines []APIBaseline) []APIComparison {
	rows := make([]APIComparison, len(baselines))
	for i, b := range baselines {
		monthly, overhead := APIMonthlyCost(inputs, b, est.RequestsMonth)
		be := breakEvenRequests(inputs, b, est.TotalMonthlyUSD)
		rows[i] = APIComparison{
			Baseline:               b,
			MonthlyUSD:             monthly,
			CacheOverheadUSD:       overhead,
			PerThousandRequestsUSD: monthly / est.RequestsMonth * 1000,
			BreakEvenRequests:      be,
			BreakEvenFits: est.CompatibilityIssue == "" &&
				est.ContextIssue == "" &&
				est.TopologyConfirmed &&
				be*float64(inputs.OutputTokensRequest) <= est.CapacityTokensMonth &&
				be <= est.CapacityRequestsDay*float64(inputs.ActiveDays),
			ModeNote:     APIModeNote(inputs, b),
			RequestIssue: APIRequestIssue(inputs, b),
		}
	}
	return rows
}

// HostingDecisionLabel returns the short recommendation label for a model comparison row.
func HostingDecisionLabel(model FrontierModel, node GKENodePool, est HostingEstimate) string {
	switch {
	case est.CompatibilityIssue != "":
		return "Unsupported configuration"
	case est.NodesPerReplica > 1:
		return "Validate multi-node serving"
	case model.LicenseClass != "Permissive":
		return "Review commercial terms"
	case est.RequiredMemoryGB < node.VRAMGB*0.25:
		return "Right-size the node pool"
	default:
		return "Pilot on this topology"
	}
}

// ComputeDemandLabel returns the human-readable workload name for view.
func ComputeDemandLabel(inputs HostingInputs) string {
	if inputs.Mode == "simple" {
		preset := MatchDemandPreset(inputs)
		if inputs.RequestsPerDay != preset.RequestsPerDay {
			return preset.Name + " · custom volume"
		}
		return preset.Name
	}
	for _, p := range DemandPresets {
		if inputs.RequestsPerDay == p.RequestsPerDay &&
			inputs.ActiveDays == p.ActiveDays &&
			inputs.InputTokensRequest == p.InputTokens &&
			inputs.OutputTokensRequest == p.OutputTokens {
			return p.Name
		}
	}
	return "Custom demand"
}

// HostingLatency returns the pilot evidence status headline and detail.
func HostingLatency(inputs HostingInputs) (title, detail string) {
	complete := PilotMeasurementsComplete(inputs)
	if complete && inputs.PilotConfig == "" {
		return "Confirm which configuration produced this pilot",
			"Re-submit the latency measurements to bind them to the current model, hardware, precision, and workload."
	}
	if !complete {
		return "Responsiveness is still unproved",
			"Record p95 first-token and completion times at your target concurrency using this configuration."
	}
	if inputs.MeasuredFirstToken > inputs.TargetFirstToken || inputs.MeasuredCompletion > inputs.TargetCompletion {
		return "The recorded pilot misses a latency target",
			"Revisit batching, replicas, or model size, then measure again."
	}
	return "The recorded pilot meets your latency targets",
		"Both p95 measurements meet your targets at the recorded concurrency; production performance remains unproved."
}

var sensitivityVerdicts = map[HostingVerdict]string{
	VerdictUnsupported: "Unsupported configuration",
	VerdictContext:     "Exceeds model context",
	VerdictTopology:    "Needs a multi-host pilot",
	VerdictCapacity:    "Fleet too small",
	VerdictNoAPI:       "No API accepts this request",
	VerdictAPICheaper:  "API costs less",
	VerdictFleetCase:   "Fleet has a cost case",
}

// HostingSensitivity builds the 3×3 demand × throughput sensitivity grid.
func HostingSensitivity(inputs HostingInputs, baselines []APIBaseline) []SensitivityRow {
	labels := []string{"Lower demand · ½×", "Your demand · 1×", "Higher demand · 2×"}
	demands := []float64{0.5, 1, 2}
	speeds := []float64{0.5, 1, 2}
	model := FindModel(inputs.ModelID)
	node := FindNodePool(inputs.NodePoolID)
	quant := FindQuantization(inputs.QuantizationID)

	rows := make([]SensitivityRow, len(demands))
	for ri, d := range demands {
		cells := make([]SensitivityCell, len(speeds))
		for ci, sp := range speeds {
			sc := inputs
			sc.Mode = "advanced"
			sc.RequestsPerDay = min(10_000_000, max(1, inputs.RequestsPerDay*d))
			sc.TokensPerSecond = min(1_000_000, max(0.1, inputs.TokensPerSecond*sp))
			if inputs.PilotConfig != "" && PilotConfigurationID(sc) != inputs.PilotConfig {
				sc = WithoutPilotEvidence(sc)
			}
			est := EstimateHosting(model, node, quant, sc)
			var cheapest *float64
			for _, b := range baselines {
				if APIRequestIssue(sc, b) != "" {
					continue
				}
				cost, _ := APIMonthlyCost(sc, b, est.RequestsMonth)
				if cheapest == nil || cost < *cheapest {
					v := cost
					cheapest = &v
				}
			}
			cells[ci] = SensitivityCell{
				URL:            HostingURL(sc),
				Verdict:        sensitivityVerdicts[EvalHostingVerdict(est, cheapest)],
				Inputs:         sc,
				CapacityPct:    est.DemandCapacityPct,
				CheapestAPIUSD: cheapest,
				Fits:           est.Qualified,
			}
		}
		rows[ri] = SensitivityRow{Label: labels[ri], Cells: cells}
	}
	return rows
}
