package www_test

import (
	"encoding/json/v2"
	"net/http"
	"testing"

	"github.com/fmind/go-claims"
)

var modMCP = claims.Module{
	Slug:        "mcp",
	Title:       "MCP Server & Discovery",
	Description: "POST-only Streamable HTTP transport, cross-origin protection, strict argument validation, and read-only portfolio tools.",
}

func TestClaimMCPTransportAndDiscovery(t *testing.T) {
	t.Parallel()
	modMCP.Test(t, claims.Spec{
		ID:          "MCP-TRANSPORT",
		Title:       "MCP endpoint enforces POST-only Streamable HTTP, cross-origin protection, and server card discovery",
		Description: "GET and DELETE against /mcp return 405, untrusted Origin headers are rejected with 403, valid initialize requests succeed, and /.well-known/mcp/server-card.json advertises the server catalog.",
		Tags:        []string{"mcp", "security"},
	}, func(c *claims.C) {
		h := testApp(c).Handler()
		var serverCardTools int

		c.Step("Reject non-POST methods and untrusted browser origins on /mcp", func() {
			for _, method := range []string{http.MethodGet, http.MethodDelete} {
				rec := doHTTP(c, h, method, "/mcp", "www.fmind.dev", nil)
				if rec.Code != http.StatusMethodNotAllowed {
					c.Fatalf("%s /mcp = %d, want 405", method, rec.Code)
				}
			}
			code, _ := postMCPJSON(c, h, "https://evil.example", map[string]any{
				"jsonrpc": "2.0",
				"id":      1,
				"method":  "initialize",
				"params": map[string]any{
					"protocolVersion": "2025-11-25",
					"capabilities":    map[string]any{},
					"clientInfo":      map[string]any{"name": "claims", "version": "1.0.0"},
				},
			})
			if code != http.StatusForbidden {
				c.Fatalf("untrusted Origin status = %d, want 403", code)
			}
		})

		c.Step("Initialize MCP without browser Origin and inspect server-card discovery", func() {
			code, resp := postMCPJSON(c, h, "", map[string]any{
				"jsonrpc": "2.0",
				"id":      1,
				"method":  "initialize",
				"params": map[string]any{
					"protocolVersion": "2025-11-25",
					"capabilities":    map[string]any{},
					"clientInfo":      map[string]any{"name": "claims", "version": "1.0.0"},
				},
			})
			if code != http.StatusOK || resp["error"] != nil {
				c.Fatalf("initialize got %d: %+v", code, resp)
			}

			cardRec := doHTTP(c, h, http.MethodGet, "/.well-known/mcp/server-card.json", "www.fmind.dev", nil)
			if cardRec.Code != http.StatusOK {
				c.Fatalf("server card status = %d, want 200", cardRec.Code)
			}
			var card struct {
				ServerInfo struct {
					Name    string `json:"name"`
					Version string `json:"version"`
				} `json:"serverInfo"`
				Tools []map[string]any `json:"tools"`
			}
			if err := json.Unmarshal(cardRec.Body.Bytes(), &card); err != nil {
				c.Fatalf("decode server card: %v", err)
			}
			if card.ServerInfo.Name != "www" || card.ServerInfo.Version != "3.0.0" || len(card.Tools) == 0 {
				c.Fatalf("unexpected server card: %+v", card)
			}
			serverCardTools = len(card.Tools)
		})

		c.Record("non_post_status", http.StatusMethodNotAllowed)
		c.Record("untrusted_origin_status", http.StatusForbidden)
		c.Record("server_card_tools", serverCardTools)
	})
}

