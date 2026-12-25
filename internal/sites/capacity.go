package sites

import (
	"fmt"
	"math"
	"math/bits"
	"slices"
	"strings"
)

// MonthlyHours is the average hours per calendar month (8760 / 12).
const MonthlyHours = 730.0

// ServingCapacity returns monthly output token capacity and requests per active-day window.
func ServingCapacity(inputs HostingInputs) (monthlyTokens, windowRequests float64) {
	usableRate := inputs.TokensPerSecond * float64(inputs.Replicas) * inputs.TargetUtilization / 100
	runningHours := MonthlyHours * (inputs.DutyCyclePercent / 100)
	return usableRate * runningHours * 3600, usableRate * inputs.DemandWindowHours * 3600 / float64(inputs.OutputTokensRequest)
}

// ReplicasForDemand rounds up complete replicas to cover monthly and active-window demand.
func ReplicasForDemand(inputs HostingInputs) int {
	one := inputs
	one.Replicas = 1
	monthlyTokens, dailyRequests := ServingCapacity(one)
	rMonth := int(math.Ceil(inputs.RequestsPerDay * float64(inputs.ActiveDays) * float64(inputs.OutputTokensRequest) / monthlyTokens))
	rDay := int(math.Ceil(inputs.RequestsPerDay / dailyRequests))
	return max(1, rMonth, rDay)
}

// FindModel returns the catalog model for id, falling back to the first entry.
func FindModel(id string) FrontierModel {
	for _, m := range FrontierModels {
		if m.ID == id {
			return m
		}
	}
	return FrontierModels[0]
}

// FindNodePool returns the node pool for id, falling back to the first entry.
func FindNodePool(id string) GKENodePool {
	for _, n := range GKENodePools {
		if n.ID == id {
			return n
		}
	}
	return GKENodePools[0]
}

// FindQuantization returns the catalog precision for id or panics on an unvalidated bug.
func FindQuantization(id string) Quantization {
	for _, q := range Quantizations {
		if q.ID == id {
			return q
		}
	}
	panic(fmt.Sprintf("Unknown checkpoint precision %q; parse it with ParseInputs first", id))
}

// WeightMemoryGB returns the published tensor weight memory in GB.
func WeightMemoryGB(model FrontierModel, quant Quantization) float64 {
	if mem, ok := model.CheckpointMemory[quant.ID]; ok {
		return mem
	}
	return model.ParametersB * quant.BytesPerParam
}

// RequiredMemoryGB adds runtime memory reserve to WeightMemoryGB.
func RequiredMemoryGB(model FrontierModel, quant Quantization, overheadPct float64) float64 {
	return WeightMemoryGB(model, quant) * (1 + overheadPct/100)
}

// NodesForModel computes minimum nodes per replica including TPU torus slice rounding.
func NodesForModel(model FrontierModel, node GKENodePool, requiredMemory float64) int {
	minimum := 1
	if v, ok := model.NodeMinimums[node.ID]; ok {
		minimum = v
	}
	nodes := max(minimum, int(math.Ceil(requiredMemory/node.VRAMGB)))
	if nodes <= 1 {
		return nodes
	}
	switch node.SliceRule {
	case "pow2":
		return 1 << bits.Len(uint(nodes-1))
	case "pow2-or-16x":
		if nodes <= 16 {
			return 1 << bits.Len(uint(nodes-1))
		}
		return int(math.Ceil(float64(nodes)/16)) * 16
	default:
		return nodes
	}
}

