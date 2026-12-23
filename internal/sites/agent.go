package sites

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/fmind/www/internal/site"
)

var fallbackClausePattern = regexp.MustCompile(`; [^;]+ (?:was|were) (?:used|kept|cleared)$`)

// ModelRow is the compact MCP projection of one model comparison entry.
type ModelRow struct {
	ModelID        string          `json:"model_id"`
	QuantizationID string          `json:"quantization_id"`
	NodeID         string          `json:"node_id"`
	Estimate       HostingEstimate `json:"estimate"`
	Decision       string          `json:"decision"`
}

// PrecisionRow is the compact MCP projection of one precision comparison entry.
type PrecisionRow struct {
	QuantizationID string          `json:"quantization_id"`
	NodeID         string          `json:"node_id"`
	Estimate       HostingEstimate `json:"estimate"`
	URL            string          `json:"url"`
}

// AcceleratorRow is the compact MCP projection of one accelerator comparison entry.
type AcceleratorRow struct {
	Family         string          `json:"family"`
	QuantizationID string          `json:"quantization_id"`
	NodeID         string          `json:"node_id"`
	Estimate       HostingEstimate `json:"estimate"`
	URL            string          `json:"url"`
}

// HostingResult is the structured MCP response for compare_llm_hosting.
type HostingResult struct {
	ScenarioURL            string            `json:"scenario_url"`
	Parameters             map[string]string `json:"parameters"`
	Inputs                 HostingInputs     `json:"inputs"`
	Estimate               HostingEstimate   `json:"estimate"`
	APIs                   []APIComparison   `json:"apis"`
	Models                 []FrontierModel   `json:"models"`
	NodePools              []GKENodePool     `json:"node_pools"`
	Quantizations          []Quantization    `json:"quantizations"`
	Presets                []DemandPreset    `json:"presets"`
	ModelComparisons       []ModelRow        `json:"model_comparisons"`
	PrecisionComparisons   []PrecisionRow    `json:"precision_comparisons"`
	AcceleratorComparisons []AcceleratorRow  `json:"accelerator_comparisons"`
	ComparisonReady        bool              `json:"comparison_ready"`
	Validation             []string          `json:"validation"`
	Latency                string            `json:"latency"`
	PilotConfiguration     string            `json:"pilot_configuration"`
	CalculatedOn           string            `json:"calculated_on"`
	SnapshotDate           string            `json:"snapshot_date"`
	Sources                map[string]string `json:"sources"`
	Units                  map[string]string `json:"units"`
	Limitations            []string          `json:"limitations"`
}

func validateMCPParams(parameters map[string]string) error {
	adv := DefaultHostingInputs
	adv.Mode = "advanced"
	allowed := ScenarioParameters(adv)
	allowed["pilot"] = ""
	allowed["confirm-pilot"] = ""
	allowed["preset"] = ""

	var unknown []string
	for k := range parameters {
		if _, ok := allowed[k]; !ok {
			unknown = append(unknown, k)
		}
	}
	if len(unknown) > 0 {
		slices.Sort(unknown)
		return inputErrorf("Unknown calculator parameter(s): %s; use the parameters returned by an empty call or /agents.", strings.Join(unknown, ", "))
	}
	for _, v := range parameters {
		if v == "" || strings.TrimSpace(v) != v {
			return inputErrorf("Calculator parameter values must be nonempty and have no surrounding whitespace.")
		}
	}
	if _, hasPreset := parameters["preset"]; hasPreset && parameters["mode"] != "simple" {
		var demand []string
		for _, k := range []string{"requests", "days", "input-tokens", "tokens"} {
			if _, ok := parameters[k]; ok {
				demand = append(demand, k)
			}
		}
		if len(demand) > 0 {
			return inputErrorf("preset replaces %s in advanced mode; send the preset or explicit demand.", strings.Join(demand, ", "))
		}
	}
	if _, legacy := LegacyWebModels[parameters["model"]]; legacy {
		return inputErrorf("Invalid calculator parameters: Model (model) was not recognized")
	}
	if _, legacy := LegacyWebNodes[parameters["node"]]; legacy {
		return inputErrorf("Invalid calculator parameters: GPU / TPU node (node) was not recognized")
	}
	return nil
}

