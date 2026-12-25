package mcpserver

import (
	"bytes"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/fmind/www/internal/site"
)

var (
	mcpOnce       sync.Once
	mcpSrv        *PortfolioServer
	mcpH          http.Handler
	mcpArtSlug    string
	mcpNewsSl     string
	errMCPFixture error
)

func getTestServer(t *testing.T) (*PortfolioServer, http.Handler) {
	t.Helper()
	mcpOnce.Do(func() {
		root, err := filepath.Abs(filepath.Join("..", ".."))
		if err != nil {
			errMCPFixture = err
			return
		}
		staticDir := filepath.Join(root, "static")
		assets, err := site.LoadApplicationAssets(staticDir)
		if err != nil {
			errMCPFixture = err
			return
		}
		col, err := site.LoadArticles(filepath.Join(root, "content/articles"), staticDir, assets.ImageSizes, assets.Files)
		if err != nil {
			errMCPFixture = err
			return
		}
		editions, err := site.LoadNews(filepath.Join(root, "content/news"))
		if err != nil {
			errMCPFixture = err
			return
		}
		publicArticles := site.VisibleArticles(col.All, false)
		summaries := site.ArticleSummaries(publicArticles)
		profileJSON, err := site.RenderProfileJSON(summaries)
		if err != nil {
			errMCPFixture = err
			return
		}
		mdBySlug := site.ArticleMarkdownIndex(col.All)
		newsMDBySlug := make(map[string]string, len(editions))
		for _, ed := range editions {
			newsMDBySlug[ed.Slug] = site.RenderNewsMarkdown(ed)
		}
		idx := site.NewSearchIndex(publicArticles)
		mcpSrv = NewPortfolioServer(
			"3.0.0",
			summaries,
			idx,
			publicArticles,
			func(slug string) (string, bool) { md, ok := mdBySlug[slug]; return md, ok },
			editions,
			func(slug string) (string, bool) { md, ok := newsMDBySlug[slug]; return md, ok },
			profileJSON,
		)
		mcpH = mcpSrv.NewHTTPHandler(nil)
		if len(publicArticles) > 0 {
			mcpArtSlug = publicArticles[0].Slug
		}
		if len(editions) > 0 {
			mcpNewsSl = editions[0].Slug
		}
	})
	if errMCPFixture != nil {
		t.Fatalf("buildTestServer: %v", errMCPFixture)
	}
	return mcpSrv, mcpH
}

func postMCP(t *testing.T, h http.Handler, host, origin string, headers map[string]string, payload map[string]any) (int, map[string]any) {
	t.Helper()
	body, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal payload: %v", err)
	}
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/mcp", bytes.NewReader(body))
	req.Host = host
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	if origin != "" {
		req.Header.Set("Origin", origin)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	var out map[string]any
	if rec.Header().Get("Content-Type") != "" && strings.Contains(rec.Header().Get("Content-Type"), "json") {
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("invalid JSON response (%d): %s (%v)", rec.Code, rec.Body.String(), err)
		}
	}
	return rec.Code, out
}

