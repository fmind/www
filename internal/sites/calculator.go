package sites

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"
)

// HostingComparison holds core estimates shared by HTML and MCP endpoints.
type HostingComparison struct {
	Inputs             HostingInputs
	Model              FrontierModel
	Node               GKENodePool
	Quantization       Quantization
	Estimate           HostingEstimate
	Preset             DemandPreset
	Validation         []string
	Baselines          []APIBaseline
	APIs               []APIComparison
	Comparison         []ModelComparison
	Precisions         []PrecisionComparison
	Accelerators       []AcceleratorComparison
	LatencyTitle       string
	LatencyDetail      string
	CurrentPilotConfig string
	ModelSourceURL     string
	ComparisonReady    bool
}

func catalogComparison(inputs HostingInputs, model FrontierModel) ModelComparison {
	sc := inputs
	sc.ModelID = model.ID
	sc.QuantizationID = model.DefaultQuantization
	issue := ""
	cand, node, err := AutomaticSetup(sc, inputs.BillingPlan, false, nil)
	if err != nil {
		node = FindNodePool(inputs.NodePoolID)
		issue = err.Error()
		cand = sc
	}
	cand.NodePoolID = node.ID
	quant := FindQuantization(cand.QuantizationID)
	est := EstimateHosting(model, node, quant, cand)
	if issue != "" {
		est.CompatibilityIssue = issue
		est.Qualified = false
	}
	return ModelComparison{
		Model:        model,
		Quantization: quant,
		Node:         node,
		Estimate:     est,
		Decision:     HostingDecisionLabel(model, node, est),
	}
}

func buildAcceleratorRow(inputs, start HostingInputs, model FrontierModel, famName string, pools []GKENodePool) AcceleratorComparison {
	targetPlan := inputs.BillingPlan
	chosenPlan := targetPlan
	cand, chosenNode, err := AutomaticSetup(start, targetPlan, false, pools)
	matched := err == nil
	if !matched {
		cand = start
		chosenNode = pools[0]
		if _, ok := chosenNode.Price(targetPlan); !ok {
			chosenPlan = chosenNode.Prices[0].Plan
		}
	}
	chosenQuant := FindQuantization(cand.QuantizationID)
	sc := inputs
	sc.Mode = "advanced"
	sc.NodePoolID = chosenNode.ID
	sc.QuantizationID = chosenQuant.ID
	sc.BillingPlan = chosenPlan
	if PilotConfigurationID(sc) != PilotConfigurationID(inputs) {
		sc = WithoutPilotEvidence(sc)
	}
	est := EstimateHosting(model, chosenNode, chosenQuant, sc)
	if !matched {
		est.CompatibilityIssue = unmatchedAcceleratorReason(start, model, famName, targetPlan, pools)
		est.Qualified = false
	}
	return AcceleratorComparison{Family: famName, Quantization: chosenQuant, Node: chosenNode, Estimate: est, URL: HostingURL(sc)}
}

func unmatchedAcceleratorReason(start HostingInputs, model FrontierModel, famName string, targetPlan BillingPlan, pools []GKENodePool) string {
	reasons := make(map[string]struct{})
	for _, pool := range pools {
		if _, ok := pool.Price(targetPlan); !ok {
			continue
		}
		probe := start
		probe.NodePoolID = pool.ID
		probe.BillingPlan = targetPlan
		reasons[ConfigurationIssue(probe, false)] = struct{}{}
	}
	if len(reasons) == 1 {
		for r := range reasons {
			return r
		}
	}
	return fmt.Sprintf("No %s machine in this catalog has a verified %s configuration for these settings", famName, model.Name)
}

