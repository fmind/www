package mcpserver

import (
	"bytes"
	"context"
	stdjson "encoding/json"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/fmind/www/internal/site"
	"github.com/fmind/www/internal/sites"
)

var (
	readOnlyHints = &mcp.ToolAnnotations{
		ReadOnlyHint:    true,
		DestructiveHint: new(false),
		IdempotentHint:  true,
		OpenWorldHint:   new(false),
	}
	articleSlugPattern = regexp.MustCompile(`^[a-z0-9]+(?:-[a-z0-9]+)*$`)
	newsSlugPattern    = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}(?:-[a-z0-9]+(?:-[a-z0-9]+)*)?$`)
)

// requiredField tracks presence of a non-nullable JSON field so json/v2 rejects explicit null.
type requiredField[T any] struct {
	set bool
	val T
}

func (r *requiredField[T]) UnmarshalJSONFrom(dec *jsontext.Decoder) error {
	r.set = true
	if dec.PeekKind() == 'n' {
		return errors.New("must not be null")
	}
	return json.UnmarshalDecode(dec, &r.val)
}

// strictString decodes a non-null JSON string via encoding/json/v2.
type strictString string

func (s *strictString) UnmarshalJSONFrom(dec *jsontext.Decoder) error {
	if dec.PeekKind() != '"' {
		return errors.New("must be a string")
	}
	var v string
	if err := json.UnmarshalDecode(dec, &v); err != nil {
		return fmt.Errorf("must be a string: %w", err)
	}
	*s = strictString(v)
	return nil
}

// strictInt decodes a non-null JSON integer via encoding/json/v2 (rejecting strings, booleans, floats, and null).
type strictInt int

func (n *strictInt) UnmarshalJSONFrom(dec *jsontext.Decoder) error {
	if dec.PeekKind() != '0' {
		return errors.New("must be an integer")
	}
	var v int
	if err := json.UnmarshalDecode(dec, &v); err != nil {
		return fmt.Errorf("must be an integer: %w", err)
	}
	*n = strictInt(v)
	return nil
}

// strictStringMap decodes a non-null JSON object mapping strings to non-null strings.
type strictStringMap map[string]string

func (m *strictStringMap) UnmarshalJSONFrom(dec *jsontext.Decoder) error {
	if dec.PeekKind() != '{' {
		return errors.New("must be an object mapping strings to strings")
	}
	var raw map[string]strictString
	if err := json.UnmarshalDecode(dec, &raw); err != nil {
		return fmt.Errorf("must be an object mapping strings to strings: %w", err)
	}
	out := make(map[string]string, len(raw))
	for k, v := range raw {
		out[k] = string(v)
	}
	*m = out
	return nil
}

// strictStringSlice decodes a JSON array of non-null strings.
type strictStringSlice []string

func (s *strictStringSlice) UnmarshalJSONFrom(dec *jsontext.Decoder) error {
	if dec.PeekKind() != '[' {
		return errors.New("must be an array of strings")
	}
	var raw []strictString
	if err := json.UnmarshalDecode(dec, &raw); err != nil {
		return fmt.Errorf("must be an array of strings: %w", err)
	}
	out := make([]string, len(raw))
	for i, v := range raw {
		out[i] = string(v)
	}
	*s = out
	return nil
}

func decodeToolArgs[T any](toolName string, raw []byte, out *T) error {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		trimmed = []byte("{}")
	}
	if trimmed[0] != '{' {
		return fmt.Errorf("arguments for %s must be a JSON object", toolName)
	}
	if err := json.Unmarshal(trimmed, out, json.RejectUnknownMembers(true)); err != nil {
		return sites.InputError{Msg: fmt.Sprintf("Invalid argument(s) for %s: %v", toolName, err)}
	}
	return nil
}

func validateString(key, val string, minLen, maxLen int, pat *regexp.Regexp) error {
	n := utf8.RuneCountInString(val)
	if minLen > 0 && n < minLen {
		return fmt.Errorf("%s must be at least %d characters", key, minLen)
	}
	if maxLen > 0 && n > maxLen {
		return fmt.Errorf("%s must be at most %d characters", key, maxLen)
	}
	if pat != nil && !pat.MatchString(val) {
		return fmt.Errorf("%s has invalid format", key)
	}
	return nil
}

func validateIntBounds(key string, v, minVal, maxVal int, hasMax bool) error {
	if v < minVal {
		return fmt.Errorf("%s must be >= %d", key, minVal)
	}
	if hasMax && v > maxVal {
		return fmt.Errorf("%s must be <= %d", key, maxVal)
	}
	return nil
}

var toolSchemaOpts = &jsonschema.ForOptions{
	TypeSchemas: map[reflect.Type]*jsonschema.Schema{
		reflect.TypeFor[requiredField[strictString]]():    {Type: "string"},
		reflect.TypeFor[requiredField[strictInt]]():       {Type: "integer"},
		reflect.TypeFor[requiredField[strictStringMap]](): {Type: "object"},
		reflect.TypeFor[*strictString](): {
			AnyOf:   []*jsonschema.Schema{{Type: "string"}, {Type: "null"}},
			Default: stdjson.RawMessage("null"),
		},
		reflect.TypeFor[*strictStringSlice](): {
			AnyOf:   []*jsonschema.Schema{{Type: "array", Items: &jsonschema.Schema{Type: "string"}}, {Type: "null"}},
			Default: stdjson.RawMessage("null"),
		},
	},
}

func toolSchemaFor[T any](customize func(*jsonschema.Schema)) *jsonschema.Schema {
	schema, err := jsonschema.For[T](toolSchemaOpts)
	if err != nil {
		panic(fmt.Errorf("derive MCP tool schema: %w", err))
	}
	if schema.Properties == nil {
		schema.Properties = map[string]*jsonschema.Schema{}
	}
	if customize != nil {
		customize(schema)
	}
	schema.AdditionalProperties = &jsonschema.Schema{Not: &jsonschema.Schema{}}
	return schema
}

func (p *PortfolioServer) addTool(
	known map[string]struct{},
	name, title, description string,
	schema *jsonschema.Schema,
	handler func(raw []byte) (any, error),
) {
	known[name] = struct{}{}
	p.tools = append(p.tools, toolCard{Name: name, Title: title, Description: description})
	if schema == nil {
		schema = toolSchemaFor[emptyArgs](nil)
	}
	if schema.Properties == nil {
		schema.Properties = map[string]*jsonschema.Schema{}
	}
	schema.AdditionalProperties = &jsonschema.Schema{Not: &jsonschema.Schema{}}

	p.Server.AddTool(&mcp.Tool{
		Name:        name,
		Title:       title,
		Description: description,
		Annotations: readOnlyHints,
		InputSchema: schema,
	}, func(_ context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		var raw []byte
		if req != nil && req.Params != nil {
			raw = req.Params.Arguments
		}
		out, err := handler(raw)
		if err != nil {
			return toolErrorResult(err.Error()), nil
		}
		return structuredToolResult(out)
	})
}

func addTypedTool[T any](
	ps *PortfolioServer,
	known map[string]struct{},
	name, title, description string,
	schema *jsonschema.Schema,
	handler func(args T) (any, error),
) {
	ps.addTool(known, name, title, description, schema, func(raw []byte) (any, error) {
		var in T
		if err := decodeToolArgs(name, raw, &in); err != nil {
			return nil, err
		}
		return handler(in)
	})
}

func toolErrorResult(msg string) *mcp.CallToolResult {
	return &mcp.CallToolResult{
		IsError: true,
		Content: []mcp.Content{&mcp.TextContent{Text: msg}},
	}
}

func structuredToolResult(out any) (*mcp.CallToolResult, error) {
	encoded, err := json.Marshal(out, json.Deterministic(true))
	if err != nil {
		return nil, fmt.Errorf("marshal tool result: %w", err)
	}
	return &mcp.CallToolResult{
		Content:           []mcp.Content{&mcp.TextContent{Text: string(encoded)}},
		StructuredContent: jsontext.Value(encoded),
	}, nil
}

type emptyArgs struct{}

type searchArticlesArgs struct {
	Query  requiredField[strictString] `json:"query"`
	Limit  requiredField[strictInt]    `json:"limit,omitzero"`
	Tag    *strictString               `json:"tag,omitempty"`
	Offset requiredField[strictInt]    `json:"offset,omitzero"`
}

type slugArgs struct {
	Slug requiredField[strictString] `json:"slug"`
}

type searchNewsArgs struct {
	Query    *strictString            `json:"query,omitempty"`
	Limit    requiredField[strictInt] `json:"limit,omitzero"`
	Category *strictString            `json:"category,omitempty"`
	Medium   *strictString            `json:"medium,omitempty"`
	Offset   requiredField[strictInt] `json:"offset,omitzero"`
}

func registerPortfolioTools(ps *PortfolioServer, known map[string]struct{}, articles []site.ArticleSummary, index *site.SearchIndex) {
	addTypedTool(ps, known, "get_profile", "Get profile",
		"Return the core profile: identity, headline, job title, contact, socials, biography, leadership, and areas of expertise.",
		toolSchemaFor[emptyArgs](nil),
		func(_ emptyArgs) (any, error) {
			return ProfileResult{
				Metadata:   site.SiteMetadata,
				Biography:  site.Biography,
				Leadership: site.Leadership,
				Expertise:  site.Expertise,
			}, nil
		},
	)

	addTypedTool(ps, known, "list_experience", "List work experience",
		"List professional work experience: companies, roles, descriptions, and skill tags.",
		toolSchemaFor[emptyArgs](nil),
		func(_ emptyArgs) (any, error) {
			return ExperienceResult{Experience: site.Experiences}, nil
		},
	)

	addTypedTool(ps, known, "list_certifications", "List credentials",
		"List professional certifications, badges, and course specializations with their issuers.",
		toolSchemaFor[emptyArgs](nil),
		func(_ emptyArgs) (any, error) {
			return CertificationsResult{
				Certifications:  site.Badges,
				Specializations: site.Specializations,
			}, nil
		},
	)

	addTypedTool(ps, known, "list_publications", "List publications",
		"List academic and written publications: the PhD thesis, peer-reviewed papers, and hosted articles.",
		toolSchemaFor[emptyArgs](nil),
		func(_ emptyArgs) (any, error) {
			return PublicationsResult{
				Thesis:   site.PhDThesis,
				Papers:   site.Papers,
				Articles: articles,
			}, nil
		},
	)

	tagsList := strings.Join(site.TagNames(), ", ")
	addTypedTool(ps, known, "search_articles", "Search articles",
		"Search the hosted articles by relevance (BM25 over titles, tags, descriptions, and full text) and return the best matches. Use it to answer what Fmind has written about a topic instead of listing every publication.",
		toolSchemaFor[searchArticlesArgs](func(s *jsonschema.Schema) {
			q := s.Properties["query"]
			q.MaxLength = new(site.SearchQueryLimit)
			q.Description = fmt.Sprintf("words to search for across article titles, tags, descriptions, and full text (at most %d characters)", site.SearchQueryLimit)
			lim := s.Properties["limit"]
			lim.Minimum = new(float64(1))
			lim.Maximum = new(float64(MaximumSearchResults))
			lim.Default = stdjson.RawMessage(strconv.Itoa(DefaultSearchResults))
			lim.Description = fmt.Sprintf("maximum number of results to return (default %d, maximum %d)", DefaultSearchResults, MaximumSearchResults)
			s.Properties["tag"] = &jsonschema.Schema{
				AnyOf:       []*jsonschema.Schema{{Type: "string", MaxLength: new(TagLimit)}, {Type: "null"}},
				Default:     stdjson.RawMessage("null"),
				Description: "optionally keep only articles with this tag, case-insensitive: " + tagsList,
			}
			off := s.Properties["offset"]
			off.Minimum = new(float64(0))
			off.Default = stdjson.RawMessage("0")
			off.Description = "number of matching results to skip for pagination (default 0)"
		}),
		func(in searchArticlesArgs) (any, error) {
			return handleSearchArticles(in, index, tagsList)
		},
	)
}

func handleSearchArticles(in searchArticlesArgs, index *site.SearchIndex, tagsList string) (any, error) {
	if !in.Query.set {
		return nil, errors.New("query is required")
	}
	query := string(in.Query.val)
	if err := validateString("query", query, 0, site.SearchQueryLimit, nil); err != nil {
		return nil, err
	}
	limit := DefaultSearchResults
	if in.Limit.set {
		limit = int(in.Limit.val)
		if err := validateIntBounds("limit", limit, 1, MaximumSearchResults, true); err != nil {
			return nil, err
		}
	}
	hasTag := in.Tag != nil
	tag := ""
	if hasTag {
		tag = string(*in.Tag)
		if err := validateString("tag", tag, 0, TagLimit, nil); err != nil {
			return nil, err
		}
	}
	offset := 0
	if in.Offset.set {
		offset = int(in.Offset.val)
		if err := validateIntBounds("offset", offset, 0, 0, false); err != nil {
			return nil, err
		}
	}
	normalized := site.NormalizeSearchQuery(query)
	if normalized == "" {
		return nil, errors.New("query must not be empty")
	}
	wanted, err := resolveOptionalFilter(hasTag, tag, site.TagNames(), "tag", tagsList)
	if err != nil {
		return nil, err
	}
	matches := index.Search(normalized)
	filtered := make([]site.Article, 0, len(matches))
	for _, item := range matches {
		if wanted == "" || slices.Contains(item.Tags, wanted) {
			filtered = append(filtered, item)
		}
	}
	page := sliceArticles(filtered, offset, limit)
	summaries := make([]site.ArticleSummary, len(page))
	for i, item := range page {
		summaries[i] = item.Summary()
	}
	return SearchArticlesResult{Query: normalized, Articles: summaries, Total: len(filtered)}, nil
}

func resolveOptionalFilter(present bool, raw string, allowed []string, label, allowedList string) (string, error) {
	if !present {
		return "", nil
	}
	trimmed := strings.TrimSpace(raw)
	for _, name := range allowed {
		if strings.EqualFold(name, trimmed) {
			return name, nil
		}
	}
	return "", fmt.Errorf("unknown %s %q; use one of: %s", label, raw, allowedList)
}

func sliceArticles(items []site.Article, offset, limit int) []site.Article {
	if offset >= len(items) || limit <= 0 {
		return nil
	}
	return items[offset:min(offset+limit, len(items))]
}

func sliceNewsSummaries(items []site.NewsEditionSummary, offset, limit int) []site.NewsEditionSummary {
	if offset >= len(items) || limit <= 0 {
		return []site.NewsEditionSummary{}
	}
	return items[offset:min(offset+limit, len(items))]
}

func registerArticleTools(ps *PortfolioServer, known map[string]struct{}, articleResults map[string]ArticleResult) {
	addTypedTool(ps, known, "list_projects", "List projects",
		"List open-source projects and educational YouTube series.",
		toolSchemaFor[emptyArgs](nil),
		func(_ emptyArgs) (any, error) {
			return ProjectsResult{
				OpenSource:    site.OpenSource,
				YouTubeSeries: site.YouTubeSeries,
			}, nil
		},
	)

	addTypedTool(ps, known, "get_services", "Get professional services",
		"List the professional services on offer (AI architecture advisory and mentoring) with availability and how to book.",
		toolSchemaFor[emptyArgs](nil),
		func(_ emptyArgs) (any, error) {
			return ServicesResult{Services: site.Services}, nil
		},
	)

	addTypedTool(ps, known, "get_article", "Read an article",
		"Read a public article's complete Markdown, dates, canonical URL, and hosted section links. Use a slug from search_articles; unknown and draft articles are unavailable.",
		toolSchemaFor[slugArgs](func(s *jsonschema.Schema) {
			sl := s.Properties["slug"]
			sl.MinLength = new(1)
			sl.MaxLength = new(200)
			sl.Pattern = articleSlugPattern.String()
			sl.Description = "public article slug from search_articles or list_publications"
		}),
		func(in slugArgs) (any, error) {
			if !in.Slug.set {
				return nil, errors.New("slug is required")
			}
			slug := string(in.Slug.val)
			if err := validateString("slug", slug, 1, 200, articleSlugPattern); err != nil {
				return nil, err
			}
			res, ok := articleResults[slug]
			if !ok {
				return nil, sites.InputError{Msg: "Article not found. Use search_articles to find a public article slug."}
			}
			return res, nil
		},
	)
}

func registerNewsTools(
	ps *PortfolioServer,
	known map[string]struct{},
	news []site.NewsEdition,
	newsSummaries []site.NewsEditionSummary,
	newsResults map[string]NewsResult,
) {
	categoriesList := strings.Join(site.NewsCategories, ", ")
	mediaList := strings.Join(site.NewsMedia, ", ")
	addTypedTool(ps, known, "search_news", "Search news",
		"Search, filter, or list the daily curated tech news editions (titles, domains, URLs, descriptions, categories, medium, and dates). Omit query to list or filter the latest editions, or pass a query to return matching editions and links.",
		toolSchemaFor[searchNewsArgs](func(s *jsonschema.Schema) {
			s.Properties["query"] = &jsonschema.Schema{
				AnyOf:       []*jsonschema.Schema{{Type: "string", MaxLength: new(site.SearchQueryLimit)}, {Type: "null"}},
				Default:     stdjson.RawMessage("null"),
				Description: fmt.Sprintf("optional words or YYYY-MM-DD date to search for across news titles, domains, descriptions, categories, medium, and edition dates (at most %d characters); omit for the latest editions", site.SearchQueryLimit),
			}
			lim := s.Properties["limit"]
			lim.Minimum = new(float64(1))
			lim.Maximum = new(float64(MaximumSearchResults))
			lim.Default = stdjson.RawMessage(strconv.Itoa(DefaultSearchResults))
			lim.Description = fmt.Sprintf("maximum number of editions to return (default %d, maximum %d)", DefaultSearchResults, MaximumSearchResults)
			s.Properties["category"] = &jsonschema.Schema{
				AnyOf:       []*jsonschema.Schema{{Type: "string", MaxLength: new(TagLimit)}, {Type: "null"}},
				Default:     stdjson.RawMessage("null"),
				Description: "optionally keep only links in this category, case-insensitive: " + categoriesList,
			}
			s.Properties["medium"] = &jsonschema.Schema{
				AnyOf:       []*jsonschema.Schema{{Type: "string", MaxLength: new(TagLimit)}, {Type: "null"}},
				Default:     stdjson.RawMessage("null"),
				Description: "optionally keep only links with this medium, case-insensitive: " + mediaList,
			}
			off := s.Properties["offset"]
			off.Minimum = new(float64(0))
			off.Default = stdjson.RawMessage("0")
			off.Description = "number of editions to skip for pagination (default 0)"
		}),
		func(in searchNewsArgs) (any, error) {
			return handleSearchNews(in, news, newsSummaries, categoriesList, mediaList)
		},
	)

	addTypedTool(ps, known, "get_news", "Read a news edition",
		"Read a published daily news edition's complete Markdown, curated links, dates, and canonical URL. Use an edition slug (YYYY-MM-DD or YYYY-MM-DD-topic) from search_news.",
		toolSchemaFor[slugArgs](func(s *jsonschema.Schema) {
			sl := s.Properties["slug"]
			sl.MinLength = new(10)
			sl.MaxLength = new(200)
			sl.Pattern = newsSlugPattern.String()
			sl.Description = "published news edition slug (YYYY-MM-DD or YYYY-MM-DD-topic) from search_news"
		}),
		func(in slugArgs) (any, error) {
			if !in.Slug.set {
				return nil, errors.New("slug is required")
			}
			slug := string(in.Slug.val)
			if err := validateString("slug", slug, 10, 200, newsSlugPattern); err != nil {
				return nil, err
			}
			res, ok := newsResults[slug]
			if !ok {
				return nil, sites.InputError{Msg: "News edition not found. Use search_news to find a published edition slug."}
			}
			return res, nil
		},
	)
}

func handleSearchNews(in searchNewsArgs, news []site.NewsEdition, newsSummaries []site.NewsEditionSummary, categoriesList, mediaList string) (any, error) {
	hasQuery := in.Query != nil
	query := ""
	if hasQuery {
		query = string(*in.Query)
		if err := validateString("query", query, 0, site.SearchQueryLimit, nil); err != nil {
			return nil, err
		}
	}
	limit := DefaultSearchResults
	if in.Limit.set {
		limit = int(in.Limit.val)
		if err := validateIntBounds("limit", limit, 1, MaximumSearchResults, true); err != nil {
			return nil, err
		}
	}
	hasCat := in.Category != nil
	category := ""
	if hasCat {
		category = string(*in.Category)
		if err := validateString("category", category, 0, TagLimit, nil); err != nil {
			return nil, err
		}
	}
	hasMedium := in.Medium != nil
	medium := ""
	if hasMedium {
		medium = string(*in.Medium)
		if err := validateString("medium", medium, 0, TagLimit, nil); err != nil {
			return nil, err
		}
	}
	offset := 0
	if in.Offset.set {
		offset = int(in.Offset.val)
		if err := validateIntBounds("offset", offset, 0, 0, false); err != nil {
			return nil, err
		}
	}
	wantedCategory, err := resolveOptionalFilter(hasCat, category, site.NewsCategories, "category", categoriesList)
	if err != nil {
		return nil, err
	}
	wantedMedium, err := resolveOptionalFilter(hasMedium, medium, site.NewsMedia, "medium", mediaList)
	if err != nil {
		return nil, err
	}
	if !hasQuery {
		if wantedCategory == "" && wantedMedium == "" {
			return SearchNewsResult{Query: "", Editions: sliceNewsSummaries(newsSummaries, offset, limit), Total: len(newsSummaries)}, nil
		}
		page, total := site.SearchNewsPage(news, nil, wantedCategory, wantedMedium, offset, limit)
		return SearchNewsResult{Query: "", Editions: page, Total: total}, nil
	}
	normalized := site.NormalizeSearchQuery(query)
	if normalized == "" {
		return nil, errors.New("query must not be empty")
	}
	page, total := site.SearchNewsPage(news, &normalized, wantedCategory, wantedMedium, offset, limit)
	return SearchNewsResult{Query: normalized, Editions: page, Total: total}, nil
}
