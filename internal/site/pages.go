package site

import (
	"fmt"
	"strings"
)

var (
	identityStr     = fmt.Sprintf("%s (%s)", SiteMetadata.Name, SiteMetadata.AlternateName)
	articleIdxTitle = "Articles | " + identityStr
	homeURL         = SiteMetadata.SiteURL + "/"
	articlesURL     = SiteMetadata.SiteURL + "/articles/"
	sitesURL        = SiteMetadata.SiteURL + "/sites/"
	websiteBase     = PageMetadata{
		ImageURL:  SiteMetadata.SiteURL + "/static/img/og-image.jpg",
		ImageAlt:  "Fmind.dev — AI, Agents, Security",
		Kind:      "website",
		FeedPath:  "/articles/feed.xml",
		FeedTitle: "Fmind articles",
	}
)

const articleIndexDescription = "Articles on AI agents, MLOps, cloud architecture, security, and pragmatic engineering systems."

var newsIndexDescription = fmt.Sprintf(
	"Daily curated links on %s, with one sentence on what changed. I read and watch all the content I share.",
	NewsTopics,
)

func resolveImageSize(imageURL string, imageSizes map[string]ImageSize) (ImageSize, bool) {
	if len(imageSizes) == 0 {
		return ImageSize{}, false
	}
	prefix := SiteMetadata.SiteURL + "/static/"
	if len(imageURL) <= len(prefix) || imageURL[:len(prefix)] != prefix {
		return ImageSize{}, false
	}
	dims, ok := imageSizes["/static/"+imageURL[len(prefix):]]
	return dims, ok
}

func imageObject(u, caption string, imageSizes map[string]ImageSize) map[string]any {
	obj := map[string]any{
		"@type":   "ImageObject",
		"url":     u,
		"caption": caption,
	}
	if dims, ok := resolveImageSize(u, imageSizes); ok {
		obj["width"] = dims.Width
		obj["height"] = dims.Height
	}
	return obj
}

func breadcrumbList(u string, crumbs ...[2]string) map[string]any {
	items := make([]map[string]any, len(crumbs))
	for i, c := range crumbs {
		items[i] = map[string]any{
			"@type":    "ListItem",
			"position": i + 1,
			"name":     c[0],
			"item":     c[1],
		}
	}
	return map[string]any{
		"@id":             u + "#breadcrumb",
		"@type":           "BreadcrumbList",
		"itemListElement": items,
	}
}

func enrichedPageStructuredData(pageType, canonical, title, description, breadcrumbLabel string, imageSizes map[string]ImageSize) string {
	page := map[string]any{
		"@id":                canonical + "#webpage",
		"@type":              pageType,
		"url":                canonical,
		"name":               title,
		"description":        description,
		"isPartOf":           map[string]any{"@id": SiteMetadata.SiteURL + "/#website"},
		"about":              map[string]any{"@id": SiteMetadata.SiteURL + "/#person"},
		"inLanguage":         "en",
		"primaryImageOfPage": imageObject(websiteBase.ImageURL, websiteBase.ImageAlt, imageSizes),
	}
	graph := IdentityGraph()
	if breadcrumbLabel != "" {
		bc := breadcrumbList(canonical, [2]string{"Home", homeURL}, [2]string{breadcrumbLabel, canonical})
		page["breadcrumb"] = map[string]any{"@id": bc["@id"]}
		graph = append(graph, bc)
	}
	graph = append(graph, page)
	return JSONLD(graph)
}

func webPage(pageType, title, description, canonical, breadcrumbLabel string, noIndex, preloadCodeFont bool, imageSizes map[string]ImageSize) PageMetadata {
	label := breadcrumbLabel
	if noIndex {
		label = ""
	}
	p := websiteBase
	p.Title = title
	p.Description = description
	p.Canonical = canonical
	p.StructuredData = enrichedPageStructuredData(pageType, canonical, title, description, label, imageSizes)
	p.NoIndex = noIndex
	p.PreloadCodeFont = preloadCodeFont
	return p
}

// HomeMetadata builds metadata for the homepage.
func HomeMetadata(structuredData string) PageMetadata {
	p := websiteBase
	p.Title = SiteMetadata.Title
	p.Description = SiteMetadata.Description
	p.Canonical = homeURL
	p.StructuredData = structuredData
	p.IsHome = true
	p.InstantScroll = true
	return p
}

