package www_test

import (
	"encoding/json/v2"
	"encoding/xml"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/fmind/go-claims"
	"github.com/google/jsonschema-go/jsonschema"

	"github.com/fmind/www/internal/site"
	"github.com/fmind/www/internal/templates"
)

var modContent = claims.Module{
	Slug:        "content",
	Title:       "Content, Feeds & API Contracts",
	Description: "Markdown content negotiation, schema-validated JSON APIs, feeds, and AST-rendered article HTML integrity.",
}

func TestClaimMarkdownNegotiationAndLLMS(t *testing.T) {
	t.Parallel()
	modContent.Test(t, claims.Spec{
		ID:          "CONTENT-NEGOTIATION",
		Title:       "Markdown negotiation, .md mirrors, and llms.txt endpoints serve valid Markdown",
		Description: "Requesting Accept: text/markdown on / serves Markdown with Vary: Accept matching the llms and .md discovery endpoints.",
		Tags:        []string{"content", "agents"},
	}, func(c *claims.C) {
		h := testApp(c).Handler()

		c.Step("Negotiate Markdown on / and verify .md mirrors, /llms.txt, and /llms-full.txt", func() {
			homeMD := doHTTP(c, h, http.MethodGet, "/", "www.fmind.dev", map[string]string{
				"Accept": "text/markdown",
			})
			if homeMD.Code != http.StatusOK || !strings.HasPrefix(homeMD.Header().Get("Content-Type"), "text/markdown") {
				c.Fatalf("GET / (Accept: text/markdown) = %d (%q)", homeMD.Code, homeMD.Header().Get("Content-Type"))
			}
			if !strings.Contains(homeMD.Body.String(), "# ") {
				c.Fatalf("negotiated home Markdown missing heading")
			}
			if !strings.Contains(strings.ToLower(strings.Join(homeMD.Header().Values("Vary"), ",")), "accept") {
				c.Fatalf("expected Vary: Accept, got %v", homeMD.Header().Values("Vary"))
			}

			var articleSlug, newsSlug string
			profRec := doHTTP(c, h, http.MethodGet, "/api/profile", "www.fmind.dev", nil)
			var prof struct {
				Articles []struct {
					Slug string `json:"slug"`
				} `json:"articles"`
			}
			if err := json.Unmarshal(profRec.Body.Bytes(), &prof); err != nil || len(prof.Articles) == 0 {
				c.Fatalf("decode /api/profile articles: %v (len=%d)", err, len(prof.Articles))
			}
			articleSlug = prof.Articles[0].Slug

			newsRec := doHTTP(c, h, http.MethodGet, "/api/news", "www.fmind.dev", nil)
			var news struct {
				Editions []struct {
					Slug string `json:"slug"`
				} `json:"editions"`
			}
			if err := json.Unmarshal(newsRec.Body.Bytes(), &news); err != nil || len(news.Editions) == 0 {
				c.Fatalf("decode /api/news editions: %v (len=%d)", err, len(news.Editions))
			}
			newsSlug = news.Editions[0].Slug

			for _, p := range []string{"/articles/" + articleSlug + ".md", "/news/" + newsSlug + ".md", "/llms.txt", "/llms-full.txt"} {
				rec := doHTTP(c, h, http.MethodGet, p, "www.fmind.dev", nil)
				if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "# ") {
					c.Fatalf("GET %s = %d (len=%d, missing heading)", p, rec.Code, len(rec.Body.Bytes()))
				}
			}
		})

		c.Record("negotiated_content_type", "text/markdown")
	})
}

