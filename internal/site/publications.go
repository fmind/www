package site

import (
	"errors"
	"fmt"
	"html"
	"io"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/jsonschema-go/jsonschema"
	xhtml "golang.org/x/net/html"
)

const (
	// AtomFullContentLimit caps full-HTML entries in /articles/feed.xml.
	AtomFullContentLimit = 15
	// RelatedArticleCount sets the number of related articles shown per article.
	RelatedArticleCount = 3
)

var xmlTextReplacer = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;")

func escapeXMLText(s string) string {
	return xmlTextReplacer.Replace(s)
}

func writeXMLElem(b *strings.Builder, indent, name, text string) {
	b.WriteString(indent)
	b.WriteByte('<')
	b.WriteString(name)
	b.WriteByte('>')
	b.WriteString(escapeXMLText(text))
	b.WriteString("</")
	b.WriteString(name)
	b.WriteString(">\n")
}

func writeAtomHeader(b *strings.Builder, title, pagePath, feedPath string, updated time.Time, subtitle string, includeMedia bool) {
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>` + "\n")
	if includeMedia {
		b.WriteString(`<feed xmlns:media="http://search.yahoo.com/mrss/" xmlns="http://www.w3.org/2005/Atom">` + "\n")
	} else {
		b.WriteString(`<feed xmlns="http://www.w3.org/2005/Atom">` + "\n")
	}
	writeXMLElem(b, "  ", "title", title)
	if subtitle != "" {
		writeXMLElem(b, "  ", "subtitle", subtitle)
	}
	writeXMLElem(b, "  ", "id", SiteMetadata.SiteURL+pagePath)
	writeXMLElem(b, "  ", "updated", UTCStamp(updated))
	fmt.Fprintf(b, "  <link href=\"%s\" rel=\"self\" type=\"application/atom+xml\" />\n", html.EscapeString(SiteMetadata.SiteURL+feedPath))
	fmt.Fprintf(b, "  <link href=\"%s\" rel=\"alternate\" type=\"text/html\" />\n", html.EscapeString(SiteMetadata.SiteURL+pagePath))
	writeXMLElem(b, "  ", "icon", SiteMetadata.SiteURL+"/static/img/favicons/icon-192.png")
	b.WriteString("  <author>\n")
	writeXMLElem(b, "    ", "name", SiteMetadata.Name)
	writeXMLElem(b, "    ", "uri", SiteMetadata.SiteURL+"/")
	b.WriteString("  </author>\n")
}

func absoluteSrcset(candidates string) string {
	parts := strings.Split(candidates, ",")
	for i, part := range parts {
		c := strings.TrimSpace(part)
		if strings.HasPrefix(c, "/") && !strings.HasPrefix(c, "//") {
			c = SiteMetadata.SiteURL + c
		}
		parts[i] = c
	}
	return strings.Join(parts, ", ")
}

func rewriteStartTagAttrs(tok *xhtml.Token, fragmentBase string) bool {
	changed := false
	for i := range tok.Attr {
		k := strings.ToLower(tok.Attr[i].Key)
		v := tok.Attr[i].Val
		switch k {
		case "href", "src":
			if strings.HasPrefix(v, "/") && !strings.HasPrefix(v, "//") {
				tok.Attr[i].Val = SiteMetadata.SiteURL + v
				changed = true
			} else if k == "href" && fragmentBase != "" && strings.HasPrefix(v, "#") {
				tok.Attr[i].Val = fragmentBase + v
				changed = true
			}
		case "srcset":
			if updated := absoluteSrcset(v); updated != v {
				tok.Attr[i].Val = updated
				changed = true
			}
		}
	}
	return changed
}

// AbsoluteArticleHTML rewrites root-relative href/src/srcset and #fragment links strictly inside HTML start tags.
func AbsoluteArticleHTML(body, fragmentBase string) string {
	z := xhtml.NewTokenizer(strings.NewReader(body))
	var b strings.Builder
	for {
		tt := z.Next()
		if tt == xhtml.ErrorToken {
			if !errors.Is(z.Err(), io.EOF) {
				b.Write(z.Raw())
			}
			break
		}
		if tt == xhtml.StartTagToken || tt == xhtml.SelfClosingTagToken {
			tok := z.Token()
			if rewriteStartTagAttrs(&tok, fragmentBase) {
				b.WriteString(tok.String())
				continue
			}
		}
		b.Write(z.Raw())
	}
	return b.String()
}

// RenderAtomFeed renders the /articles/feed.xml Atom feed.
func RenderAtomFeed(articles []Article) string {
	updated := time.Date(1970, 1, 1, 0, 0, 0, 0, time.UTC)
	for _, a := range articles {
		if a.ModifiedDate().After(updated) {
			updated = a.ModifiedDate()
		}
	}
	var b strings.Builder
	writeAtomHeader(&b, "Fmind articles", "/articles/", "/articles/feed.xml", updated, "", true)
	for i, a := range articles {
		b.WriteString("  <entry>\n")
		writeXMLElem(&b, "    ", "title", a.Title)
		writeXMLElem(&b, "    ", "id", a.URL)
		writeXMLElem(&b, "    ", "published", UTCStamp(a.Date))
		writeXMLElem(&b, "    ", "updated", UTCStamp(a.ModifiedDate()))
		fmt.Fprintf(&b, "    <link href=\"%s\" rel=\"alternate\" type=\"text/html\" />\n", html.EscapeString(a.URL))
		fmt.Fprintf(&b, "    <media:thumbnail url=\"%s\" />\n", html.EscapeString(a.CardImageURL))
		for _, tag := range a.Tags {
			fmt.Fprintf(&b, "    <category term=\"%s\" scheme=\"%s\" label=\"%s\" />\n", html.EscapeString(tag), html.EscapeString(SiteMetadata.SiteURL+"/articles/?tag="), html.EscapeString(tag))
		}
		if i < AtomFullContentLimit {
			body := AbsoluteArticleHTML(a.HTML, a.URL)
			fmt.Fprintf(&b, "    <content type=\"html\">%s</content>\n", escapeXMLText(body))
		}
		fmt.Fprintf(&b, "    <summary type=\"text\">%s</summary>\n", escapeXMLText(a.Description))
		b.WriteString("  </entry>\n")
	}
	b.WriteString("</feed>\n")
	return b.String()
}

// RenderSitemap renders /sitemap.xml.
func RenderSitemap(articles []Article, newsModified *time.Time) string {
	var articlesMod *time.Time
	for i := range articles {
		m := articles[i].ModifiedDate()
		if articlesMod == nil || m.After(*articlesMod) {
			v := m
			articlesMod = &v
		}
	}
	type entry struct {
		loc string
		mod *time.Time
	}
	locs := make([]entry, 0, 7+len(SitePages)+len(articles))
	locs = append(locs,
		entry{SiteMetadata.SiteURL + "/", nil},
		entry{SiteMetadata.SiteURL + "/articles/", articlesMod},
		entry{SiteMetadata.SiteURL + "/news/", newsModified},
		entry{SiteMetadata.SiteURL + "/connect", nil},
		entry{SiteMetadata.SiteURL + "/privacy", nil},
		entry{SiteMetadata.SiteURL + "/agents", nil},
		entry{SiteMetadata.SiteURL + "/sites/", nil},
	)
	for _, p := range SitePages {
		locs = append(locs, entry{p.URL, nil})
	}
	for i := range articles {
		m := articles[i].ModifiedDate()
		locs = append(locs, entry{articles[i].URL, &m})
	}

	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>` + "\n")
	b.WriteString(`<urlset xmlns="http://www.sitemaps.org/schemas/sitemap/0.9">` + "\n")
	for _, e := range locs {
		b.WriteString("  <url>\n")
		writeXMLElem(&b, "    ", "loc", e.loc)
		if e.mod != nil {
			writeXMLElem(&b, "    ", "lastmod", e.mod.UTC().Format("2006-01-02"))
		}
		b.WriteString("  </url>\n")
	}
	b.WriteString("</urlset>\n")
	return b.String()
}

