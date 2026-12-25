package site

import (
	"encoding/json/v2"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
)

func mustUnmarshalJSONLD(t *testing.T, raw string) []map[string]any {
	t.Helper()
	var doc struct {
		Context string           `json:"@context"`
		Graph   []map[string]any `json:"@graph"`
	}
	if err := json.Unmarshal([]byte(raw), &doc); err != nil {
		t.Fatalf("invalid JSON-LD: %v\n%s", err, raw)
	}
	if doc.Context != "https://schema.org" || len(doc.Graph) < 2 {
		t.Fatalf("unexpected JSON-LD graph: context=%q len=%d", doc.Context, len(doc.Graph))
	}
	return doc.Graph
}

func TestStructuredDataAndPagesMetadata(t *testing.T) {
	t.Parallel()
	root := repoRoot(t)
	staticDir := filepath.Join(root, "static")
	assets, err := LoadApplicationAssets(staticDir)
	if err != nil {
		t.Fatalf("LoadApplicationAssets: %v", err)
	}
	if got := assets.StylesheetURL(); !strings.HasPrefix(got, StylesheetPath+"?v=") {
		t.Fatalf("StylesheetURL = %q", got)
	}

	homeLD := BuildHomeStructuredData(SiteMetadata, IdentityGraph())
	homeGraph := mustUnmarshalJSONLD(t, homeLD)
	if homeGraph[len(homeGraph)-1]["@type"] != "ProfilePage" {
		t.Fatalf("expected ProfilePage node in home JSON-LD, got %v", homeGraph[len(homeGraph)-1]["@type"])
	}
	homeMeta := HomeMetadata()
	if !homeMeta.IsHome || !homeMeta.InstantScroll || homeMeta.Canonical != SiteMetadata.SiteURL+"/" {
		t.Fatalf("unexpected HomeMetadata: %+v", homeMeta)
	}

	// Verify static page metadata helpers & structured data graphs.
	connectMeta, connectLD := ConnectMetadata(assets.ImageSizes)
	agentsMeta, agentsLD := AgentsMetadata(assets.ImageSizes)
	privacyMeta, privacyLD := PrivacyMetadata(assets.ImageSizes)
	scanMeta, scanLD := ScanMetadata(assets.ImageSizes)
	newsMeta, newsLD := NewsIndexMetadata(assets.ImageSizes)
	sitesMeta, sitesLD := SiteIndexMetadata(assets.ImageSizes)
	staticPages := []struct {
		name    string
		meta    PageMetadata
		ld      string
		noIndex bool
		wantURL string
	}{
		{"connect", connectMeta, connectLD, false, ConnectURL},
		{"agents", agentsMeta, agentsLD, false, SiteMetadata.SiteURL + "/agents"},
		{"privacy", privacyMeta, privacyLD, false, SiteMetadata.SiteURL + "/privacy"},
		{"scan", scanMeta, scanLD, true, SiteMetadata.SiteURL + "/scan"},
		{"news-index", newsMeta, newsLD, false, SiteMetadata.SiteURL + "/news/"},
		{"sites-index", sitesMeta, sitesLD, false, SiteMetadata.SiteURL + "/sites/"},
	}
	for _, tc := range staticPages {
		if tc.meta.Canonical != tc.wantURL || tc.meta.NoIndex != tc.noIndex {
			t.Errorf("%s metadata mismatch: canonical=%q noIndex=%v", tc.name, tc.meta.Canonical, tc.meta.NoIndex)
		}
		mustUnmarshalJSONLD(t, tc.ld)
	}

	// Verify NotFoundMetadata.
	nf := NotFoundMetadata()
	if !nf.NoIndex || nf.Canonical != "" {
		t.Fatalf("unexpected NotFoundMetadata: %+v", nf)
	}

	// Verify SiteStructuredData & SitePageMetadata.
	if len(SitePages) == 0 {
		t.Fatal("expected at least one SitePage")
	}
	siteLD := SiteStructuredData(SitePages[0], assets.ImageSizes)
	siteGraph := mustUnmarshalJSONLD(t, siteLD)
	if siteGraph[len(siteGraph)-1]["@type"] != "WebApplication" {
		t.Fatalf("expected WebApplication node, got %v", siteGraph[len(siteGraph)-1]["@type"])
	}
	spMeta := SitePageMetadata(SitePages[0])
	if spMeta.Canonical != SitePages[0].URL || !spMeta.InstantScroll {
		t.Fatalf("unexpected SitePageMetadata: %+v", spMeta)
	}

	// Verify ArticleStructuredData, ArticleMetadata, and ArticleIndexMetadata variants.
	col, err := LoadArticles(filepath.Join(root, "content/articles"), staticDir, assets.ImageSizes, assets.Files)
	if err != nil {
		t.Fatalf("LoadArticles: %v", err)
	}
	pub := VisibleArticles(col.All, false)
	if len(pub) < 2 {
		t.Fatalf("expected at least 2 public articles, got %d", len(pub))
	}
	artLD := ArticleStructuredData(pub[0], assets.ImageSizes)
	artGraph := mustUnmarshalJSONLD(t, artLD)
	if artGraph[len(artGraph)-1]["@type"] != "BlogPosting" {
		t.Fatalf("expected BlogPosting node, got %v", artGraph[len(artGraph)-1]["@type"])
	}
	artMeta := ArticleMetadata(&pub[0])
	if artMeta.Kind != "article" || artMeta.Canonical != pub[0].URL {
		t.Fatalf("unexpected ArticleMetadata: %+v", artMeta)
	}
	if artMeta.Article.HTML != "" || artMeta.Article.Markdown != "" || artMeta.Article.SearchText != "" {
		t.Fatalf("ArticleMetadata must strip body fields from retained Article copy")
	}

	idx := NewSearchIndex(pub)
	for _, hit := range idx.Search(pub[0].Title) {
		if hit.HTML != "" || hit.Markdown != "" || hit.SearchText != "" {
			t.Fatalf("SearchIndex.Search must strip body fields from %q", hit.Slug)
		}
	}
	idxLD := ArticleIndexStructuredData(assets.ImageSizes)
	mustUnmarshalJSONLD(t, idxLD)

	browseView := ArticleIndexData(pub, idx, "", "")
	browseMeta := ArticleIndexMetadata(browseView)
	if browseMeta.NoIndex || browseMeta.PreloadImage == "" {
		t.Fatalf("unexpected browse ArticleIndexMetadata: %+v", browseMeta)
	}

	tagView := ArticleIndexData(pub, idx, "agent", "")
	tagMeta := ArticleIndexMetadata(tagView)
	if !strings.HasPrefix(tagMeta.Title, "Agent Articles |") || tagMeta.NoIndex {
		t.Fatalf("unexpected tag ArticleIndexMetadata: %+v", tagMeta)
	}

	searchView := ArticleIndexData(pub, idx, "", "agents")
	searchMeta := ArticleIndexMetadata(searchView)
	if !strings.HasPrefix(searchMeta.Title, "Search: agents |") || !searchMeta.NoIndex {
		t.Fatalf("unexpected search ArticleIndexMetadata: %+v", searchMeta)
	}

	bothView := ArticleIndexData(pub, idx, "agent", "agents")
	bothMeta := ArticleIndexMetadata(bothView)
	if !strings.HasPrefix(bothMeta.Title, "Search: agents (Agent) |") || !bothMeta.NoIndex {
		t.Fatalf("unexpected search+tag ArticleIndexMetadata: %+v", bothMeta)
	}
}

