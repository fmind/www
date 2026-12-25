package site

import (
	"fmt"
	"html"
	"strings"
	"time"
)

func updatedLabel(t time.Time) string {
	u := t.UTC()
	if u.Hour() == 0 && u.Minute() == 0 && u.Second() == 0 {
		return u.Format("2006-01-02")
	}
	return UTCStamp(u)
}

// RenderNewsMarkdown renders one edition's canonical Markdown export.
func RenderNewsMarkdown(ed NewsEdition) string {
	lines := []string{
		"# News: " + ed.Title(),
		"",
		"> " + ed.Description(),
		"",
		fmt.Sprintf("- Author: [%s (%s)](%s/)", SiteMetadata.Name, SiteMetadata.AlternateName, SiteMetadata.SiteURL),
		"- Published: " + ed.Date.Format("2006-01-02"),
	}
	if !ed.Updated.Equal(ed.Published()) {
		lines = append(lines, "- Updated: "+updatedLabel(ed.Updated))
	}
	lines = append(lines, "- URL: "+ed.URL(), "")
	return strings.Join(lines, "\n") + "\n" + strings.TrimSpace(ed.Source) + "\n"
}

// RenderNewsIndexMarkdown renders the /news/ Markdown index.
func RenderNewsIndexMarkdown(editions []NewsEdition) string {
	lines := []string{
		fmt.Sprintf("# News — %s (%s)", SiteMetadata.Name, SiteMetadata.AlternateName),
		"",
		fmt.Sprintf("> Daily curated links on %s, with one sentence on what changed.", NewsTopics),
		"",
		fmt.Sprintf("- Author: [%s (%s)](%s/)", SiteMetadata.Name, SiteMetadata.AlternateName, SiteMetadata.SiteURL),
		"- Feed: " + SiteMetadata.SiteURL + NewsFeedPath,
		"- JSON API: " + SiteMetadata.SiteURL + "/api/news",
		"- URL: " + SiteMetadata.SiteURL + "/news/",
	}
	limit := min(FeedEditionLimit, len(editions))
	for _, ed := range editions[:limit] {
		lines = append(lines,
			"",
			fmt.Sprintf("## [%s](%s) ([Markdown](%s))", ed.Title(), ed.URL(), ed.MarkdownURL()),
			"",
			strings.TrimSpace(ed.Source),
		)
	}
	if len(editions) > limit {
		lines = append(lines, "", "## Older editions", "")
		for _, ed := range editions[limit:] {
			lines = append(lines, fmt.Sprintf("- [%s](%s) ([Markdown](%s))", ed.Title(), ed.URL(), ed.MarkdownURL()))
		}
	}
	return strings.Join(lines, "\n") + "\n"
}

// NewsArchiveSnapshot builds the canonical NewsArchive struct.
func NewsArchiveSnapshot(editions []NewsEdition) NewsArchive {
	updated := time.Date(1970, 1, 1, 0, 0, 0, 0, time.UTC)
	sums := make([]NewsEditionSummary, len(editions))
	for i, ed := range editions {
		sums[i] = ed.Summary(nil)
		if ed.Modified().After(updated) {
			updated = ed.Modified()
		}
	}
	return NewsArchive{
		Title:       "Fmind news",
		Description: fmt.Sprintf("Daily curated links on %s, selected by %s.", NewsTopics, SiteMetadata.Name),
		URL:         SiteMetadata.SiteURL + "/news/",
		FeedURL:     SiteMetadata.SiteURL + NewsFeedPath,
		Updated:     UTCStamp(updated),
		Total:       len(sums),
		Editions:    sums,
	}
}

// RenderNewsArchiveJSON renders a prebuilt NewsArchive snapshot as pretty-printed JSON.
func RenderNewsArchiveJSON(archive NewsArchive) ([]byte, error) {
	return marshalPrettyJSON(archive)
}

// RenderNewsPageJSON renders one bounded page from archive with total, limit, and offset metadata.
func RenderNewsPageJSON(archive NewsArchive, offset, limit int) ([]byte, error) {
	total := len(archive.Editions)
	pageEditions := []NewsEditionSummary{}
	if offset < total {
		pageEditions = archive.Editions[offset:min(offset+limit, total)]
	}
	page := archive
	page.Total = total
	page.Limit = new(limit)
	page.Offset = new(offset)
	page.Editions = pageEditions
	return marshalPrettyJSON(page)
}

func editionHTML(ed NewsEdition) string {
	var b strings.Builder
	b.WriteString("<ul>")
	for _, item := range ed.Items {
		b.WriteString(`<li data-medium="`)
		b.WriteString(html.EscapeString(item.Medium))
		b.WriteByte('"')
		if len(item.Categories) > 0 {
			b.WriteString(` data-categories="`)
			b.WriteString(strings.Join(item.Categories, ","))
			b.WriteByte('"')
		}
		b.WriteString(`><a href="`)
		b.WriteString(html.EscapeString(item.URL))
		b.WriteString(`">`)
		b.WriteString(html.EscapeString(item.Title))
		b.WriteString(`</a>: `)
		b.WriteString(html.EscapeString(item.Description))
		b.WriteString("</li>")
	}
	b.WriteString("</ul>")
	return b.String()
}

// RenderNewsFeed renders the Atom feed with up to FeedEditionLimit recent editions.
func RenderNewsFeed(editions []NewsEdition) string {
	entries := editions
	if len(entries) > FeedEditionLimit {
		entries = entries[:FeedEditionLimit]
	}
	latest := time.Date(1970, 1, 1, 0, 0, 0, 0, time.UTC)
	for _, ed := range entries {
		if ed.Modified().After(latest) {
			latest = ed.Modified()
		}
	}
	var b strings.Builder
	writeAtomHeader(&b, "Fmind news", "/news/", NewsFeedPath, latest, fmt.Sprintf("Daily curated links on %s.", NewsTopics), false)
	for _, ed := range entries {
		b.WriteString("  <entry>\n")
		writeXMLElem(&b, "    ", "title", "News: "+ed.Title())
		writeXMLElem(&b, "    ", "id", ed.URL())
		writeXMLElem(&b, "    ", "published", UTCStamp(ed.Published()))
		writeXMLElem(&b, "    ", "updated", UTCStamp(ed.Modified()))
		fmt.Fprintf(&b, "    <link href=\"%s\" rel=\"alternate\" type=\"text/html\" />\n", html.EscapeString(ed.URL()))
		for _, cat := range ed.Categories() {
			fmt.Fprintf(&b, "    <category term=\"%s\" />\n", html.EscapeString(cat))
		}
		fmt.Fprintf(&b, "    <content type=\"html\">%s</content>\n", escapeXMLText(editionHTML(ed)))
		fmt.Fprintf(&b, "    <summary type=\"text\">%s</summary>\n", escapeXMLText(ed.Description()))
		b.WriteString("  </entry>\n")
	}
	b.WriteString("</feed>\n")
	return b.String()
}