func hostingAccelerators(inputs HostingInputs, model FrontierModel) []AcceleratorComparison {
	var gpuPools, tpuPools []GKENodePool
	for _, p := range GKENodePools {
		if p.Chip() == "TPU" {
			tpuPools = append(tpuPools, p)
		} else {
			gpuPools = append(gpuPools, p)
		}
	}
	start := inputs
	if !slices.Contains(model.SupportedQuantizations, inputs.QuantizationID) {
		start.QuantizationID = model.DefaultQuantization
	}
	return []AcceleratorComparison{
		buildAcceleratorRow(inputs, start, model, "GPU", gpuPools),
		buildAcceleratorRow(inputs, start, model, "Cloud TPU", tpuPools),
	}
}

func planAlternatives(inputs HostingInputs, model FrontierModel) []PlanAlternative {
	preset := MatchDemandPreset(inputs)
	var rows []PlanAlternative
	for _, plan := range AllBillingPlans {
		if plan == inputs.BillingPlan || (plan == BillingFlex && preset.APIMode != APIModeBatch) {
			continue
		}
		cand := inputs
		cand.QuantizationID = model.DefaultQuantization
		sc, node, err := AutomaticSetup(cand, plan, false, nil)
		if err != nil {
			continue
		}
		sc.NodePoolID = node.ID
		sc.BillingPlan = plan
		if ConfigurationIssue(sc, true) != "" {
			continue
		}
		price, _ := node.Price(plan)
		est := EstimateHosting(model, node, FindQuantization(sc.QuantizationID), sc)
		rows = append(rows, PlanAlternative{Label: price.Label, MonthlyUSD: est.TotalMonthlyUSD, URL: HostingURL(sc)})
	}
	slices.SortFunc(rows, func(a, b PlanAlternative) int {
		return cmp.Compare(a.MonthlyUSD, b.MonthlyUSD)
	})
	return rows
}

// ComputeHostingComparison evaluates one already-parsed hosting scenario.
func ComputeHostingComparison(inputs HostingInputs, parsedValidation []string, now time.Time) HostingComparison {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	validation := slices.Clone(parsedValidation)
	model := FindModel(inputs.ModelID)
	node := FindNodePool(inputs.NodePoolID)
	quant := FindQuantization(inputs.QuantizationID)
	est := EstimateHosting(model, node, quant, inputs)
	preset := MatchDemandPreset(inputs)
	if est.ContextIssue != "" && !slices.Contains(validation, est.ContextIssue) {
		validation = append(validation, est.ContextIssue)
	}
	baselines := CurrentAPIBaselines(now, inputs.InputTokensRequest)
	reviewDate := UTCDate(now)
	apis := CompareAPIs(inputs, est, baselines)
	anyAPIReady := false
	for i := range apis {
		overdue := reviewDate >= apis[i].Baseline.ReviewOn
		apis[i].NeedsReview = overdue
		apis[i].Freshness = fmt.Sprintf("Verified %s · review by %s", apis[i].Baseline.VerifiedOn, apis[i].Baseline.ReviewOn)
		if overdue {
			apis[i].Freshness += " · review overdue: check the linked price before deciding"
		}
		if apis[i].RequestIssue == "" {
			anyAPIReady = true
		}
	}
	latTitle, latDetail := HostingLatency(inputs)
	pilotID := PilotConfigurationID(inputs)
	var precisions []PrecisionComparison
	for _, q := range Quantizations {
		if !slices.Contains(model.SupportedQuantizations, q.ID) {
			continue
		}
		sc := inputs
		sc.Mode = "advanced"
		sc.QuantizationID = q.ID
		pNode, err := AutomaticNode(sc, inputs.BillingPlan, nil)
		if err != nil {
			pNode = node
		}
		sc.NodePoolID = pNode.ID
		if PilotConfigurationID(sc) != pilotID {
			sc = WithoutPilotEvidence(sc)
		}
		precisions = append(precisions, PrecisionComparison{
			Quantization: q,
			Estimate:     EstimateHosting(model, pNode, q, sc),
			Node:         pNode,
			URL:          HostingURL(sc),
		})
	}
	comparisons := make([]ModelComparison, len(FrontierModels))
	for i, m := range FrontierModels {
		comparisons[i] = catalogComparison(inputs, m)
	}
	modelSourceURL := model.WeightsURL
	for _, pair := range model.CheckpointURLs {
		if pair[0] == quant.ID {
			modelSourceURL = pair[1]
			break
		}
	}
	return HostingComparison{
		Inputs:             inputs,
		Model:              model,
		Node:               node,
		Quantization:       quant,
		Estimate:           est,
		Preset:             preset,
		Validation:         validation,
		Baselines:          baselines,
		APIs:               apis,
		Comparison:         comparisons,
		Precisions:         precisions,
		Accelerators:       hostingAccelerators(inputs, model),
		LatencyTitle:       latTitle,
		LatencyDetail:      latDetail,
		CurrentPilotConfig: pilotID,
		ModelSourceURL:     modelSourceURL,
		ComparisonReady:    est.Qualified && anyAPIReady,
	}
}