func TestMCPContractAndStrictValidation(t *testing.T) {
	t.Parallel()
	srv, handler := getTestServer(t)

	cardBytes, err := srv.RenderServerCard()
	if err != nil {
		t.Fatalf("RenderServerCard: %v", err)
	}
	var card struct {
		Tools []struct {
			Name string `json:"name"`
		} `json:"tools"`
	}
	if err := json.Unmarshal(cardBytes, &card); err != nil {
		t.Fatalf("unmarshal server card: %v", err)
	}
	wantOrder := []string{
		"get_profile", "list_experience", "list_certifications", "list_publications",
		"search_articles", "list_projects", "get_services", "get_article",
		"search_news", "get_news", "compare_llm_hosting", "compare_mcp_context_cost",
	}
	gotOrder := make([]string, len(card.Tools))
	for i, tool := range card.Tools {
		gotOrder[i] = tool.Name
	}
	if diff := cmp.Diff(wantOrder, gotOrder); diff != "" {
		t.Fatalf("server card tool order mismatch (-want +got):\n%s", diff)
	}

	// Host & Origin guards + POST-only 405 + Sec-Fetch-Site via CrossOriginProtection.
	for _, method := range []string{http.MethodGet, http.MethodDelete, http.MethodHead} {
		req := httptest.NewRequestWithContext(t.Context(), method, "/mcp", nil)
		req.Host = "www.fmind.dev"
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusMethodNotAllowed || rec.Header().Get("Allow") != "POST" {
			t.Fatalf("%s /mcp got %d Allow=%q, want 405 Allow=POST", method, rec.Code, rec.Header().Get("Allow"))
		}
	}
	if code, _ := postMCP(t, handler, "evil.example", "", nil, map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/list"}); code != http.StatusForbidden {
		t.Fatalf("bad Host got %d, want 403", code)
	}
	if code, _ := postMCP(t, handler, "www.fmind.dev", "https://evil.example", nil, map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/list"}); code != http.StatusForbidden {
		t.Fatalf("bad Origin got %d, want 403", code)
	}
	if code, _ := postMCP(t, handler, "www.fmind.dev", "", map[string]string{"Sec-Fetch-Site": "cross-site"}, map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/list"}); code != http.StatusForbidden {
		t.Fatalf("cross-site Sec-Fetch-Site got %d, want 403", code)
	}

	// IPv6 loopback same-origin passes CrossOriginProtection.
	if code, _ := postMCP(t, handler, "[::1]:8080", "http://[::1]:8080", nil, map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/list"}); code != http.StatusOK {
		t.Fatalf("IPv6 loopback Origin got %d, want 200", code)
	}

	// tools/list carries additionalProperties: false and cache hints.
	code, listResp := postMCP(t, handler, "www.fmind.dev", "https://www.fmind.dev", nil, map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/list", "params": map[string]any{}})
	if code != 200 {
		t.Fatalf("tools/list code=%d", code)
	}
	result, ok := listResp["result"].(map[string]any)
	if !ok {
		t.Fatalf("missing result map: %v", listResp)
	}
	if result["ttlMs"] != float64(MCPCacheTTLMS) || result["cacheScope"] != "public" {
		t.Fatalf("unexpected cache hints: ttlMs=%v scope=%v", result["ttlMs"], result["cacheScope"])
	}
	tools, ok := result["tools"].([]any)
	if !ok {
		t.Fatalf("missing tools slice: %v", result)
	}
	for _, raw := range tools {
		tool, ok := raw.(map[string]any)
		if !ok {
			t.Fatalf("tool entry not a map: %#v", raw)
		}
		schema, ok := tool["inputSchema"].(map[string]any)
		if !ok {
			t.Fatalf("tool %s inputSchema not a map", tool["name"])
		}
		addProps, hasAdd := schema["additionalProperties"].(bool)
		if !hasAdd || addProps {
			t.Fatalf("tool %s missing additionalProperties: false", tool["name"])
		}
	}

	// Unknown tool -> -32602.
	_, errResp := postMCP(t, handler, "www.fmind.dev", "", nil, map[string]any{
		"jsonrpc": "2.0", "id": 2, "method": "tools/call",
		"params": map[string]any{"name": "does_not_exist", "arguments": map[string]any{}},
	})
	if errObj, ok := errResp["error"].(map[string]any); !ok || errObj["code"] != float64(-32602) {
		t.Fatalf("unknown tool expected -32602, got %v", errResp)
	}

	// Unknown arg -> isError tool result.
	_, argResp := postMCP(t, handler, "www.fmind.dev", "", nil, map[string]any{
		"jsonrpc": "2.0", "id": 3, "method": "tools/call",
		"params": map[string]any{"name": "get_profile", "arguments": map[string]any{"extra": 1}},
	})
	if res, ok := argResp["result"].(map[string]any); !ok {
		t.Fatalf("unknown arg missing result: %v", argResp)
	} else if isErr, _ := res["isError"].(bool); !isErr {
		t.Fatalf("unknown arg expected isError=true, got %v", argResp)
	}

	// Strict json/v2 type enforcement ("3", true, 2.0, null rejected).
	for _, bad := range []any{"3", true, jsontext.Value("2.0"), nil} {
		_, resp := postMCP(t, handler, "www.fmind.dev", "", nil, map[string]any{
			"jsonrpc": "2.0", "id": 4, "method": "tools/call",
			"params": map[string]any{"name": "search_articles", "arguments": map[string]any{"query": "agents", "limit": bad}},
		})
		res, ok := resp["result"].(map[string]any)
		isErr, _ := res["isError"].(bool)
		if !ok || !isErr {
			t.Fatalf("non-integer limit %#v expected isError=true, got %v", bad, resp)
		}
	}
	// Null required string rejected.
	_, nullResp := postMCP(t, handler, "www.fmind.dev", "", nil, map[string]any{
		"jsonrpc": "2.0", "id": 4, "method": "tools/call",
		"params": map[string]any{"name": "search_articles", "arguments": map[string]any{"query": nil}},
	})
	if res, _ := nullResp["result"].(map[string]any); res == nil {
		t.Fatalf("null query expected result map, got %v", nullResp)
	} else if isErr, _ := res["isError"].(bool); !isErr {
		t.Fatalf("null query expected isError=true, got %v", nullResp)
	}

	// Unknown prompt and bad prompt arg -> -32602.
	_, pErr := postMCP(t, handler, "www.fmind.dev", "", nil, map[string]any{
		"jsonrpc": "2.0", "id": 5, "method": "prompts/get",
		"params": map[string]any{"name": "nope", "arguments": map[string]any{}},
	})
	if errObj, ok := pErr["error"].(map[string]any); !ok || errObj["code"] != float64(-32602) {
		t.Fatalf("unknown prompt expected -32602, got %v", pErr)
	}
	_, pArgErr := postMCP(t, handler, "www.fmind.dev", "", nil, map[string]any{
		"jsonrpc": "2.0", "id": 6, "method": "prompts/get",
		"params": map[string]any{"name": "brief_me", "arguments": map[string]any{"audience": "   "}},
	})
	if errObj, ok := pArgErr["error"].(map[string]any); !ok || errObj["code"] != float64(-32602) {
		t.Fatalf("empty prompt arg expected -32602, got %v", pArgErr)
	}

	// Resource read returns valid portfolio JSON.
	_, rResp := postMCP(t, handler, "www.fmind.dev", "", nil, map[string]any{
		"jsonrpc": "2.0", "id": 7, "method": "resources/read",
		"params": map[string]any{"uri": MCPProfileURI},
	})
	rResult, ok := rResp["result"].(map[string]any)
	if !ok {
		t.Fatalf("missing resource result: %v", rResp)
	}
	contents, ok := rResult["contents"].([]any)
	if !ok || len(contents) == 0 {
		t.Fatalf("missing resource contents: %v", rResult)
	}
	first, ok := contents[0].(map[string]any)
	if !ok {
		t.Fatalf("resource item not a map: %#v", contents[0])
	}
	text, _ := first["text"].(string)
	if !strings.Contains(text, `"alternate_name": "Fmind"`) {
		t.Fatalf("unexpected resource body")
	}

	// Body over 1 MiB rejected with 413.
	big := bytes.Repeat([]byte("x"), maxBodyBytes+1024)
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/mcp", bytes.NewReader(big))
	req.Host = "www.fmind.dev"
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	_, _ = io.Copy(io.Discard, rec.Result().Body)
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized body got %d, want 413", rec.Code)
	}
}

