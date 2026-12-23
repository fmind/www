package sites

import (
	"fmt"
	"math"
)

// ClusterHourlyUSD is the GKE control-plane management fee per cluster hour.
const ClusterHourlyUSD = 0.10

// HostingVerdict names the first blocker or cost conclusion for a scenario.
type HostingVerdict string

const (
	// VerdictUnsupported indicates invalid hardware/precision/delivery selection.
	VerdictUnsupported HostingVerdict = "unsupported"
	// VerdictContext indicates request exceeds model context window.
	VerdictContext HostingVerdict = "context"
	// VerdictTopology indicates multi-host serving lacks bound pilot evidence.
	VerdictTopology HostingVerdict = "topology"
	// VerdictCapacity indicates fleet cannot sustain modeled demand.
	VerdictCapacity HostingVerdict = "capacity"
	// VerdictNoAPI indicates no managed API accepts the request budget.
	VerdictNoAPI HostingVerdict = "no-api"
	// VerdictAPICheaper indicates a managed API costs less than the fleet.
	VerdictAPICheaper HostingVerdict = "api-cheaper"
	// VerdictFleetCase indicates the modeled fleet beats every eligible API.
	VerdictFleetCase HostingVerdict = "fleet-case"
)

// EvalHostingVerdict returns the first blocker or cost comparison verdict.
func EvalHostingVerdict(est HostingEstimate, cheapestAPIUSD *float64) HostingVerdict {
	switch {
	case est.CompatibilityIssue != "":
		return VerdictUnsupported
	case est.ContextIssue != "":
		return VerdictContext
	case !est.TopologyConfirmed:
		return VerdictTopology
	case !est.DemandFits || !est.DailyDemandFits:
		return VerdictCapacity
	case cheapestAPIUSD == nil:
		return VerdictNoAPI
	case *cheapestAPIUSD < est.TotalMonthlyUSD:
		return VerdictAPICheaper
	default:
		return VerdictFleetCase
	}
}

// PilotMeasurementsComplete reports whether pilot evidence covers modeled concurrency.
func PilotMeasurementsComplete(inputs HostingInputs) bool {
	return inputs.MeasuredConcurrency >= inputs.Concurrency &&
		inputs.MeasuredFirstToken > 0 &&
		inputs.MeasuredCompletion > 0
}

// EstimateHosting calculates memory, topology, monthly cost, and capacity for one scenario.
func EstimateHosting(model FrontierModel, node GKENodePool, quant Quantization, inputs HostingInputs) HostingEstimate {
	weightMem := WeightMemoryGB(model, quant)
	reqMem := RequiredMemoryGB(model, quant, inputs.MemoryOverheadPct)
	nodesPerReplica := NodesForModel(model, node, reqMem)
	totalNodes := nodesPerReplica * inputs.Replicas
	duty := inputs.DutyCyclePercent / 100
	price, _ := node.Price(inputs.BillingPlan)
	paidDuty := duty
	if price.Committed() {
		paidDuty = 1
	}
	computeMonthly := float64(totalNodes) * price.HourlyUSD * MonthlyHours * paidDuty
	controlMonthly := ClusterHourlyUSD * MonthlyHours
	totalMonthly := computeMonthly + controlMonthly
	capTokens, capReqDay := ServingCapacity(inputs)
	requests := inputs.RequestsPerDay * float64(inputs.ActiveDays)
	outputTokens := requests * float64(inputs.OutputTokensRequest)
	contextIssue := ""
	totalTokens := inputs.InputTokensRequest + inputs.OutputTokensRequest
	if totalTokens > model.ContextTokens {
		contextIssue = fmt.Sprintf(
			"The request needs %s tokens, above %s's %s-token context limit",
			FormatDecimal(float64(totalTokens), 0),
			model.Name,
			FormatDecimal(float64(model.ContextTokens), 0),
		)
	}
	scenario := inputs
	scenario.ModelID = model.ID
	scenario.NodePoolID = node.ID
	scenario.QuantizationID = quant.ID
	topologyConfirmed := nodesPerReplica == 1 || (node.MultiHost &&
		inputs.PilotConfig == PilotConfigurationID(scenario) &&
		PilotMeasurementsComplete(inputs))
	compatIssue := ConfigurationIssue(scenario, true)
	dailyFits := inputs.RequestsPerDay <= capReqDay
	demandFits := outputTokens <= capTokens
	qualified := demandFits && dailyFits && contextIssue == "" && topologyConfirmed && compatIssue == ""
	return HostingEstimate{
		WeightMemoryGB:             weightMem,
		RequiredMemoryGB:           reqMem,
		NodesPerReplica:            nodesPerReplica,
		TotalNodes:                 totalNodes,
		TotalGPUs:                  totalNodes * node.GPUCount,
		ComputeMonthlyUSD:          computeMonthly,
		ControlMonthlyUSD:          controlMonthly,
		TotalMonthlyUSD:            totalMonthly,
		CapacityTokensMonth:        capTokens,
		CapacityRequestsDay:        capReqDay,
		RequestsMonth:              requests,
		InputTokensMonth:           requests * float64(inputs.InputTokensRequest),
		OutputTokensMonth:          outputTokens,
		DemandCapacityPct:          outputTokens / capTokens * 100,
		WindowCapacityPct:          inputs.RequestsPerDay / capReqDay * 100,
		RequiredOutputTokensPerSec: inputs.RequestsPerDay * float64(inputs.OutputTokensRequest) / (inputs.DemandWindowHours * 3600),
		UsableOutputTokensPerSec:   inputs.TokensPerSecond * float64(inputs.Replicas) * inputs.TargetUtilization / 100,
		CapacityRequestsMonth:      int(math.Floor(min(capTokens/float64(inputs.OutputTokensRequest), capReqDay*float64(inputs.ActiveDays)))),
		PerThousandRequestsUSD:     totalMonthly / requests * 1000,
		DemandFits:                 demandFits,
		ContextIssue:               contextIssue,
		TopologyConfirmed:          topologyConfirmed,
		Qualified:                  qualified,
		CompatibilityIssue:         compatIssue,
		DailyDemandFits:            dailyFits,
	}
}

