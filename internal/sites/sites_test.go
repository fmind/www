package sites

import (
	"encoding/json/v2"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
)

func TestCompareHostingDefaultsAndValidation(t *testing.T) {
	t.Parallel()
	res, err := CompareHosting(map[string]string{})
	if err != nil {
		t.Fatalf("CompareHosting({}): %v", err)
	}
	if res.ScenarioURL == "" || !strings.HasPrefix(res.ScenarioURL, "https://www.fmind.dev/sites/llm-self-hosting/") {
		t.Fatalf("unexpected scenario_url: %q", res.ScenarioURL)
	}
	if len(res.Models) == 0 || len(res.NodePools) == 0 || len(res.APIs) == 0 || len(res.Presets) == 0 {
		t.Fatalf("empty catalogs: models=%d nodes=%d apis=%d presets=%d", len(res.Models), len(res.NodePools), len(res.APIs), len(res.Presets))
	}

	if _, err := CompareHosting(map[string]string{"bogus": "1"}); err == nil {
		t.Fatal("expected unknown parameter error")
	}
	if _, err := CompareHosting(map[string]string{"model": " "}); err == nil {
		t.Fatal("expected whitespace-only value error")
	}
	if _, err := CompareHosting(map[string]string{"preset": "document-pipeline", "requests": "500"}); err == nil {
		t.Fatal("expected advanced preset+demand conflict error")
	}

	autoAdv, errs := ParseInputs(Query{"replicas": {"2"}})
	if autoAdv.Mode != "advanced" || len(errs) != 0 {
		t.Fatalf("expected auto-advanced inference for replicas=2, got mode=%q errs=%v", autoAdv.Mode, errs)
	}
	simpleReject, simpleErrs := ParseInputs(Query{"mode": {"simple"}, "replicas": {"2"}})
	if simpleReject.Mode != "simple" || !strings.Contains(strings.Join(simpleErrs, " "), "Advanced parameters require advanced mode") {
		t.Fatalf("expected simple mode rejection warning for replicas=2, got mode=%q errs=%v", simpleReject.Mode, simpleErrs)
	}

	batch, err := CompareHosting(map[string]string{"preset": "document-pipeline", "mode": "simple", "requests": "2000"})
	if err != nil {
		t.Fatalf("simple batch preset failed: %v", err)
	}
	if batch.Inputs.Mode != "simple" || batch.Estimate.TotalMonthlyUSD <= 0 {
		t.Fatalf("unexpected batch result: mode=%q total=%f", batch.Inputs.Mode, batch.Estimate.TotalMonthlyUSD)
	}
}

func TestBuildLLMSelfHostingView(t *testing.T) {
	t.Parallel()
	view := BuildLLMSelfHostingView(Query{"mode": {"simple"}, "preset": {"document-pipeline"}}, time.Date(2026, 12, 22, 0, 0, 0, 0, time.UTC))
	if view.SelectedModel.ID == "" || view.SelectedNode.ID == "" || len(view.APIs) == 0 {
		t.Fatalf("incomplete view: model=%q node=%q apis=%d", view.SelectedModel.ID, view.SelectedNode.ID, len(view.APIs))
	}
}

func TestCompareMCPContextCost(t *testing.T) {
	t.Parallel()
	all, err := CompareContext(nil, 1000)
	if err != nil {
		t.Fatalf("CompareContext(nil, 1000): %v", err)
	}
	if len(all.Servers) != len(MCPServerIDs) || all.TokensPerRequest <= 0 || all.TokensPerMonth != all.TokensPerRequest*1000*MCPDaysPerMonth {
		t.Fatalf("unexpected all-servers result: %+v", all)
	}

	subset, err := CompareContext([]string{"github", "playwright"}, 500)
	if err != nil {
		t.Fatalf("CompareContext subset: %v", err)
	}
	gotIDs := make([]string, len(subset.Servers))
	for i, srv := range subset.Servers {
		gotIDs[i] = srv.ID
	}
	if diff := cmp.Diff([]string{"github", "playwright"}, gotIDs); diff != "" {
		t.Fatalf("subset servers mismatch (-want +got):\n%s", diff)
	}

	if _, err := CompareContext([]string{"github", "github"}, 100); err == nil {
		t.Fatal("expected duplicate server error")
	}
	if _, err := CompareContext([]string{"unknown"}, 100); err == nil {
		t.Fatal("expected unknown server error")
	}
	if _, err := CompareContext(nil, 0); err == nil {
		t.Fatal("expected requests_per_day=0 error")
	}
	if _, err := CompareContext(nil, MCPMaxRequests+1); err == nil {
		t.Fatal("expected requests_per_day overflow error")
	}
}