func TestClaimMCPStrictArguments(t *testing.T) {
	t.Parallel()
	modMCP.Test(t, claims.Spec{
		ID:          "MCP-STRICT",
		Title:       "MCP tools reject unknown keys, invalid types, and unknown tool names",
		Description: "Calling any MCP tool with unexpected argument fields or wrong JSON types returns an explicit tool error rather than silently falling back to defaults.",
		Tags:        []string{"mcp", "validation"},
	}, func(c *claims.C) {
		h := testApp(c).Handler()

		cases := []struct {
			name    string
			tool    string
			args    map[string]any
			jsonErr bool
		}{
			{
				name: "unknown argument key on get_profile",
				tool: "get_profile",
				args: map[string]any{"unexpected": true},
			},
			{
				name: "string passed for integer limit",
				tool: "search_articles",
				args: map[string]any{"query": "agents", "limit": "5"},
			},
			{
				name:    "unknown tool name",
				tool:    "delete_everything",
				args:    map[string]any{},
				jsonErr: true,
			},
		}

		for _, tc := range cases {
			c.Case(claims.Case{Name: tc.name, Params: claims.Params{"tool": tc.tool}}, func(sub *claims.C) {
				code, resp := postMCPJSON(sub, h, "", map[string]any{
					"jsonrpc": "2.0",
					"id":      2,
					"method":  "tools/call",
					"params": map[string]any{
						"name":      tc.tool,
						"arguments": tc.args,
					},
				})
				if code != http.StatusOK {
					sub.Fatalf("HTTP status = %d, want 200 JSON-RPC envelope", code)
				}
				if tc.jsonErr {
					if resp["error"] == nil {
						sub.Fatalf("expected JSON-RPC error for unknown tool, got %+v", resp)
					}
					sub.Record("rejected_via", "jsonrpc_error")
					return
				}
				result, ok := resp["result"].(map[string]any)
				isErr, _ := result["isError"].(bool)
				if !ok || !isErr {
					sub.Fatalf("expected isError=true tool result, got %+v", resp)
				}
				sub.Record("rejected_via", "tool_error")
			})
		}
	})
}

func TestClaimMCPReadOnlyTools(t *testing.T) {
	t.Parallel()
	modMCP.Test(t, claims.Spec{
		ID:          "MCP-TOOLS",
		Title:       "Portfolio, news, and cost-calculator MCP tools return grounded structured data",
		Description: "Calling get_profile, search_articles, search_news, compare_llm_hosting, and compare_mcp_context_cost succeeds with structured JSON results.",
		Tags:        []string{"mcp"},
	}, func(c *claims.C) {
		h := testApp(c).Handler()

		calls := []struct {
			tool      string
			args      map[string]any
			expectKey string
		}{
			{tool: "get_profile", args: map[string]any{}, expectKey: "metadata"},
			{tool: "search_articles", args: map[string]any{"query": "agents", "limit": 3}, expectKey: "articles"},
			{tool: "search_news", args: map[string]any{"limit": 2}, expectKey: "editions"},
			{tool: "compare_llm_hosting", args: map[string]any{"parameters": map[string]any{}}, expectKey: "estimate"},
			{tool: "compare_mcp_context_cost", args: map[string]any{"requests_per_day": 100}, expectKey: "tokens_per_request"},
		}

		var succeeded int
		c.Step("Invoke each core read-only tool and verify structured output", func() {
			for i, call := range calls {
				code, resp := postMCPJSON(c, h, "", map[string]any{
					"jsonrpc": "2.0",
					"id":      10 + i,
					"method":  "tools/call",
					"params": map[string]any{
						"name":      call.tool,
						"arguments": call.args,
					},
				})
				if code != http.StatusOK || resp["error"] != nil {
					c.Fatalf("tool %s failed (%d): %+v", call.tool, code, resp)
				}
				result, ok := resp["result"].(map[string]any)
				isErr, _ := result["isError"].(bool)
				sc, hasSC := result["structuredContent"].(map[string]any)
				if !ok || isErr || !hasSC {
					c.Fatalf("tool %s returned invalid result: %+v", call.tool, resp)
				}
				if _, ok := sc[call.expectKey]; !ok || sc[call.expectKey] == nil {
					c.Fatalf("tool %s structuredContent missing %q: %+v", call.tool, call.expectKey, sc)
				}
				succeeded++
			}
		})

		c.Record("tools_verified", succeeded)
	})
}
