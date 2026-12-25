package server

import (
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/a-h/templ"

	"github.com/fmind/www/internal/site"
	"github.com/fmind/www/internal/sites"
	"github.com/fmind/www/internal/templates"
)

var legacyRedirects = map[string]string{
	"/contact":  "/connect",
	"/support":  "/connect",
	"/about":    "/",
	"/about-us": "/",
}

var brandingAssets = map[string]struct{}{
	"/banner.png":   {},
	"/logo.png":     {},
	"/portrait.jpg": {},
}

func isReadMethod(method string) bool {
	return method == http.MethodGet || method == http.MethodHead
}

func prefersMarkdown(r *http.Request) bool {
	return site.PrefersMarkdown(strings.Join(r.Header.Values("Accept"), ","))
}

func (a *App) handleInfraRoute(w http.ResponseWriter, r *http.Request, meta requestMeta) bool {
	p := meta.path
	switch {
	case p == "/":
		a.handleHome(w, r, meta)
	case p == site.StylesheetPath:
		vVals := r.URL.Query()["v"]
		cc := dayCache
		if len(vVals) == 1 && vVals[0] == a.assets.StylesheetDigest {
			cc = immutableCache
		}
		serveSnapshot(w, r, a.pub.stylesheet, "text/css; charset=utf-8", cc, false, nil, true)
	case p == "/health":
		writeStaticBytes(w, r, []byte(`{"status":"ok"}`), "application/json; charset=utf-8", "no-store", http.StatusOK, false)
	case p == "/security.txt" || p == "/.well-known/security.txt":
		writeStaticBytes(w, r, SecurityPolicy(), "text/plain; charset=utf-8", dayCache, http.StatusOK, false)
	case p == "/mcp/server-card" || p == "/.well-known/mcp/server-card.json":
		serveSnapshot(w, r, a.pub.serverCard, "application/mcp-server-card+json; charset=utf-8", hourCache, true, nil, true)
	case p == "/static":
		writeStaticBytes(w, r, []byte("404 page not found\n"), "text/plain; charset=utf-8", noCache, http.StatusNotFound, false)
	case strings.HasPrefix(p, "/static/"):
		a.serveStaticAsset(w, r, strings.TrimPrefix(p, "/static/"))
	default:
		if _, ok := brandingAssets[p]; ok {
			a.serveStaticAsset(w, r, p)
			return true
		}
		if rf, ok := a.assets.RootFiles[p]; ok {
			serveSnapshot(w, r, a.pub.rootFiles[p], rf.ContentType, dayCache, false, nil, true)
			return true
		}
		return false
	}
	return true
}

func (a *App) handleStaticInfoPage(w http.ResponseWriter, r *http.Request, meta requestMeta) bool {
	p := meta.path
	base := strings.TrimSuffix(p, "/")
	switch base {
	case "/agents", "/privacy", "/connect", "/scan":
		if strings.HasSuffix(p, "/") || meta.encodedSlash {
			redirectKeepingQuery(w, r, base, meta.rawQuery)
			return true
		}
	default:
		return false
	}
	switch base {
	case "/agents":
		a.renderPage(w, r, meta, a.pages.agents, a.pages.agentsSD, http.StatusOK, templates.AgentsPage, "", nil)
	case "/privacy":
		a.renderPage(w, r, meta, a.pages.privacy, a.pages.privacySD, http.StatusOK, templates.PrivacyPage, "", nil)
	case "/connect":
		a.renderPage(w, r, meta, a.pages.connect, a.pages.connectSD, http.StatusOK, func(props templates.PageProps) templ.Component {
			return templates.ConnectPage(props, site.LinkedInURL)
		}, "", nil)
	case "/scan":
		a.renderPage(w, r, meta, a.pages.scan, a.pages.scanSD, http.StatusOK, func(props templates.PageProps) templ.Component {
			return templates.ScanPage(props, site.ConnectURL)
		}, "", nil)
	}
	return true
}