func TestAdvancedPilotLegacyAndValidationPaths(t *testing.T) {
	t.Parallel()

	// Legacy model & node query normalization.
	norm := normalizeLegacyQuery(Query{"model": {"kimi-k3"}, "node": {"a4-flex"}})
	if norm["model"][0] != "kimi-k3-1-pro" || norm["node"][0] != "a4" || norm["billing"][0] != "flex" {
		t.Fatalf("unexpected legacy normalization: %v", norm)
	}
	// Unchanged query returns without cloning modifications.
	plain := Query{"model": {"llama-4-scout"}}
	if got := normalizeLegacyQuery(plain); got["model"][0] != "llama-4-scout" {
		t.Fatalf("unexpected non-legacy normalization: %v", got)
	}

	// Advanced mode with full fields + bad measurements cleared.
	advQuery := Query{
		"mode":                 {"advanced"},
		"model":                {FrontierModels[0].ID},
		"node":                 {"auto"},
		"quant":                {"auto"},
		"billing":              {"on-demand"},
		"window":               {"12"},
		"replicas":             {"2"},
		"duty":                 {"50"},
		"overhead":             {"20"},
		"throughput":           {"45.5"},
		"utilization":          {"70"},
		"tokens":               {"512"},
		"input-tokens":         {"2048"},
		"requests":             {"5000"},
		"days":                 {"22"},
		"api-mode":             {"cached"},
		"cache-requests":       {"10"},
		"cache-prefix":         {"1024"},
		"concurrency":          {"8"},
		"measured-concurrency": {"8"},
		"target-first":         {"2"},
		"target-complete":      {"10"},
		"measured-first":       {"9"},
		"measured-complete":    {"5"},
	}
	parsed, errs := ParseInputs(advQuery)
	if parsed.Mode != "advanced" || parsed.Replicas != 2 || parsed.MeasuredFirstToken != 0 || parsed.MeasuredCompletion != 0 {
		t.Fatalf("unexpected advanced parsed inputs: mode=%q rep=%d mft=%v mc=%v", parsed.Mode, parsed.Replicas, parsed.MeasuredFirstToken, parsed.MeasuredCompletion)
	}
	if len(errs) == 0 || !strings.Contains(strings.Join(errs, " "), "first-token") {
		t.Fatalf("expected measured latency clearing error, got %v", errs)
	}

	// Legacy platform parameter notice, invalid preset, invalid int/float/choice.
	_, badErrs := ParseInputs(Query{
		"mode":     {"advanced"},
		"platform": {"1"},
		"preset":   {"no-such-preset"},
		"replicas": {"abc"},
		"duty":     {"999"},
		"quant":    {"bogus-quant"},
		"billing":  {"bogus-billing"},
	})
	if len(badErrs) < 5 {
		t.Fatalf("expected >=5 validation messages, got %v", badErrs)
	}

	// Pilot binding: matching, confirm without saved, mismatched saved.
	base := DefaultHostingInputs
	base.Mode = "advanced"
	base.MeasuredConcurrency = 4
	base.MeasuredFirstToken = 0.5
	base.MeasuredCompletion = 2.0
	pid := PilotConfigurationID(base)

	var v []string
	bound := bindPilotMeasurements(Query{"pilot": {pid}}, base, &v)
	if bound.PilotConfig != pid || len(v) != 0 {
		t.Fatalf("expected matching pilot bound: cfg=%q v=%v", bound.PilotConfig, v)
	}
	v = nil
	unconfirmed := bindPilotMeasurements(Query{"confirm-pilot": {"wrong-id"}}, base, &v)
	if unconfirmed.PilotConfig != "" || len(v) != 1 {
		t.Fatalf("expected confirm mismatch warning: cfg=%q v=%v", unconfirmed.PilotConfig, v)
	}
	v = nil
	cleared := bindPilotMeasurements(Query{"pilot": {"stale-id"}}, base, &v)
	if cleared.MeasuredFirstToken != 0 || len(v) != 1 {
		t.Fatalf("expected stale pilot cleared: mft=%v v=%v", cleared.MeasuredFirstToken, v)
	}

	// MCP validation errors: legacy model, legacy node, missing pilot measurements, mismatched pilot.
	if _, err := CompareHosting(map[string]string{"model": "kimi-k3"}); err == nil {
		t.Fatal("expected legacy model rejection in MCP")
	}
	if _, err := CompareHosting(map[string]string{"node": "a4-flex"}); err == nil {
		t.Fatal("expected legacy node rejection in MCP")
	}
	if _, err := CompareHosting(map[string]string{"pilot": "v1-abc"}); err == nil {
		t.Fatal("expected pilot without measurements rejection")
	}
	if _, err := CompareHosting(map[string]string{
		"mode":                 "advanced",
		"measured-concurrency": "4",
		"measured-first":       "0.5",
		"measured-complete":    "2",
		"pilot":                "v1-mismatch",
	}); err == nil {
		t.Fatal("expected mismatched pilot rejection")
	}
	// Unknown billing plan must not echo raw value in error message.
	_, err := CompareHosting(map[string]string{"billing": "secret-invalid-plan"})
	if err == nil || strings.Contains(err.Error(), "secret-invalid-plan") {
		t.Fatalf("unexpected billing error (must reject without echoing): %v", err)
	}
	// ScenarioParameters in advanced mode.
	params := ScenarioParameters(base)
	if params["mode"] != "advanced" || params["replicas"] == "" {
		t.Fatalf("unexpected advanced ScenarioParameters: %v", params)
	}
	// MatchDemandPreset fallback for custom demand.
	custom := base
	custom.ActiveDays = 17
	if MatchDemandPreset(custom).ID != DefaultPreset.ID {
		t.Fatalf("expected DefaultPreset fallback for custom days")
	}
	// formatBound with decimals and thousands.
	if got := formatBound(1000.5); got != "1,000.5" {
		t.Fatalf("formatBound(1000.5) = %q, want 1,000.5", got)
	}
	if got := addThousands("-12"); got != "-12" {
		t.Fatalf("addThousands(-12) = %q, want -12", got)
	}
	if got := fieldLabel("unmapped"); got != "unmapped" {
		t.Fatalf("fieldLabel(unmapped) = %q, want unmapped", got)
	}
}

