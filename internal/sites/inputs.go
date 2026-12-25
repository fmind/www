package sites

import (
	"maps"
	"strconv"
)

// LegacyWebModels maps retired model IDs to their replacements for web URL redirects.
var LegacyWebModels = map[string]string{
	"kimi-k3":     "kimi-k3-1-pro",
	"qwen3-8-27b": "qwen4-35b-a3b",
}

// LegacyWebNodes maps retired node IDs encoding billing plans to their new plan IDs.
var LegacyWebNodes = map[string]string{
	"a4-cud-3y": "cud-3y",
	"a4-flex":   "flex",
}

func stringSet(items ...string) map[string]struct{} {
	m := make(map[string]struct{}, len(items))
	for _, s := range items {
		m[s] = struct{}{}
	}
	return m
}

func applyDemandPreset(presetID string, hasPreset bool, inputs HostingInputs, validation *[]string) HostingInputs {
	if !hasPreset || presetID == "" {
		return inputs
	}
	for _, p := range DemandPresets {
		if p.ID != presetID {
			continue
		}
		inputs.RequestsPerDay = p.RequestsPerDay
		inputs.ActiveDays = p.ActiveDays
		inputs.InputTokensRequest = p.InputTokens
		inputs.OutputTokensRequest = p.OutputTokens
		return inputs
	}
	*validation = append(*validation, fieldLabel("preset")+" was not recognized; the validated demand inputs were kept")
	return inputs
}

func normalizeLegacyQuery(query Query) Query {
	rawNode, _ := FirstValue(query, "node")
	rawModel, _ := FirstValue(query, "model")
	legacyPlan, hasNode := LegacyWebNodes[rawNode]
	legacyModel, hasModel := LegacyWebModels[rawModel]
	if !hasNode && !hasModel {
		return query
	}
	updated := maps.Clone(query)
	if hasNode {
		updated["node"] = []string{"a4"}
		if b, ok := FirstValue(updated, "billing"); !ok || b == "" {
			updated["billing"] = []string{legacyPlan}
		}
	}
	if hasModel {
		updated["model"] = []string{legacyModel}
	}
	return updated
}

func parseSimpleModeInputs(query Query, defaults HostingInputs, preset DemandPreset, model FrontierModel, validation *[]string) HostingInputs {
	window := preset.WindowHours
	if rawWin, ok := FirstValue(query, "window"); ok && rawWin != "auto" {
		choice := parseChoice(query, "window", strconv.Itoa(int(preset.WindowHours)), stringSet("24", "8", "1"), validation)
		if parsed, err := strconv.ParseFloat(choice, 64); err == nil {
			window = parsed
		}
	}
	inputs := defaults
	inputs.Mode = "simple"
	inputs.ModelID = model.ID
	inputs.DemandWindowHours = window
	inputs.QuantizationID = model.DefaultQuantization
	inputs.APIMode = preset.APIMode
	pid, hasPreset := FirstValue(query, "preset")
	inputs = applyDemandPreset(pid, hasPreset, inputs, validation)
	inputs.RequestsPerDay = parseBoundedFloat(query, "requests", inputs.RequestsPerDay, 1, 10_000_000, validation)
	if preset.Scheduled {
		inputs.DutyCyclePercent = min(100, float64(inputs.ActiveDays)*inputs.DemandWindowHours/MonthlyHours*100)
	} else {
		inputs.DutyCyclePercent = 100
	}
	inputs.Replicas = ReplicasForDemand(inputs)
	return inputs
}