func TestAllToolsAndPromptsHappyPath(t *testing.T) {
	t.Parallel()
	_, handler := getTestServer(t)

	cases := []struct {
		name string
		args map[string]any
	}{
		{"get_profile", map[string]any{}},
		{"list_experience", map[string]any{}},
		{"list_certifications", map[string]any{}},
		{"list_publications", map[string]any{}},
		{"search_articles", map[string]any{"query": "agents", "limit": 2}},
		{"list_projects", map[string]any{}},
		{"get_services", map[string]any{}},
		{"get_article", map[string]any{"slug": mcpArtSlug}},
		{"search_news", map[string]any{"limit": 2}},
		{"get_news", map[string]any{"slug": mcpNewsSl}},
		{"compare_llm_hosting", map[string]any{"parameters": map[string]any{}}},
		{"compare_mcp_context_cost", map[string]any{"servers": []string{"github"}, "requests_per_day": 100}},
	}
	for _, tc := range cases {
		code, resp := postMCP(t, handler, "www.fmind.dev", "", nil, map[string]any{
			"jsonrpc": "2.0", "id": 10, "method": "tools/call",
			"params": map[string]any{"name": tc.name, "arguments": tc.args},
		})
		if code != http.StatusOK {
			t.Errorf("tool %s HTTP %d", tc.name, code)
			continue
		}
		if resp["error"] != nil {
			t.Errorf("tool %s JSON-RPC error: %v", tc.name, resp["error"])
			continue
		}
		res, ok := resp["result"].(map[string]any)
		if !ok {
			t.Errorf("tool %s missing result", tc.name)
			continue
		}
		if isErr, _ := res["isError"].(bool); isErr {
			t.Errorf("tool %s returned isError: %v", tc.name, res)
		}
		if res["structuredContent"] == nil {
			t.Errorf("tool %s missing structuredContent", tc.name)
			continue
		}
		if tc.name == "get_article" || tc.name == "get_news" {
			sc, ok := res["structuredContent"].(map[string]any)
			md, isStr := sc["markdown"].(string)
			if !ok || !isStr || strings.TrimSpace(md) == "" {
				t.Errorf("tool %s missing non-empty markdown in structuredContent: %v", tc.name, res["structuredContent"])
			}
		}
	}

	for _, p := range []struct {
		name string
		args map[string]string
	}{
		{"assess_fit", map[string]string{"brief": "AI Architect for agent platform"}},
		{"brief_me", map[string]string{"audience": "CTO"}},
	} {
		code, resp := postMCP(t, handler, "www.fmind.dev", "", nil, map[string]any{
			"jsonrpc": "2.0", "id": 11, "method": "prompts/get",
			"params": map[string]any{"name": p.name, "arguments": p.args},
		})
		if code != 200 || resp["error"] != nil {
			t.Errorf("prompt %s failed: code=%d resp=%v", p.name, code, resp)
		}
	}
}

