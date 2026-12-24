package templates

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/a-h/templ"

	"github.com/fmind/www/internal/site"
	"github.com/fmind/www/internal/sites"
)

func TestValidateFragmentHTML(t *testing.T) {
	t.Parallel()
	valid := []string{
		`<p>Hello <strong>world</strong> with <a href="https://example.com">link</a>.</p>`,
		`<pre><code class="language-go">fmt.Println("hi")</code></pre>`,
		`<figure><img src="/static/img/a.webp" alt="desc" width="100" height="100"></figure>`,
	}
	for _, frag := range valid {
		if err := ValidateFragmentHTML(frag, "test"); err != nil {
			t.Errorf("expected valid fragment %q, got error: %v", frag, err)
		}
	}

	invalid := []string{
		`<script>alert(1)</script>`,
		`<style>body{color:red}</style>`,
		`<iframe src="https://evil.test"></iframe>`,
		`<p onclick="alert(1)">click</p>`,
		`<a href="javascript:alert(1)">bad</a>`,
		`<img src="data:text/html,<script>1</script>">`,
	}
	for _, frag := range invalid {
		if err := ValidateFragmentHTML(frag, "test"); err == nil {
			t.Errorf("expected unsafe fragment %q to be rejected", frag)
		}
	}
}

func TestValidateJSONLD(t *testing.T) {
	t.Parallel()
	escaped, err := ValidateJSONLD(`{"name":"</script><script>alert(1)"}`)
	if err != nil {
		t.Fatalf("valid JSON-LD rejected: %v", err)
	}
	if strings.Contains(escaped, "</script>") || !strings.Contains(escaped, `\u003c/script>`) {
		t.Fatalf("expected < to be escaped as \\u003c, got %s", escaped)
	}
	if _, err := ValidateJSONLD(`{not json`); err == nil {
		t.Fatal("expected invalid JSON-LD to fail")
	}
}

func TestRenderAllCorePagesSmoke(t *testing.T) {
	t.Parallel()
	assets := &site.ApplicationAssets{
		Hashes:           map[string]string{"/static/img/avatar.webp": "abcd1234", "/static/fonts/GoogleSans-Variable.woff2": "11112222", "/static/fonts/GoogleSansCode-Variable.woff2": "33334444"},
		ImageSizes:       map[string]site.ImageSize{"/static/img/avatar.webp": {Width: 400, Height: 400}},
		StylesheetDigest: "deadbeef",
	}
	sd := site.GetStructuredData()
	bio := site.MarkdownToHTML(site.Biography[0])
	r := NewRenderer(assets, nil)
	safeLD, err := ParseSafeJSONLD(sd)
	if err != nil {
		t.Fatalf("ParseSafeJSONLD: %v", err)
	}
	props, err := r.BuildPagePropsWithJSONLD(site.HomeMetadata(sd), safeLD, "nonce-123", SectionScript)
	if err != nil {
		t.Fatalf("BuildPagePropsWithJSONLD: %v", err)
	}
	bioComp, err := ValidateHTMLComponent(bio, "biography")
	if err != nil {
		t.Fatalf("ValidateHTMLComponent: %v", err)
	}

	now := time.Date(2026, 12, 22, 0, 0, 0, 0, time.UTC)
	art := site.Article{
		Slug:           "sample-article",
		Title:          "Sample Article",
		Description:    "Sample description.",
		Date:           now,
		URL:            "https://www.fmind.dev/articles/sample-article/",
		CardImageURL:   "https://www.fmind.dev/static/img/avatar.webp",
		ImageAlt:       "Alt",
		Tags:           []string{"Agent"},
		ReadingMinutes: 3,
	}
	ed := site.NewsEdition{
		Slug:    "2026-12-22",
		Date:    now,
		Updated: now,
		Items:   []site.NewsItem{{Title: "Item", URL: "https://example.org", Domain: "example.org", Description: "Releases v1."}},
	}
	pages := map[string]templ.Component{
		"home":           HomePage(props, []templ.Component{bioComp}),
		"articles_index": ArticlesIndexPage(props, site.ArticleIndexView{Tags: []string{"Agent"}, Years: []site.ArticleYear{{Year: 2026, Articles: []site.Article{art}}}}),
		"article":        ArticlePage(props, art, templ.Raw("<p>Body</p>"), []site.Article{art}, site.SitePages[:1]),
		"news_index":     NewsIndexPage(props, site.NewsIndex{Latest: &ed}, site.NewsFeedPath),
		"news_edition":   NewsEditionPage(props, ed, nil, nil, site.NewsFeedPath),
		"sites_index":    SitesIndexPage(props, site.SitePages),
		"llm_hosting":    LLMSelfHostingPage(props, sites.BuildLLMSelfHostingView(sites.Query{}, now)),
		"mcp_context":    MCPContextCostPage(props, sites.ContextViewFromQuery(sites.Query{})),
		"agents":         AgentsPage(props),
		"privacy":        PrivacyPage(props),
		"connect":        ConnectPage(props, site.LinkedInURL),
		"scan":           ScanPage(props, site.ConnectURL),
		"not_found":      NotFoundPage(props),
	}
	for name, comp := range pages {
		var buf bytes.Buffer
		if err := RenderComponent(t.Context(), &buf, comp); err != nil {
			t.Errorf("%s render failed: %v", name, err)
			continue
		}
		out := buf.String()
		if !strings.Contains(out, `nonce="nonce-123"`) || !strings.Contains(out, "/styles.css?v=deadbeef") {
			t.Errorf("%s missing CSP nonce or versioned stylesheet", name)
		}
	}
	if cs := consentScript("G-TEST123"); !strings.Contains(cs, `"G-TEST123"`) || strings.Contains(cs, "__GA_ID__") {
		t.Fatalf("consentScript interpolation failed")
	}
	// Verify cached default consent script returns identical output.
	if consentScript(site.SiteMetadata.GoogleAnalyticsID) != defaultConsentScript {
		t.Fatal("defaultConsentScript fast path mismatch")
	}
}

