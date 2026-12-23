package server

import (
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/a-h/templ"

	"github.com/fmind/www/internal/mcpserver"
	"github.com/fmind/www/internal/site"
	"github.com/fmind/www/internal/templates"
)

type publications struct {
	related            map[string][]site.Article
	markdownBySlug     map[string]string
	markdownSnapshots  map[string]Snapshot
	profile            Snapshot
	profileSchema      Snapshot
	feed               Snapshot
	sitemap            Snapshot
	llmsIndex          Snapshot
	llmsFull           Snapshot
	homeMarkdown       Snapshot
	apiCatalog         Snapshot
	skillBody          Snapshot
	skillIndex         Snapshot
	rootFiles          map[string]Snapshot
	newsAPI            Snapshot
	newsSchema         Snapshot
	newsIndexMarkdown  Snapshot
	newsMarkdownBySlug map[string]string
	newsMarkdown       map[string]Snapshot
	newsFeed           Snapshot
	stylesheet         Snapshot
	contactCard        Snapshot
	serverCard         Snapshot
}

type pageCatalog struct {
	home                   site.PageMetadata
	bioHTML                []templ.Component
	articlesStructuredData string
	connect                site.PageMetadata
	scan                   site.PageMetadata
	notFound               site.PageMetadata
	agents                 site.PageMetadata
	privacy                site.PageMetadata
	sitesIndex             site.PageMetadata
	siteMeta               map[string]site.PageMetadata
	news                   site.PageMetadata
	newsIndex              site.NewsIndex
	editions               map[string]site.NewsEdition
	editionMeta            map[string]site.PageMetadata
	editionNeighbours      map[string]site.EditionNeighbours
	articleMeta            map[string]site.PageMetadata
	articleHTML            map[string]templ.Component
}

// App is the immutable server assembled once at startup.
type App struct {
	cfg              site.Config
	logger           *slog.Logger
	assets           *site.ApplicationAssets
	staticRoot       *os.Root
	pub              publications
	pages            pageCatalog
	renderer         *templates.Renderer
	pageArticles     []site.Article
	routableArticles map[string]site.Article
	pageSearch       *site.SearchIndex
	mcpServer        *mcpserver.PortfolioServer
	mcpHandler       http.Handler
}

// Options overrides default paths for tests or custom deployments.
type Options struct {
	Version    string
	StaticDir  string
	ContentDir string
	NewsDir    string
	Logger     *slog.Logger
}