func hardwarePrecisionIssue(model FrontierModel, node GKENodePool, quant Quantization) string {
	if !slices.Contains(model.SupportedQuantizations, quant.ID) {
		return fmt.Sprintf("%s has no verified %s checkpoint in this catalog", model.Name, quant.Name)
	}
	if len(model.RequiredNodeIDs) > 0 && !slices.Contains(model.RequiredNodeIDs, node.ID) {
		names := make([]string, len(model.RequiredNodeIDs))
		for i, id := range model.RequiredNodeIDs {
			names[i] = FindNodePool(id).Name
		}
		return fmt.Sprintf("%s requires one of the verified machines: %s", model.Name, strings.Join(names, "; "))
	}
	for _, qn := range model.QuantizationNodeIDs {
		if qn.Quantization == quant.ID && len(qn.NodeIDs) > 0 && !slices.Contains(qn.NodeIDs, node.ID) {
			prec, _, _ := strings.Cut(quant.Name, " · ")
			names := make([]string, len(qn.NodeIDs))
			for i, id := range qn.NodeIDs {
				names[i] = FindNodePool(id).Name
			}
			return fmt.Sprintf("The %s %s checkpoint is verified only on: %s", model.Name, prec, strings.Join(names, "; "))
		}
	}
	if len(node.AllowedQuantizations) > 0 && !slices.Contains(node.AllowedQuantizations, quant.ID) {
		return node.QuantizationRestriction
	}
	if msg, blocked := node.PrecisionIssues[quant.ID]; blocked {
		return msg
	}
	if quant.ID == "nvfp4" && !node.SupportsNVFP4 {
		return quant.Name + " requires Blackwell hardware in this conservative compatibility snapshot"
	}
	return ""
}

func topologyAndWorkloadIssue(inputs HostingInputs, model FrontierModel, node GKENodePool, quant Quantization, checkWorkload bool) string {
	if checkWorkload {
		if lim, ok := model.NodeContextLimits[node.ID]; ok && inputs.InputTokensRequest+inputs.OutputTokensRequest > lim {
			return fmt.Sprintf("The verified %s recipe on %s is limited to %s context tokens", model.Name, node.Name, FormatDecimal(float64(lim), 0))
		}
	}
	required := RequiredMemoryGB(model, quant, inputs.MemoryOverheadPct)
	nodes := NodesForModel(model, node, required)
	if nodes > 1 && !node.MultiHost {
		return fmt.Sprintf("%s does not fit on one %s; this catalog does not support sharding across those nodes", model.Name, node.Name)
	}
	if node.MaxPodNodes > 0 && nodes > node.MaxPodNodes {
		return model.Name + " " + node.MaxPodMessage
	}
	if inputs.BillingPlan == BillingFlex && inputs.APIMode != APIModeBatch {
		return "Flex-start queues bounded jobs and does not support this interactive serving comparison; select batch or reserved capacity"
	}
	return ""
}

// ConfigurationIssue reports the first compatibility, topology, or delivery blocker.
func ConfigurationIssue(inputs HostingInputs, checkWorkload bool) string {
	model := FindModel(inputs.ModelID)
	node := FindNodePool(inputs.NodePoolID)
	quant := FindQuantization(inputs.QuantizationID)
	if issue := hardwarePrecisionIssue(model, node, quant); issue != "" {
		return issue
	}
	return topologyAndWorkloadIssue(inputs, model, node, quant, checkWorkload)
}

// AutomaticNode picks the lowest-cost compatible node pool under plan.
func AutomaticNode(inputs HostingInputs, plan BillingPlan, pools []GKENodePool) (GKENodePool, error) {
	if pools == nil {
		pools = GKENodePools
	}
	quant := FindQuantization(inputs.QuantizationID)
	model := FindModel(inputs.ModelID)
	required := RequiredMemoryGB(model, quant, inputs.MemoryOverheadPct)
	var candidates []GKENodePool
	for _, node := range pools {
		if _, ok := node.Price(plan); !ok {
			continue
		}
		cand := inputs
		cand.NodePoolID = node.ID
		cand.BillingPlan = plan
		if ConfigurationIssue(cand, false) == "" {
			candidates = append(candidates, node)
		}
	}
	if len(candidates) == 0 {
		return GKENodePool{}, fmt.Errorf("no compatible hardware for %s under %s", model.Name, plan)
	}
	var workloadCands []GKENodePool
	for _, node := range candidates {
		cand := inputs
		cand.NodePoolID = node.ID
		cand.BillingPlan = plan
		if ConfigurationIssue(cand, true) == "" {
			workloadCands = append(workloadCands, node)
		}
	}
	chosen := candidates
	if len(workloadCands) > 0 {
		chosen = workloadCands
	}
	best := chosen[0]
	for _, node := range chosen[1:] {
		if compareAutoNodes(model, required, plan, node, best) < 0 {
			best = node
		}
	}
	return best, nil
}