// RenderLLMSTxt renders /llms.txt.
func RenderLLMSTxt(articles []Article) string {
	lines := make([]string, 0, 64+len(Services)+len(SiteMetadata.Socials)+len(YouTubeSeries)+len(Expertise)+len(SitePages)+len(articles)+len(Papers))
	lines = append(lines,
		fmt.Sprintf("# %s — %s", SiteMetadata.Name, SiteMetadata.AlternateName),
		"",
		"> "+SiteMetadata.HeadlinePrimary,
		"> "+SiteMetadata.HeadlineSecondary,
		"",
		SiteMetadata.Description,
		"",
		"## Services and contact",
		"",
		fmt.Sprintf("Based in %s.", SiteMetadata.WorkLocation),
		"",
	)
	for _, s := range Services {
		lines = append(lines, fmt.Sprintf("- **%s**: %s %s. [%s](%s)", s.Title, s.Description, s.Badge, s.CTAText, s.CTAURL))
	}
	lines = append(lines,
		"",
		fmt.Sprintf("- [Professional profile and experience](%s/#about)", SiteMetadata.SiteURL),
		"",
		"## Channels",
		"",
	)
	for _, s := range SiteMetadata.Socials {
		lines = append(lines, fmt.Sprintf("- [%s](%s)", s.Name, s.URL))
	}
	for _, p := range YouTubeSeries {
		lines = append(lines, fmt.Sprintf("- [%s](%s): %s", p.Title, p.URL, p.Description))
	}
	lines = append(lines,
		"",
		"## Machine-readable portfolio",
		"",
		fmt.Sprintf("- [Connect](%s/connect): LinkedIn, a downloadable contact card, and the full website.", SiteMetadata.SiteURL),
		fmt.Sprintf("- [Agent guide](%s/agents): Connection instructions, tool examples, and data boundaries.", SiteMetadata.SiteURL),
		fmt.Sprintf("- [API catalog](%s/.well-known/api-catalog): Public API discovery.", SiteMetadata.SiteURL),
		fmt.Sprintf("- [Agent skill](%s/.well-known/agent-skills/index.json): Research articles and compare hosting or MCP context-cost scenarios.", SiteMetadata.SiteURL),
		fmt.Sprintf("- [MCP server](%s/agents#mcp): Read-only portfolio tools, resources, and prompts at `%s/mcp` (Streamable HTTP, POST only).", SiteMetadata.SiteURL, SiteMetadata.SiteURL),
		fmt.Sprintf("- [JSON profile](%s/api/profile): Canonical portfolio and article index.", SiteMetadata.SiteURL),
		fmt.Sprintf("- [Profile schema](%s/api/profile/schema.json): JSON Schema for validating the profile response.", SiteMetadata.SiteURL),
		fmt.Sprintf("- [JSON news](%s/api/news): Curated daily tech news archive as JSON.", SiteMetadata.SiteURL),
		fmt.Sprintf("- [News schema](%s/api/news/schema.json): JSON Schema for validating the news response.", SiteMetadata.SiteURL),
		fmt.Sprintf("- [MCP discovery](%s/.well-known/mcp/server-card.json): Available tools, prompts, and portfolio resource URI.", SiteMetadata.SiteURL),
		fmt.Sprintf("- [Bulk article export](%s/llms-full.txt): This index plus every public article in Markdown. Use only when you need the whole collection and your reader can handle its size; otherwise search and read individual articles.", SiteMetadata.SiteURL),
		fmt.Sprintf("- Article source: append `.md` to any article slug (%s/articles/<slug>.md) for its raw Markdown.", SiteMetadata.SiteURL),
		"- If your reader rejects `text/markdown`, read the regular article URL as HTML; the full article requires no JavaScript.",
		fmt.Sprintf("- [Atom feed](%s/articles/feed.xml): Reverse-chronological publication feed.", SiteMetadata.SiteURL),
		fmt.Sprintf("- [News](%s/news/): Daily curated links, one page per day; request `Accept: text/markdown` on `/news/` or append `.md` to an edition (`%s/news/<YYYY-MM-DD>.md`) for Markdown.", SiteMetadata.SiteURL, SiteMetadata.SiteURL),
		fmt.Sprintf("- [News feed](%s%s): Atom feed with one entry per daily edition.", SiteMetadata.SiteURL, NewsFeedPath),
		fmt.Sprintf("- [Sitemap](%s/sitemap.xml): Canonical hosted pages.", SiteMetadata.SiteURL),
		"",
		"## Expertise",
		"",
	)
	for _, c := range Expertise {
		lines = append(lines, fmt.Sprintf("- **%s**: %s", c.Title, c.Description))
	}
	lines = append(lines, "", "## Sites", "")
	for _, p := range SitePages {
		lines = append(lines, fmt.Sprintf("- [%s](%s): %s", p.Title, p.URL, p.Description))
	}
	lines = append(lines, "", "## Articles", "")
	for _, a := range articles {
		lines = append(lines, fmt.Sprintf("- [%s](%s): %s ([Markdown](%s))", a.Title, a.URL, a.Description, a.MarkdownURL()))
	}
	lines = append(lines, "", "## Optional", "", fmt.Sprintf("- [PhD thesis](%s): %s", PhDThesis.URL, PhDThesis.Title))
	for _, p := range Papers {
		lines = append(lines, fmt.Sprintf("- [%s](%s): %s", p.Title, p.URL, p.Venue))
	}
	return strings.Join(lines, "\n") + "\n"
}