// New builds the complete immutable App from disk assets, articles, and news.
func New(cfg site.Config, opts Options) (*App, error) {
	started := time.Now()
	phases := map[string]float64{}
	timed := func(name string, fn func() error) error {
		t0 := time.Now()
		err := fn()
		phases[name] = float64(time.Since(t0).Milliseconds()) / 1000.0
		return err
	}

	logger := opts.Logger
	if logger == nil {
		logger = site.ConfigureLogging(cfg, nil)
	}
	staticDir := opts.StaticDir
	if staticDir == "" {
		staticDir = "static"
	}
	contentDir := opts.ContentDir
	if contentDir == "" {
		contentDir = "content/articles"
	}
	newsDir := opts.NewsDir
	if newsDir == "" {
		newsDir = "content/news"
	}
	version := opts.Version
	if version == "" {
		version = "dev"
	}

	var assets *site.ApplicationAssets
	if err := timed("assets", func() error {
		var err error
		assets, err = site.LoadApplicationAssets(staticDir)
		return err
	}); err != nil {
		return nil, fmt.Errorf("load assets: %w", err)
	}

	staticRoot, err := openStaticRoot(staticDir)
	if err != nil {
		return nil, fmt.Errorf("open static root %s: %w", staticDir, err)
	}

	var (
		collection    site.ArticleCollection
		articlesErr   error
		articlesDur   float64
		editions      []site.NewsEdition
		newsErr       error
		newsDur       float64
		loadWaitGroup sync.WaitGroup
	)
	loadWaitGroup.Go(func() {
		t0 := time.Now()
		collection, articlesErr = site.LoadArticles(contentDir, staticDir, assets.ImageSizes, assets.Files)
		articlesDur = float64(time.Since(t0).Milliseconds()) / 1000.0
	})
	loadWaitGroup.Go(func() {
		t0 := time.Now()
		editions, newsErr = site.LoadNews(newsDir)
		newsDur = float64(time.Since(t0).Milliseconds()) / 1000.0
	})
	loadWaitGroup.Wait()
	phases["articles"] = articlesDur
	phases["news"] = newsDur
	if articlesErr != nil {
		_ = staticRoot.Close()
		return nil, fmt.Errorf("load articles: %w", articlesErr)
	}
	if newsErr != nil {
		_ = staticRoot.Close()
		return nil, fmt.Errorf("load news: %w", newsErr)
	}

	publicArticles := site.VisibleArticles(collection.All, false)
	pageArticles := site.VisibleArticles(collection.All, cfg.Environment == site.EnvDevelopment)
	summaries := site.ArticleSummaries(publicArticles)

	var publicSearch *site.SearchIndex
	var pageSearch *site.SearchIndex
	_ = timed("search", func() error {
		publicSearch = site.NewSearchIndex(publicArticles)
		if len(pageArticles) == len(publicArticles) {
			pageSearch = publicSearch
		} else {
			pageSearch = site.NewSearchIndex(pageArticles)
		}
		return nil
	})

	var pub publications
	if err := timed("publications", func() error {
		var err error
		pub, err = buildPublications(assets, staticDir, collection, publicArticles, pageArticles, summaries, editions)
		return err
	}); err != nil {
		_ = staticRoot.Close()
		return nil, fmt.Errorf("build publications: %w", err)
	}

	var pages pageCatalog
	var renderer *templates.Renderer
	if err := timed("renderer", func() error {
		var err error
		pages, renderer, err = buildPagesAndRenderer(assets, collection, editions)
		return err
	}); err != nil {
		_ = staticRoot.Close()
		return nil, fmt.Errorf("build renderer: %w", err)
	}

	var mcpSrv *mcpserver.PortfolioServer
	var mcpHandler http.Handler
	if err := timed("mcp", func() error {
		mcpSrv = mcpserver.NewPortfolioServer(
			version,
			summaries,
			publicSearch,
			publicArticles,
			pub.markdownBySlug,
			editions,
			pub.newsMarkdownBySlug,
			pub.profile.Body,
		)
		cardBytes, err := mcpSrv.RenderServerCard()
		if err != nil {
			return err
		}
		pub.serverCard = NewSnapshot(cardBytes, "", true)
		mcpHandler = withDynamicCompression(mcpSrv.NewHTTPHandler(cfg.Environment, logger))
		return nil
	}); err != nil {
		_ = staticRoot.Close()
		return nil, fmt.Errorf("build MCP server: %w", err)
	}

	routable := make(map[string]site.Article, len(pageArticles))
	for _, art := range pageArticles {
		routable[art.Slug] = art
	}

	phases["total"] = float64(time.Since(started).Milliseconds()) / 1000.0
	logger.Info("application startup timed", "phase_seconds", phases)

	return &App{
		cfg:              cfg,
		logger:           logger,
		assets:           assets,
		staticRoot:       staticRoot,
		pub:              pub,
		pages:            pages,
		renderer:         renderer,
		pageArticles:     pageArticles,
		routableArticles: routable,
		pageSearch:       pageSearch,
		mcpServer:        mcpSrv,
		mcpHandler:       mcpHandler,
	}, nil
}

// Close releases the os.Root handle opened for static files.
func (a *App) Close() error {
	if a.staticRoot != nil {
		return a.staticRoot.Close()
	}
	return nil
}

// Handler returns the root HTTP handler with security, redirect, trace, and analytics middleware.
func (a *App) Handler() http.Handler {
	return a.middleware(a.routeRequest)
}

