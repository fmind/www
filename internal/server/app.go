package server

import (
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/a-h/templ"
	"github.com/andybalholm/brotli"

	"github.com/fmind/www/internal/mcpserver"
	"github.com/fmind/www/internal/site"
	"github.com/fmind/www/internal/templates"
)

type publications struct {
	related           map[string][]site.Article
	markdownSnapshots map[string]Snapshot
	profile           Snapshot
	profileSchema     Snapshot
	feed              Snapshot
	sitemap           Snapshot
	llmsIndex         Snapshot
	llmsFull          Snapshot
	homeMarkdown      Snapshot
	apiCatalog        Snapshot
	skillBody         Snapshot
	skillIndex        Snapshot
	rootFiles         map[string]Snapshot
	newsAPI           Snapshot
	newsSchema        Snapshot
	newsIndexMarkdown Snapshot
	newsMarkdown      map[string]Snapshot
	newsFeed          Snapshot
	stylesheet        Snapshot
	contactCard       Snapshot
	serverCard        Snapshot
}

type pageCatalog struct {
	home              site.PageMetadata
	homeSD            templates.SafeJSONLD
	bioHTML           []templ.Component
	articlesSD        templates.SafeJSONLD
	connect           site.PageMetadata
	connectSD         templates.SafeJSONLD
	scan              site.PageMetadata
	scanSD            templates.SafeJSONLD
	notFound          site.PageMetadata
	agents            site.PageMetadata
	agentsSD          templates.SafeJSONLD
	privacy           site.PageMetadata
	privacySD         templates.SafeJSONLD
	sitesIndex        site.PageMetadata
	sitesIndexSD      templates.SafeJSONLD
	siteMeta          map[string]site.PageMetadata
	siteSD            map[string]templates.SafeJSONLD
	news              site.PageMetadata
	newsSD            templates.SafeJSONLD
	newsIndex         site.NewsIndex
	editions          map[string]site.NewsEdition
	editionMeta       map[string]site.PageMetadata
	editionSD         map[string]templates.SafeJSONLD
	editionNeighbours map[string]site.EditionNeighbours
	articleMeta       map[string]site.PageMetadata
	articleSD         map[string]templates.SafeJSONLD
	articleHTML       map[string]templ.Component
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

	staticRoot, err := os.OpenRoot(staticDir)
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

	bw := brotli.NewWriterLevel(io.Discard, compressionQualityBrotli)
	var built builtPublications
	if err := timed("publications", func() error {
		var err error
		built, err = buildPublications(assets, staticDir, publicArticles, pageArticles, summaries, editions, bw)
		return err
	}); err != nil {
		_ = staticRoot.Close()
		return nil, fmt.Errorf("build publications: %w", err)
	}
	pub := built.pub
	for i := range editions {
		editions[i].Source = ""
	}

	var pages pageCatalog
	var renderer *templates.Renderer
	if err := timed("renderer", func() error {
		var err error
		pages, renderer, err = buildPagesAndRenderer(assets, pageArticles, editions)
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
			built.markdownBySlug,
			editions,
			built.newsMarkdownBySlug,
			pub.profile.Body,
		)
		cardBytes, err := mcpSrv.RenderServerCard()
		if err != nil {
			return err
		}
		pub.serverCard = newSnapshotWithBrotli(cardBytes, "", true, bw)
		mcpHandler = withDynamicCompression(mcpSrv.NewHTTPHandler(logger))
		return nil
	}); err != nil {
		_ = staticRoot.Close()
		return nil, fmt.Errorf("build MCP server: %w", err)
	}

	// Release startup-only payloads so the steady-state heap keeps only serving state.
	assets.Stylesheet = ""
	assets.Files = nil
	routable := make(map[string]site.Article, len(pageArticles))
	for i := range pageArticles {
		pageArticles[i].HTML = ""
		pageArticles[i].Markdown = ""
		pageArticles[i].SearchText = ""
		routable[pageArticles[i].Slug] = pageArticles[i]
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

type builtPublications struct {
	pub                publications
	markdownBySlug     map[string]string
	newsMarkdownBySlug map[string]string
}

func buildPublications(
	assets *site.ApplicationAssets,
	staticDir string,
	publicArticles []site.Article,
	pageArticles []site.Article,
	summaries []site.ArticleSummary,
	editions []site.NewsEdition,
	bw *brotli.Writer,
) (builtPublications, error) {
	mdBySlug := site.ArticleMarkdownIndex(pageArticles)
	mdSnaps := make(map[string]Snapshot, len(mdBySlug))
	for slug, text := range mdBySlug {
		mdSnaps[slug] = newSnapshotWithBrotli([]byte(text), "", false, nil)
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
		return builtPublications{}, err
	}
	profileSchema, err := site.RenderProfileSchema()
	if err != nil {
		return builtPublications{}, err
	}
	homeMD := site.RenderHomeMarkdown(summaries)
	apiCatalog, err := site.RenderAPICatalog()
	if err != nil {
		return builtPublications{}, err
	}
	skillBody, skillIndex, err := site.PublicSkill()
	if err != nil {
		return builtPublications{}, err
	}
	newsAPI, err := site.RenderNewsJSON(editions)
	if err != nil {
		return builtPublications{}, err
	}
	newsSchema, err := site.RenderNewsSchema()
	if err != nil {
		return builtPublications{}, err
	}
	contactCard, err := site.RenderContactCard(staticDir)
	if err != nil {
		return builtPublications{}, err
	}

	rootFiles := make(map[string]Snapshot, len(assets.RootFiles))
	for p, rf := range assets.RootFiles {
		rootFiles[p] = newSnapshotWithBrotli(rf.Body, "", strings.HasPrefix(rf.ContentType, "text/"), bw)
	}

	newsMDBySlug := make(map[string]string, len(editions))
	newsMDSnaps := make(map[string]Snapshot, len(editions))
	for _, ed := range editions {
		text := site.RenderNewsMarkdown(ed)
		newsMDBySlug[ed.Slug] = text
		newsMDSnaps[ed.Slug] = newSnapshotWithBrotli([]byte(text), "", false, nil)
	}

	return builtPublications{
		pub: publications{
			related:           site.RelatedArticleIndex(pageArticles),
			markdownSnapshots: mdSnaps,
			profile:           newSnapshotWithBrotli(profileBytes, "", true, bw),
			profileSchema:     newSnapshotWithBrotli(profileSchema, "", true, bw),
			feed:              newSnapshotWithBrotli([]byte(site.RenderAtomFeed(publicArticles)), "", true, bw),
			sitemap:           newSnapshotWithBrotli([]byte(site.RenderSitemap(publicArticles, newsModified)), "", true, bw),
			llmsIndex:         newSnapshotWithBrotli([]byte(llms), "", true, bw),
			llmsFull:          newSnapshotWithBrotli([]byte(site.RenderLLMSFull(llms, publicArticles, mdBySlug)), "", true, bw),
			homeMarkdown:      newSnapshotWithBrotli(homeMD, "", false, nil),
			apiCatalog:        newSnapshotWithBrotli(apiCatalog, "", true, bw),
			skillBody:         newSnapshotWithBrotli(skillBody, "", true, bw),
			skillIndex:        newSnapshotWithBrotli(skillIndex, "", true, bw),
			rootFiles:         rootFiles,
			newsAPI:           newSnapshotWithBrotli(newsAPI, "", true, bw),
			newsSchema:        newSnapshotWithBrotli(newsSchema, "", true, bw),
			newsIndexMarkdown: newSnapshotWithBrotli([]byte(site.RenderNewsIndexMarkdown(editions)), "", false, nil),
			newsMarkdown:      newsMDSnaps,
			newsFeed:          newSnapshotWithBrotli([]byte(site.RenderNewsFeed(editions)), "", true, bw),
			stylesheet:        newSnapshotWithBrotli([]byte(assets.Stylesheet), `W/"`+assets.StylesheetDigest+`"`, true, bw),
			contactCard:       newSnapshotWithBrotli(contactCard, "", true, bw),
		},
		markdownBySlug:     mdBySlug,
		newsMarkdownBySlug: newsMDBySlug,
	}, nil
}

func buildPagesAndRenderer(
	assets *site.ApplicationAssets,
	pageArticles []site.Article,
	editions []site.NewsEdition,
) (pageCatalog, *templates.Renderer, error) {
	imageSizes := assets.ImageSizes
	homeMeta := site.HomeMetadata()
	homeSD, err := templates.ParseSafeJSONLD(site.GetStructuredData())
	if err != nil {
		return pageCatalog{}, nil, err
	}
	articlesSD, err := templates.ParseSafeJSONLD(site.ArticleIndexStructuredData(imageSizes))
	if err != nil {
		return pageCatalog{}, nil, err
	}

	siteMeta := make(map[string]site.PageMetadata, len(site.SitePages))
	siteSD := make(map[string]templates.SafeJSONLD, len(site.SitePages))
	for _, sp := range site.SitePages {
		sd, err := templates.ParseSafeJSONLD(site.SiteStructuredData(sp, imageSizes))
		if err != nil {
			return pageCatalog{}, nil, err
		}
		siteMeta[sp.Slug] = site.SitePageMetadata(sp)
		siteSD[sp.Slug] = sd
	}

	editionsMap := make(map[string]site.NewsEdition, len(editions))
	editionMeta := make(map[string]site.PageMetadata, len(editions))
	editionSD := make(map[string]templates.SafeJSONLD, len(editions))
	for _, ed := range editions {
		editionsMap[ed.Slug] = ed
		editionMeta[ed.Slug] = site.NewsEditionMetadata(ed)
		editionSD[ed.Slug] = templates.SafeJSONLD{}
	}

	articleMeta := make(map[string]site.PageMetadata, len(pageArticles))
	articleSD := make(map[string]templates.SafeJSONLD, len(pageArticles))
	articleHTML := make(map[string]templ.Component, len(pageArticles))
	for _, art := range pageArticles {
		sd, err := templates.ParseSafeJSONLD(site.ArticleStructuredData(art, imageSizes))
		if err != nil {
			return pageCatalog{}, nil, err
		}
		comp, err := templates.ValidateHTMLComponent(art.HTML, "article")
		if err != nil {
			return pageCatalog{}, nil, err
		}
		articleMeta[art.Slug] = site.ArticleMetadata(&art)
		articleSD[art.Slug] = sd
		articleHTML[art.Slug] = comp
	}

	connectMeta, connectRawLD := site.ConnectMetadata(imageSizes)
	connectSD, err := templates.ParseSafeJSONLD(connectRawLD)
	if err != nil {
		return pageCatalog{}, nil, err
	}
	scanMeta, scanRawLD := site.ScanMetadata(imageSizes)
	scanSD, err := templates.ParseSafeJSONLD(scanRawLD)
	if err != nil {
		return pageCatalog{}, nil, err
	}
	agentsMeta, agentsRawLD := site.AgentsMetadata(imageSizes)
	agentsSD, err := templates.ParseSafeJSONLD(agentsRawLD)
	if err != nil {
		return pageCatalog{}, nil, err
	}
	privacyMeta, privacyRawLD := site.PrivacyMetadata(imageSizes)
	privacySD, err := templates.ParseSafeJSONLD(privacyRawLD)
	if err != nil {
		return pageCatalog{}, nil, err
	}
	sitesIndexMeta, sitesIndexRawLD := site.SiteIndexMetadata(imageSizes)
	sitesIndexSD, err := templates.ParseSafeJSONLD(sitesIndexRawLD)
	if err != nil {
		return pageCatalog{}, nil, err
	}
	newsMeta, newsRawLD := site.NewsIndexMetadata(imageSizes)
	newsSD, err := templates.ParseSafeJSONLD(newsRawLD)
	if err != nil {
		return pageCatalog{}, nil, err
	}

	bioHTML := make([]templ.Component, len(site.Biography))
	for i, p := range site.Biography {
		comp, err := templates.ValidateHTMLComponent(site.MarkdownToHTML(p), "biography")
		if err != nil {
			return pageCatalog{}, nil, err
		}
		bioHTML[i] = comp
	}

	renderer := templates.NewRenderer(assets, nil)
	return pageCatalog{
		home:              homeMeta,
		homeSD:            homeSD,
		bioHTML:           bioHTML,
		articlesSD:        articlesSD,
		connect:           connectMeta,
		connectSD:         connectSD,
		scan:              scanMeta,
		scanSD:            scanSD,
		notFound:          site.NotFoundMetadata(),
		agents:            agentsMeta,
		agentsSD:          agentsSD,
		privacy:           privacyMeta,
		privacySD:         privacySD,
		sitesIndex:        sitesIndexMeta,
		sitesIndexSD:      sitesIndexSD,
		siteMeta:          siteMeta,
		siteSD:            siteSD,
		news:              newsMeta,
		newsSD:            newsSD,
		newsIndex:         site.SplitNewsIndex(editions),
		editions:          editionsMap,
		editionMeta:       editionMeta,
		editionSD:         editionSD,
		editionNeighbours: site.AdjacentEditions(editions),
		articleMeta:       articleMeta,
		articleSD:         articleSD,
		articleHTML:       articleHTML,
	}, renderer, nil
}