// RenderLLMSFull renders /llms-full.txt.
func RenderLLMSFull(index string, articles []Article, mdBySlug map[string]string) string {
	var b strings.Builder
	b.WriteString(index)
	b.WriteString("\n## Full articles\n")
	for _, a := range articles {
		b.WriteByte('\n')
		b.WriteString(mdBySlug[a.Slug])
		b.WriteByte('\n')
	}
	return b.String()
}

// RelatedArticles returns up to RelatedArticleCount articles sharing the most tags with current.
func RelatedArticles(current Article, articles []Article) []Article {
	cands := make([]Article, 0, len(articles))
	for _, a := range articles {
		if a.Slug != current.Slug {
			cands = append(cands, a.withoutBodies())
		}
	}
	overlap := func(a Article) int {
		n := 0
		for _, t := range a.Tags {
			if slices.Contains(current.Tags, t) {
				n++
			}
		}
		return n
	}
	slices.SortStableFunc(cands, func(a, b Article) int {
		return overlap(b) - overlap(a)
	})
	if len(cands) > RelatedArticleCount {
		cands = cands[:RelatedArticleCount]
	}
	return cands
}

// RelatedArticleIndex precomputes related articles for every slug.
func RelatedArticleIndex(articles []Article) map[string][]Article {
	out := make(map[string][]Article, len(articles))
	for _, a := range articles {
		out[a.Slug] = RelatedArticles(a, articles)
	}
	return out
}