func buildPublications(
	assets *site.ApplicationAssets,
	staticDir string,
	collection site.ArticleCollection,
	publicArticles []site.Article,
	pageArticles []site.Article,
	summaries []site.ArticleSummary,
	editions []site.NewsEdition,
) (publications, error) {
	mdBySlug := site.ArticleMarkdownIndex(collection.All)
	mdSnaps := make(map[string]Snapshot, len(mdBySlug))
	for slug, text := range mdBySlug {
		mdSnaps[slug] = NewSnapshot([]byte(text), "", false)
	}

	var newsModified *time.Time
	for _, ed := range editions {
		mod := ed.Modified()
		if newsModified == nil || mod.After(*newsModified) {
			m := mod
			newsModified = &m
		}
	}

	llms := site.RenderLLMSTxt(publicArticles)
	profileBytes, err := site.RenderProfileJSON(summaries)
	if err != nil {
		return publications{}, err
	}
	profileSchema, err := site.RenderProfileSchema()
	if err != nil {
		return publications{}, err
	}
	homeMD, err := site.RenderHomeMarkdown(summaries)
	if err != nil {
		return publications{}, err
	}
	apiCatalog, err := site.RenderAPICatalog()
	if err != nil {
		return publications{}, err
	}
	skillBody, skillIndex, err := site.PublicSkill()
	if err != nil {
		return publications{}, err
	}
	newsAPI, err := site.RenderNewsJSON(editions)
	if err != nil {
		return publications{}, err
	}
	newsSchema, err := site.RenderNewsSchema()
	if err != nil {
		return publications{}, err
	}
	contactCard, err := site.RenderContactCard(staticDir)
	if err != nil {
		return publications{}, err
	}

	rootFiles := make(map[string]Snapshot, len(assets.RootFiles))
	for p, rf := range assets.RootFiles {
		rootFiles[p] = NewSnapshot(rf.Body, "", strings.HasPrefix(rf.ContentType, "text/"))
	}

	newsMDBySlug := make(map[string]string, len(editions))
	newsMDSnaps := make(map[string]Snapshot, len(editions))
	for _, ed := range editions {
		text := site.RenderNewsMarkdown(ed)
		newsMDBySlug[ed.Slug] = text
		newsMDSnaps[ed.Slug] = NewSnapshot([]byte(text), "", false)
	}

	return publications{
		related:            site.RelatedArticleIndex(pageArticles),
		markdownBySlug:     mdBySlug,
		markdownSnapshots:  mdSnaps,
		profile:            NewSnapshot(profileBytes, "", true),
		profileSchema:      NewSnapshot(profileSchema, "", true),
		feed:               NewSnapshot([]byte(site.RenderAtomFeed(publicArticles)), "", true),
		sitemap:            NewSnapshot([]byte(site.RenderSitemap(publicArticles, newsModified)), "", true),
		llmsIndex:          NewSnapshot([]byte(llms), "", true),
		llmsFull:           NewSnapshot([]byte(site.RenderLLMSFull(llms, publicArticles, mdBySlug)), "", true),
		homeMarkdown:       NewSnapshot(homeMD, "", false),
		apiCatalog:         NewSnapshot(apiCatalog, "", true),
		skillBody:          NewSnapshot(skillBody, "", true),
		skillIndex:         NewSnapshot(skillIndex, "", true),
		rootFiles:          rootFiles,
		newsAPI:            NewSnapshot(newsAPI, "", true),
		newsSchema:         NewSnapshot(newsSchema, "", true),
		newsIndexMarkdown:  NewSnapshot([]byte(site.RenderNewsIndexMarkdown(editions)), "", false),
		newsMarkdownBySlug: newsMDBySlug,
		newsMarkdown:       newsMDSnaps,
		newsFeed:           NewSnapshot([]byte(site.RenderNewsFeed(editions)), "", true),
		stylesheet:         NewSnapshot([]byte(assets.Stylesheet), `W/"`+assets.StylesheetDigest+`"`, true),
		contactCard:        NewSnapshot(contactCard, "", true),
	}, nil
}