// ConnectMetadata builds metadata for /connect.
func ConnectMetadata(imageSizes map[string]ImageSize) PageMetadata {
	return webPage(
		"ContactPage",
		"Connect with "+identityStr,
		"Connect with Médéric Hurier (Fmind), freelance AI Architect based in Luxembourg. Find me on LinkedIn or save my contact details.",
		ConnectURL,
		"Connect",
		false, false, imageSizes,
	)
}

// AgentsMetadata builds metadata for /agents.
func AgentsMetadata(imageSizes map[string]ImageSize) PageMetadata {
	return webPage(
		"WebPage",
		"For AI agents | "+identityStr,
		"Explore Médéric Hurier (Fmind)'s profile, services, articles, and decision tools through free, read-only APIs and MCP.",
		SiteMetadata.SiteURL+"/agents",
		"For AI agents",
		false, true, imageSizes,
	)
}

// PrivacyMetadata builds metadata for /privacy.
func PrivacyMetadata(imageSizes map[string]ImageSize) PageMetadata {
	return webPage(
		"WebPage",
		"Privacy | "+identityStr,
		"How this website measures visits and handles personal information.",
		SiteMetadata.SiteURL+"/privacy",
		"Privacy",
		false, true, imageSizes,
	)
}

// ScanMetadata builds metadata for /scan.
func ScanMetadata(imageSizes map[string]ImageSize) PageMetadata {
	return webPage(
		"ContactPage",
		"Scan to connect | "+identityStr,
		"Scan the QR code to connect with Médéric Hurier on LinkedIn or save his contact details.",
		SiteMetadata.SiteURL+"/scan",
		"",
		true, true, imageSizes,
	)
}

// ArticleIndexStructuredData builds JSON-LD for /articles/.
func ArticleIndexStructuredData(imageSizes map[string]ImageSize) string {
	return enrichedPageStructuredData(
		"CollectionPage",
		articlesURL,
		articleIdxTitle,
		articleIndexDescription,
		"Articles",
		imageSizes,
	)
}

// ArticleIndexMetadata builds metadata for /articles/ honoring tag and search query.
func ArticleIndexMetadata(view ArticleIndexView, structuredData string) PageMetadata {
	preload := ""
	if len(view.Results) > 0 {
		preload = view.Results[0].CardImagePath()
	} else if len(view.Years) > 0 && len(view.Years[0].Articles) > 0 {
		preload = view.Years[0].Articles[0].CardImagePath()
	}
	title := articleIdxTitle
	switch {
	case view.Searching() && view.ActiveTag != "":
		title = fmt.Sprintf("Search: %s (%s) | %s", view.Query, view.ActiveTag, articleIdxTitle)
	case view.Searching():
		title = fmt.Sprintf("Search: %s | %s", view.Query, articleIdxTitle)
	case view.ActiveTag != "":
		title = fmt.Sprintf("%s Articles | %s", view.ActiveTag, identityStr)
	}
	if structuredData == "" {
		structuredData = ArticleIndexStructuredData(nil)
	}
	p := websiteBase
	p.Title = title
	p.Description = articleIndexDescription
	p.Canonical = articlesURL
	p.StructuredData = structuredData
	p.PreloadImage = preload
	p.NoIndex = view.Searching()
	return p
}

// ArticleStructuredData builds BlogPosting JSON-LD for one article.
func ArticleStructuredData(a Article, imageSizes map[string]ImageSize) string {
	personID := SiteMetadata.SiteURL + "/#person"
	websiteID := SiteMetadata.SiteURL + "/#website"
	posting := map[string]any{
		"@id":                 a.URL + "#article",
		"@type":               "BlogPosting",
		"headline":            a.Title,
		"description":         a.Description,
		"url":                 a.URL,
		"datePublished":       a.Date.Format("2006-01-02"),
		"dateModified":        a.ModifiedDate().Format("2006-01-02"),
		"author":              map[string]any{"@id": personID},
		"publisher":           map[string]any{"@id": personID},
		"isPartOf":            map[string]any{"@id": websiteID},
		"mainEntityOfPage":    a.URL,
		"inLanguage":          "en",
		"isAccessibleForFree": true,
		"timeRequired":        fmt.Sprintf("PT%dM", a.ReadingMinutes),
		"image":               imageObject(a.ImageURL, a.ImageAlt, imageSizes),
		"keywords":            a.Tags,
	}
	if len(a.Tags) > 0 {
		posting["articleSection"] = a.Tags
	}
	bc := breadcrumbList(a.URL, [2]string{"Home", homeURL}, [2]string{"Articles", articlesURL}, [2]string{a.Title, a.URL})
	graph := IdentityGraph()
	graph = append(graph, bc, posting)
	return JSONLD(graph)
}