// ArticleIndexData builds the view for /articles/ honoring tag and search query.
func ArticleIndexData(articles []Article, index *SearchIndex, requestedTag, requestedQuery string) ArticleIndexView {
	tagSet := make(map[string]struct{})
	for _, a := range articles {
		for _, t := range a.Tags {
			tagSet[t] = struct{}{}
		}
	}
	rawTags := make([]string, 0, len(tagSet))
	for t := range tagSet {
		rawTags = append(rawTags, t)
	}
	tags := SortTags(rawTags)
	activeTag := ""
	for _, t := range tags {
		if strings.EqualFold(t, requestedTag) {
			activeTag = t
			break
		}
	}
	matchesTag := func(a Article) bool {
		return activeTag == "" || slices.Contains(a.Tags, activeTag)
	}
	query := NormalizeSearchQuery(requestedQuery)
	if query != "" {
		var results []Article
		for _, a := range index.Search(query) {
			if matchesTag(a) {
				results = append(results, a)
			}
		}
		return ArticleIndexView{
			Query:     query,
			ActiveTag: activeTag,
			Tags:      tags,
			Results:   results,
		}
	}
	var years []ArticleYear
	for _, a := range articles {
		if !matchesTag(a) {
			continue
		}
		y := a.Date.Year()
		if len(years) == 0 || years[len(years)-1].Year != y {
			years = append(years, ArticleYear{Year: y})
		}
		last := &years[len(years)-1]
		last.Articles = append(last.Articles, a)
	}
	return ArticleIndexView{
		ActiveTag: activeTag,
		Tags:      tags,
		Years:     years,
	}
}