func TestEconomicsComparisonsCapacityAndAPIs(t *testing.T) {
	t.Parallel()

	// FindModel / FindNodePool / FindQuantization fallback + WeightMemoryGB fallback.
	if FindModel("missing").ID != FrontierModels[0].ID {
		t.Fatal("FindModel fallback failed")
	}
	if FindNodePool("missing").ID != GKENodePools[0].ID {
		t.Fatal("FindNodePool fallback failed")
	}
	synth := FrontierModel{ParametersB: 10}
	if got := WeightMemoryGB(synth, Quantization{ID: "fp16", BytesPerParam: 2}); got != 20 {
		t.Fatalf("WeightMemoryGB fallback = %v, want 20", got)
	}

	// EvalHostingVerdict branches.
	cheaper := 10.0
	pricier := 9999.0
	if v := EvalHostingVerdict(HostingEstimate{CompatibilityIssue: "no"}, &cheaper); v != VerdictUnsupported {
		t.Errorf("got %q, want unsupported", v)
	}
	if v := EvalHostingVerdict(HostingEstimate{ContextIssue: "no"}, &cheaper); v != VerdictContext {
		t.Errorf("got %q, want context", v)
	}
	if v := EvalHostingVerdict(HostingEstimate{TopologyConfirmed: false}, &cheaper); v != VerdictTopology {
		t.Errorf("got %q, want topology", v)
	}
	if v := EvalHostingVerdict(HostingEstimate{TopologyConfirmed: true, DemandFits: false, DailyDemandFits: true}, &cheaper); v != VerdictCapacity {
		t.Errorf("got %q, want capacity", v)
	}
	if v := EvalHostingVerdict(HostingEstimate{TopologyConfirmed: true, DemandFits: true, DailyDemandFits: true}, nil); v != VerdictNoAPI {
		t.Errorf("got %q, want no-api", v)
	}
	if v := EvalHostingVerdict(HostingEstimate{TopologyConfirmed: true, DemandFits: true, DailyDemandFits: true, TotalMonthlyUSD: 100}, &cheaper); v != VerdictAPICheaper {
		t.Errorf("got %q, want api-cheaper", v)
	}
	if v := EvalHostingVerdict(HostingEstimate{TopologyConfirmed: true, DemandFits: true, DailyDemandFits: true, TotalMonthlyUSD: 100}, &pricier); v != VerdictFleetCase {
		t.Errorf("got %q, want fleet-case", v)
	}

	// APIRequestIssue: input, output, context.
	b := APIBaseline{InputTokenLimit: 100, OutputTokenLimit: 50, ContextTokenLimit: 120}
	if issue := APIRequestIssue(HostingInputs{InputTokensRequest: 101}, b); !strings.Contains(issue, "Input exceeds") {
		t.Errorf("unexpected input issue: %q", issue)
	}
	if issue := APIRequestIssue(HostingInputs{InputTokensRequest: 10, OutputTokensRequest: 51}, b); !strings.Contains(issue, "Output exceeds") {
		t.Errorf("unexpected output issue: %q", issue)
	}
	if issue := APIRequestIssue(HostingInputs{InputTokensRequest: 90, OutputTokensRequest: 40}, b); !strings.Contains(issue, "context limit") {
		t.Errorf("unexpected context issue: %q", issue)
	}

	// APIMonthlyCost & APIModeNote for standard, batch, implicit cache, explicit storage cache, and too-small prefix.
	stdIn := HostingInputs{APIMode: APIModeStandard, InputTokensRequest: 1000, OutputTokensRequest: 200}
	baseAPI := APIBaseline{
		InputPerMillion: 2, OutputPerMillion: 10, BatchMultiplier: 0.5,
		CacheMinimum: 100, CacheReadPerMillion: 0.2, CacheWritePerMillion: 2.5, CacheRetention: "5m",
	}
	if cost, oh := APIMonthlyCost(stdIn, baseAPI, 1000); cost <= 0 || oh != 0 {
		t.Errorf("standard APIMonthlyCost = (%v, %v)", cost, oh)
	}
	if !strings.Contains(APIModeNote(stdIn, baseAPI), "Standard uncached") {
		t.Error("unexpected standard APIModeNote")
	}

	batchIn := stdIn
	batchIn.APIMode = APIModeBatch
	if cost, _ := APIMonthlyCost(batchIn, baseAPI, 1000); cost <= 0 {
		t.Errorf("batch APIMonthlyCost = %v", cost)
	}
	if !strings.Contains(APIModeNote(batchIn, baseAPI), "50% off") {
		t.Error("unexpected batch APIModeNote")
	}
	noDiscAPI := baseAPI
	noDiscAPI.BatchMultiplier = 1.0
	if !strings.Contains(APIModeNote(batchIn, noDiscAPI), "no batch discount") {
		t.Error("unexpected no-discount batch APIModeNote")
	}

	cachedIn := stdIn
	cachedIn.APIMode = APIModeCached
	cachedIn.CachePrefixTokens = 500
	cachedIn.CacheRequests = 5
	if cost, oh := APIMonthlyCost(cachedIn, baseAPI, 1000); cost <= 0 || oh <= 0 {
		t.Errorf("cached APIMonthlyCost = (%v, %v)", cost, oh)
	}
	if !strings.Contains(APIModeNote(cachedIn, baseAPI), "prefix tokens on the first call") {
		t.Error("unexpected explicit write APIModeNote")
	}
	impAPI := baseAPI
	impAPI.CacheWritePerMillion = impAPI.InputPerMillion
	if !strings.Contains(APIModeNote(cachedIn, impAPI), "Implicit cache") {
		t.Error("unexpected implicit APIModeNote")
	}
	storAPI := baseAPI
	storAPI.CacheStoragePerMillionHour = 1.0
	if cost, oh := APIMonthlyCost(cachedIn, storAPI, 1000); cost <= 0 || oh <= 0 {
		t.Errorf("storage cached APIMonthlyCost = (%v, %v)", cost, oh)
	}
	if !strings.Contains(APIModeNote(cachedIn, storAPI), "Explicit cache") {
		t.Error("unexpected storage APIModeNote")
	}
	tooSmall := cachedIn
	tooSmall.CachePrefixTokens = 10
	if !strings.Contains(APIModeNote(tooSmall, baseAPI), "Standard rates applied") {
		t.Error("unexpected below-minimum cache APIModeNote")
	}

	// CurrentAPIBaselines applies post-validity and long-prompt rates.
	longRows := CurrentAPIBaselines(time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC), 500_000)
	if len(longRows) != len(APIBaselines) {
		t.Fatalf("CurrentAPIBaselines len = %d", len(longRows))
	}

	// HostingDecisionLabel, ComputeDemandLabel, HostingLatency.
	if got := HostingDecisionLabel(FrontierModel{}, GKENodePool{}, HostingEstimate{CompatibilityIssue: "x"}); got != "Unsupported configuration" {
		t.Errorf("got %q", got)
	}
	if got := HostingDecisionLabel(FrontierModel{}, GKENodePool{}, HostingEstimate{NodesPerReplica: 2}); got != "Validate multi-node serving" {
		t.Errorf("got %q", got)
	}
	if got := HostingDecisionLabel(FrontierModel{LicenseClass: "Custom"}, GKENodePool{}, HostingEstimate{NodesPerReplica: 1}); got != "Review commercial terms" {
		t.Errorf("got %q", got)
	}
	if got := HostingDecisionLabel(FrontierModel{LicenseClass: "Permissive"}, GKENodePool{VRAMGB: 1000}, HostingEstimate{NodesPerReplica: 1, RequiredMemoryGB: 100}); got != "Right-size the node pool" {
		t.Errorf("got %q", got)
	}
	if got := HostingDecisionLabel(FrontierModel{LicenseClass: "Permissive"}, GKENodePool{VRAMGB: 100}, HostingEstimate{NodesPerReplica: 1, RequiredMemoryGB: 80}); got != "Pilot on this topology" {
		t.Errorf("got %q", got)
	}

	customDemand := stdIn
	customDemand.Mode = "advanced"
	customDemand.ActiveDays = 19
	if got := ComputeDemandLabel(customDemand); got != "Custom demand" {
		t.Errorf("got %q, want Custom demand", got)
	}
	simpleCustom := DefaultHostingInputs
	simpleCustom.Mode = "simple"
	simpleCustom.RequestsPerDay = DefaultPreset.RequestsPerDay + 123
	if got := ComputeDemandLabel(simpleCustom); !strings.Contains(got, "custom volume") {
		t.Errorf("got %q, want custom volume", got)
	}

	// HostingLatency states.
	latBase := HostingInputs{Concurrency: 4, MeasuredConcurrency: 4, MeasuredFirstToken: 0.5, MeasuredCompletion: 2.0, TargetFirstToken: 1.0, TargetCompletion: 5.0}
	if title, _ := HostingLatency(latBase); !strings.Contains(title, "Confirm which configuration") {
		t.Errorf("unexpected unbound latency title: %q", title)
	}
	latBound := latBase
	latBound.PilotConfig = PilotConfigurationID(latBound)
	if title, _ := HostingLatency(latBound); !strings.Contains(title, "meets your latency targets") {
		t.Errorf("unexpected passing latency title: %q", title)
	}
	latSlow := latBound
	latSlow.MeasuredCompletion = 99
	if title, _ := HostingLatency(latSlow); !strings.Contains(title, "misses a latency target") {
		t.Errorf("unexpected failing latency title: %q", title)
	}

	// Flex-start on interactive mode rejected by topologyAndWorkloadIssue.
	flexIn := DefaultHostingInputs
	flexIn.BillingPlan = BillingFlex
	flexIn.APIMode = APIModeStandard
	if msg := topologyAndWorkloadIssue(flexIn, FrontierModels[0], FindNodePool("a4"), FindQuantization("fp16"), false); !strings.Contains(msg, "Flex-start") {
		t.Errorf("expected Flex-start issue, got %q", msg)
	}

	// Sparse ticks edge cases in charts.
	if ticks := sparseTicks([]float64{0, 25, 50, 75, 100, 125}); len(ticks) != 5 {
		t.Errorf("expected 5 sparseTicks, got %d", len(ticks))
	}

	// Unmatched accelerator reason with incompatible billing plan.
	noMatch := DefaultHostingInputs
	noMatch.BillingPlan = BillingFlex
	if reason := unmatchedAcceleratorReason(noMatch, FrontierModels[0], "Cloud TPU", BillingFlex, GKENodePools); reason == "" {
		t.Error("expected non-empty unmatchedAcceleratorReason")
	}
}