func (a *App) routeRequest(w http.ResponseWriter, r *http.Request, meta requestMeta) {
	p := meta.path
	if p == "/mcp" || p == "/mcp/" {
		a.mcpHandler.ServeHTTP(w, r)
		return
	}
	if !isReadMethod(r.Method) {
		w.Header().Set("Allow", "GET, HEAD")
		w.Header().Set("X-Robots-Tag", "noindex")
		writeStaticBytes(w, r, []byte("Method Not Allowed\n"), "text/plain; charset=utf-8", noCache, http.StatusMethodNotAllowed, false)
		return
	}
	if a.handleInfraRoute(w, r, meta) || a.handleSnapshotRoute(w, r, p) {
		return
	}
	if target, ok := legacyRedirects[strings.TrimSuffix(p, "/")]; ok {
		redirectKeepingQuery(w, r, target, meta.rawQuery)
		return
	}
	if a.handleStaticInfoPage(w, r, meta) || a.handleContentRoute(w, r, meta) {
		return
	}
	a.renderNotFound(w, r, meta)
}

func (a *App) handleContentRoute(w http.ResponseWriter, r *http.Request, meta requestMeta) bool {
	p := meta.path
	switch {
	case p == "/articles" || p == "/articles/":
		if !strings.HasSuffix(p, "/") || meta.encodedSlash {
			redirectKeepingQuery(w, r, "/articles/", meta.rawQuery)
			return true
		}
		q := r.URL.Query()
		view := site.ArticleIndexData(a.pageArticles, a.pageSearch, q.Get("tag"), q.Get("q"))
		pageMeta := site.ArticleIndexMetadata(view)
		a.renderPage(w, r, meta, pageMeta, a.pages.articlesSD, http.StatusOK, func(props templates.PageProps) templ.Component {
			return templates.ArticlesIndexPage(props, view)
		}, "", nil)
	case strings.HasPrefix(p, "/articles/"):
		a.handleArticle(w, r, meta, strings.TrimPrefix(p, "/articles/"))
	case p == "/news" || p == "/news/":
		if !strings.HasSuffix(p, "/") || meta.encodedSlash {
			redirectKeepingQuery(w, r, "/news/", meta.rawQuery)
			return true
		}
		if prefersMarkdown(r) {
			serveMarkdownSnapshot(w, r, a.pub.newsIndexMarkdown, site.SiteMetadata.SiteURL+"/news/", true, false)
			return true
		}
		extra := map[string]string{
			"Vary": "Accept",
			"Link": `<` + site.NewsFeedPath + `>; rel="alternate"; type="application/atom+xml", </api/news>; rel="alternate"; type="application/json"`,
		}
		a.renderPage(w, r, meta, a.pages.news, a.pages.newsSD, http.StatusOK, func(props templates.PageProps) templ.Component {
			return templates.NewsIndexPage(props, a.pages.newsIndex, site.NewsFeedPath)
		}, "", extra)
	case strings.HasPrefix(p, "/news/"):
		a.handleNewsEdition(w, r, meta, strings.TrimPrefix(p, "/news/"))
	case p == "/sites" || p == "/sites/":
		if !strings.HasSuffix(p, "/") || meta.encodedSlash {
			redirectKeepingQuery(w, r, "/sites/", meta.rawQuery)
			return true
		}
		a.renderPage(w, r, meta, a.pages.sitesIndex, a.pages.sitesIndexSD, http.StatusOK, func(props templates.PageProps) templ.Component {
			return templates.SitesIndexPage(props, site.SitePages)
		}, "", nil)
	case strings.HasPrefix(p, "/sites/"):
		a.handleSitePage(w, r, meta, strings.TrimPrefix(p, "/sites/"))
	default:
		return false
	}
	return true
}