// RenderArticleMarkdown renders an article's canonical Markdown export.
func RenderArticleMarkdown(a Article) string {
	lines := []string{
		"# " + a.Title,
		"",
		"> " + a.Description,
		"",
		fmt.Sprintf("- Author: [%s (%s)](%s/)", SiteMetadata.Name, SiteMetadata.AlternateName, SiteMetadata.SiteURL),
		"- Published: " + a.Date.Format("2006-01-02"),
	}
	if a.ModifiedDate().After(a.Date) {
		lines = append(lines, "- Updated: "+a.ModifiedDate().Format("2006-01-02"))
	}
	lines = append(lines,
		fmt.Sprintf("- Reading time: %d min", a.ReadingMinutes),
		"- Tags: "+strings.Join(a.Tags, ", "),
		"- URL: "+a.URL,
		"",
		a.Markdown,
	)
	return strings.Join(lines, "\n") + "\n"
}

// ArticleMarkdownIndex precomputes Markdown exports for every article slug.
func ArticleMarkdownIndex(articles []Article) map[string]string {
	out := make(map[string]string, len(articles))
	for _, a := range articles {
		out[a.Slug] = RenderArticleMarkdown(a)
	}
	return out
}

// PortfolioSnapshot builds the canonical Portfolio struct.
func PortfolioSnapshot(articles []ArticleSummary) Portfolio {
	return Portfolio{
		Metadata:        SiteMetadata,
		Biography:       Biography,
		Leadership:      Leadership,
		Expertise:       Expertise,
		Experience:      Experiences,
		Certifications:  Badges,
		Specializations: Specializations,
		Thesis:          PhDThesis,
		Papers:          Papers,
		Tags:            Tags,
		Articles:        articles,
		SitePages:       SitePages,
		OpenSource:      OpenSource,
		YouTubeSeries:   YouTubeSeries,
		Services:        Services,
	}
}

// RenderProfileJSON renders /api/profile.
func RenderProfileJSON(articles []ArticleSummary) ([]byte, error) {
	return marshalPrettyJSON(PortfolioSnapshot(articles))
}

func normalizeSchemaArrays(s *jsonschema.Schema) {
	if s == nil {
		return
	}
	if len(s.Types) == 2 &&
		((s.Types[0] == "null" && s.Types[1] == "array") || (s.Types[0] == "array" && s.Types[1] == "null")) {
		s.Types = nil
		s.Type = "array"
	}
	for _, prop := range s.Properties {
		normalizeSchemaArrays(prop)
	}
	for _, def := range s.Defs {
		normalizeSchemaArrays(def)
	}
	for _, def := range s.Definitions {
		normalizeSchemaArrays(def)
	}
	normalizeSchemaArrays(s.Items)
	normalizeSchemaArrays(s.AdditionalProperties)
	for _, sub := range s.AnyOf {
		normalizeSchemaArrays(sub)
	}
	for _, sub := range s.OneOf {
		normalizeSchemaArrays(sub)
	}
	for _, sub := range s.AllOf {
		normalizeSchemaArrays(sub)
	}
}

func renderSchemaFor[T any](id string) ([]byte, error) {
	schema, err := jsonschema.For[T](nil)
	if err != nil {
		return nil, fmt.Errorf("derive schema %s: %w", id, err)
	}
	schema.Schema = "https://json-schema.org/draft/2020-12/schema"
	schema.ID = id
	normalizeSchemaArrays(schema)
	return marshalPrettyJSON(schema)
}

// RenderProfileSchema renders /api/profile/schema.json.
func RenderProfileSchema() ([]byte, error) {
	return renderSchemaFor[Portfolio](SiteMetadata.SiteURL + "/api/profile/schema.json")
}

// RenderNewsSchema renders /api/news/schema.json.
func RenderNewsSchema() ([]byte, error) {
	return renderSchemaFor[NewsArchive](SiteMetadata.SiteURL + "/api/news/schema.json")
}

// ArticleSections lists every anchored heading generated for an article.
func ArticleSections(a Article) []ArticleSectionLink {
	out := make([]ArticleSectionLink, len(a.Headings))
	for i, h := range a.Headings {
		out[i] = ArticleSectionLink{Title: h.Label, URL: a.URL + "#" + h.Identifier}
	}
	return out
}

