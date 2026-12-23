package sites

import (
	"strings"
	"testing"
)

func TestFormatHelpers(t *testing.T) {
	t.Parallel()

	decimalCases := []struct {
		val    float64
		digits int
		want   string
	}{
		{0, 0, "0"},
		{-0.0001, 2, "0.00"},
		{-0.0001, 0, "0"},
		{1234.567, 2, "1,234.57"},
		{-9876543.2, 1, "-9,876,543.2"},
		{42, 0, "42"},
	}
	for _, tc := range decimalCases {
		if got := FormatDecimal(tc.val, tc.digits); got != tc.want {
			t.Errorf("FormatDecimal(%v, %d) = %q, want %q", tc.val, tc.digits, got, tc.want)
		}
	}

	if got := FormatUSD(1234.6); got != "$1,235" {
		t.Errorf("FormatUSD = %q, want $1,235", got)
	}
	if got := FormatUSD2(12.3); got != "$12.30" {
		t.Errorf("FormatUSD2 = %q, want $12.30", got)
	}

	budgetCases := []struct {
		val  float64
		want string
	}{
		{0, "$0.00"},
		{3.456, "$3.46"},
		{9.99, "$9.99"},
		{10, "$10"},
		{999.4, "$999"},
		{1250, "$1.3k"},
		{999_999, "$1.0M"},
		{2_500_000, "$2.5M"},
		{3_400_000_000, "$3.4B"},
		{1_200_000_000_000, "$1,200.0B"},
	}
	for _, tc := range budgetCases {
		if got := FormatBudget(tc.val); got != tc.want {
			t.Errorf("FormatBudget(%v) = %q, want %q", tc.val, got, tc.want)
		}
	}

	inputCases := []struct {
		val  float64
		want string
	}{
		{1000, "1,000"},
		{12.5, "12.5"},
		{12.34, "12.34"},
		{0.00, "0"},
	}
	for _, tc := range inputCases {
		if got := FormatInput(tc.val); got != tc.want {
			t.Errorf("FormatInput(%v) = %q, want %q", tc.val, got, tc.want)
		}
	}

	if got := FormatUngrouped(12345.67, 1); got != "12345.7" {
		t.Errorf("FormatUngrouped = %q, want 12345.7", got)
	}
	if got := FormatCount(1, "node"); got != "1 node" {
		t.Errorf("FormatCount(1) = %q, want 1 node", got)
	}
	if got := FormatCount(1200, "node"); got != "1,200 nodes" {
		t.Errorf("FormatCount(1200) = %q, want 1,200 nodes", got)
	}
	if got := FormatNumberWithSuffix(1_500_000); got != "1.50M" {
		t.Errorf("FormatNumberWithSuffix(1.5M) = %q, want 1.50M", got)
	}

	empCases := []struct {
		reqDay float64
		want   string
	}{
		{0.4, "≈ 1 call/day for 1 employee"},
		{3, "= 3 calls/day for 1 employee"},
		{3.4, "≈ 3 calls/day for 1 employee"},
		{10, "= 5 calls/day for 2 employees"},
		{12, "≈ 5 calls/day for 2 employees"},
	}
	for _, tc := range empCases {
		if got := FormatEmployeeEquivalent(tc.reqDay); got != tc.want {
			t.Errorf("FormatEmployeeEquivalent(%v) = %q, want %q", tc.reqDay, got, tc.want)
		}
	}
}

func TestHostingDecisionTitleAndCopy(t *testing.T) {
	t.Parallel()
	baseEst := HostingEstimate{
		TopologyConfirmed: true,
		DemandFits:        true,
		DailyDemandFits:   true,
		TotalMonthlyUSD:   5000,
	}
	cases := []struct {
		name      string
		est       HostingEstimate
		apis      []APIComparison
		wantTitle string
		wantSub   string
	}{
		{
			name:      "unsupported",
			est:       HostingEstimate{CompatibilityIssue: "Bad GPU"},
			wantTitle: "This configuration is not supported",
			wantSub:   "Bad GPU.",
		},
		{
			name:      "context",
			est:       HostingEstimate{ContextIssue: "Too long"},
			wantTitle: "The request exceeds this model's context limit",
			wantSub:   "Too long.",
		},
		{
			name:      "topology",
			est:       HostingEstimate{TopologyConfirmed: false},
			wantTitle: "Confirm this multi-host configuration with a pilot",
			wantSub:   "more than one host",
		},
		{
			name:      "capacity",
			est:       HostingEstimate{TopologyConfirmed: true, DemandFits: false, DailyDemandFits: true},
			wantTitle: "This fleet cannot cover the modeled demand",
			wantSub:   "Increase replicas",
		},
		{
			name:      "no_api",
			est:       baseEst,
			apis:      []APIComparison{{RequestIssue: "over limit", MonthlyUSD: 10}},
			wantTitle: "No managed API baseline accepts this request",
			wantSub:   "Reduce the input or output budget",
		},
		{
			name:      "api_cheaper",
			est:       baseEst,
			apis:      []APIComparison{{Baseline: APIBaseline{Name: "Test API"}, MonthlyUSD: 250}},
			wantTitle: "Start with an API on cost grounds",
			wantSub:   "Test API starts at $250/month",
		},
		{
			name:      "fleet_case",
			est:       baseEst,
			apis:      []APIComparison{{Baseline: APIBaseline{Name: "Test API"}, MonthlyUSD: 9000}},
			wantTitle: "Self-hosting has a cost case to test",
			wantSub:   "candidate for a pilot",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			view := LLMSelfHostingView{Estimate: tc.est, APIs: tc.apis}
			if got := HostingDecisionTitle(view); got != tc.wantTitle {
				t.Errorf("title = %q, want %q", got, tc.wantTitle)
			}
			if got := HostingDecisionCopy(view); !strings.Contains(got, tc.wantSub) {
				t.Errorf("copy = %q, want substring %q", got, tc.wantSub)
			}
		})
	}
}