func TestSimpleModeIgnoresQuantAndBreakEvenFloat64Precision(t *testing.T) {
	t.Parallel()
	parsed, errs := ParseInputs(Query{
		"mode":    {"simple"},
		"model":   {"mistral-large-4"},
		"billing": {"on-demand"},
		"quant":   {"fp8"},
	})
	if parsed.QuantizationID != "fp8" || parsed.NodePoolID != "a3-ultra" || ConfigurationIssue(parsed, true) != "" {
		t.Fatalf("simple mode should fall back to fp8 on a3-ultra ignoring quant query: quant=%q node=%q issue=%q errs=%v",
			parsed.QuantizationID, parsed.NodePoolID, ConfigurationIssue(parsed, true), errs)
	}
	if !strings.Contains(strings.Join(errs, " "), "Advanced parameters require advanced mode") {
		t.Fatalf("expected warning for advanced parameter in simple mode, got %v", errs)
	}

	extreme, errs := ParseInputs(Query{
		"mode":         {"advanced"},
		"model":        {"qwen4-35b-a3b"},
		"node":         {"a3-high"},
		"billing":      {"on-demand"},
		"replicas":     {"100000"},
		"throughput":   {"50000"},
		"utilization":  {"95"},
		"input-tokens": {"1"},
		"tokens":       {"1"},
		"api-mode":     {"batch"},
		"days":         {"31"},
		"window":       {"24"},
	})
	if len(errs) != 0 {
		t.Fatalf("unexpected validation errors on extreme bounded inputs: %v", errs)
	}
	est := EstimateHosting(FindModel(extreme.ModelID), FindNodePool(extreme.NodePoolID), FindQuantization(extreme.QuantizationID), extreme)
	rows := CompareAPIs(extreme, est, CurrentAPIBaselines(time.Date(2026, 12, 22, 0, 0, 0, 0, time.UTC), extreme.InputTokensRequest))
	foundHaiku := false
	for _, r := range rows {
		if r.Baseline.Name != "Claude Haiku 5.5" {
			continue
		}
		foundHaiku = true
		if r.BreakEvenRequests <= 2e16 || r.BreakEvenFits {
			t.Fatalf("expected Claude Haiku 5.5 break-even > 2e16 and BreakEvenFits=false, got be=%g fits=%t", r.BreakEvenRequests, r.BreakEvenFits)
		}
	}
	if !foundHaiku {
		t.Fatal("Claude Haiku 5.5 missing from CompareAPIs")
	}

	cached, errs := ParseInputs(Query{
		"mode":           {"advanced"},
		"model":          {"qwen4-35b-a3b"},
		"node":           {"g4-standard-48"},
		"billing":        {"on-demand"},
		"api-mode":       {"cached"},
		"cache-prefix":   {"1024"},
		"cache-requests": {"10"},
	})
	if len(errs) != 0 {
		t.Fatalf("unexpected validation errors on cached inputs: %v", errs)
	}
	cachedEst := EstimateHosting(FindModel(cached.ModelID), FindNodePool(cached.NodePoolID), FindQuantization(cached.QuantizationID), cached)
	cachedRows := CompareAPIs(cached, cachedEst, CurrentAPIBaselines(time.Date(2026, 12, 22, 0, 0, 0, 0, time.UTC), cached.InputTokensRequest))
	for _, r := range cachedRows {
		costAt, _ := APIMonthlyCost(cached, r.Baseline, r.BreakEvenRequests)
		if costAt < cachedEst.TotalMonthlyUSD {
			t.Errorf("%s cached cost at break-even %g (%f) < fleet (%f)", r.Baseline.Name, r.BreakEvenRequests, costAt, cachedEst.TotalMonthlyUSD)
		}
		if r.BreakEvenRequests > 1 {
			costBelow, _ := APIMonthlyCost(cached, r.Baseline, r.BreakEvenRequests-1)
			if costBelow >= cachedEst.TotalMonthlyUSD {
				t.Errorf("%s cached cost at break-even-1 %g (%f) >= fleet (%f)", r.Baseline.Name, r.BreakEvenRequests-1, costBelow, cachedEst.TotalMonthlyUSD)
			}
		}
	}
}