func appendMDLine(lines *[]string, indent, label, val string) {
	if val != "" {
		*lines = append(*lines, indent+"- "+label+": "+val)
	}
}

func appendMDStrings(lines *[]string, indent, label string, vals []string) {
	if len(vals) == 0 {
		return
	}
	*lines = append(*lines, indent+"- "+label+":")
	for _, v := range vals {
		if v != "" {
			*lines = append(*lines, indent+"  - "+v)
		}
	}
}

// RenderHomeMarkdown renders the complete public portfolio as Markdown for Accept: text/markdown.
func RenderHomeMarkdown(articles []ArticleSummary) []byte {
	p := PortfolioSnapshot(articles)
	lines := []string{
		fmt.Sprintf("# %s (%s)", SiteMetadata.Name, SiteMetadata.AlternateName),
		"",
		SiteMetadata.Description,
		"",
		fmt.Sprintf("[Agent guide](%s/agents)", SiteMetadata.SiteURL),
		"",
		"## Metadata",
		"",
	}
	appendMDLine(&lines, "", "Alternate name", p.Metadata.AlternateName)
	appendMDLine(&lines, "", "Calendar url", p.Metadata.CalendarURL)
	appendMDLine(&lines, "", "Description", p.Metadata.Description)
	appendMDLine(&lines, "", "Email", p.Metadata.Email)
	appendMDLine(&lines, "", "Headline primary", p.Metadata.HeadlinePrimary)
	appendMDLine(&lines, "", "Headline secondary", p.Metadata.HeadlineSecondary)
	appendMDLine(&lines, "", "Job title", p.Metadata.JobTitle)
	appendMDStrings(&lines, "", "Keywords", p.Metadata.Keywords)
	appendMDLine(&lines, "", "Name", p.Metadata.Name)
	appendMDLine(&lines, "", "Site name", p.Metadata.SiteName)
	appendMDLine(&lines, "", "Site url", p.Metadata.SiteURL)
	if len(p.Metadata.Socials) > 0 {
		lines = append(lines, "- Socials:")
		for _, s := range p.Metadata.Socials {
			appendMDLine(&lines, "  ", "Name", s.Name)
			appendMDLine(&lines, "    ", "Url", s.URL)
		}
	}
	appendMDLine(&lines, "", "Title", p.Metadata.Title)
	appendMDLine(&lines, "", "Twitter handle", p.Metadata.TwitterHandle)
	appendMDLine(&lines, "", "Work location", p.Metadata.WorkLocation)

	lines = append(lines, "", "## Biography", "")
	for _, para := range p.Biography {
		if para != "" {
			lines = append(lines, "- "+para)
		}
	}

	lines = append(lines, "", "## Leadership", "")
	for _, r := range p.Leadership {
		appendMDLine(&lines, "", "Role", r.Role)
		appendMDLine(&lines, "  ", "Organization", r.Organization)
		appendMDLine(&lines, "  ", "Description", r.Description)
		appendMDLine(&lines, "  ", "Url", r.URL)
	}

	lines = append(lines, "", "## Expertise", "")
	for _, e := range p.Expertise {
		appendMDLine(&lines, "", "Title", e.Title)
		appendMDLine(&lines, "  ", "Emoji", e.Emoji)
		appendMDLine(&lines, "  ", "Description", e.Description)
	}

	lines = append(lines, "", "## Experience", "")
	for _, exp := range p.Experience {
		appendMDLine(&lines, "", "Company", exp.Company)
		appendMDLine(&lines, "  ", "Title", exp.Title)
		appendMDLine(&lines, "  ", "Description", exp.Description)
		appendMDStrings(&lines, "  ", "Tags", exp.Tags)
	}

	lines = append(lines, "", "## Certifications", "")
	for _, c := range p.Certifications {
		appendMDLine(&lines, "", "Title", c.Title)
		appendMDLine(&lines, "  ", "Issuer", c.Issuer)
		appendMDLine(&lines, "  ", "Cert id", c.CertID)
		appendMDLine(&lines, "  ", "Active", strconv.FormatBool(c.Active))
		appendMDLine(&lines, "  ", "Url", c.URL)
	}

	lines = append(lines, "", "## Specializations", "")
	for _, s := range p.Specializations {
		appendMDLine(&lines, "", "Title", s.Title)
		appendMDLine(&lines, "  ", "Issuer details", s.IssuerDetails)
		appendMDLine(&lines, "  ", "Url", s.URL)
	}

	lines = append(lines, "", "## Thesis", "")
	appendMDLine(&lines, "", "Description", p.Thesis.Description)
	appendMDLine(&lines, "", "Institution details", p.Thesis.InstitutionDetails)
	if len(p.Thesis.Links) > 0 {
		lines = append(lines, "- Links:")
		for _, l := range p.Thesis.Links {
			appendMDLine(&lines, "  ", "Label", l.Label)
			appendMDLine(&lines, "    ", "Url", l.URL)
		}
	}
	appendMDLine(&lines, "", "Title", p.Thesis.Title)
	appendMDLine(&lines, "", "Url", p.Thesis.URL)

	lines = append(lines, "", "## Papers", "")
	for _, paper := range p.Papers {
		appendMDLine(&lines, "", "Title", paper.Title)
		appendMDLine(&lines, "  ", "Venue", paper.Venue)
		appendMDLine(&lines, "  ", "Url", paper.URL)
		appendMDLine(&lines, "  ", "Code", paper.Code)
		appendMDLine(&lines, "  ", "Code label", paper.CodeLabel)
	}

	lines = append(lines, "", "## Tags", "")
	for _, tag := range p.Tags {
		appendMDLine(&lines, "", "Name", tag.Name)
		appendMDLine(&lines, "  ", "Description", tag.Description)
	}

	lines = append(lines, "", "## Articles", "")
	for _, a := range p.Articles {
		appendMDLine(&lines, "", "Title", a.Title)
		appendMDLine(&lines, "  ", "Date", a.Date)
		appendMDLine(&lines, "  ", "Updated", a.Updated)
		appendMDLine(&lines, "  ", "Description", a.Description)
		appendMDLine(&lines, "  ", "Slug", a.Slug)
		appendMDLine(&lines, "  ", "Url", a.URL)
		appendMDLine(&lines, "  ", "Reading minutes", strconv.Itoa(a.ReadingMinutes))
		appendMDStrings(&lines, "  ", "Tags", a.Tags)
	}

	lines = append(lines, "", "## Site pages", "")
	for _, sp := range p.SitePages {
		appendMDLine(&lines, "", "Title", sp.Title)
		appendMDLine(&lines, "  ", "Slug", sp.Slug)
		appendMDLine(&lines, "  ", "Audience", sp.Audience)
		appendMDLine(&lines, "  ", "Description", sp.Description)
		appendMDLine(&lines, "  ", "Url", sp.URL)
	}

	lines = append(lines, "", "## Open source", "")
	for _, proj := range p.OpenSource {
		appendMDLine(&lines, "", "Title", proj.Title)
		appendMDLine(&lines, "  ", "Href", proj.Href)
		appendMDLine(&lines, "  ", "Description", proj.Description)
		appendMDLine(&lines, "  ", "Repo", proj.Repo)
	}

	lines = append(lines, "", "## Youtube series", "")
	for _, yt := range p.YouTubeSeries {
		appendMDLine(&lines, "", "Title", yt.Title)
		appendMDLine(&lines, "  ", "Url", yt.URL)
		appendMDLine(&lines, "  ", "Description", yt.Description)
		appendMDLine(&lines, "  ", "Cta", yt.CTA)
	}

	lines = append(lines, "", "## Services", "")
	for _, svc := range p.Services {
		appendMDLine(&lines, "", "Title", svc.Title)
		appendMDLine(&lines, "  ", "Badge", svc.Badge)
		appendMDLine(&lines, "  ", "Description", svc.Description)
		appendMDLine(&lines, "  ", "Cta text", svc.CTAText)
		appendMDLine(&lines, "  ", "Cta url", svc.CTAURL)
	}

	return []byte(strings.Join(lines, "\n") + "\n")
}