func parseModeInputs(query Query, defaults HostingInputs, preset DemandPreset, mode string, model FrontierModel, validation *[]string) HostingInputs {
	if mode == "simple" {
		return parseSimpleModeInputs(query, defaults, preset, model, validation)
	}

	window := parseBoundedFloat(query, "window", defaults.DemandWindowHours, 0.1, 24, validation)
	quantAllowed := stringSet("auto")
	for _, q := range Quantizations {
		quantAllowed[q.ID] = struct{}{}
	}
	quantID := parseChoice(query, "quant", model.DefaultQuantization, quantAllowed, validation)
	if quantID == "auto" {
		quantID = model.DefaultQuantization
	}
	nodeAllowed := stringSet("auto")
	for _, n := range GKENodePools {
		nodeAllowed[n.ID] = struct{}{}
	}
	inputs := defaults
	inputs.Mode = mode
	inputs.ModelID = model.ID
	inputs.DemandWindowHours = window
	inputs.QuantizationID = quantID
	inputs.NodePoolID = parseChoice(query, "node", defaults.NodePoolID, nodeAllowed, validation)

	// Fleet fields in form order.
	inputs.Replicas = parseBoundedInt(query, "replicas", inputs.Replicas, 1, 100_000, validation)
	inputs.DutyCyclePercent = parseBoundedFloat(query, "duty", inputs.DutyCyclePercent, 0.1, 100, validation)
	inputs.MemoryOverheadPct = parseBoundedFloat(query, "overhead", inputs.MemoryOverheadPct, 0, 50, validation)
	inputs.TokensPerSecond = parseBoundedFloat(query, "throughput", inputs.TokensPerSecond, 0.1, 1_000_000, validation)
	inputs.TargetUtilization = parseBoundedFloat(query, "utilization", inputs.TargetUtilization, 1, 95, validation)
	inputs.OutputTokensRequest = parseBoundedInt(query, "tokens", inputs.OutputTokensRequest, 1, 1_000_000, validation)
	inputs.InputTokensRequest = parseBoundedInt(query, "input-tokens", inputs.InputTokensRequest, 1, 1_000_000, validation)
	inputs.RequestsPerDay = parseBoundedFloat(query, "requests", inputs.RequestsPerDay, 1, 10_000_000, validation)
	inputs.ActiveDays = parseBoundedInt(query, "days", inputs.ActiveDays, 1, 31, validation)

	pid, hasPreset := FirstValue(query, "preset")
	inputs = applyDemandPreset(pid, hasPreset, inputs, validation)

	// Option fields in form order.
	apiMode := parseChoice(query, "api-mode", string(inputs.APIMode), stringSet(string(APIModeStandard), string(APIModeBatch), string(APIModeCached)), validation)
	inputs.APIMode = APIMode(apiMode)
	inputs.CacheRequests = parseBoundedInt(query, "cache-requests", inputs.CacheRequests, 1, 1_000_000, validation)
	inputs.Concurrency = parseBoundedInt(query, "concurrency", inputs.Concurrency, 1, 100_000, validation)
	inputs.MeasuredConcurrency = parseBoundedInt(query, "measured-concurrency", inputs.MeasuredConcurrency, 0, 100_000, validation)
	inputs.CachePrefixTokens = parseBoundedInt(query, "cache-prefix", inputs.CachePrefixTokens, 0, 1_000_000, validation)
	inputs.TargetFirstToken = parseBoundedFloat(query, "target-first", inputs.TargetFirstToken, 0.1, 3600, validation)
	inputs.TargetCompletion = parseBoundedFloat(query, "target-complete", inputs.TargetCompletion, 0.1, 86_400, validation)
	inputs.MeasuredFirstToken = parseBoundedFloat(query, "measured-first", inputs.MeasuredFirstToken, 0, 3600, validation)
	inputs.MeasuredCompletion = parseBoundedFloat(query, "measured-complete", inputs.MeasuredCompletion, 0, 86_400, validation)
	if inputs.MeasuredFirstToken > 0 && inputs.MeasuredCompletion > 0 && inputs.MeasuredFirstToken > inputs.MeasuredCompletion {
		*validation = append(*validation, "Recorded first-token time cannot exceed completion time; both measurements were cleared")
		inputs.MeasuredFirstToken = 0
		inputs.MeasuredCompletion = 0
	}
	return inputs
}

func autoSelectNodeAndPlan(query Query, defaults HostingInputs, preset DemandPreset, mode string, inputs HostingInputs, planAllowed map[string]struct{}, validation *[]string) (HostingInputs, string) {
	var rawPlan string
	if mode == "simple" {
		allowed := stringSet("auto", string(BillingOnDemand), string(BillingCUD1Y), string(BillingCUD3Y))
		if preset.APIMode == APIModeBatch {
			allowed[string(BillingFlex)] = struct{}{}
		}
		rawPlan = parseChoice(query, "billing", "auto", allowed, validation)
	} else {
		rawPlan = parseChoice(query, "billing", string(BillingOnDemand), planAllowed, validation)
	}
	var node GKENodePool
	var err error
	if rawPlan == "auto" {
		var selectedPlan BillingPlan
		selectedPlan, inputs, node, err = WorkloadSetup(inputs, preset)
		if err == nil {
			rawPlan = string(selectedPlan)
		}
	} else {
		rawQuant, _ := FirstValue(query, "quant")
		keep := mode != "simple" && rawQuant != "" && rawQuant != "auto"
		inputs, node, err = AutomaticSetup(inputs, BillingPlan(rawPlan), keep, nil)
	}
	if err != nil {
		*validation = append(*validation, err.Error()+"; select a compatible checkpoint, GPU and billing plan")
		node = FindNodePool(defaults.NodePoolID)
		if rawPlan == "auto" {
			rawPlan = string(BillingOnDemand)
		}
	}
	inputs.NodePoolID = node.ID
	return inputs, rawPlan
}

