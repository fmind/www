package sites

import (
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
)

func TestParseMCPContextQueryAndView(t *testing.T) {
	t.Parallel()

	servers, reqs, errs := ParseMCPContextQuery(Query{})
	if diff := cmp.Diff(MCPServerIDs, servers); diff != "" || reqs != MCPDefaultRequests || len(errs) != 0 {
		t.Fatalf("empty query = (%v, %d, %v)\nservers (-want +got):\n%s", servers, reqs, errs, diff)
	}

	servers, reqs, errs = ParseMCPContextQuery(Query{"server": {"github", "unknown"}, "requests": {"250"}})
	if diff := cmp.Diff([]string{"github"}, servers); diff != "" || reqs != 250 || len(errs) != 1 || !strings.Contains(errs[0], "Unknown MCP servers were ignored") {
		t.Fatalf("partial unknown query = (%v, %d, %v)\nservers (-want +got):\n%s", servers, reqs, errs, diff)
	}

	servers, reqs, errs = ParseMCPContextQuery(Query{"server": {"unknown"}, "requests": {"0"}})
	if diff := cmp.Diff(MCPServerIDs, servers); diff != "" || reqs != MCPDefaultRequests || len(errs) != 2 {
		t.Fatalf("all-unknown + bad req = (%v, %d, %v)\nservers (-want +got):\n%s", servers, reqs, errs, diff)
	}

	servers, reqs, errs = ParseMCPContextQuery(Query{"requests": {"500"}})
	if diff := cmp.Diff(MCPServerIDs, servers); diff != "" || reqs != 500 || len(errs) != 1 || !strings.Contains(errs[0], "Select at least one") {
		t.Fatalf("missing servers with requests = (%v, %d, %v)\nservers (-want +got):\n%s", servers, reqs, errs, diff)
	}

	for _, bad := range [][]string{{"-5"}, {"abc"}, {"1", "2"}, {strings.Repeat("9", 13)}, {"999999999"}} {
		if _, errMsg := parseMCPRequests(bad); errMsg == "" {
			t.Errorf("parseMCPRequests(%v) expected error", bad)
		}
	}

	view := ContextViewFromQuery(Query{"server": {"github", "playwright"}, "requests": {"100"}})
	if len(view.Selected) != 2 || view.RequestsPerDay != 100 || view.TokensRequest <= 0 || view.TokensMonth != view.TokensRequest*100*MCPDaysPerMonth {
		t.Fatalf("unexpected ContextView: selected=%d req=%d tokReq=%d tokMo=%d", len(view.Selected), view.RequestsPerDay, view.TokensRequest, view.TokensMonth)
	}
	if !strings.Contains(view.ScenarioURL, "server=github") || !strings.Contains(view.ScenarioURL, "requests=100") {
		t.Fatalf("unexpected ScenarioURL: %q", view.ScenarioURL)
	}

	// Empty server slice is rejected by strict CompareContext.
	if _, err := CompareContext([]string{}, 100); err == nil {
		t.Fatal("CompareContext([]) expected error")
	}

	// Review overdue flag triggers after ReviewOn.
	futureView := BuildContextView([]string{"github"}, 100, nil, time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC))
	if len(futureView.Models) == 0 || !futureView.Models[0].NeedsReview {
		t.Fatal("expected NeedsReview=true in 2030")
	}
}
