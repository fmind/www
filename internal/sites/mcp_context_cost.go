package sites

import (
	"cmp"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/fmind/www/internal/site"
)

const (
	// MCPContextPath is the canonical page route for the MCP context-cost tool.
	MCPContextPath = "/sites/mcp-context-cost/"
	// MCPContextSnapshotDate is when the measured tool catalogs were last verified.
	MCPContextSnapshotDate = "2026-11-09"
	// MCPBenchmarkCommit pins the source benchmark commit.
	MCPBenchmarkCommit = "8251908e2e32977467515d40fbd1d47c9668d25d"
	// MCPBenchmarkTreeURL links the pinned benchmark repository tree.
	MCPBenchmarkTreeURL = "https://github.com/fmind/mcp-context-benchmark/tree/" + MCPBenchmarkCommit
	// MCPBenchmarkURL links the pinned catalogue.json measurement file.
	MCPBenchmarkURL = "https://github.com/fmind/mcp-context-benchmark/blob/" + MCPBenchmarkCommit + "/results/catalogue.json"
	// MCPDaysPerMonth sets the monthly request multiplier.
	MCPDaysPerMonth = 30
	// MCPDefaultRequests sets the default daily model call count.
	MCPDefaultRequests = 1000
	// MCPMaxRequests caps daily model calls.
	MCPMaxRequests = 10_000_000
)

// MCPServerIDs lists valid server IDs in display order.
var MCPServerIDs = []string{"github", "filesystem", "memory", "playwright"}

// MCPContextLimitations documents assumptions and exclusions.
var MCPContextLimitations = []string{
	"Reference tokens: tiktoken o200k_base over each server's normalized input declarations. Provider tokenizers, tool wrappers and hidden system tokens differ.",
	"Costs use standard input prices from a dated snapshot. Prompt caching lowers the price of repeated definitions, not the context they occupy.",
	"Only tool definitions are counted: instructions, history, tool results, output and reasoning need their own budget.",
	"A month is 30 days of the given daily requests. Every model call in an agent loop counts as a request.",
}

// ServerSnapshot holds one measured MCP server tool catalog.
type ServerSnapshot struct {
	ID            string `json:"id"`
	Name          string `json:"name"`
	Version       string `json:"version"`
	Tools         int    `json:"tools"`
	Tokens        int    `json:"tokens"`
	MeasuredOn    string `json:"measured_on"`
	SourceURL     string `json:"source_url"`
	EvidenceURL   string `json:"evidence_url"`
	EvidenceLabel string `json:"evidence_label"`
	Note          string `json:"note"`
}

// MCPServers lists the four measured MCP servers.
var MCPServers = []ServerSnapshot{
	{
		ID: "github", Name: "GitHub (default toolset)", Version: "v2.0.2", Tools: 46, Tokens: 11157,
		MeasuredOn: "2026-10-10", SourceURL: "https://github.com/github/github-mcp-server/tree/v2.0.2",
		EvidenceURL: MCPBenchmarkURL, EvidenceLabel: "Pinned measurement source",
		Note: "Default catalog from the pinned public benchmark; not every available GitHub tool.",
	},
	{
		ID: "filesystem", Name: "Filesystem", Version: "1.0.0", Tools: 14, Tokens: 1681,
		MeasuredOn: "2026-10-13", SourceURL: "https://github.com/modelcontextprotocol/servers/tree/main/src/filesystem",
		EvidenceURL: "https://registry.npmjs.org/@modelcontextprotocol/server-filesystem/1.0.0", EvidenceLabel: "Package release",
		Note: "Official reference server; tools/list only, with an empty allowed directory.",
	},
	{
		ID: "memory", Name: "Memory", Version: "1.0.0", Tools: 9, Tokens: 953,
		MeasuredOn: "2026-10-13", SourceURL: "https://github.com/modelcontextprotocol/servers/tree/main/src/memory",
		EvidenceURL: "https://registry.npmjs.org/@modelcontextprotocol/server-memory/1.0.0", EvidenceLabel: "Package release",
		Note: "Official reference server; tools/list only, with a scratch memory path.",
	},
	{
		ID: "playwright", Name: "Playwright", Version: "0.0.83", Tools: 25, Tokens: 3745,
		MeasuredOn: "2026-10-13", SourceURL: "https://github.com/microsoft/playwright-mcp",
		EvidenceURL: "https://registry.npmjs.org/@playwright/mcp/0.0.83", EvidenceLabel: "Package release",
		Note: "Default tools/list; no browser launched. Package embeds Playwright 1.64.0-alpha-1790635538000.",
	},
}