func TestMCPToolFiltersErrorsAndHostHelpers(t *testing.T) {
	t.Parallel()
	_, handler := getTestServer(t)

	// Filtering & pagination happy paths.
	okCases := []struct {
		name string
		args map[string]any
	}{
		{"search_articles", map[string]any{"query": "agents", "tag": "Agent", "offset": 0, "limit": 5}},
		{"search_news", map[string]any{"query": "security", "category": "security", "medium": "article", "offset": 0, "limit": 5}},
		{"search_news", map[string]any{"category": "agents", "medium": "code", "limit": 3}},
		{"compare_llm_hosting", map[string]any{"parameters": map[string]any{"mode": "simple", "preset": "document-pipeline", "requests": "2000"}}},
		{"compare_mcp_context_cost", map[string]any{"servers": []string{"github", "playwright"}, "requests_per_day": 500}},
	}
	for _, tc := range okCases {
		code, resp := postMCP(t, handler, "www.fmind.dev", "", nil, map[string]any{
			"jsonrpc": "2.0", "id": 20, "method": "tools/call",
			"params": map[string]any{"name": tc.name, "arguments": tc.args},
		})
		res, _ := resp["result"].(map[string]any)
		isErr, _ := res["isError"].(bool)
		if code != 200 || resp["error"] != nil || isErr {
			t.Errorf("tool %s(%v) failed: code=%d resp=%v", tc.name, tc.args, code, resp)
		}
	}

	// Tool-level validation errors (must return isError=true).
	errCases := []struct {
		name string
		args map[string]any
	}{
		{"get_article", map[string]any{"slug": "does-not-exist"}},
		{"get_article", map[string]any{"slug": "bad slug!"}},
		{"get_news", map[string]any{"slug": "1999-01-01"}},
		{"search_articles", map[string]any{"query": "agents", "limit": 999}},
		{"search_articles", map[string]any{"query": "agents", "offset": -1}},
		{"search_articles", map[string]any{"query": ""}},
		{"search_articles", map[string]any{"query": strings.Repeat("a", 500)}},
		{"search_news", map[string]any{"category": "not-a-category"}},
		{"search_news", map[string]any{"medium": "not-a-medium"}},
		{"search_news", map[string]any{"query": "   "}},
		{"compare_llm_hosting", map[string]any{"parameters": map[string]any{"bogus": "1"}}},
		{"compare_mcp_context_cost", map[string]any{"servers": []string{"unknown"}, "requests_per_day": 10}},
		{"compare_mcp_context_cost", map[string]any{"servers": []string{"github"}, "requests_per_day": 0}},
		{"compare_mcp_context_cost", map[string]any{"servers": []string{"github"}, "extra": true}},
	}
	for _, tc := range errCases {
		_, resp := postMCP(t, handler, "www.fmind.dev", "", nil, map[string]any{
			"jsonrpc": "2.0", "id": 21, "method": "tools/call",
			"params": map[string]any{"name": tc.name, "arguments": tc.args},
		})
		res, _ := resp["result"].(map[string]any)
		isErr, _ := res["isError"].(bool)
		if !isErr {
			t.Errorf("tool %s(%v) expected isError=true, got %v", tc.name, tc.args, resp)
		}
	}

	// Prompt with unknown extra argument rejected.
	_, pErr := postMCP(t, handler, "www.fmind.dev", "", nil, map[string]any{
		"jsonrpc": "2.0", "id": 22, "method": "prompts/get",
		"params": map[string]any{"name": "brief_me", "arguments": map[string]any{"audience": "CTO", "extra": "x"}},
	})
	if errObj, _ := pErr["error"].(map[string]any); errObj == nil || errObj["code"] != float64(-32602) {
		t.Errorf("extra prompt arg expected -32602, got %v", pErr)
	}

	// Host extraction helpers.
	if isAllowedHost("", []string{"www.fmind.dev"}) {
		t.Error("empty host must be rejected")
	}
	if !isAllowedHost("www.fmind.dev:443", []string{"www.fmind.dev"}) {
		t.Error("host with port should match")
	}
	if !isAllowedHost("[::1]:8080", []string{"::1"}) || !isAllowedHost("[::1]", []string{"::1"}) {
		t.Error("IPv6 loopback host should match")
	}
	if got := site.ExtractHost("[::1]:8080"); got != "::1" {
		t.Errorf("site.ExtractHost([::1]:8080) = %q, want ::1", got)
	}
	if got := site.ExtractHost("LOCALHOST:8080"); got != "localhost" {
		t.Errorf("site.ExtractHost(LOCALHOST:8080) = %q, want localhost", got)
	}
	for _, badHost := range []string{"[bad", "[::1]evil", "www.fmind.dev:garbage", "www.fmind.dev:1:2", "www.fmind.dev:99999"} {
		if got := site.ExtractHost(badHost); got != "" {
			t.Errorf("site.ExtractHost(%q) = %q, want empty (fail closed)", badHost, got)
		}
		if isAllowedHost(badHost, []string{"www.fmind.dev", "::1"}) {
			t.Errorf("malformed host %q must be rejected", badHost)
		}
	}
}