func buildPagesAndRenderer(
	assets *site.ApplicationAssets,
	collection site.ArticleCollection,
	editions []site.NewsEdition,
) (pageCatalog, *templates.Renderer, error) {
	imageSizes := assets.ImageSizes
	homeSD := site.GetStructuredData()
	articlesSD := site.ArticleIndexStructuredData(imageSizes)

	siteMeta := make(map[string]site.PageMetadata, len(site.SitePages))
	for _, sp := range site.SitePages {
		siteMeta[sp.Slug] = site.SitePageMetadata(sp, site.SiteStructuredData(sp, imageSizes))
	}

	editionsMap := make(map[string]site.NewsEdition, len(editions))
	editionMeta := make(map[string]site.PageMetadata, len(editions))
	for _, ed := range editions {
		editionsMap[ed.Slug] = ed
		editionMeta[ed.Slug] = site.NewsEditionMetadata(ed)
	}

	articleMeta := make(map[string]site.PageMetadata, len(collection.All))
	articleRawHTML := make([]string, 0, len(collection.All))
	for _, art := range collection.All {
		articleMeta[art.Slug] = site.ArticleMetadata(&art, site.ArticleStructuredData(art, imageSizes), imageSizes)
		articleRawHTML = append(articleRawHTML, art.HTML)
	}

	connectMeta := site.ConnectMetadata(imageSizes)
	scanMeta := site.ScanMetadata(imageSizes)
	agentsMeta := site.AgentsMetadata(imageSizes)
	privacyMeta := site.PrivacyMetadata(imageSizes)
	sitesIndexMeta := site.SiteIndexMetadata(imageSizes)
	newsMeta := site.NewsIndexMetadata(imageSizes)

	bioRawHTML := make([]string, len(site.Biography))
	for i, p := range site.Biography {
		bioRawHTML[i] = site.MarkdownToHTML(p)
	}

	allSD := make([]string, 0, 8+len(editionMeta)+len(siteMeta)+len(articleMeta))
	allSD = append(allSD,
		homeSD, articlesSD, sitesIndexMeta.StructuredData, connectMeta.StructuredData,
		scanMeta.StructuredData, agentsMeta.StructuredData, privacyMeta.StructuredData, newsMeta.StructuredData,
	)
	for _, m := range editionMeta {
		allSD = append(allSD, m.StructuredData)
	}
	for _, m := range siteMeta {
		allSD = append(allSD, m.StructuredData)
	}
	for _, m := range articleMeta {
		allSD = append(allSD, m.StructuredData)
	}

	renderer, err := templates.NewRenderer(assets, articleRawHTML, bioRawHTML, allSD, nil)
	if err != nil {
		return pageCatalog{}, nil, err
	}

	bioHTML := make([]templ.Component, len(bioRawHTML))
	for i, raw := range bioRawHTML {
		comp, err := renderer.TrustedHTML(raw, "biography")
		if err != nil {
			return pageCatalog{}, nil, err
		}
		bioHTML[i] = comp
	}

	articleHTML := make(map[string]templ.Component, len(collection.All))
	for _, art := range collection.All {
		comp, err := renderer.TrustedHTML(art.HTML, "article")
		if err != nil {
			return pageCatalog{}, nil, err
		}
		articleHTML[art.Slug] = comp
	}

	return pageCatalog{
		home:                   site.HomeMetadata(homeSD),
		bioHTML:                bioHTML,
		articlesStructuredData: articlesSD,
		connect:                connectMeta,
		scan:                   scanMeta,
		notFound:               site.NotFoundMetadata(),
		agents:                 agentsMeta,
		privacy:                privacyMeta,
		sitesIndex:             sitesIndexMeta,
		siteMeta:               siteMeta,
		news:                   newsMeta,
		newsIndex:              site.SplitNewsIndex(editions),
		editions:               editionsMap,
		editionMeta:            editionMeta,
		editionNeighbours:      site.AdjacentEditions(editions),
		articleMeta:            articleMeta,
		articleHTML:            articleHTML,
	}, renderer, nil
}