// BuildLLMSelfHostingView evaluates a web query into a complete page view.
func BuildLLMSelfHostingView(query Query, now time.Time) LLMSelfHostingView {
	if query == nil {
		query = Query{}
	}
	inputs, parsedValidation := ParseInputs(query)
	core := ComputeHostingComparison(inputs, parsedValidation, now)
	var lowBudget, highBudget float64
	for i, speed := range []float64{0.5, 2} {
		sc := inputs
		sc.TokensPerSecond = inputs.TokensPerSecond * speed
		sc.Replicas = ReplicasForDemand(sc)
		cost := EstimateHosting(core.Model, core.Node, core.Quantization, sc).TotalMonthlyUSD
		if i == 0 {
			lowBudget = cost
			highBudget = cost
		} else {
			lowBudget = min(lowBudget, cost)
			highBudget = max(highBudget, cost)
		}
	}
	rawWin, hasWin := FirstValue(query, "window")
	rawBill, hasBill := FirstValue(query, "billing")
	var alts []PlanAlternative
	if inputs.Mode == "simple" {
		alts = planAlternatives(inputs, core.Model)
	}
	advInputs := inputs
	advInputs.Mode = "advanced"
	simpInputs := inputs
	simpInputs.Mode = "simple"
	if simpInputs.BillingPlan == BillingFlex && core.Preset.APIMode != APIModeBatch {
		simpInputs.BillingPlan = BillingOnDemand
	}
	selectedPrice, _ := core.Node.Price(inputs.BillingPlan)
	_, offersFlex := core.Node.Price(BillingFlex)
	sortedAPIs := sortAPIsByMonthly(core.APIs)
	var availableAPIs []APIComparison
	for _, r := range sortedAPIs {
		if r.RequestIssue == "" {
			availableAPIs = append(availableAPIs, r)
		}
	}
	defaultQuantName, _, _ := strings.Cut(FindQuantization(core.Model.DefaultQuantization).Name, " · ")
	selectedQuantName, _, _ := strings.Cut(core.Quantization.Name, " · ")
	blocker := ""
	if core.Estimate.CompatibilityIssue != "" {
		blocker = "Unsupported configuration"
	} else if core.Estimate.ContextIssue != "" {
		blocker = "Exceeds model context"
	}
	return LLMSelfHostingView{
		Inputs:                 inputs,
		Models:                 FrontierModels,
		NodePools:              GKENodePools,
		Quantizations:          Quantizations,
		SelectedModel:          core.Model,
		SelectedNode:           core.Node,
		SelectedPrice:          selectedPrice,
		SelectedQuant:          core.Quantization,
		Estimate:               core.Estimate,
		Comparison:             core.Comparison,
		Validation:             core.Validation,
		SnapshotDate:           ModelSnapshot,
		Presets:                DemandPresets,
		APIs:                   core.APIs,
		SortedAPIs:             sortedAPIs,
		AvailableAPIs:          availableAPIs,
		CacheMinimumsText:      cacheMinimumsText(core.APIs),
		CacheRetentionsText:    cacheRetentionsText(core.APIs),
		SelectedNodeOffersFlex: offersFlex,
		DefaultQuantShortName:  defaultQuantName,
		SelectedQuantShortName: selectedQuantName,
		BreakEvenBlocker:       blocker,
		Precisions:             core.Precisions,
		Accelerators:           core.Accelerators,
		DemandLabel:            ComputeDemandLabel(inputs),
		SelectedPreset:         core.Preset,
		WindowIsAuto:           !hasWin || rawWin == "auto",
		BillingIsAuto:          !hasBill || rawBill == "" || rawBill == "auto",
		PlanAlternatives:       alts,
		FlexStartSourceURL:     FlexStartSourceURL,
		CustomRequests:         inputs.RequestsPerDay != core.Preset.RequestsPerDay,
		BudgetLowUSD:           lowBudget,
		BudgetHighUSD:          highBudget,
		CostPlot:               HostingCostPlot(inputs, core.Estimate, core.APIs),
		Sensitivity:            HostingSensitivity(inputs, core.Baselines),
		LatencyTitle:           core.LatencyTitle,
		LatencyDetail:          core.LatencyDetail,
		ModelSourceURL:         core.ModelSourceURL,
		GKESourceURL:           GKESourceURL,
		ClusterHourlyUSD:       ClusterHourlyUSD,
		MonthlyHours:           MonthlyHours,
		PriceSourceURL:         PriceSourceURL,
		TPUPriceSourceURL:      TPUPriceSourceURL,
		CurrentPilotConfig:     core.CurrentPilotConfig,
		ComparisonReady:        core.ComparisonReady,
		FormValues:             ScenarioParameters(advInputs),
		AdvancedURL:            HostingURL(advInputs),
		SimpleURL:              HostingURL(simpInputs),
	}
}