func TestPublicationsMarkdownRelatedAndTags(t *testing.T) {
	t.Parallel()
	root := repoRoot(t)
	staticDir := filepath.Join(root, "static")
	assets, err := LoadApplicationAssets(staticDir)
	if err != nil {
		t.Fatalf("LoadApplicationAssets: %v", err)
	}
	col, err := LoadArticles(filepath.Join(root, "content/articles"), staticDir, assets.ImageSizes, assets.Files)
	if err != nil {
		t.Fatalf("LoadArticles: %v", err)
	}
	pub := VisibleArticles(col.All, false)

	// Tag ordering places canonical tags first, then unknown tags lexicographically.
	names := TagNames()
	if len(names) != len(Tags) || names[0] != "Agent" {
		t.Fatalf("unexpected TagNames: %v", names)
	}
	sorted := SortTags([]string{"Zebra", "Guide", "Alpha", "Agent"})
	wantSorted := []string{"Agent", "Guide", "Alpha", "Zebra"}
	if diff := cmp.Diff(wantSorted, sorted); diff != "" {
		t.Fatalf("SortTags mismatch (-want +got):\n%s", diff)
	}

	// RelatedArticles excludes current slug and caps at RelatedArticleCount.
	relIdx := RelatedArticleIndex(pub)
	rel := relIdx[pub[0].Slug]
	if len(rel) == 0 || len(rel) > RelatedArticleCount {
		t.Fatalf("unexpected related count: %d", len(rel))
	}
	for _, r := range rel {
		if r.Slug == pub[0].Slug {
			t.Fatalf("RelatedArticles included current article %q", pub[0].Slug)
		}
		if r.HTML != "" || r.Markdown != "" || r.SearchText != "" {
			t.Fatalf("RelatedArticles must strip body fields from %q", r.Slug)
		}
	}

	// ArticleSections, Markdown exports, llms.txt, llms-full.txt, and RenderHomeMarkdown.
	secs := ArticleSections(pub[0])
	if len(secs) != len(pub[0].Headings) {
		t.Fatalf("ArticleSections len = %d, want %d", len(secs), len(pub[0].Headings))
	}
	mdIdx := ArticleMarkdownIndex(pub)
	if !strings.HasPrefix(mdIdx[pub[0].Slug], "# "+pub[0].Title) {
		t.Fatalf("unexpected article Markdown prefix for %q", pub[0].Slug)
	}

	llms := RenderLLMSTxt(pub)
	if !strings.Contains(llms, "## Machine-readable portfolio") || !strings.Contains(llms, pub[0].URL) {
		t.Fatalf("llms.txt missing expected sections")
	}
	llmsFull := RenderLLMSFull(llms, pub[:2], mdIdx)
	if !strings.Contains(llmsFull, "## Full articles") || !strings.Contains(llmsFull, pub[1].Title) {
		t.Fatalf("llms-full.txt missing full article content")
	}

	homeMD := RenderHomeMarkdown(ArticleSummaries(pub[:2]))
	for _, heading := range []string{"# " + SiteMetadata.Name, "## Expertise", "## Articles", "## Services"} {
		if !strings.Contains(string(homeMD), heading) {
			t.Fatalf("RenderHomeMarkdown missing %q", heading)
		}
	}
}