func validateMCPInputs(parameters map[string]string) (HostingInputs, error) {
	if err := validateMCPParams(parameters); err != nil {
		return HostingInputs{}, err
	}
	parsed, errs := ParseInputs(QueryFromStrings(parameters))
	if len(errs) > 0 {
		reasons := make([]string, len(errs))
		for i, e := range errs {
			reasons[i] = fallbackClausePattern.ReplaceAllString(e, "")
		}
		return HostingInputs{}, inputErrorf("Invalid calculator parameters: %s", strings.Join(reasons, "; "))
	}
	_, hasPilot := parameters["pilot"]
	_, hasConfirm := parameters["confirm-pilot"]
	if hasPilot || hasConfirm {
		if parsed.MeasuredConcurrency == 0 && parsed.MeasuredFirstToken == 0 && parsed.MeasuredCompletion == 0 {
			return HostingInputs{}, inputErrorf("Invalid calculator parameters: pilot and confirm-pilot require recorded latency measurements (measured-concurrency, measured-first, measured-complete).")
		}
		expected := PilotConfigurationID(parsed)
		if (hasPilot && parameters["pilot"] != expected) || (hasConfirm && parameters["confirm-pilot"] != expected) {
			return HostingInputs{}, inputErrorf("Invalid calculator parameters: pilot and confirm-pilot must match the current pilot_configuration.")
		}
	}
	return parsed, nil
}

// CompareHosting validates strict MCP parameters and runs the shared hosting calculator.
func CompareHosting(parameters map[string]string) (HostingResult, error) {
	parsed, err := validateMCPInputs(parameters)
	if err != nil {
		return HostingResult{}, err
	}
	now := time.Now().UTC()
	core := ComputeHostingComparison(parsed, nil, now)
	modelRows := make([]ModelRow, len(core.Comparison))
	for i, r := range core.Comparison {
		modelRows[i] = ModelRow{ModelID: r.Model.ID, QuantizationID: r.Quantization.ID, NodeID: r.Node.ID, Estimate: r.Estimate, Decision: r.Decision}
	}
	precRows := make([]PrecisionRow, len(core.Precisions))
	for i, r := range core.Precisions {
		precRows[i] = PrecisionRow{QuantizationID: r.Quantization.ID, NodeID: r.Node.ID, Estimate: r.Estimate, URL: r.URL}
	}
	accRows := make([]AcceleratorRow, len(core.Accelerators))
	for i, r := range core.Accelerators {
		accRows[i] = AcceleratorRow{Family: r.Family, QuantizationID: r.Quantization.ID, NodeID: r.Node.ID, Estimate: r.Estimate, URL: r.URL}
	}
	validation := core.Validation
	if validation == nil {
		validation = []string{}
	}
	return HostingResult{
		ScenarioURL:            site.SiteMetadata.SiteURL + HostingURL(core.Inputs),
		Parameters:             ScenarioParameters(core.Inputs),
		Inputs:                 core.Inputs,
		Estimate:               core.Estimate,
		APIs:                   core.APIs,
		Models:                 FrontierModels,
		NodePools:              GKENodePools,
		Quantizations:          Quantizations,
		Presets:                DemandPresets,
		ModelComparisons:       modelRows,
		PrecisionComparisons:   precRows,
		AcceleratorComparisons: accRows,
		ComparisonReady:        core.ComparisonReady,
		Validation:             validation,
		Latency:                core.LatencyTitle + ". " + core.LatencyDetail,
		PilotConfiguration:     core.CurrentPilotConfig,
		CalculatedOn:           now.Format("2006-01-02"),
		SnapshotDate:           ModelSnapshot,
		Sources: map[string]string{
			"models":     core.ModelSourceURL,
			"gke":        GKESourceURL,
			"compute":    PriceSourceURL,
			"tpu":        TPUPriceSourceURL,
			"flex_start": FlexStartSourceURL,
		},
		Units: map[string]string{
			"currency":            "USD",
			"month":               fmt.Sprintf("%g hours", MonthlyHours),
			"memory":              "GB",
			"throughput":          "output tokens per second per replica",
			"latency":             "seconds (p95)",
			"api_prices":          "USD per million tokens unless field states otherwise",
			"break_even_requests": "requests per month",
			"capacity_load":       "percent of assumed usable output capacity, not measured GPU utilization",
		},
		Limitations: []string{
			"Planning estimates from a dated snapshot, not live prices or a capacity quote; check linked sources.",
			"Model quality is not equivalent across providers. Throughput is an assumption unless measured.",
			"Memory fit does not prove runtime support, topology, concurrency, or latency; validate with a pilot.",
			"Totals include GPU compute and the GKE fee; additional disks, network, load balancers, licenses, and operations are excluded.",
			"Committed machines are billed for the full term even when idle; regional availability needs a quote.",
			"Pilot inputs are caller-supplied evidence, not measurements performed by this server.",
			"Usage windows constrain average output rate, not bursts or latency. Running hours are scheduled inside active windows; startup needs a pilot.",
			"Simple mode sizes replicas and schedules batch presets; interactive presets stay on 24/7. Batch presets default to queued Flex-start nodes and batch API rates. Advanced mode keeps the fleet fixed. Break-even holds it fixed.",
		},
	}, nil
}