func resolveNodeAndPlan(query Query, defaults HostingInputs, preset DemandPreset, mode string, inputs HostingInputs, validation *[]string) HostingInputs {
	planAllowed := stringSet(string(BillingOnDemand), string(BillingCUD1Y), string(BillingCUD3Y), string(BillingFlex))
	rawNode, hasNode := FirstValue(query, "node")
	var rawPlan string
	if mode == "simple" || !hasNode || rawNode == "auto" {
		inputs, rawPlan = autoSelectNodeAndPlan(query, defaults, preset, mode, inputs, planAllowed, validation)
	} else {
		rawPlan = parseChoice(query, "billing", "", planAllowed, validation)
	}
	node := FindNodePool(inputs.NodePoolID)
	fallback := node.Prices[0]
	for _, price := range node.Prices {
		cand := inputs
		cand.BillingPlan = price.Plan
		if ConfigurationIssue(cand, true) == "" {
			fallback = price
			break
		}
	}
	plan := fallback.Plan
	if rawPlan != "" {
		if _, ok := node.Price(BillingPlan(rawPlan)); !ok {
			*validation = append(*validation, node.Name+" does not offer the "+rawPlan+" billing plan; "+fallback.Label+" was used")
		} else {
			plan = BillingPlan(rawPlan)
		}
	}
	inputs.BillingPlan = plan
	return inputs
}

func bindPilotMeasurements(query Query, inputs HostingInputs, validation *[]string) HostingInputs {
	current := PilotConfigurationID(inputs)
	saved, _ := FirstValue(query, "pilot")
	confirm, _ := FirstValue(query, "confirm-pilot")
	present := inputs.MeasuredConcurrency != 0 || inputs.MeasuredFirstToken != 0 || inputs.MeasuredCompletion != 0
	if !present {
		inputs.PilotConfig = ""
		return inputs
	}
	if saved == current || confirm == current {
		inputs.PilotConfig = current
		return inputs
	}
	if confirm != "" && saved == "" {
		*validation = append(*validation, "The serving configuration changed in the same update as the pilot measurements; check recorded latency again to confirm them")
		inputs.PilotConfig = ""
		return inputs
	}
	if saved != "" {
		*validation = append(*validation, "The pilot measurements belong to a different serving configuration; they were cleared")
		return WithoutPilotEvidence(inputs)
	}
	return inputs
}

// ParseInputs parses and validates calculator query parameters.
func ParseInputs(query Query) (HostingInputs, []string) {
	var validation []string
	if _, hasPlatform := query["platform"]; hasPlatform {
		validation = append(validation, "Operations budget is no longer included; totals cover GPU compute and the GKE fee")
	}
	defaults := DefaultHostingInputs
	preset := DefaultPreset
	if pid, ok := FirstValue(query, "preset"); ok {
		for _, p := range DemandPresets {
			if p.ID == pid {
				preset = p
				break
			}
		}
	}
	advDefaults := defaults
	advDefaults.Mode = "advanced"
	advKeys := ScenarioParameters(advDefaults)
	advKeys["pilot"] = ""
	advKeys["confirm-pilot"] = ""
	delete(advKeys, "model")
	delete(advKeys, "billing")
	delete(advKeys, "mode")
	delete(advKeys, "preset")
	delete(advKeys, "window")

	hasAdv := false
	hasAdvNonRequests := false
	for k := range advKeys {
		if _, exists := query[k]; exists {
			hasAdv = true
			if k != "requests" {
				hasAdvNonRequests = true
			}
		}
	}
	defaultMode := "simple"
	if hasAdv {
		defaultMode = "advanced"
	}
	mode := parseChoice(query, "mode", defaultMode, stringSet("simple", "advanced"), &validation)
	if mode == "simple" && hasAdvNonRequests {
		validation = append(validation, "Advanced parameters require advanced mode; simple defaults were used")
	}
	query = normalizeLegacyQuery(query)
	modelAllowed := make(map[string]struct{}, len(FrontierModels))
	for _, m := range FrontierModels {
		modelAllowed[m.ID] = struct{}{}
	}
	model := FindModel(parseChoice(query, "model", defaults.ModelID, modelAllowed, &validation))
	inputs := parseModeInputs(query, defaults, preset, mode, model, &validation)
	inputs = resolveNodeAndPlan(query, defaults, preset, mode, inputs, &validation)
	if issue := ConfigurationIssue(inputs, true); issue != "" {
		validation = append(validation, issue)
	}
	bound := bindPilotMeasurements(query, inputs, &validation)
	return bound, validation
}