func TestClaimAPISchemasAndFeeds(t *testing.T) {
	t.Parallel()
	modContent.Test(t, claims.Spec{
		ID:          "CONTENT-API",
		Title:       "Published JSON APIs validate against their published JSON Schemas and feeds are well-formed",
		Description: "/api/profile validates against /api/profile/schema.json, /api/news validates against /api/news/schema.json, and Atom feeds and sitemap.xml are served with 200 OK.",
		Tags:        []string{"api", "content"},
	}, func(c *claims.C) {
		h := testApp(c).Handler()

		c.Step("Validate /api/profile and /api/news against their published schemas", func() {
			for _, pair := range [][2]string{
				{"/api/profile", "/api/profile/schema.json"},
				{"/api/news", "/api/news/schema.json"},
			} {
				dataRec := doHTTP(c, h, http.MethodGet, pair[0], "www.fmind.dev", nil)
				schemaRec := doHTTP(c, h, http.MethodGet, pair[1], "www.fmind.dev", nil)
				if dataRec.Code != http.StatusOK || schemaRec.Code != http.StatusOK {
					c.Fatalf("%s (%d) / %s (%d) failed", pair[0], dataRec.Code, pair[1], schemaRec.Code)
				}
				var sc jsonschema.Schema
				if err := json.Unmarshal(schemaRec.Body.Bytes(), &sc); err != nil {
					c.Fatalf("parse schema %s: %v", pair[1], err)
				}
				resolved, err := sc.Resolve(nil)
				if err != nil {
					c.Fatalf("resolve schema %s: %v", pair[1], err)
				}
				var payload any
				if err := json.Unmarshal(dataRec.Body.Bytes(), &payload); err != nil {
					c.Fatalf("parse payload %s: %v", pair[0], err)
				}
				if err := resolved.Validate(payload); err != nil {
					c.Fatalf("%s failed schema validation against %s: %v", pair[0], pair[1], err)
				}
			}
		})

		c.Step("Verify Atom feeds and sitemap.xml parse as well-formed XML", func() {
			for _, p := range []string{"/articles/feed.xml", "/news/feed.xml"} {
				rec := doHTTP(c, h, http.MethodGet, p, "www.fmind.dev", nil)
				var feed struct {
					XMLName xml.Name `xml:"http://www.w3.org/2005/Atom feed"`
					Entries []struct {
						ID string `xml:"id"`
					} `xml:"entry"`
				}
				if rec.Code != http.StatusOK {
					c.Fatalf("GET %s = %d, want 200", p, rec.Code)
				}
				if err := xml.Unmarshal(rec.Body.Bytes(), &feed); err != nil || len(feed.Entries) == 0 {
					c.Fatalf("GET %s invalid Atom XML: err=%v entries=%d", p, err, len(feed.Entries))
				}
			}
			smRec := doHTTP(c, h, http.MethodGet, "/sitemap.xml", "www.fmind.dev", nil)
			var sm struct {
				XMLName xml.Name `xml:"http://www.sitemaps.org/schemas/sitemap/0.9 urlset"`
				URLs    []struct {
					Loc string `xml:"loc"`
				} `xml:"url"`
			}
			if smRec.Code != http.StatusOK {
				c.Fatalf("GET /sitemap.xml = %d, want 200", smRec.Code)
			}
			if err := xml.Unmarshal(smRec.Body.Bytes(), &sm); err != nil || len(sm.URLs) == 0 {
				c.Fatalf("GET /sitemap.xml invalid XML: err=%v urls=%d", err, len(sm.URLs))
			}
		})

		c.Record("schemas_validated", 2)
		c.Record("xml_feeds_verified", 3)
	})
}

func TestClaimArticleASTHTMLIntegrity(t *testing.T) {
	t.Parallel()
	modContent.Test(t, claims.Spec{
		ID:          "CONTENT-MARKDOWN",
		Title:       "Goldmark AST media transformation renders valid HTML fragments for figures, captions, and videos",
		Description: "Standalone article images render as responsive figures with optional folded figcaptions, .mp4 references promote to video elements, and every rendered fragment passes the safe-HTML validator.",
		Tags:        []string{"content", "security"},
	}, func(c *claims.C) {
		staticDir := c.TempDir()
		articleDir := filepath.Join(staticDir, "img", "articles", "spec")
		if err := os.MkdirAll(articleDir, 0o755); err != nil {
			c.Fatalf("mkdir: %v", err)
		}
		opts := &site.MediaOptions{
			StaticDir: staticDir,
			ImageSizes: map[string]site.ImageSize{
				"/static/img/articles/spec/arch.webp": {Width: 1600, Height: 900},
				"/static/img/articles/spec/demo.mp4":  {Width: 1280, Height: 720},
			},
			StaticFiles: map[string]string{
				"/static/img/articles/spec/arch.webp":     "a",
				"/static/img/articles/spec/arch-800.webp": "b",
				"/static/img/articles/spec/demo.mp4":      "c",
			},
		}

		c.Step("Render Markdown with figure, folded caption, and promoted video and validate HTML", func() {
			md := strings.Join([]string{
				"![System overview](/static/img/articles/spec/arch.webp)",
				"",
				"System [overview](https://example.com)",
				"",
				"![Walkthrough](/static/img/articles/spec/demo.mp4)",
			}, "\n")
			rendered, err := site.RenderMarkdown(md, opts)
			if err != nil {
				c.Fatalf("RenderMarkdown: %v", err)
			}
			if !strings.Contains(rendered.HTML, "<figure>") || !strings.Contains(rendered.HTML, "<figcaption>") {
				c.Fatalf("expected <figure> and <figcaption>:\n%s", rendered.HTML)
			}
			if !strings.Contains(rendered.HTML, `<video width="1280" height="720"`) {
				c.Fatalf("expected promoted <video>:\n%s", rendered.HTML)
			}
			if err := templates.ValidateFragmentHTML(rendered.HTML, "article-body"); err != nil {
				c.Fatalf("ValidateFragmentHTML failed: %v", err)
			}
		})

		c.Record("fragment_valid", true)
	})
}