// APIRequestIssue reports why a request exceeds a managed API baseline's token limits.
func APIRequestIssue(inputs HostingInputs, b APIBaseline) string {
	if inputs.InputTokensRequest > b.InputTokenLimit {
		return fmt.Sprintf("Input exceeds the %s-token limit", FormatDecimal(float64(b.InputTokenLimit), 0))
	}
	if inputs.OutputTokensRequest > b.OutputTokenLimit {
		return fmt.Sprintf("Output exceeds the %s-token limit", FormatDecimal(float64(b.OutputTokenLimit), 0))
	}
	if b.ContextTokenLimit > 0 && inputs.InputTokensRequest+inputs.OutputTokensRequest > b.ContextTokenLimit {
		return fmt.Sprintf("Input plus output exceeds the %s-token context limit", FormatDecimal(float64(b.ContextTokenLimit), 0))
	}
	return ""
}

// APIMonthlyCost computes total monthly USD and cache overhead USD for requests calls.
func APIMonthlyCost(inputs HostingInputs, b APIBaseline, requests float64) (totalUSD, cacheOverheadUSD float64) {
	inputCost := float64(inputs.InputTokensRequest) * requests * b.InputPerMillion
	outputCost := float64(inputs.OutputTokensRequest) * requests * b.OutputPerMillion
	if inputs.APIMode == APIModeBatch {
		return (inputCost + outputCost) * b.BatchMultiplier / 1_000_000, 0
	}
	overhead := 0.0
	if inputs.APIMode == APIModeCached {
		prefix := float64(inputs.CachePrefixTokens)
		if prefix >= b.CacheMinimum && prefix <= float64(inputs.InputTokensRequest) {
			writes := min(requests, math.Ceil(requests/float64(inputs.CacheRequests)))
			reads := requests - writes
			inputCost = (float64(inputs.InputTokensRequest) - prefix) * requests * b.InputPerMillion
			if b.CacheStoragePerMillionHour > 0 {
				reads = requests
				overhead = writes * prefix * b.CacheStoragePerMillionHour / 12
			} else {
				overhead = writes * prefix * b.CacheWritePerMillion
			}
			inputCost += reads*prefix*b.CacheReadPerMillion + overhead
		}
	}
	return (inputCost + outputCost) / 1_000_000, overhead / 1_000_000
}
