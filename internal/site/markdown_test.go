package site

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRenderMarkdownASTMediaAndHeadings(t *testing.T) {
	t.Parallel()
	staticDir := t.TempDir()
	articleDir := filepath.Join(staticDir, "img", "articles", "demo")
	if err := os.MkdirAll(articleDir, 0o755); err != nil {
		t.Fatal(err)
	}
	files := map[string]string{
		"/static/img/articles/demo/first.webp":      "h1",
		"/static/img/articles/demo/first-800.webp":  "h2",
		"/static/img/articles/demo/second.webp":     "h3",
		"/static/img/articles/demo/inline.webp":     "h4",
		"/static/img/articles/demo/clip.mp4":        "h5",
		"/static/img/articles/demo/clip-nodims.mp4": "h6",
	}
	sizes := map[string]ImageSize{
		"/static/img/articles/demo/first.webp":  {Width: 1600, Height: 900},
		"/static/img/articles/demo/second.webp": {Width: 600, Height: 400},
		"/static/img/articles/demo/inline.webp": {Width: 320, Height: 180},
		"/static/img/articles/demo/clip.mp4":    {Width: 1280, Height: 720},
	}
	opts := &MediaOptions{
		StaticDir:   staticDir,
		ImageSizes:  sizes,
		StaticFiles: files,
	}

	md := strings.Join([]string{
		"# Main Content",
		"",
		"## Main Content",
		"",
		`![Architecture's \#1 overview](/static/img/articles/demo/first.webp "Diagram title")`,
		"",
		`Architecture's \#1 [overview](https://example.com/arch)`,
		"",
		"![Second chart](/static/img/articles/demo/second.webp)",
		"",
		"Unrelated paragraph after second image.",
		"",
		"Text with ![Inline badge](/static/img/articles/demo/inline.webp) inside.",
		"",
		"![Walkthrough clip](/static/img/articles/demo/clip.mp4)",
		"",
		"![Clip without dims](/static/img/articles/demo/clip-nodims.mp4)",
		"",
		"~~deprecated~~ [Home](/articles/)",
		"",
		"```go",
		"x := \"[not-rewritten](/static/foo)\"",
		"```",
		"",
		"    indented code",
	}, "\n")

	res, err := RenderMarkdown(md, opts)
	if err != nil {
		t.Fatalf("RenderMarkdown: %v", err)
	}

	// Heading normalization shifts h1->h2, h2->h3, and avoids reserved template ID "main-content".
	if len(res.Headings) != 2 || res.Headings[0].Identifier != "main-content-1" || res.Headings[1].Identifier != "main-content-2" {
		t.Fatalf("unexpected headings: %+v", res.Headings)
	}
	if len(res.Sections) != 1 || res.Sections[0].Identifier != "main-content-1" {
		t.Fatalf("unexpected h2 sections: %+v", res.Sections)
	}
	// Image alt text in Media decodes typographer entities and Markdown escapes without leaking "rsquo" or doubling in SearchText.
	if len(res.Media) == 0 || res.Media[0][1] != "Architecture\u2019s #1 overview" {
		t.Fatalf("unexpected first media alt: %+v", res.Media)
	}
	if strings.Contains(res.SearchText, "rsquo") {
		t.Fatalf("SearchText leaked raw HTML entity name: %q", res.SearchText)
	}
	if got := strings.Count(res.SearchText, "Architecture\u2019s #1 overview"); got != 1 {
		t.Fatalf("expected image alt once in SearchText, got %d in %q", got, res.SearchText)
	}

	// First image: figure with folded caption (links preserved, alt cleared on img, kept on link, typographer & unescaped #).
	wantFirst := `<figure><a href="/static/img/articles/demo/first.webp" target="_blank" rel="noopener" aria-label="Architecture&rsquo;s #1 overview (opens the full-resolution image in a new tab)"><img decoding="async" width="1600" height="900" srcset="/static/img/articles/demo/first-800.webp 800w, /static/img/articles/demo/first.webp 1600w" sizes="` + FigureSizes + `" src="/static/img/articles/demo/first.webp" alt="" title="Diagram title"></a><figcaption>Architecture&rsquo;s #1 <a href="https://example.com/arch">overview</a></figcaption></figure>`
	if !strings.Contains(res.HTML, wantFirst) {
		t.Fatalf("missing expected first figure:\nwant: %s\ngot:\n%s", wantFirst, res.HTML)
	}

	// Second image: lazy loaded, no srcset (width 600 < 800), non-matching paragraph stays separate.
	wantSecond := `<figure><a href="/static/img/articles/demo/second.webp" target="_blank" rel="noopener" aria-label="Second chart (opens the full-resolution image in a new tab)"><img loading="lazy" decoding="async" width="600" height="400" src="/static/img/articles/demo/second.webp" alt="Second chart"></a></figure>`
	if !strings.Contains(res.HTML, wantSecond) {
		t.Fatalf("missing expected second figure:\nwant: %s\ngot:\n%s", wantSecond, res.HTML)
	}
	if !strings.Contains(res.HTML, "<p>Unrelated paragraph after second image.</p>") {
		t.Fatalf("unrelated paragraph should not be folded into figcaption:\n%s", res.HTML)
	}

	// Inline image stays inside paragraph without figure wrapper.
	wantInline := `<p>Text with <img loading="lazy" decoding="async" width="320" height="180" src="/static/img/articles/demo/inline.webp" alt="Inline badge"> inside.</p>`
	if !strings.Contains(res.HTML, wantInline) {
		t.Fatalf("missing expected inline image:\nwant: %s\ngot:\n%s", wantInline, res.HTML)
	}

	// Video promotion with and without known dimensions.
	wantVideo := `<p><video width="1280" height="720" muted loop playsinline data-autoplay controls aria-label="Walkthrough clip"><source src="/static/img/articles/demo/clip.mp4" type="video/mp4">Your browser does not support embedded video.</video></p>`
	if !strings.Contains(res.HTML, wantVideo) {
		t.Fatalf("missing expected video with dims:\nwant: %s\ngot:\n%s", wantVideo, res.HTML)
	}
	wantVideoNoDims := `<p><video muted loop playsinline data-autoplay controls aria-label="Clip without dims"><source src="/static/img/articles/demo/clip-nodims.mp4" type="video/mp4">Your browser does not support embedded video.</video></p>`
	if !strings.Contains(res.HTML, wantVideoNoDims) {
		t.Fatalf("missing expected video without dims:\nwant: %s\ngot:\n%s", wantVideoNoDims, res.HTML)
	}

	// Strikethrough uses <del>, and Markdown export rewrites only links outside fences.
	if !strings.Contains(res.HTML, "<del>deprecated</del>") {
		t.Fatalf("expected <del> for strikethrough:\n%s", res.HTML)
	}
	if !strings.Contains(res.Markdown, "[Home](https://www.fmind.dev/articles/)") {
		t.Fatalf("expected rewritten link in Markdown export:\n%s", res.Markdown)
	}
	if !strings.Contains(res.Markdown, `"[not-rewritten](/static/foo)"`) {
		t.Fatalf("fenced code link must not be rewritten:\n%s", res.Markdown)
	}
}