func (a *App) handleSnapshotRoute(w http.ResponseWriter, r *http.Request, p string) bool {
	const (
		jsonType   = "application/json; charset=utf-8"
		schemaType = "application/schema+json; charset=utf-8"
		textType   = "text/plain; charset=utf-8"
		atomType   = "application/atom+xml; charset=utf-8"
	)
	switch p {
	case "/api/profile":
		serveSnapshot(w, r, a.pub.profile, jsonType, hourCacheWithoutRevalidation, true,
			map[string]string{"Link": `</api/profile/schema.json>; rel="describedby"; type="application/schema+json"`}, true)
	case "/api/profile/schema.json":
		serveSnapshot(w, r, a.pub.profileSchema, schemaType, hourCache, true, nil, true)
	case "/api/news":
		a.handleNewsAPI(w, r)
	case "/api/news/schema.json":
		serveSnapshot(w, r, a.pub.newsSchema, schemaType, hourCache, true, nil, true)
	case "/llms.txt":
		serveSnapshot(w, r, a.pub.llmsIndex, textType, hourCache, true, nil, true)
	case "/llms-full.txt":
		serveSnapshot(w, r, a.pub.llmsFull, textType, hourCache, true, map[string]string{"X-Robots-Tag": "noindex"}, false)
	case "/sitemap.xml":
		serveSnapshot(w, r, a.pub.sitemap, "application/xml; charset=utf-8", hourCache, false, nil, true)
	case "/articles/feed.xml":
		serveSnapshot(w, r, a.pub.feed, atomType, hourCache, false, nil, true)
	case site.NewsFeedPath:
		serveSnapshot(w, r, a.pub.newsFeed, atomType, hourCache, false, nil, true)
	case "/.well-known/api-catalog":
		serveSnapshot(w, r, a.pub.apiCatalog, `application/linkset+json; profile="https://www.rfc-editor.org/info/rfc9727"; charset=utf-8`, hourCache, true,
			map[string]string{"Link": site.AgentLinks}, true)
	case "/.well-known/agent-skills/index.json":
		serveSnapshot(w, r, a.pub.skillIndex, jsonType, hourCache, true, nil, true)
	case site.AgentSkillPath:
		serveSnapshot(w, r, a.pub.skillBody, "text/markdown; charset=utf-8", hourCache, true, nil, true)
	case "/connect.vcf":
		serveSnapshot(w, r, a.pub.contactCard, "text/vcard; charset=utf-8", noCache, false,
			map[string]string{"Content-Disposition": `attachment; filename="mederic-hurier.vcf"`}, true)
	default:
		return false
	}
	return true
}

func parseASCIIUint(raw string) (int, bool) {
	if raw == "" || len(raw) > 9 {
		return 0, false
	}
	for i := range len(raw) {
		if raw[i] < '0' || raw[i] > '9' {
			return 0, false
		}
	}
	v, err := strconv.Atoi(raw)
	return v, err == nil
}

func parseNewsPagination(q url.Values) (usePagination bool, offset, limit int, ok bool) {
	rawLimits, hasLimit := q["limit"]
	rawOffsets, hasOffset := q["offset"]
	if !hasLimit && !hasOffset {
		return false, 0, 0, true
	}
	limit = 20
	if hasLimit {
		if len(rawLimits) != 1 {
			return true, 0, 0, false
		}
		v, valid := parseASCIIUint(rawLimits[0])
		if !valid || v < 1 || v > 100 {
			return true, 0, 0, false
		}
		limit = v
	}
	if hasOffset {
		if len(rawOffsets) != 1 {
			return true, 0, 0, false
		}
		v, valid := parseASCIIUint(rawOffsets[0])
		if !valid || v < 0 {
			return true, 0, 0, false
		}
		offset = v
	}
	return true, offset, limit, true
}

func (a *App) handleNewsAPI(w http.ResponseWriter, r *http.Request) {
	const jsonType = "application/json; charset=utf-8"
	const schemaLink = `</api/news/schema.json>; rel="describedby"; type="application/schema+json"`
	usePagination, offset, limit, ok := parseNewsPagination(r.URL.Query())
	if !usePagination {
		serveSnapshot(w, r, a.pub.newsAPI, jsonType, hourCache, true, map[string]string{"Link": schemaLink}, false)
		return
	}
	if !ok {
		writeStaticBytes(w, r, []byte("{\"error\":\"invalid pagination parameters: limit must be 1..100 and offset must be >= 0\"}\n"), jsonType, noCache, http.StatusBadRequest, true)
		return
	}
	body, err := site.RenderNewsPageJSON(a.pub.newsArchive, offset, limit)
	if err != nil {
		a.logger.ErrorContext(r.Context(), "render paginated news API failed", "error", err)
		writeStaticBytes(w, r, []byte("Internal Server Error\n"), "text/plain; charset=utf-8", noCache, http.StatusInternalServerError, true)
		return
	}
	links := []string{schemaLink}
	if offset > 0 {
		links = append(links, "</api/news?limit="+strconv.Itoa(limit)+"&offset="+strconv.Itoa(max(0, offset-limit))+`>; rel="prev"`)
	}
	if offset+limit < a.pub.newsArchive.Total {
		links = append(links, "</api/news?limit="+strconv.Itoa(limit)+"&offset="+strconv.Itoa(offset+limit)+`>; rel="next"`)
	}
	h := w.Header()
	h.Set("Access-Control-Allow-Origin", "*")
	h.Set("Link", strings.Join(links, ", "))
	writeCompressed(w, r, body, jsonType, hourCache, http.StatusOK)
}

