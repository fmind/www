package sites

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

// DefaultPreset is the small-team baseline preset.
var DefaultPreset = func() DemandPreset {
	for _, p := range DemandPresets {
		if p.ID == "small-team" {
			return p
		}
	}
	return DemandPresets[0]
}()

var (
	floatQueryPattern = regexp.MustCompile(`^[+-]?(?:[0-9]+(?:\.[0-9]*)?|\.[0-9]+)(?:[eE][+-]?[0-9]+)?$`)
	intQueryPattern   = regexp.MustCompile(`^[+-]?[0-9]+$`)
)

// Query maps URL query keys to their raw values.
type Query map[string][]string

// QueryFromStrings converts single-value string maps (such as MCP inputs) to Query.
func QueryFromStrings(m map[string]string) Query {
	q := make(Query, len(m))
	for k, v := range m {
		q[k] = []string{v}
	}
	return q
}

// FirstValue returns the first value for key, if present.
func FirstValue(query Query, key string) (string, bool) {
	vals, ok := query[key]
	if !ok || len(vals) == 0 {
		return "", false
	}
	return vals[0], true
}

func formatBound(value float64) string {
	s := strconv.FormatFloat(value, 'f', -1, 64)
	intPart, fracPart, hasFrac := strings.Cut(s, ".")
	grouped := addThousands(intPart)
	if hasFrac {
		return grouped + "." + fracPart
	}
	return grouped
}

func addThousands(digits string) string {
	neg := false
	if strings.HasPrefix(digits, "-") {
		neg = true
		digits = digits[1:]
	}
	n := len(digits)
	if n <= 3 {
		if neg {
			return "-" + digits
		}
		return digits
	}
	var b strings.Builder
	if neg {
		b.WriteByte('-')
	}
	rem := n % 3
	if rem > 0 {
		b.WriteString(digits[:rem])
		b.WriteByte(',')
	}
	for i := rem; i < n; i += 3 {
		if i > rem {
			b.WriteByte(',')
		}
		b.WriteString(digits[i : i+3])
	}
	return b.String()
}

// InputError preserves exact user-facing validation copy across HTML and MCP callers.
type InputError struct{ Msg string }

func (e InputError) Error() string { return e.Msg }

func inputErrorf(format string, args ...any) error {
	return InputError{Msg: fmt.Sprintf(format, args...)}
}

var fieldLabels = map[string]string{ //nolint:gosec // G101: UI display labels for token budget form fields, not credentials
	"api-mode":             "API pricing mode",
	"billing":              "Pricing plan",
	"cache-prefix":         "Shared prefix tokens",
	"cache-requests":       "Calls per cache group",
	"concurrency":          "Target simultaneous requests",
	"days":                 "Active days per month",
	"duty":                 "Fleet running time (%)",
	"input-tokens":         "Input tokens per request",
	"measured-complete":    "Measured p95 completion",
	"measured-concurrency": "Pilot simultaneous requests",
	"measured-first":       "Measured p95 first token",
	"model":                "Model",
	"node":                 "GPU / TPU node",
	"overhead":             "Runtime memory reserve (%)",
	"preset":               "Workload",
	"quant":                "Checkpoint precision",
	"replicas":             "Serving replicas",
	"requests":             "Calls per active day",
	"target-complete":      "Target p95 completion",
	"target-first":         "Target p95 first token",
	"throughput":           "Assumed output tokens/s per replica",
	"tokens":               "Output tokens per request",
	"utilization":          "Usable share of throughput (%)",
	"window":               "Usage window (hours/active day)",
}

func fieldLabel(key string) string {
	if label, ok := fieldLabels[key]; ok {
		return label + " (" + key + ")"
	}
	return key
}

func parseChoice(query Query, key, fallback string, allowed map[string]struct{}, validation *[]string) string {
	raw, ok := FirstValue(query, key)
	if !ok || raw == "" {
		return fallback
	}
	if _, valid := allowed[raw]; valid {
		return raw
	}
	*validation = append(*validation, fieldLabel(key)+" was not recognized; the default was used")
	return fallback
}

func parseBoundedFloat(query Query, key string, fallback, minimum, maximum float64, validation *[]string) float64 {
	raw, ok := FirstValue(query, key)
	if !ok || raw == "" {
		return fallback
	}
	val := math.NaN()
	if len(raw) <= 128 && floatQueryPattern.MatchString(raw) {
		if parsed, err := strconv.ParseFloat(raw, 64); err == nil {
			val = parsed
		}
	}
	if math.IsNaN(val) || math.IsInf(val, 0) || val < minimum || val > maximum {
		*validation = append(*validation, fmt.Sprintf("%s must be between %s and %s; the default was used", fieldLabel(key), formatBound(minimum), formatBound(maximum)))
		return fallback
	}
	return val
}