func TestRenderMarkdownMediaValidationErrors(t *testing.T) {
	t.Parallel()
	opts := &MediaOptions{
		StaticDir:   t.TempDir(),
		ImageSizes:  map[string]ImageSize{},
		StaticFiles: map[string]string{"/static/img/articles/demo/ok.webp": "h"},
	}

	cases := []struct {
		name    string
		md      string
		wantErr string
	}{
		{
			name:    "external image rejected",
			md:      "![Alt](https://example.com/pic.png)",
			wantErr: "must be a file under /static/img/articles/",
		},
		{
			name:    "missing image rejected",
			md:      "![Alt](/static/img/articles/demo/missing.webp)",
			wantErr: "missing body media",
		},
		{
			name:    "empty alt rejected",
			md:      "![](/static/img/articles/demo/ok.webp)",
			wantErr: "needs alt text",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, err := RenderMarkdown(tc.md, opts)
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("expected error containing %q, got %v", tc.wantErr, err)
			}
		})
	}
}

func TestRenderMarkdownTypographerAndAttributeEscaping(t *testing.T) {
	t.Parallel()
	opts := &MediaOptions{
		StaticDir:   t.TempDir(),
		ImageSizes:  map[string]ImageSize{"/static/img/articles/demo/x.webp": {Width: 640, Height: 360}},
		StaticFiles: map[string]string{"/static/img/articles/demo/x.webp": "h"},
	}
	md := strings.Join([]string{
		"## What's Next -- A... Test",
		"",
		"Use `uniqueTokenXYZ` here.",
		"",
		`![See <https://example.com/"data-x="1>](/static/img/articles/demo/x.webp)`,
	}, "\n")
	res, err := RenderMarkdown(md, opts)
	if err != nil {
		t.Fatalf("RenderMarkdown: %v", err)
	}
	if len(res.Headings) != 1 {
		t.Fatalf("expected 1 heading, got %+v", res.Headings)
	}
	gotH := res.Headings[0]
	if gotH.Label != "What\u2019s Next \u2013 A\u2026 Test" {
		t.Fatalf("decoded heading label = %q", gotH.Label)
	}
	if strings.Contains(gotH.Identifier, "rsquo") || strings.Contains(gotH.Identifier, "ndash") || strings.Contains(gotH.Identifier, "hellip") {
		t.Fatalf("heading slug leaked entity name: %q", gotH.Identifier)
	}
	if strings.Contains(res.HTML, "&amp;rsquo;") {
		t.Fatalf("aria-label double-escaped entity:\n%s", res.HTML)
	}
	if got := strings.Count(res.SearchText, "uniqueTokenXYZ"); got != 1 {
		t.Fatalf("code span counted %d times in SearchText (want 1): %q", got, res.SearchText)
	}
	if strings.Contains(res.HTML, `"data-x="`) || !strings.Contains(res.HTML, `&quot;data-x=&quot;1`) {
		t.Fatalf("autolink quote was not HTML-escaped in attribute:\n%s", res.HTML)
	}
}

