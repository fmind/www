package mcpserver

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/fmind/www/internal/site"
)

const (
	serverName   = "www"
	maxBodyBytes = 1 << 20
)

var (
	serverTitle       = fmt.Sprintf("%s (%s) — %s Portfolio", site.SiteMetadata.Name, site.SiteMetadata.AlternateName, site.SiteMetadata.JobTitle)
	serverWebsiteURL  = site.SiteMetadata.SiteURL + "/"
	serverIconURL     = site.SiteMetadata.SiteURL + "/static/img/favicons/icon-192.png"
	serverDescription = site.SiteMetadata.Description + " Read-only access to the public profile, services, articles, news, and sites."
	serverInstruct    = fmt.Sprintf(
		"Query the portfolio of %s (%s): %s. "+
			"Explore profile, leadership, work experience, credentials, publications, projects, and services. "+
			"Search and read published articles with citations, browse daily curated tech news, or compare LLM hosting and MCP context costs using the calculators.",
		site.SiteMetadata.Name,
		site.SiteMetadata.AlternateName,
		site.SiteMetadata.HeadlinePrimary,
	)
)

// PortfolioServer wraps the configured MCP server alongside exact discovery metadata.
type PortfolioServer struct {
	Server    *mcp.Server
	Version   string
	tools     []toolCard
	prompts   []promptCard
	resources []resourceCard
}

type toolCard struct {
	Name        string `json:"name"`
	Title       string `json:"title"`
	Description string `json:"description"`
}

type promptCard struct {
	Name        string `json:"name"`
	Title       string `json:"title"`
	Description string `json:"description"`
}

type resourceCard struct {
	Name        string `json:"name"`
	Title       string `json:"title"`
	URI         string `json:"uri"`
	Description string `json:"description"`
	MIMEType    string `json:"mimeType"`
}

func buildArticleResults(articles []site.ArticleSummary, publications []site.Article, markdownBySlug map[string]string) map[string]ArticleResult {
	summariesBySlug := make(map[string]site.ArticleSummary, len(articles))
	for _, s := range articles {
		summariesBySlug[s.Slug] = s
	}
	results := make(map[string]ArticleResult, len(publications))
	for _, a := range publications {
		if a.Draft {
			continue
		}
		summary, ok := summariesBySlug[a.Slug]
		if !ok {
			summary = a.Summary()
		}
		results[a.Slug] = ArticleResult{
			Article:      summary,
			CanonicalURL: a.URL,
			Markdown:     markdownBySlug[a.Slug],
			Sections:     site.ArticleSections(a),
		}
	}
	return results
}

func buildNewsResults(news []site.NewsEdition, newsMarkdownBySlug map[string]string) ([]site.NewsEditionSummary, map[string]NewsResult) {
	summaries := make([]site.NewsEditionSummary, len(news))
	results := make(map[string]NewsResult, len(news))
	for i, ed := range news {
		summary := ed.Summary(nil)
		summaries[i] = summary
		md := newsMarkdownBySlug[ed.Slug]
		if md == "" {
			md = site.RenderNewsMarkdown(ed)
		}
		results[ed.Slug] = NewsResult{
			Edition:      summary,
			CanonicalURL: ed.URL(),
			Markdown:     md,
		}
	}
	return summaries, results
}

func checkKnownMethodParams(method string, req mcp.Request, knownTools map[string]struct{}, knownPrompts map[string]promptMeta) error {
	switch method {
	case "tools/call":
		if callReq, ok := req.(*mcp.CallToolRequest); ok && callReq.Params != nil {
			if _, exists := knownTools[callReq.Params.Name]; !exists {
				return &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: "Unknown tool: " + callReq.Params.Name}
			}
		}
	case "prompts/get":
		if promptReq, ok := req.(*mcp.GetPromptRequest); ok && promptReq.Params != nil {
			meta, exists := knownPrompts[promptReq.Params.Name]
			if !exists {
				return &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: "Unknown prompt: " + promptReq.Params.Name}
			}
			if err := validatePromptArgs(promptReq.Params.Name, promptReq.Params.Arguments, meta); err != nil {
				return &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: err.Error()}
			}
		}
	}
	return nil
}

func invalidParamsMiddleware(knownTools map[string]struct{}, knownPrompts map[string]promptMeta) mcp.Middleware {
	return func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			if err := checkKnownMethodParams(method, req, knownTools, knownPrompts); err != nil {
				return nil, err
			}
			return next(ctx, method, req)
		}
	}
}

// NewPortfolioServer builds the immutable read-only portfolio MCP server.
func NewPortfolioServer(
	version string,
	articles []site.ArticleSummary,
	index *site.SearchIndex,
	publications []site.Article,
	markdownBySlug map[string]string,
	news []site.NewsEdition,
	newsMarkdownBySlug map[string]string,
	profileJSONBytes []byte,
) *PortfolioServer {
	if version == "" {
		version = "dev"
	}
	articleResults := buildArticleResults(articles, publications, markdownBySlug)
	newsSummaries, newsResults := buildNewsResults(news, newsMarkdownBySlug)

	srv := mcp.NewServer(
		&mcp.Implementation{
			Name:        serverName,
			Title:       serverTitle,
			Description: serverDescription,
			Version:     version,
			WebsiteURL:  serverWebsiteURL,
			Icons:       []mcp.Icon{{Source: serverIconURL, MIMEType: "image/png", Sizes: []string{"192x192"}}},
		},
		&mcp.ServerOptions{
			Instructions: serverInstruct,
			Capabilities: &mcp.ServerCapabilities{
				Tools:     &mcp.ToolCapabilities{},
				Prompts:   &mcp.PromptCapabilities{},
				Resources: &mcp.ResourceCapabilities{},
			},
			SetCacheable: func(_ context.Context, _ mcp.Request, c *mcp.Cacheable) {
				c.TTLMs = MCPCacheTTLMS
				c.CacheScope = "public"
			},
		},
	)

	ps := &PortfolioServer{Server: srv, Version: version}
	knownTools := map[string]struct{}{}
	knownPrompts := map[string]promptMeta{}

	registerPortfolioTools(ps, knownTools, articles, index)
	registerArticleTools(ps, knownTools, articleResults)
	registerNewsTools(ps, knownTools, news, newsSummaries, newsResults)
	registerCalculatorTools(ps, knownTools)
	registerPromptsAndResources(ps, knownPrompts, string(profileJSONBytes))

	srv.AddReceivingMiddleware(invalidParamsMiddleware(knownTools, knownPrompts))

	return ps
}