func (a *App) handleHome(w http.ResponseWriter, r *http.Request, meta requestMeta) {
	if prefersMarkdown(r) {
		extra := map[string]string{
			"Vary": "Accept",
			"Link": `<` + site.SiteMetadata.SiteURL + `/>; rel="canonical", ` + site.AgentLinks,
		}
		serveSnapshot(w, r, a.pub.homeMarkdown, "text/markdown; charset=utf-8", hourCache, true, extra, false)
		return
	}
	extra := map[string]string{
		"Vary": "Accept",
		"Link": site.AgentLinks,
	}
	a.renderPage(w, r, meta, a.pages.home, a.pages.homeSD, http.StatusOK, func(props templates.PageProps) templ.Component {
		return templates.HomePage(props, a.pages.bioHTML)
	}, templates.SectionScript, extra)
}

func (a *App) handleArticle(w http.ResponseWriter, r *http.Request, meta requestMeta, rest string) {
	slug := strings.TrimSuffix(rest, "/")
	if slug == "" || strings.Contains(slug, "/") {
		a.renderNotFound(w, r, meta)
		return
	}
	if strings.HasSuffix(rest, "/") && !meta.encodedSlash {
		article, ok := a.routableArticles[slug]
		if !ok {
			a.renderNotFound(w, r, meta)
			return
		}
		if prefersMarkdown(r) {
			serveMarkdownSnapshot(w, r, a.pub.markdownSnapshots[slug], article.URL, true, false)
			return
		}
		var relatedSites []site.SitePage
		for _, sp := range site.SitePages {
			if sp.RelatesTo(article.Slug) {
				relatedSites = append(relatedSites, sp)
			}
		}
		extra := map[string]string{
			"Vary": "Accept",
			"Link": `<` + article.MarkdownPath() + `>; rel="alternate"; type="text/markdown"`,
		}
		a.renderPage(w, r, meta, a.pages.articleMeta[slug], a.pages.articleSD[slug], http.StatusOK, func(props templates.PageProps) templ.Component {
			return templates.ArticlePage(props, article, a.pages.articleHTML[slug], a.pub.related[slug], relatedSites)
		}, templates.ArticleScript, extra)
		return
	}
	if before, ok := strings.CutSuffix(slug, ".md"); ok {
		baseSlug := before
		article, ok := a.routableArticles[baseSlug]
		if !ok {
			a.renderNotFound(w, r, meta)
			return
		}
		if meta.encodedSlash {
			redirectKeepingQuery(w, r, article.MarkdownPath(), meta.rawQuery)
			return
		}
		serveMarkdownSnapshot(w, r, a.pub.markdownSnapshots[article.Slug], article.URL, false, false)
		return
	}
	if _, ok := a.routableArticles[slug]; !ok {
		a.renderNotFound(w, r, meta)
		return
	}
	redirectKeepingQuery(w, r, "/articles/"+url.PathEscape(slug)+"/", meta.rawQuery)
}

func (a *App) handleNewsEdition(w http.ResponseWriter, r *http.Request, meta requestMeta, rest string) {
	slug := strings.TrimSuffix(rest, "/")
	if slug == "" || strings.Contains(slug, "/") {
		a.renderNotFound(w, r, meta)
		return
	}
	if strings.HasSuffix(rest, "/") && !meta.encodedSlash {
		ed, ok := a.pages.editions[slug]
		if !ok {
			a.renderNotFound(w, r, meta)
			return
		}
		if prefersMarkdown(r) {
			serveMarkdownSnapshot(w, r, a.pub.newsMarkdown[slug], ed.URL(), true, true)
			return
		}
		neighbours := a.pages.editionNeighbours[slug]
		extra := map[string]string{
			"Vary": "Accept",
			"Link": `<` + ed.MarkdownPath() + `>; rel="alternate"; type="text/markdown"`,
		}
		a.renderPage(w, r, meta, a.pages.editionMeta[slug], templates.SafeJSONLD{}, http.StatusOK, func(props templates.PageProps) templ.Component {
			return templates.NewsEditionPage(props, ed, neighbours.Older, neighbours.Newer, site.NewsFeedPath)
		}, "", extra)
		return
	}
	if before, ok := strings.CutSuffix(slug, ".md"); ok {
		baseSlug := before
		ed, ok := a.pages.editions[baseSlug]
		if !ok {
			a.renderNotFound(w, r, meta)
			return
		}
		if meta.encodedSlash {
			redirectKeepingQuery(w, r, ed.MarkdownPath(), meta.rawQuery)
			return
		}
		serveMarkdownSnapshot(w, r, a.pub.newsMarkdown[ed.Slug], ed.URL(), false, true)
		return
	}
	if _, ok := a.pages.editions[slug]; !ok {
		a.renderNotFound(w, r, meta)
		return
	}
	redirectKeepingQuery(w, r, "/news/"+url.PathEscape(slug)+"/", meta.rawQuery)
}

