package mcpserver

import (
	stdjson "encoding/json"
	"errors"
	"fmt"
	"strconv"
	"unicode/utf8"

	"github.com/google/jsonschema-go/jsonschema"

	"github.com/fmind/www/internal/sites"
)

type compareHostingArgs struct {
	Parameters requiredField[strictStringMap] `json:"parameters"`
}

type compareMCPContextArgs struct {
	Servers        *strictStringSlice       `json:"servers,omitempty"`
	RequestsPerDay requiredField[strictInt] `json:"requests_per_day,omitzero"`
}

func handleCompareHosting(in compareHostingArgs) (any, error) {
	if !in.Parameters.set {
		return nil, errors.New("parameters is required")
	}
	params := map[string]string(in.Parameters.val)
	if len(params) > 64 {
		return nil, errors.New("parameters must have at most 64 entries")
	}
	for k, v := range params {
		if utf8.RuneCountInString(k) > 64 {
			return nil, fmt.Errorf("parameter key %q exceeds 64 characters", k)
		}
		if utf8.RuneCountInString(v) > 128 {
			return nil, fmt.Errorf("parameter %q value exceeds 128 characters", k)
		}
	}
	return sites.CompareHosting(params)
}

func handleCompareMCPContext(in compareMCPContextArgs) (any, error) {
	var servers []string
	if in.Servers != nil {
		servers = []string(*in.Servers)
		if servers == nil {
			servers = []string{}
		}
	}
	rpd := sites.MCPDefaultRequests
	if in.RequestsPerDay.set {
		rpd = int(in.RequestsPerDay.val)
	}
	return sites.CompareContext(servers, rpd)
}

func registerCalculatorTools(ps *PortfolioServer, known map[string]struct{}) {
	addTypedTool(ps, known, "compare_llm_hosting", "Compare LLM hosting costs",
		"Compare a GKE infrastructure budget with managed APIs. Call with parameters={} for defaults and supported models, hardware, and plans. Simple mode accepts preset, model, billing, requests (calls/day), and window (auto, 24, 8, or 1 hour/day); set mode=simple when overriding requests. It sizes replicas under illustrative throughput assumptions. Interactive presets run 24/7; batch presets (document-pipeline) schedule running hours inside active windows. Omit billing (or send auto) for the workload default: batch presets take the cheaper of Flex-start and on-demand and compare against batch API rates. Commitments bill idle hours. Advanced mode keeps the fleet fixed and exposes custom token budgets, throughput, and running time. Break-even holds that fleet fixed and checks its capacity. Totals include compute and GKE; operations and additional services are excluded. Returns assumptions, USD costs, GPU/TPU accelerator comparisons, constraints, sources, and a shareable URL. Invalid inputs fail; no resources are provisioned. See /agents#calculator.",
		toolSchemaFor[compareHostingArgs](func(s *jsonschema.Schema) {
			params := s.Properties["parameters"]
			params.MaxProperties = new(64)
			params.PropertyNames = &jsonschema.Schema{MaxLength: new(64)}
			params.AdditionalProperties = &jsonschema.Schema{Type: "string", MaxLength: new(128)}
			params.Description = "Calculator URL parameters as strings; use an empty object for defaults and available choices."
		}),
		handleCompareHosting,
	)

	serverEnums := make([]any, len(sites.MCPServerIDs))
	for i, id := range sites.MCPServerIDs {
		serverEnums[i] = id
	}
	addTypedTool(ps, known, "compare_mcp_context_cost", "Compare MCP context costs",
		"Count the tool-definition tokens that measured MCP servers (GitHub default toolset, Filesystem, Memory, Playwright) add to every model request, then price them as standard input for the managed APIs in the hosting snapshot. Omit servers for all four. Returns tokens per request and month, context share and USD per 1,000 requests and per 30-day month for each model, dated sources, limitations and a shareable page URL. Reference tokens, not provider billing. See /agents#mcp-context.",
		toolSchemaFor[compareMCPContextArgs](func(s *jsonschema.Schema) {
			s.Properties["servers"] = &jsonschema.Schema{
				AnyOf: []*jsonschema.Schema{
					{
						Type:        "array",
						MinItems:    new(1),
						MaxItems:    new(len(sites.MCPServerIDs)),
						UniqueItems: true,
						Items:       &jsonschema.Schema{Type: "string", Enum: serverEnums},
					},
					{Type: "null"},
				},
				Default:     stdjson.RawMessage("null"),
				Description: "Distinct server ids; omit for all.",
			}
			rpd := s.Properties["requests_per_day"]
			rpd.Minimum = new(float64(1))
			rpd.Maximum = new(float64(sites.MCPMaxRequests))
			rpd.Default = stdjson.RawMessage(strconv.Itoa(sites.MCPDefaultRequests))
			rpd.Description = "Model requests per day; count every call in agent loops."
		}),
		handleCompareMCPContext,
	)
}