// RenderServerCard renders /.well-known/mcp/server-card.json from the registered primitives.
func (p *PortfolioServer) RenderServerCard() ([]byte, error) {
	versions := mcp.SupportedProtocolVersions()
	protocolVersion := "2025-11-25"
	if len(versions) > 0 {
		protocolVersion = versions[0]
	}
	card := struct {
		Version          string         `json:"version"`
		ProtocolVersion  string         `json:"protocolVersion"`
		ServerInfo       map[string]any `json:"serverInfo"`
		Description      string         `json:"description"`
		IconURL          string         `json:"iconUrl"`
		DocumentationURL string         `json:"documentationUrl"`
		Transport        map[string]any `json:"transport"`
		Capabilities     map[string]any `json:"capabilities"`
		Instructions     string         `json:"instructions"`
		Resources        []resourceCard `json:"resources"`
		Tools            []toolCard     `json:"tools"`
		Prompts          []promptCard   `json:"prompts"`
	}{
		Version:         "1.0",
		ProtocolVersion: protocolVersion,
		ServerInfo: map[string]any{
			"name":       serverName,
			"title":      serverTitle,
			"version":    p.Version,
			"websiteUrl": serverWebsiteURL,
		},
		Description:      serverDescription,
		IconURL:          serverIconURL,
		DocumentationURL: site.SiteMetadata.SiteURL + "/agents",
		Transport: map[string]any{
			"type":     "streamable-http",
			"endpoint": site.SiteMetadata.SiteURL + "/mcp",
		},
		Capabilities: map[string]any{
			"tools":     map[string]bool{"listChanged": false},
			"resources": map[string]bool{"subscribe": false, "listChanged": false},
			"prompts":   map[string]bool{"listChanged": false},
		},
		Instructions: serverInstruct,
		Resources:    p.resources,
		Tools:        p.tools,
		Prompts:      p.prompts,
	}
	raw, err := json.Marshal(card, json.Deterministic(true), jsontext.WithIndent("  "))
	if err != nil {
		return nil, fmt.Errorf("marshal MCP server card: %w", err)
	}
	return append(raw, '\n'), nil
}

// NewHTTPHandler serves stateless JSON Streamable HTTP MCP requests restricted to POST and allowed hosts/origins.
func (p *PortfolioServer) NewHTTPHandler(logger *slog.Logger) http.Handler {
	publicURL, _ := url.Parse(site.SiteMetadata.SiteURL)
	publicHost := "www.fmind.dev"
	if publicURL != nil && publicURL.Hostname() != "" {
		publicHost = strings.ToLower(publicURL.Hostname())
	}

	allowedHosts := []string{publicHost, "localhost", "127.0.0.1", "::1"}
	cop := http.NewCrossOriginProtection()

	sdkHandler := mcp.NewStreamableHTTPHandler(
		func(_ *http.Request) *mcp.Server {
			return p.Server
		},
		&mcp.StreamableHTTPOptions{
			Stateless:           true,
			JSONResponse:        true,
			MaxRequestBodyBytes: maxBodyBytes,
			Logger:              logger,
		},
	)

	inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !isAllowedHost(r.Host, allowedHosts) {
			http.Error(w, "Invalid Host header", http.StatusForbidden)
			return
		}
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", "POST")
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			w.WriteHeader(http.StatusMethodNotAllowed)
			_, _ = w.Write([]byte("MCP accepts POST only; notification streams and sessions are not supported.\n"))
			return
		}
		if r.ContentLength > maxBodyBytes {
			http.Error(w, "Request entity too large", http.StatusRequestEntityTooLarge)
			return
		}
		sdkHandler.ServeHTTP(w, r)
	})
	return cop.Handler(inner)
}

func isAllowedHost(hostHeader string, allowed []string) bool {
	host := extractHost(hostHeader)
	if host == "" {
		return false
	}
	return slices.Contains(allowed, host)
}

func parseHostIPv6(raw string) string {
	addr, err := netip.ParseAddr(raw)
	if err != nil || addr.Zone() != "" {
		return ""
	}
	return strings.ToLower(addr.String())
}

func extractHost(hostPort string) string {
	h := strings.TrimSpace(hostPort)
	if h == "" {
		return ""
	}
	if host, port, err := net.SplitHostPort(h); err == nil {
		p, perr := strconv.Atoi(port)
		if perr != nil || p < 1 || p > 65535 || host == "" {
			return ""
		}
		if strings.Contains(host, ":") {
			return parseHostIPv6(host)
		}
		if strings.ContainsAny(host, "[]") {
			return ""
		}
		return strings.ToLower(strings.TrimRight(host, "."))
	}
	if strings.HasPrefix(h, "[") && strings.HasSuffix(h, "]") {
		return parseHostIPv6(h[1 : len(h)-1])
	}
	if strings.ContainsAny(h, ":[]") {
		return ""
	}
	return strings.ToLower(strings.TrimRight(h, "."))
}