func TestQuantizationNodesJSONTags(t *testing.T) {
	t.Parallel()
	model := FrontierModel{
		ID: "test-model",
		QuantizationNodeIDs: []QuantizationNodes{
			{Quantization: "fp8", NodeIDs: []string{"a3-ultra"}},
		},
	}
	raw, err := json.Marshal(model)
	if err != nil {
		t.Fatalf("marshal FrontierModel: %v", err)
	}
	out := string(raw)
	if !strings.Contains(out, `"quantization":"fp8"`) || !strings.Contains(out, `"node_ids":["a3-ultra"]`) {
		t.Fatalf("expected snake_case quantization_node_ids keys, got %s", out)
	}
	if strings.Contains(out, `"Quantization"`) || strings.Contains(out, `"NodeIDs"`) {
		t.Fatalf("unexpected PascalCase quantization_node_ids keys in %s", out)
	}
}

func TestAPIRolloverOrdering(t *testing.T) {
	t.Parallel()
	pre := []string{
		"Claude Haiku 5.5",
		"GPT-6 Luna",
		"Gemini 3.5 Flash-Lite",
		"Gemini 3.8 Flash",
		"Amazon Ergo 1.0",
		"GPT-6.1 Terra",
		"Gemini 4 Hydrogen",
		"Claude Sonnet 5.5",
		"GPT-6.2 Sol",
		"Gemini 4 Neon",
		"Gemini 4 Carbon",
		"Claude Opus 5.5",
		"Claude Fable 5.2",
		"GPT-6.2 Astra",
	}
	post := []string{
		"Claude Haiku 5.5",
		"GPT-6 Luna",
		"Gemini 3.5 Flash-Lite",
		"Amazon Ergo 1.0",
		"GPT-6.1 Terra",
		"Gemini 3.8 Flash",
		"Gemini 4 Hydrogen",
		"Claude Sonnet 5.5",
		"GPT-6.2 Sol",
		"Gemini 4 Neon",
		"Gemini 4 Carbon",
		"Claude Opus 5.5",
		"Claude Fable 5.2",
		"GPT-6.2 Astra",
	}
	for _, tc := range []struct {
		name string
		now  time.Time
		want []string
	}{
		{"2026-12-31", time.Date(2026, 12, 31, 23, 59, 0, 0, time.UTC), pre},
		{"2027-01-01", time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC), post},
	} {
		hosting := BuildLLMSelfHostingView(Query{"mode": {"simple"}, "preset": {"department"}}, tc.now)
		gotHosting := make([]string, len(hosting.SortedAPIs))
		for i, row := range hosting.SortedAPIs {
			gotHosting[i] = row.Baseline.Name
		}
		if diff := cmp.Diff(tc.want, gotHosting); diff != "" {
			t.Errorf("%s BuildLLMSelfHostingView API order mismatch (-want +got):\n%s", tc.name, diff)
		}
		ctxView := BuildContextView(MCPServerIDs, MCPDefaultRequests, nil, tc.now)
		gotCtx := make([]string, len(ctxView.Models))
		for i, row := range ctxView.Models {
			gotCtx[i] = row.Name
		}
		if diff := cmp.Diff(tc.want, gotCtx); diff != "" {
			t.Errorf("%s BuildContextView API order mismatch (-want +got):\n%s", tc.name, diff)
		}
	}
}