func parseBoundedInt(query Query, key string, fallback, minimum, maximum int, validation *[]string) int {
	raw, ok := FirstValue(query, key)
	if !ok || raw == "" {
		return fallback
	}
	val := minimum - 1
	if len(raw) <= 128 && intQueryPattern.MatchString(raw) {
		if parsed, err := strconv.Atoi(raw); err == nil {
			val = parsed
		}
	}
	if val < minimum || val > maximum {
		*validation = append(*validation, fmt.Sprintf("%s must be a whole number between %s and %s; the default was used", fieldLabel(key), FormatDecimal(float64(minimum), 0), FormatDecimal(float64(maximum), 0)))
		return fallback
	}
	return val
}

func floatForURL(value float64) string {
	if value == math.Trunc(value) && !math.IsInf(value, 0) && !math.IsNaN(value) && math.Abs(value) < 1e15 {
		return strconv.FormatInt(int64(value), 10)
	}
	return strconv.FormatFloat(value, 'f', -1, 64)
}

// PilotConfigurationID returns a stable hash identifying the serving setup behind pilot evidence.
func PilotConfigurationID(inputs HostingInputs) string {
	parts := []string{
		inputs.ModelID,
		inputs.NodePoolID,
		inputs.QuantizationID,
		strconv.Itoa(inputs.Replicas),
		floatForURL(inputs.MemoryOverheadPct),
		floatForURL(inputs.TokensPerSecond),
		strconv.Itoa(inputs.InputTokensRequest),
		strconv.Itoa(inputs.OutputTokensRequest),
		strconv.Itoa(inputs.Concurrency),
	}
	sum := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	return "v1-" + hex.EncodeToString(sum[:])[:24]
}

// WithoutPilotEvidence clears pilot measurements from inputs.
func WithoutPilotEvidence(inputs HostingInputs) HostingInputs {
	inputs.MeasuredConcurrency = 0
	inputs.MeasuredFirstToken = 0
	inputs.MeasuredCompletion = 0
	inputs.PilotConfig = ""
	return inputs
}

// MatchDemandPreset matches a workload's token mix and calendar, falling back to DefaultPreset.
func MatchDemandPreset(inputs HostingInputs) DemandPreset {
	for _, p := range DemandPresets {
		if inputs.ActiveDays == p.ActiveDays &&
			inputs.InputTokensRequest == p.InputTokens &&
			inputs.OutputTokensRequest == p.OutputTokens {
			return p
		}
	}
	return DefaultPreset
}

// ScenarioParameters serializes inputs into exact sorted URL/form/MCP parameters.
func ScenarioParameters(inputs HostingInputs) map[string]string {
	if inputs.Mode == "simple" {
		window := inputs.DemandWindowHours
		if window != 24 && window != 8 && window != 1 {
			window = 24
		}
		preset := MatchDemandPreset(inputs)
		out := map[string]string{
			"mode":    "simple",
			"model":   inputs.ModelID,
			"billing": string(inputs.BillingPlan),
			"window":  floatForURL(window),
			"preset":  preset.ID,
		}
		if inputs.RequestsPerDay != preset.RequestsPerDay {
			out["requests"] = floatForURL(inputs.RequestsPerDay)
		}
		return out
	}
	out := map[string]string{
		"mode":                 inputs.Mode,
		"model":                inputs.ModelID,
		"node":                 inputs.NodePoolID,
		"billing":              string(inputs.BillingPlan),
		"quant":                inputs.QuantizationID,
		"api-mode":             string(inputs.APIMode),
		"replicas":             strconv.Itoa(inputs.Replicas),
		"cache-requests":       strconv.Itoa(inputs.CacheRequests),
		"concurrency":          strconv.Itoa(inputs.Concurrency),
		"measured-concurrency": strconv.Itoa(inputs.MeasuredConcurrency),
		"duty":                 floatForURL(inputs.DutyCyclePercent),
		"overhead":             floatForURL(inputs.MemoryOverheadPct),
		"throughput":           floatForURL(inputs.TokensPerSecond),
		"utilization":          floatForURL(inputs.TargetUtilization),
		"tokens":               strconv.Itoa(inputs.OutputTokensRequest),
		"input-tokens":         strconv.Itoa(inputs.InputTokensRequest),
		"requests":             floatForURL(inputs.RequestsPerDay),
		"days":                 strconv.Itoa(inputs.ActiveDays),
		"window":               floatForURL(inputs.DemandWindowHours),
		"cache-prefix":         strconv.Itoa(inputs.CachePrefixTokens),
		"target-first":         floatForURL(inputs.TargetFirstToken),
		"target-complete":      floatForURL(inputs.TargetCompletion),
		"measured-first":       floatForURL(inputs.MeasuredFirstToken),
		"measured-complete":    floatForURL(inputs.MeasuredCompletion),
	}
	if inputs.PilotConfig != "" {
		out["pilot"] = inputs.PilotConfig
	}
	return out
}

// HostingURL builds the shareable root-relative calculator URL for inputs.
func HostingURL(inputs HostingInputs) string {
	params := ScenarioParameters(inputs)
	vals := url.Values{}
	for k, v := range params {
		vals.Set(k, v)
	}
	return "/sites/llm-self-hosting/?" + vals.Encode()
}