func TestHeadingSlugAndRewriteMarkdownLinks(t *testing.T) {
	t.Parallel()
	if got := HeadingSlug("  Hello, World_1!  "); got != "hello-world-1" {
		t.Fatalf("HeadingSlug = %q", got)
	}
	if got := HeadingSlug("🚀✨"); got != "heading" {
		t.Fatalf("non-ASCII HeadingSlug = %q", got)
	}
	if got := RewriteMarkdownLinks("", "https://www.fmind.dev"); got != "" {
		t.Fatalf("empty RewriteMarkdownLinks = %q", got)
	}
	in := "~~~\n[a](/b)\n~~~\n[c](/d)"
	want := "~~~\n[a](/b)\n~~~\n[c](https://www.fmind.dev/d)"
	if got := RewriteMarkdownLinks(in, "https://www.fmind.dev"); got != want {
		t.Fatalf("RewriteMarkdownLinks:\ngot:  %q\nwant: %q", got, want)
	}
	nested := "```\n```go\n[stay](/relative)\n```\n[out](/outside)"
	wantNested := "```\n```go\n[stay](/relative)\n```\n[out](https://www.fmind.dev/outside)"
	if got := RewriteMarkdownLinks(nested, "https://www.fmind.dev"); got != wantNested {
		t.Fatalf("RewriteMarkdownLinks closed fence on info-string line:\ngot:  %q\nwant: %q", got, wantNested)
	}
}