// ServerShare pairs a measured server with its share of selected tokens.
type ServerShare struct {
	Server  ServerSnapshot
	Percent float64
}

// ModelCost holds the token overhead cost on one managed API.
type ModelCost struct {
	Name                   string  `json:"name"`
	InputPerMillion        float64 `json:"input_per_million"`
	InputTokenLimit        int     `json:"input_token_limit"`
	ContextPercent         float64 `json:"context_percent"`
	PerThousandRequestsUSD float64 `json:"per_thousand_requests_usd"`
	MonthUSD               float64 `json:"month_usd"`
	SourceURL              string  `json:"source_url"`
	VerifiedOn             string  `json:"verified_on"`
	NeedsReview            bool    `json:"needs_review"`
}

// ContextView drives the /sites/mcp-context-cost/ HTML page.
type ContextView struct {
	Servers           []ServerSnapshot
	Selected          []ServerShare
	RequestsPerDay    int
	Tools             int
	TokensRequest     int
	TokensMonth       int
	Models            []ModelCost
	MaxContextPercent float64
	Validation        []string
	ScenarioURL       string
	SnapshotDate      string
	PriceDate         string
	BenchmarkURL      string
}

// IsSelected reports whether the server ID is included in the active selection.
func (v ContextView) IsSelected(id string) bool {
	for _, s := range v.Selected {
		if s.Server.ID == id {
			return true
		}
	}
	return false
}

// ContextResult is the structured MCP response for compare_mcp_context_cost.
type ContextResult struct {
	Servers            []ServerSnapshot `json:"servers"`
	RequestsPerDay     int              `json:"requests_per_day"`
	DaysPerMonth       int              `json:"days_per_month"`
	Tools              int              `json:"tools"`
	TokensPerRequest   int              `json:"tokens_per_request"`
	TokensPerMonth     int              `json:"tokens_per_month"`
	Models             []ModelCost      `json:"models"`
	ScenarioURL        string           `json:"scenario_url"`
	SnapshotVerifiedOn string           `json:"snapshot_verified_on"`
	PricesCheckedOn    string           `json:"prices_checked_on"`
	Limitations        []string         `json:"limitations"`
}

var digitsOnlyPattern = regexp.MustCompile(`^[0-9]+$`)

// MCPScenarioURL builds the root-relative shareable URL for the MCP context-cost calculator.
func MCPScenarioURL(servers []string, requestsPerDay int) string {
	vals := url.Values{}
	for _, s := range servers {
		vals.Add("server", s)
	}
	vals.Set("requests", strconv.Itoa(requestsPerDay))
	return MCPContextPath + "?" + vals.Encode()
}

// ParseMCPContextQuery reads the native GET form parameters.
func ParseMCPContextQuery(query Query) ([]string, int, []string) {
	var errs []string
	rawServers := query["server"]
	unknown := false
	for _, v := range rawServers {
		if !slices.Contains(MCPServerIDs, v) {
			unknown = true
			break
		}
	}
	var servers []string
	for _, id := range MCPServerIDs {
		if slices.Contains(rawServers, id) {
			servers = append(servers, id)
		}
	}
	if len(servers) == 0 {
		if unknown {
			errs = append(errs, "Unknown MCP servers were ignored; all servers were used")
		} else if _, hasReq := query["requests"]; hasReq {
			errs = append(errs, "Select at least one MCP server; all servers were used")
		}
		servers = slices.Clone(MCPServerIDs)
	} else if unknown {
		errs = append(errs, "Unknown MCP servers were ignored")
	}
	requests := MCPDefaultRequests
	if rawReqs, ok := query["requests"]; ok {
		parsed, errMsg := parseMCPRequests(rawReqs)
		if errMsg != "" {
			errs = append(errs, errMsg)
		} else {
			requests = parsed
		}
	}
	return servers, requests, errs
}

func parseMCPRequests(rawReqs []string) (int, string) {
	errMsg := fmt.Sprintf("Requests per day must be a whole number between 1 and %s; %s was used", FormatDecimal(MCPMaxRequests, 0), FormatDecimal(MCPDefaultRequests, 0))
	if len(rawReqs) != 1 || len(rawReqs[0]) > 12 || !digitsOnlyPattern.MatchString(rawReqs[0]) {
		return 0, errMsg
	}
	parsed, err := strconv.Atoi(rawReqs[0])
	if err != nil || parsed < 1 || parsed > MCPMaxRequests {
		return 0, errMsg
	}
	return parsed, ""
}