func TestCatalogInvariantsAndTupleWireShape(t *testing.T) {
	t.Parallel()
	nodeIDs := map[string]bool{}
	for _, n := range GKENodePools {
		if n.ID == "" || nodeIDs[n.ID] {
			t.Fatalf("duplicate or empty node pool ID: %q", n.ID)
		}
		nodeIDs[n.ID] = true
		if n.Chip() != "GPU" && n.Chip() != "TPU" {
			t.Errorf("node %s unexpected chip family %q", n.ID, n.Chip())
		}
		if n.SliceRule != "" && n.SliceRule != "pow2" && n.SliceRule != "pow2-or-16x" {
			t.Errorf("node %s unexpected slice rule %q", n.ID, n.SliceRule)
		}
	}
	quantIDs := map[string]bool{}
	for _, q := range Quantizations {
		if q.ID == "" || quantIDs[q.ID] {
			t.Fatalf("duplicate or empty quantization ID: %q", q.ID)
		}
		quantIDs[q.ID] = true
	}
	for _, n := range GKENodePools {
		for _, qid := range n.AllowedQuantizations {
			if !quantIDs[qid] {
				t.Errorf("node %s references unknown allowed quantization %q", n.ID, qid)
			}
		}
		for qid := range n.PrecisionIssues {
			if !quantIDs[qid] {
				t.Errorf("node %s precision issue references unknown quantization %q", n.ID, qid)
			}
		}
	}
	for _, m := range FrontierModels {
		if !quantIDs[m.DefaultQuantization] {
			t.Errorf("model %s unknown default quantization %q", m.ID, m.DefaultQuantization)
		}
		for _, qid := range m.SupportedQuantizations {
			if !quantIDs[qid] {
				t.Errorf("model %s unknown supported quantization %q", m.ID, qid)
			}
		}
		for _, nid := range m.RequiredNodeIDs {
			if !nodeIDs[nid] {
				t.Errorf("model %s unknown required node %q", m.ID, nid)
			}
		}
		for _, qn := range m.QuantizationNodeIDs {
			if !quantIDs[qn.Quantization] {
				t.Errorf("model %s quantization_node_ids unknown quant %q", m.ID, qn.Quantization)
			}
			for _, nid := range qn.NodeIDs {
				if !nodeIDs[nid] {
					t.Errorf("model %s quantization_node_ids unknown node %q", m.ID, nid)
				}
			}
		}
		for qid, mem := range m.CheckpointMemory {
			if !quantIDs[qid] || mem <= 0 {
				t.Errorf("model %s invalid checkpoint memory entry %q: %v", m.ID, qid, mem)
			}
		}
		for nid, lim := range m.NodeContextLimits {
			if !nodeIDs[nid] || lim <= 0 {
				t.Errorf("model %s invalid node context limit %q: %d", m.ID, nid, lim)
			}
		}
		for nid, minN := range m.NodeMinimums {
			if !nodeIDs[nid] || minN < 1 {
				t.Errorf("model %s invalid node minimum %q: %d", m.ID, nid, minN)
			}
		}
	}

	// Catalog maps serialize as self-describing JSON objects in MCP compare_llm_hosting.
	model := FrontierModel{
		ID:                "object-test",
		CheckpointMemory:  map[string]float64{"fp8": 39.7},
		NodeContextLimits: map[string]int{"a3-ultra": 262144},
		NodeMinimums:      map[string]int{"a4": 2},
	}
	raw, err := json.Marshal(model, json.Deterministic(true))
	if err != nil {
		t.Fatalf("marshal model: %v", err)
	}
	out := string(raw)
	for _, want := range []string{
		`"checkpoint_memory":{"fp8":39.7}`,
		`"node_context_limits":{"a3-ultra":262144}`,
		`"node_minimums":{"a4":2}`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("marshal model missing %s in %s", want, out)
		}
	}
	poolRaw, err := json.Marshal(FindNodePool("ct6e-standard-8t"))
	if err != nil {
		t.Fatalf("marshal node pool: %v", err)
	}
	for _, forbidden := range []string{"ChipFamily", "SliceRule", "MaxPodNodes", "AllowedQuantizations", "PrecisionIssues", "SupportsNVFP4"} {
		if strings.Contains(string(poolRaw), forbidden) {
			t.Errorf("internal node metadata %s leaked into JSON: %s", forbidden, string(poolRaw))
		}
	}
}