func TestNewsIndexNeighborsMarkdownAndSearch(t *testing.T) {
	t.Parallel()
	mkEdition := func(slug, updated, itemTitle string) NewsEdition {
		t.Helper()
		raw := "+++\nupdated = \"" + updated + "\"\n+++\n\n" +
			"- [" + itemTitle + "](https://example.com/" + slug + "): Short summary about " + itemTitle + ".\n"
		ed, err := ParseEdition(slug, raw)
		if err != nil {
			t.Fatalf("ParseEdition(%q): %v", slug, err)
		}
		return ed
	}

	editions := []NewsEdition{
		mkEdition("2026-06-15", "2026-06-15T03:00:00Z", "Agent Routing"),
		mkEdition("2026-06-12", "2026-06-13", "Compiler Passes"),
		mkEdition("2026-05-01", "2026-05-01", "Archive Entry"),
	}

	// Empty SplitNewsIndex returns zero value.
	if empty := SplitNewsIndex(nil); empty.Latest != nil || len(empty.Recent) != 0 || len(empty.Archive) != 0 {
		t.Fatalf("SplitNewsIndex(nil) = %+v", empty)
	}

	// ParseEdition normalizes uppercase, trailing dot, www prefix, and port in Domain.
	normEd, err := ParseEdition("2026-06-16", "- [Norm](https://WWW.Example.COM:443/post): Normalizes domain consistently.\n")
	if err != nil {
		t.Fatalf("ParseEdition domain normalization failed: %v", err)
	}
	if normEd.Items[0].Domain != "example.com" {
		t.Fatalf("Domain = %q, want example.com", normEd.Items[0].Domain)
	}

	idx := SplitNewsIndex(editions)
	if idx.Latest == nil || idx.Latest.Slug != "2026-06-15" || len(idx.Recent) != 1 || len(idx.Archive) != 1 || idx.Archive[0].Month != "May 2026" {
		t.Fatalf("unexpected SplitNewsIndex: %+v", idx)
	}

	adj := AdjacentEditions(editions)
	if adj["2026-06-15"].Newer != nil || adj["2026-06-15"].Older.Slug != "2026-06-12" {
		t.Fatalf("unexpected newest neighbor: %+v", adj["2026-06-15"])
	}
	if adj["2026-06-12"].Newer.Slug != "2026-06-15" || adj["2026-06-12"].Older.Slug != "2026-05-01" {
		t.Fatalf("unexpected middle neighbors: %+v", adj["2026-06-12"])
	}
	if adj["2026-05-01"].Older != nil || adj["2026-05-01"].Newer.Slug != "2026-06-12" {
		t.Fatalf("unexpected oldest neighbor: %+v", adj["2026-05-01"])
	}

	if got := editions[0].Path(); got != "/news/2026-06-15/" {
		t.Fatalf("NewsEdition.Path = %q", got)
	}
	edMeta := NewsEditionMetadata(editions[0])
	if !edMeta.NoIndex || edMeta.Canonical != editions[0].URL() {
		t.Fatalf("unexpected NewsEditionMetadata: %+v", edMeta)
	}

	mdWithStamp := RenderNewsMarkdown(editions[0])
	if !strings.Contains(mdWithStamp, "- Updated: 2026-06-15T03:00:00Z") {
		t.Fatalf("expected UTC timestamp updated label:\n%s", mdWithStamp)
	}
	mdWithDate := RenderNewsMarkdown(editions[1])
	if !strings.Contains(mdWithDate, "- Updated: 2026-06-13\n") {
		t.Fatalf("expected date-only updated label:\n%s", mdWithDate)
	}

	// RenderNewsIndexMarkdown exercises both main entries and "Older editions" overflow.
	many := make([]NewsEdition, 0, FeedEditionLimit+2)
	for i := range FeedEditionLimit + 2 {
		day := time.Date(2026, 6, 30, 0, 0, 0, 0, time.UTC).AddDate(0, 0, -i)
		slug := day.Format("2006-01-02")
		many = append(many, mkEdition(slug, slug, "Item "+slug))
	}
	idxMD := RenderNewsIndexMarkdown(many)
	if !strings.Contains(idxMD, "## Older editions") {
		t.Fatalf("expected Older editions section in RenderNewsIndexMarkdown")
	}

	q := "agent"
	page, total := SearchNewsPage(editions, &q, "agents", "article", 0, 5)
	if total != 1 || len(page) != 1 || page[0].Slug != "2026-06-15" {
		t.Fatalf("SearchNewsPage = (%+v, %d), want 1 match", page, total)
	}
	if filtered, n := SearchNewsPage(editions, nil, "agents", "video", 0, 5); n != 0 || len(filtered) != 0 {
		t.Fatalf("expected 0 video matches, got (%+v, %d)", filtered, n)
	}
	if neg, n := SearchNewsPage(editions, &q, "agents", "article", -5, 5); n != 1 || len(neg) != 1 || neg[0].Slug != "2026-06-15" {
		t.Fatalf("SearchNewsPage negative offset = (%+v, %d), want 1 match", neg, n)
	}
}

