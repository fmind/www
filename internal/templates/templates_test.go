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
	r, err := NewRenderer(assets, nil, []string{bio}, []string{sd}, nil)
	if err != nil {
		t.Fatalf("NewRenderer: %v", err)
	}
	props, err := r.BuildPageProps(site.HomeMetadata(sd), "nonce-123", SectionScript)
	if err != nil {
		t.Fatalf("BuildPageProps: %v", err)
	}
	bioComp, err := r.TrustedHTML(bio, "biography")
	if err != nil {
		t.Fatalf("TrustedHTML: %v", err)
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
}