func TestGemini4CacheWriteTransition(t *testing.T) {
	t.Parallel()
	pre := CurrentAPIBaselines(time.Date(2027, 1, 11, 23, 59, 0, 0, time.UTC), 0)
	post := CurrentAPIBaselines(time.Date(2027, 1, 12, 0, 0, 0, 0, time.UTC), 0)
	want := map[string][2]float64{
		"Gemini 4 Hydrogen": {1.5, 1.875},
		"Gemini 4 Neon":     {3.0, 3.75},
		"Gemini 4 Carbon":   {4.0, 5.0},
	}
	for _, row := range pre {
		if pair, ok := want[row.Name]; ok {
			if row.CacheWritePerMillion != pair[0] {
				t.Errorf("%s pre-2027-01-12 cache write = %v, want %v", row.Name, row.CacheWritePerMillion, pair[0])
			}
			if row.VerifiedOn != APIPriceSnapshot {
				t.Errorf("%s VerifiedOn = %q, want %q", row.Name, row.VerifiedOn, APIPriceSnapshot)
			}
		}
	}
	for _, row := range post {
		if pair, ok := want[row.Name]; ok {
			if row.CacheWritePerMillion != pair[1] {
				t.Errorf("%s post-2027-01-12 cache write = %v, want %v", row.Name, row.CacheWritePerMillion, pair[1])
			}
		}
	}
}