func (a *App) handleSitePage(w http.ResponseWriter, r *http.Request, meta requestMeta, rest string) {
	slug := strings.TrimSuffix(rest, "/")
	if slug == "" || strings.Contains(slug, "/") {
		a.renderNotFound(w, r, meta)
		return
	}
	pageMeta, ok := a.pages.siteMeta[slug]
	if !ok {
		a.renderNotFound(w, r, meta)
		return
	}
	if !strings.HasSuffix(rest, "/") || meta.encodedSlash {
		redirectKeepingQuery(w, r, "/sites/"+url.PathEscape(slug)+"/", meta.rawQuery)
		return
	}
	q := sites.Query(r.URL.Query())
	switch slug {
	case "llm-self-hosting":
		view := sites.BuildLLMSelfHostingView(q, time.Now().UTC())
		a.renderPage(w, r, meta, pageMeta, a.pages.siteSD[slug], http.StatusOK, func(props templates.PageProps) templ.Component {
			return templates.LLMSelfHostingPage(props, view)
		}, templates.CalculatorScript, nil)
	case "mcp-context-cost":
		view := sites.ContextViewFromQuery(q)
		a.renderPage(w, r, meta, pageMeta, a.pages.siteSD[slug], http.StatusOK, func(props templates.PageProps) templ.Component {
			return templates.MCPContextCostPage(props, view)
		}, templates.CalculatorScript, nil)
	default:
		a.renderNotFound(w, r, meta)
	}
}

func (a *App) renderPage(
	w http.ResponseWriter,
	r *http.Request,
	meta requestMeta,
	page site.PageMetadata,
	safeLD templates.SafeJSONLD,
	status int,
	build func(templates.PageProps) templ.Component,
	inlineScript string,
	extra map[string]string,
) {
	props, err := a.renderer.BuildPagePropsWithJSONLD(page, safeLD, meta.nonce, inlineScript)
	if err != nil {
		a.logger.ErrorContext(r.Context(), "build page props failed", "path", logPath(meta.path), "error", err)
		writeStaticBytes(w, r, []byte("Internal Server Error\n"), "text/plain; charset=utf-8", noCache, http.StatusInternalServerError, false)
		return
	}
	buf := templ.GetBuffer()
	defer templ.ReleaseBuffer(buf)
	if err := build(props).Render(r.Context(), buf); err != nil {
		a.logger.ErrorContext(r.Context(), "render template failed", "path", logPath(meta.path), "error", err)
		writeStaticBytes(w, r, []byte("Internal Server Error\n"), "text/plain; charset=utf-8", noCache, http.StatusInternalServerError, false)
		return
	}
	for k, v := range extra {
		w.Header().Set(k, v)
	}
	writeCompressed(w, r, buf.Bytes(), "text/html; charset=utf-8", noCache, status)
}

func (a *App) renderNotFound(w http.ResponseWriter, r *http.Request, meta requestMeta) {
	a.renderPage(w, r, meta, a.pages.notFound, templates.SafeJSONLD{}, http.StatusNotFound, templates.NotFoundPage, "", nil)
}

func redirect301(w http.ResponseWriter, _ *http.Request, target string) {
	w.Header().Set("Location", target)
	w.Header().Set("Content-Length", "0")
	w.WriteHeader(http.StatusMovedPermanently)
}

func redirectKeepingQuery(w http.ResponseWriter, r *http.Request, target, rawQuery string) {
	if rawQuery != "" {
		target += "?" + sanitizeURIBytes(rawQuery)
	}
	redirect301(w, r, target)
}