func TestValidateStaticManifestCases(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	filePath := filepath.Join(dir, "sample.txt")
	if err := os.WriteFile(filePath, []byte("hello"), 0o600); err != nil {
		t.Fatal(err)
	}
	files := map[string]string{"/static/sample.txt": filePath}

	valid := map[string]ManifestEntry{
		"/static/sample.txt": {Hash: "01234567", Size: 5},
	}
	if err := validateStaticManifest("manifest.json", dir, valid, files); err != nil {
		t.Fatalf("valid manifest failed: %v", err)
	}

	badCases := []struct {
		name    string
		entries map[string]ManifestEntry
	}{
		{"wrong count", map[string]ManifestEntry{}},
		{"unknown route", map[string]ManifestEntry{"/static/other.txt": {Hash: "01234567", Size: 5}}},
		{"bad hash", map[string]ManifestEntry{"/static/sample.txt": {Hash: "ZZZZZZZZ", Size: 5}}},
		{"wrong size", map[string]ManifestEntry{"/static/sample.txt": {Hash: "01234567", Size: 99}}},
		{"half-zero dimensions", map[string]ManifestEntry{"/static/sample.txt": {Hash: "01234567", Size: 5, Width: 100, Height: 0}}},
	}
	for _, tc := range badCases {
		if err := validateStaticManifest("manifest.json", dir, tc.entries, files); err == nil {
			t.Errorf("%s: expected error, got nil", tc.name)
		}
	}
}