func sortAPIsByMonthly(apis []APIComparison) []APIComparison {
	out := slices.Clone(apis)
	slices.SortStableFunc(out, func(a, b APIComparison) int {
		return cmp.Compare(a.MonthlyUSD, b.MonthlyUSD)
	})
	return out
}

func cacheMinimumsText(apis []APIComparison) string {
	type grp struct {
		val   float64
		names []string
	}
	var groups []grp
	idx := make(map[float64]int)
	for _, r := range apis {
		v := r.Baseline.CacheMinimum
		if i, ok := idx[v]; ok {
			groups[i].names = append(groups[i].names, r.Baseline.Name)
		} else {
			idx[v] = len(groups)
			groups = append(groups, grp{val: v, names: []string{r.Baseline.Name}})
		}
	}
	slices.SortFunc(groups, func(a, b grp) int {
		return cmp.Compare(a.val, b.val)
	})
	parts := make([]string, len(groups))
	for i, g := range groups {
		parts[i] = FormatDecimal(g.val, 0) + " for " + strings.Join(g.names, ", ")
	}
	return strings.Join(parts, "; ")
}

func cacheRetentionsText(apis []APIComparison) string {
	type grp struct {
		val   string
		names []string
	}
	var groups []grp
	idx := make(map[string]int)
	for _, r := range apis {
		v := r.Baseline.CacheRetention
		if i, ok := idx[v]; ok {
			groups[i].names = append(groups[i].names, r.Baseline.Name)
		} else {
			idx[v] = len(groups)
			groups = append(groups, grp{val: v, names: []string{r.Baseline.Name}})
		}
	}
	slices.SortFunc(groups, func(a, b grp) int {
		return strings.Compare(a.val, b.val)
	})
	parts := make([]string, len(groups))
	for i, g := range groups {
		parts[i] = g.val + " for " + strings.Join(g.names, ", ")
	}
	return strings.Join(parts, "; ")
}