func compareAutoNodes(model FrontierModel, required float64, plan BillingPlan, a, b GKENodePool) int {
	an := NodesForModel(model, a, required)
	bn := NodesForModel(model, b, required)
	aMulti := an > 1
	bMulti := bn > 1
	if aMulti != bMulti {
		if !aMulti {
			return -1
		}
		return 1
	}
	ap, _ := a.Price(plan)
	bp, _ := b.Price(plan)
	ac := float64(an) * ap.HourlyUSD
	bc := float64(bn) * bp.HourlyUSD
	if ac < bc {
		return -1
	}
	if ac > bc {
		return 1
	}
	return an - bn
}

// AutomaticSetup picks the lowest-cost machine and checkpoint for plan.
func AutomaticSetup(inputs HostingInputs, plan BillingPlan, keepCheckpoint bool, pools []GKENodePool) (HostingInputs, GKENodePool, error) {
	model := FindModel(inputs.ModelID)
	seen := make(map[string]struct{})
	var quants []string
	add := func(q string) {
		if _, ok := seen[q]; !ok {
			seen[q] = struct{}{}
			quants = append(quants, q)
		}
	}
	add(inputs.QuantizationID)
	if !keepCheckpoint {
		add(model.DefaultQuantization)
		for _, q := range model.SupportedQuantizations {
			add(q)
		}
	}
	var hasCompatible bool
	var compatInputs HostingInputs
	var compatNode GKENodePool
	var firstErr error
	for _, q := range quants {
		cand := inputs
		cand.QuantizationID = q
		node, err := AutomaticNode(cand, plan, pools)
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		check := cand
		check.NodePoolID = node.ID
		check.BillingPlan = plan
		if ConfigurationIssue(check, true) == "" {
			return cand, node, nil
		}
		if !hasCompatible {
			hasCompatible = true
			compatInputs = cand
			compatNode = node
		}
	}
	if hasCompatible {
		return compatInputs, compatNode, nil
	}
	if firstErr != nil {
		return HostingInputs{}, GKENodePool{}, firstErr
	}
	return HostingInputs{}, GKENodePool{}, fmt.Errorf("no compatible hardware for %s under %s", model.Name, plan)
}

// WorkloadPlans returns the no-commitment plans eligible for preset.
func WorkloadPlans(preset DemandPreset) []BillingPlan {
	if preset.APIMode == APIModeBatch {
		return []BillingPlan{BillingFlex, BillingOnDemand}
	}
	return []BillingPlan{BillingOnDemand}
}

// WorkloadSetup picks the lowest-cost no-commitment plan, checkpoint, and machine for preset.
func WorkloadSetup(inputs HostingInputs, preset DemandPreset) (BillingPlan, HostingInputs, GKENodePool, error) {
	model := FindModel(inputs.ModelID)
	type rank struct {
		issue bool
		multi bool
		cost  float64
	}
	var hasBest bool
	var bestRank rank
	var bestPlan BillingPlan
	var bestInputs HostingInputs
	var bestNode GKENodePool
	var firstErr error
	for _, plan := range WorkloadPlans(preset) {
		cand, node, err := AutomaticSetup(inputs, plan, false, nil)
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		req := RequiredMemoryGB(model, FindQuantization(cand.QuantizationID), cand.MemoryOverheadPct)
		nodes := NodesForModel(model, node, req)
		check := cand
		check.NodePoolID = node.ID
		check.BillingPlan = plan
		price, _ := node.Price(plan)
		r := rank{
			issue: ConfigurationIssue(check, true) != "",
			multi: nodes > 1,
			cost:  float64(nodes) * price.HourlyUSD,
		}
		better := !hasBest ||
			(!r.issue && bestRank.issue) ||
			(r.issue == bestRank.issue && !r.multi && bestRank.multi) ||
			(r.issue == bestRank.issue && r.multi == bestRank.multi && r.cost < bestRank.cost)
		if better {
			hasBest = true
			bestRank = r
			bestPlan = plan
			bestInputs = cand
			bestNode = node
		}
	}
	if !hasBest {
		if firstErr != nil {
			return "", HostingInputs{}, GKENodePool{}, firstErr
		}
		return "", HostingInputs{}, GKENodePool{}, fmt.Errorf("no compatible hardware for %s", model.Name)
	}
	return bestPlan, bestInputs, bestNode, nil
}
