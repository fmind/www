package sites

import (
	"fmt"
	"math"
	"strconv"
	"strings"
)

// FormatDecimal formats value rounded half away from zero with thousands separators.
func FormatDecimal(value float64, digits int) string {
	scale := math.Pow10(digits)
	rounded := math.Round(value*scale) / scale
	raw := strconv.FormatFloat(rounded, 'f', digits, 64)
	if raw == "-0" {
		raw = "0"
	} else if strings.HasPrefix(raw, "-0.") {
		allZero := true
		for i := 3; i < len(raw); i++ {
			if raw[i] != '0' {
				allZero = false
				break
			}
		}
		if allZero {
			raw = raw[1:]
		}
	}
	intPart, fracPart, hasFrac := strings.Cut(raw, ".")
	grouped := addThousands(intPart)
	if hasFrac {
		return grouped + "." + fracPart
	}
	return grouped
}

// FormatUSD formats value as whole US dollars with thousands separators.
func FormatUSD(value float64) string {
	return "$" + FormatDecimal(value, 0)
}

// FormatUSD2 formats value as US dollars with two decimal places.
func FormatUSD2(value float64) string {
	return "$" + FormatDecimal(value, 2)
}

type numUnit struct {
	suffix string
	scale  float64
	digits int
}

var numberUnits = []numUnit{
	{"", 1, 0},
	{"k", 1e3, 1},
	{"M", 1e6, 2},
	{"B", 1e9, 2},
	{"T", 1e12, 2},
}

func scaled(value, scale float64, digits int) float64 {
	factor := math.Pow10(digits)
	return math.Round(value/scale*factor) / factor
}

// FormatBudget formats coarse headline budgets ($1.2k, $3.4M) while keeping small bills precise.
func FormatBudget(value float64) string {
	if value < 10 {
		return FormatUSD2(value)
	}
	if value < 1000 {
		return FormatUSD(value)
	}
	budgetUnits := []struct {
		suffix string
		scale  float64
	}{
		{"k", 1e3},
		{"M", 1e6},
		{"B", 1e9},
	}
	chosen := budgetUnits[len(budgetUnits)-1]
	for _, u := range budgetUnits[:len(budgetUnits)-1] {
		if scaled(value, u.scale, 1) < 1000 {
			chosen = u
			break
		}
	}
	return "$" + FormatDecimal(value/chosen.scale, 1) + chosen.suffix
}

// FormatInput echoes numeric inputs with up to two decimals, trimming trailing zeroes.
func FormatInput(value float64) string {
	s := FormatDecimal(value, 2)
	s = strings.TrimRight(s, "0")
	return strings.TrimRight(s, ".")
}

// FormatNumberWithSuffix formats abbreviated quantities with unit suffix.
func FormatNumberWithSuffix(value float64) string {
	chosen := numberUnits[len(numberUnits)-1]
	for _, u := range numberUnits[:len(numberUnits)-1] {
		if math.Abs(scaled(value, u.scale, u.digits)) < 1000 {
			chosen = u
			break
		}
	}
	return strconv.FormatFloat(scaled(value, chosen.scale, chosen.digits), 'f', chosen.digits, 64) + chosen.suffix
}

// FormatUngrouped formats like FormatDecimal without commas for SVG attributes.
func FormatUngrouped(value float64, digits int) string {
	return strings.ReplaceAll(FormatDecimal(value, digits), ",", "")
}

// FormatCount formats a whole count with simple English pluralization.
func FormatCount(value int, noun string) string {
	suffix := "s"
	if value == 1 {
		suffix = ""
	}
	return FormatDecimal(float64(value), 0) + " " + noun + suffix
}

// FormatEmployeeEquivalent expresses daily calls in employee-equivalents at 5 calls/employee/day.
func FormatEmployeeEquivalent(requestsPerDay float64) string {
	if requestsPerDay < 5 {
		calls := max(1, int(math.Round(requestsPerDay)))
		sign := "≈"
		if float64(calls) == requestsPerDay {
			sign = "="
		}
		return fmt.Sprintf("%s %s/day for 1 employee", sign, FormatCount(calls, "call"))
	}
	employees := int(math.Round(requestsPerDay / 5))
	sign := "≈"
	if float64(employees*5) == requestsPerDay {
		sign = "="
	}
	return fmt.Sprintf("%s 5 calls/day for %s", sign, FormatCount(employees, "employee"))
}

var decisionTitles = map[HostingVerdict]string{
	VerdictUnsupported: "This configuration is not supported",
	VerdictContext:     "The request exceeds this model's context limit",
	VerdictTopology:    "Confirm this multi-host configuration with a pilot",
	VerdictCapacity:    "This fleet cannot cover the modeled demand",
	VerdictNoAPI:       "No managed API baseline accepts this request",
	VerdictAPICheaper:  "Start with an API on cost grounds",
	VerdictFleetCase:   "Self-hosting has a cost case to test",
}

var decisionCopy = map[HostingVerdict]string{
	VerdictTopology:  "The model spans more than one host. Record latency and completion measurements on this exact serving configuration before using its capacity or cost verdict.",
	VerdictCapacity:  "Do not treat the current fleet bill as a quote for all this work. Increase replicas, measure a faster configuration, or reduce demand, then recalculate. A monthly average cannot establish peak-time capacity.",
	VerdictNoAPI:     "Reduce the input or output budget before comparing this fleet with managed APIs.",
	VerdictFleetCase: "The modeled fleet bill is below these API baselines at your demand. This is a candidate for a pilot: verify quality, sustained throughput, memory, model terms, and an operating owner before committing capacity.",
}

func hostingDecisionPair(view LLMSelfHostingView) (HostingVerdict, *APIComparison) {
	var cheapest *APIComparison
	for i := range view.APIs {
		if view.APIs[i].RequestIssue != "" {
			continue
		}
		if cheapest == nil || view.APIs[i].MonthlyUSD < cheapest.MonthlyUSD {
			cheapest = &view.APIs[i]
		}
	}
	var minUSD *float64
	if cheapest != nil {
		v := cheapest.MonthlyUSD
		minUSD = &v
	}
	return EvalHostingVerdict(view.Estimate, minUSD), cheapest
}

// HostingDecisionTitle returns the short verdict headline for view.
func HostingDecisionTitle(view LLMSelfHostingView) string {
	v, _ := hostingDecisionPair(view)
	return decisionTitles[v]
}

// HostingDecisionCopy returns the decision-ready verdict explanation for view.
func HostingDecisionCopy(view LLMSelfHostingView) string {
	v, cheapest := hostingDecisionPair(view)
	switch v {
	case VerdictUnsupported:
		return view.Estimate.CompatibilityIssue + ". Choose compatible hardware or the model's published checkpoint format."
	case VerdictContext:
		return view.Estimate.ContextIssue + ". Reduce the request or choose a model with a larger context window."
	case VerdictAPICheaper:
		if cheapest != nil {
			return fmt.Sprintf(
				"%s starts at %s/month for this token budget. Self-hosting may still be worth paying for control, residency, or customization. Test task quality before choosing.",
				cheapest.Baseline.Name,
				FormatBudget(cheapest.MonthlyUSD),
			)
		}
	case VerdictTopology, VerdictCapacity, VerdictNoAPI, VerdictFleetCase:
	}
	return decisionCopy[v]
}