func TestRenderAdvancedAndArchiveBranches(t *testing.T) {
	t.Parallel()
	assets := &site.ApplicationAssets{
		Hashes:           map[string]string{"/static/img/avatar.webp": "abcd1234", "/static/fonts/GoogleSans-Variable.woff2": "11112222", "/static/fonts/GoogleSansCode-Variable.woff2": "33334444"},
		ImageSizes:       map[string]site.ImageSize{"/static/img/avatar.webp": {Width: 400, Height: 400}},
		StylesheetDigest: "deadbeef",
	}
	sd := site.GetStructuredData()
	safeLD, err := ParseSafeJSONLD(sd)
	if err != nil {
		t.Fatalf("ParseSafeJSONLD: %v", err)
	}
	r := NewRenderer(assets, nil)
	props, err := r.BuildPagePropsWithJSONLD(site.HomeMetadata(sd), safeLD, "nonce-456", CalculatorScript)
	if err != nil {
		t.Fatalf("BuildPagePropsWithJSONLD: %v", err)
	}
	now := time.Date(2026, 12, 22, 0, 0, 0, 0, time.UTC)
	art := site.Article{
		Slug:           "sample-article",
		Title:          "Sample Article",
		Description:    "Sample description.",
		Date:           now,
		Updated:        now.AddDate(0, 0, 2),
		HasUpdated:     true,
		URL:            "https://www.fmind.dev/articles/sample-article/",
		CardImageURL:   "https://www.fmind.dev/static/img/avatar.webp",
		ImageAlt:       "Alt",
		Tags:           []string{"Agent"},
		ReadingMinutes: 3,
		Sections:       []site.ArticleSection{{Identifier: "sec-1", Label: "One"}, {Identifier: "sec-2", Label: "Two"}},
	}
	ed := site.NewsEdition{
		Slug:    "2026-12-22",
		Date:    now,
		Updated: now,
		Topic:   "Agents",
		Items: []site.NewsItem{
			{Title: "One", URL: "https://example.org/1", Domain: "example.org", Description: "Releases one."},
			{Title: "Two", URL: "https://example.org/2", Domain: "example.org", Description: "Releases two."},
			{Title: "Three", URL: "https://example.org/3", Domain: "example.org", Description: "Releases three."},
			{Title: "Four", URL: "https://example.org/4", Domain: "example.org", Description: "Releases four."},
		},
	}
	older := ed
	older.Slug = "2026-12-21"
	newer := ed
	newer.Slug = "2026-12-23"

	pilotBase, _ := sites.ParseInputs(sites.Query{
		"mode": {"advanced"}, "concurrency": {"4"}, "measured-concurrency": {"4"}, "measured-first": {"0.5"}, "measured-complete": {"2"},
	})
	pilotID := sites.PilotConfigurationID(pilotBase)

	cases := map[string]struct {
		comp templ.Component
		want string
	}{
		"articles_search_results": {
			comp: ArticlesIndexPage(props, site.ArticleIndexView{Query: "agent", ActiveTag: "Agent", Tags: []string{"Agent"}, Results: []site.Article{art}}),
			want: "1 result",
		},
		"articles_search_empty": {
			comp: ArticlesIndexPage(props, site.ArticleIndexView{Query: "missing", Tags: []string{"Agent"}}),
			want: "No articles match this search.",
		},
		"articles_tag_empty": {
			comp: ArticlesIndexPage(props, site.ArticleIndexView{ActiveTag: "Cloud", Tags: []string{"Agent", "Cloud"}}),
			want: "No articles match this tag.",
		},
		"article_sections_updated": {
			comp: ArticlePage(props, art, templ.Raw("<p>Body</p>"), []site.Article{art}, site.SitePages[:1]),
			want: "Updated",
		},
		"news_index_full": {
			comp: NewsIndexPage(props, site.NewsIndex{
				Latest:  &ed,
				Recent:  []site.NewsEdition{older},
				Archive: []site.NewsArchiveGroup{{Month: "November 2026", Editions: []site.NewsEdition{older}}},
			}, site.NewsFeedPath),
			want: "November 2026",
		},
		"news_index_empty": {
			comp: NewsIndexPage(props, site.NewsIndex{}, site.NewsFeedPath),
			want: "No news yet.",
		},
		"news_edition_pagination": {
			comp: NewsEditionPage(props, ed, &older, &newer, site.NewsFeedPath),
			want: `rel="next"`,
		},
		"llm_simple_batch": {
			comp: LLMSelfHostingPage(props, sites.BuildLLMSelfHostingView(sites.Query{"mode": {"simple"}, "preset": {"document-pipeline"}}, now)),
			want: "Batch rates",
		},
		"llm_advanced_charts": {
			comp: LLMSelfHostingPage(props, sites.BuildLLMSelfHostingView(sites.Query{
				"mode": {"advanced"}, "api-mode": {"cached"}, "cache-prefix": {"2048"}, "cache-requests": {"10"},
			}, now)),
			want: "Open-weight model catalog",
		},
		"llm_advanced_pilot": {
			comp: LLMSelfHostingPage(props, sites.BuildLLMSelfHostingView(sites.Query{
				"mode": {"advanced"}, "concurrency": {"4"}, "measured-concurrency": {"4"}, "measured-first": {"0.5"}, "measured-complete": {"2"}, "pilot": {pilotID},
			}, now)),
			want: "meets your latency targets",
		},
		"llm_advanced_blocker_validation": {
			comp: LLMSelfHostingPage(props, sites.BuildLLMSelfHostingView(sites.Query{
				"mode": {"advanced"}, "node": {"g2"}, "quant": {"fp16"}, "replicas": {"bad"},
			}, now)),
			want: "Unavailable:",
		},
	}

	for name, tc := range cases {
		var buf bytes.Buffer
		if err := RenderComponent(t.Context(), &buf, tc.comp); err != nil {
			t.Errorf("%s render failed: %v", name, err)
			continue
		}
		if !strings.Contains(buf.String(), tc.want) {
			t.Errorf("%s output missing %q", name, tc.want)
		}
	}
}