// ArticleMetadata builds metadata for one article page.
func ArticleMetadata(a *Article, structuredData string, imageSizes map[string]ImageSize) PageMetadata {
	if structuredData == "" {
		structuredData = ArticleStructuredData(*a, imageSizes)
	}
	return PageMetadata{
		Article:         a,
		Title:           a.Title + " | Fmind",
		Description:     a.Description,
		Canonical:       a.URL,
		ImageURL:        a.ImageURL,
		ImageAlt:        a.ImageAlt,
		Kind:            "article",
		StructuredData:  structuredData,
		PreloadCodeFont: strings.Contains(a.HTML, "<code"),
		NoIndex:         a.Draft,
		FeedPath:        "/articles/feed.xml",
		FeedTitle:       "Fmind articles",
	}
}

// NewsIndexMetadata builds metadata for /news/.
func NewsIndexMetadata(imageSizes map[string]ImageSize) PageMetadata {
	p := webPage(
		"CollectionPage",
		"News | "+identityStr,
		newsIndexDescription,
		SiteMetadata.SiteURL+"/news/",
		"News",
		false, false, imageSizes,
	)
	p.FeedPath = NewsFeedPath
	p.FeedTitle = "Fmind news"
	return p
}

// NewsEditionMetadata builds metadata for one /news/<slug>/ page.
func NewsEditionMetadata(ed NewsEdition) PageMetadata {
	p := websiteBase
	p.Title = fmt.Sprintf("News: %s | Fmind", ed.Title())
	p.Description = ed.Description()
	p.Canonical = ed.URL()
	p.NoIndex = true
	p.FeedPath = NewsFeedPath
	p.FeedTitle = "Fmind news"
	return p
}

// SiteStructuredData builds WebPage+WebApplication JSON-LD for a decision tool under /sites/.
func SiteStructuredData(page SitePage, imageSizes map[string]ImageSize) string {
	bc := breadcrumbList(page.URL, [2]string{"Home", homeURL}, [2]string{"Sites", sitesURL}, [2]string{page.Title, page.URL})
	graph := IdentityGraph()
	graph = append(graph, bc,
		map[string]any{
			"@id":                page.URL + "#webpage",
			"@type":              "WebPage",
			"url":                page.URL,
			"name":               page.Title,
			"description":        page.Description,
			"isPartOf":           map[string]any{"@id": SiteMetadata.SiteURL + "/#website"},
			"mainEntity":         map[string]any{"@id": page.URL + "#application"},
			"inLanguage":         "en",
			"breadcrumb":         map[string]any{"@id": bc["@id"]},
			"primaryImageOfPage": imageObject(websiteBase.ImageURL, websiteBase.ImageAlt, imageSizes),
		},
		map[string]any{
			"@id":                 page.URL + "#application",
			"@type":               "WebApplication",
			"name":                page.Title,
			"description":         page.Description,
			"url":                 page.URL,
			"applicationCategory": "BusinessApplication",
			"operatingSystem":     "Web",
			"isAccessibleForFree": true,
			"offers":              map[string]any{"@type": "Offer", "price": 0, "priceCurrency": "USD"},
			"author":              map[string]any{"@id": SiteMetadata.SiteURL + "/#person"},
			"inLanguage":          "en",
			"audience":            map[string]any{"@type": "Audience", "audienceType": page.Audience},
		},
	)
	return JSONLD(graph)
}

// SiteIndexMetadata builds metadata for /sites/.
func SiteIndexMetadata(imageSizes map[string]ImageSize) PageMetadata {
	return webPage(
		"CollectionPage",
		"Sites | "+SiteMetadata.SiteName,
		"Source-backed decision tools for AI architecture, infrastructure, and operating economics.",
		sitesURL,
		"Sites",
		false, false, imageSizes,
	)
}

// SitePageMetadata builds metadata for one decision tool page.
func SitePageMetadata(page SitePage, structuredData string) PageMetadata {
	p := websiteBase
	p.Title = page.Title + " | " + SiteMetadata.SiteName
	p.Description = page.Description
	p.Canonical = page.URL
	p.StructuredData = structuredData
	p.InstantScroll = true
	return p
}

// NotFoundMetadata builds metadata for the noindex 404 page.
func NotFoundMetadata() PageMetadata {
	p := websiteBase
	p.Title = "Page not found | Fmind"
	p.Description = "The requested page could not be found."
	p.Canonical = ""
	p.NoIndex = true
	return p
}