// BuildContextView computes token overhead and API costs for the selected MCP servers.
func BuildContextView(servers []string, requestsPerDay int, validation []string, now time.Time) ContextView {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	var chosen []ServerSnapshot
	tokens := 0
	tools := 0
	for _, s := range MCPServers {
		if slices.Contains(servers, s.ID) {
			chosen = append(chosen, s)
			tokens += s.Tokens
			tools += s.Tools
		}
	}
	reqMonth := requestsPerDay * MCPDaysPerMonth
	today := UTCDate(now)
	baselines := CurrentAPIBaselines(now, 0)
	slices.SortStableFunc(baselines, func(a, b APIBaseline) int {
		return cmp.Compare(a.InputPerMillion, b.InputPerMillion)
	})
	models := make([]ModelCost, len(baselines))
	maxCtxPct := 0.0
	for i, b := range baselines {
		ctxPct := 100 * float64(tokens) / float64(b.InputTokenLimit)
		if ctxPct > maxCtxPct {
			maxCtxPct = ctxPct
		}
		models[i] = ModelCost{
			Name:                   b.Name,
			InputPerMillion:        b.InputPerMillion,
			InputTokenLimit:        b.InputTokenLimit,
			ContextPercent:         ctxPct,
			PerThousandRequestsUSD: float64(tokens) * 1000 * b.InputPerMillion / 1e6,
			MonthUSD:               float64(tokens) * float64(reqMonth) * b.InputPerMillion / 1e6,
			SourceURL:              b.SourceURL,
			VerifiedOn:             b.VerifiedOn,
			NeedsReview:            today >= b.ReviewOn,
		}
	}
	sortedChosen := slices.Clone(chosen)
	slices.SortStableFunc(sortedChosen, func(a, b ServerSnapshot) int {
		return b.Tokens - a.Tokens
	})
	selected := make([]ServerShare, len(sortedChosen))
	for i, s := range sortedChosen {
		selected[i] = ServerShare{Server: s, Percent: 100 * float64(s.Tokens) / float64(tokens)}
	}
	chosenIDs := make([]string, len(chosen))
	for i, s := range chosen {
		chosenIDs[i] = s.ID
	}
	return ContextView{
		Servers:           MCPServers,
		Selected:          selected,
		RequestsPerDay:    requestsPerDay,
		Tools:             tools,
		TokensRequest:     tokens,
		TokensMonth:       tokens * reqMonth,
		Models:            models,
		MaxContextPercent: maxCtxPct,
		Validation:        slices.Clone(validation),
		ScenarioURL:       site.SiteMetadata.SiteURL + MCPScenarioURL(chosenIDs, requestsPerDay),
		SnapshotDate:      MCPContextSnapshotDate,
		PriceDate:         ModelSnapshot,
		BenchmarkURL:      MCPBenchmarkTreeURL,
	}
}

// ContextViewFromQuery parses query parameters and returns the HTML view.
func ContextViewFromQuery(query Query) ContextView {
	servers, requests, errs := ParseMCPContextQuery(query)
	return BuildContextView(servers, requests, errs, time.Time{})
}

// CompareContext validates strict MCP parameters and computes context costs.
func CompareContext(servers []string, requestsPerDay int) (ContextResult, error) {
	if servers == nil {
		servers = MCPServerIDs
	}
	if len(servers) == 0 {
		return ContextResult{}, inputErrorf("servers must list distinct ids from %s; omit it for all servers.", strings.Join(MCPServerIDs, ", "))
	}
	seen := make(map[string]struct{}, len(servers))
	for _, s := range servers {
		if _, dup := seen[s]; dup || !slices.Contains(MCPServerIDs, s) {
			return ContextResult{}, inputErrorf("servers must list distinct ids from %s; omit it for all servers.", strings.Join(MCPServerIDs, ", "))
		}
		seen[s] = struct{}{}
	}
	if requestsPerDay < 1 || requestsPerDay > MCPMaxRequests {
		return ContextResult{}, inputErrorf("requests_per_day must be between 1 and %d.", MCPMaxRequests)
	}
	view := BuildContextView(servers, requestsPerDay, nil, time.Time{})
	selectedServers := make([]ServerSnapshot, len(view.Selected))
	for i, share := range view.Selected {
		selectedServers[i] = share.Server
	}
	return ContextResult{
		Servers:            selectedServers,
		RequestsPerDay:     view.RequestsPerDay,
		DaysPerMonth:       MCPDaysPerMonth,
		Tools:              view.Tools,
		TokensPerRequest:   view.TokensRequest,
		TokensPerMonth:     view.TokensMonth,
		Models:             view.Models,
		ScenarioURL:        view.ScenarioURL,
		SnapshotVerifiedOn: view.SnapshotDate,
		PricesCheckedOn:    view.PriceDate,
		Limitations:        MCPContextLimitations,
	}, nil
}
