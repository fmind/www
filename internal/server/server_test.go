package server

import (
	"bytes"
	"compress/gzip"
	"encoding/json/v2"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/andybalholm/brotli"
	"github.com/google/jsonschema-go/jsonschema"

	"github.com/fmind/www/internal/site"
)

type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) Reset() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.buf.Reset()
}

func (b *lockedBuffer) Bytes() []byte {
	b.mu.Lock()
	defer b.mu.Unlock()
	cp := make([]byte, b.buf.Len())
	copy(cp, b.buf.Bytes())
	return cp
}

func (b *lockedBuffer) String() string {
	return string(b.Bytes())
}

type sharedFixture struct {
	app *App
	err error
}

var (
	baseOnce sync.Once
	baseFix  sharedFixture
)

func getTestApp(t *testing.T, env site.Environment) (*App, *lockedBuffer) {
	t.Helper()
	baseOnce.Do(func() {
		root, err := filepath.Abs(filepath.Join("..", ".."))
		if err != nil {
			baseFix.err = err
			return
		}
		cfg := site.Config{Environment: site.EnvProduction, Host: "127.0.0.1", Port: 8080, GoogleCloudProject: "www-fmind-dev"}
		app, err := New(cfg, Options{
			Version:    "3.0.0",
			StaticDir:  filepath.Join(root, "static"),
			ContentDir: filepath.Join(root, "content/articles"),
			NewsDir:    filepath.Join(root, "content/news"),
			Logger:     site.ConfigureLogging(cfg, io.Discard),
		})
		if err != nil {
			baseFix.err = err
			return
		}
		baseFix.app = app
	})
	if baseFix.err != nil {
		t.Fatalf("server.New: %v", baseFix.err)
	}
	buf := &lockedBuffer{}
	clone := *baseFix.app
	clone.cfg.Environment = env
	clone.logger = site.ConfigureLogging(clone.cfg, buf)
	return &clone, buf
}

func doReq(t *testing.T, h http.Handler, method, target, host string, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequestWithContext(t.Context(), method, target, nil)
	req.Host = host
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestSecurityHeadersRedirectsAndMTASTS(t *testing.T) {
	t.Parallel()
	app, _ := getTestApp(t, site.EnvProduction)
	h := app.Handler()

	// mta-sts host isolation.
	rec := doReq(t, h, http.MethodGet, "/.well-known/mta-sts.txt", "mta-sts.fmind.dev", nil)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "mode: enforce") {
		t.Fatalf("mta-sts GET got %d: %q", rec.Code, rec.Body.String())
	}
	rec = doReq(t, h, http.MethodPost, "/.well-known/mta-sts.txt", "mta-sts.fmind.dev", nil)
	if rec.Code != 405 || rec.Header().Get("Allow") != "GET, HEAD" {
		t.Fatalf("mta-sts POST got %d Allow=%q", rec.Code, rec.Header().Get("Allow"))
	}
	rec = doReq(t, h, http.MethodGet, "/", "mta-sts.fmind.dev", nil)
	if rec.Code != 404 {
		t.Fatalf("mta-sts / got %d, want 404", rec.Code)
	}

	// Apex redirects: 301 GET/HEAD, 308 POST.
	rec = doReq(t, h, http.MethodGet, "/articles/?tag=Agent", "fmind.dev", nil)
	if rec.Code != 301 || rec.Header().Get("Location") != "https://www.fmind.dev/articles/?tag=Agent" {
		t.Fatalf("apex GET got %d Location=%q", rec.Code, rec.Header().Get("Location"))
	}
	rec = doReq(t, h, http.MethodPost, "/mcp", "fmind.dev", nil)
	if rec.Code != 308 || rec.Header().Get("Location") != "https://www.fmind.dev/mcp" {
		t.Fatalf("apex POST got %d Location=%q", rec.Code, rec.Header().Get("Location"))
	}
	// Percent-encoded path delimiters must survive apex redirect without decoding into raw URI delimiters.
	for path, wantLoc := range map[string]string{
		"/articles/100%25": "https://www.fmind.dev/articles/100%25",
		"/foo%3Fbar?a=1":   "https://www.fmind.dev/foo%3Fbar?a=1",
		"/foo%23bar?a=1":   "https://www.fmind.dev/foo%23bar?a=1",
	} {
		rec = doReq(t, h, http.MethodGet, path, "fmind.dev", nil)
		if rec.Code != 301 || rec.Header().Get("Location") != wantLoc {
			t.Fatalf("apex GET %s got %d Location=%q, want 301 -> %q", path, rec.Code, rec.Header().Get("Location"), wantLoc)
		}
	}

	// Homepage security headers + CSP nonce + HSTS + Vary.
	rec = doReq(t, h, http.MethodGet, "/", "www.fmind.dev", nil)
	if rec.Code != 200 {
		t.Fatalf("GET / got %d", rec.Code)
	}
	csp := rec.Header().Get("Content-Security-Policy")
	if !strings.Contains(csp, "'strict-dynamic'") || !strings.Contains(csp, "'nonce-") {
		t.Fatalf("missing CSP nonce/strict-dynamic: %q", csp)
	}
	if rec.Header().Get("Strict-Transport-Security") == "" {
		t.Fatal("missing HSTS header in production")
	}
	if !strings.Contains(strings.ToLower(strings.Join(rec.Header().Values("Vary"), ",")), "accept-encoding") {
		t.Fatalf("missing Vary: Accept-Encoding: %v", rec.Header().Values("Vary"))
	}

	// Sec-Fetch-Site cross-origin block on /mcp via http.NewCrossOriginProtection.
	rec = doReq(t, h, http.MethodPost, "/mcp", "www.fmind.dev", map[string]string{"Sec-Fetch-Site": "cross-site"})
	if rec.Code != 403 {
		t.Fatalf("cross-site /mcp got %d, want 403", rec.Code)
	}

	// Repeated slash & %2F redirects.
	rec = doReq(t, h, http.MethodGet, "/agents%2F", "www.fmind.dev", nil)
	if rec.Code != 301 || rec.Header().Get("Location") != "/agents" {
		t.Fatalf("/agents%%2F got %d Location=%q", rec.Code, rec.Header().Get("Location"))
	}
	for path, want := range map[string]string{
		"/contact":   "/connect",
		"/contact/":  "/connect",
		"/support":   "/connect",
		"/support/":  "/connect",
		"/about":     "/",
		"/about/":    "/",
		"/about-us":  "/",
		"/about-us/": "/",
	} {
		rec = doReq(t, h, http.MethodGet, path, "www.fmind.dev", nil)
		if rec.Code != 301 || rec.Header().Get("Location") != want {
			t.Fatalf("%s got %d Location=%q, want 301 -> %q", path, rec.Code, rec.Header().Get("Location"), want)
		}
	}

	// /security.txt and /.well-known/security.txt match SECURITY.md contact email.
	for _, secPath := range []string{"/security.txt", "/.well-known/security.txt"} {
		rec = doReq(t, h, http.MethodGet, secPath, "www.fmind.dev", nil)
		if rec.Code != 200 || !strings.Contains(rec.Body.String(), "Contact: mailto:github@fmind.dev\n") {
			t.Fatalf("%s got %d body=%q, want Contact: mailto:github@fmind.dev", secPath, rec.Code, rec.Body.String())
		}
	}

	// IPv6 host extraction.
	if got := site.ExtractHost("[::1]:8080"); got != "::1" {
		t.Fatalf("site.ExtractHost([::1]:8080) = %q, want ::1", got)
	}
	if got := site.ExtractHost("[::1]"); got != "::1" {
		t.Fatalf("site.ExtractHost([::1]) = %q, want ::1", got)
	}
}

func TestStaticAssetsCompressionAndAnalytics(t *testing.T) {
	t.Parallel()
	app, logBuf := getTestApp(t, site.EnvProduction)
	h := app.Handler()

	// Immutable cache control + strong ETag + If-Match 412 + If-None-Match 304 + Range 206/416.
	digest := app.assets.Hashes["/static/img/avatar.webp"]
	if digest == "" {
		t.Fatal("missing avatar.webp hash in asset inventory")
	}
	rec := doReq(t, h, http.MethodGet, "/static/img/avatar.webp?v="+digest, "www.fmind.dev", nil)
	if rec.Code != 200 || !strings.Contains(rec.Header().Get("Cache-Control"), "immutable") || rec.Header().Get("ETag") != `"`+digest+`"` {
		t.Fatalf("static asset got %d cc=%q etag=%q", rec.Code, rec.Header().Get("Cache-Control"), rec.Header().Get("ETag"))
	}
	rec = doReq(t, h, http.MethodGet, "/static/img/avatar.webp", "www.fmind.dev", map[string]string{"If-Match": `"wrong"`})
	if rec.Code != 412 {
		t.Fatalf("If-Match mismatch got %d, want 412", rec.Code)
	}
	rec = doReq(t, h, http.MethodGet, "/static/img/avatar.webp", "www.fmind.dev", map[string]string{"If-None-Match": `"` + digest + `"`})
	if rec.Code != 304 {
		t.Fatalf("If-None-Match match got %d, want 304", rec.Code)
	}
	// Multiple If-Match and If-None-Match header lines must all be evaluated per RFC 9110.
	multiMatchReq := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/static/img/avatar.webp", nil)
	multiMatchReq.Host = "www.fmind.dev"
	multiMatchReq.Header.Add("If-Match", `"other"`)
	multiMatchReq.Header.Add("If-Match", `"`+digest+`"`)
	multiMatchRec := httptest.NewRecorder()
	h.ServeHTTP(multiMatchRec, multiMatchReq)
	if multiMatchRec.Code != http.StatusOK {
		t.Fatalf("multi-header If-Match got %d, want 200", multiMatchRec.Code)
	}
	multiNoneReq := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/static/img/avatar.webp", nil)
	multiNoneReq.Host = "www.fmind.dev"
	multiNoneReq.Header.Add("If-None-Match", `"other"`)
	multiNoneReq.Header.Add("If-None-Match", `"`+digest+`"`)
	multiNoneRec := httptest.NewRecorder()
	h.ServeHTTP(multiNoneRec, multiNoneReq)
	if multiNoneRec.Code != http.StatusNotModified {
		t.Fatalf("multi-header If-None-Match got %d, want 304", multiNoneRec.Code)
	}
	rec = doReq(t, h, http.MethodGet, "/static/img/avatar.webp", "www.fmind.dev", map[string]string{"Range": "bytes=0-15"})
	if rec.Code != 206 || rec.Body.Len() != 16 {
		t.Fatalf("Range got %d len=%d, want 206 len=16", rec.Code, rec.Body.Len())
	}
	rec = doReq(t, h, http.MethodGet, "/static/img/avatar.webp", "www.fmind.dev", map[string]string{"Range": "bytes=99999999-"})
	if rec.Code != 416 {
		t.Fatalf("unsatisfiable Range got %d, want 416", rec.Code)
	}

	// Precompressed Brotli & Gzip negotiation.
	rec = doReq(t, h, http.MethodGet, "/api/profile", "www.fmind.dev", map[string]string{"Accept-Encoding": "br, gzip"})
	if rec.Code != 200 || rec.Header().Get("Content-Encoding") != "br" {
		t.Fatalf("/api/profile br got %d enc=%q", rec.Code, rec.Header().Get("Content-Encoding"))
	}
	brData, err := io.ReadAll(brotli.NewReader(bytes.NewReader(rec.Body.Bytes())))
	if err != nil || !bytes.Contains(brData, []byte(`"Fmind"`)) {
		t.Fatalf("brotli decode failed: err=%v", err)
	}
	rec = doReq(t, h, http.MethodGet, "/api/profile", "www.fmind.dev", map[string]string{"Accept-Encoding": "gzip;q=1, br;q=0"})
	if rec.Code != 200 || rec.Header().Get("Content-Encoding") != "gzip" {
		t.Fatalf("/api/profile gzip got %d enc=%q", rec.Code, rec.Header().Get("Content-Encoding"))
	}
	gz, err := gzip.NewReader(bytes.NewReader(rec.Body.Bytes()))
	if err != nil {
		t.Fatalf("gzip reader: %v", err)
	}
	gzData, err := io.ReadAll(gz)
	_ = gz.Close()
	if err != nil || !bytes.Contains(gzData, []byte(`"Fmind"`)) {
		t.Fatalf("gzip decode failed: err=%v", err)
	}

	// Cookieless analytics_pageview must NOT emit logging.googleapis.com/trace even when trace headers are present.
	logBuf.Reset()
	rec = doReq(t, h, http.MethodGet, "/does-not-exist-secret?utm_source=gh&evil=1", "www.fmind.dev", map[string]string{
		"User-Agent":            "Mozilla/5.0",
		"Referer":               "https://example.org/post?token=secret",
		"Traceparent":           "00-0123456789abcdef0123456789abcdef-0123456789abcdef-01",
		"X-Cloud-Trace-Context": "0123456789abcdef0123456789abcdef/1;o=1",
	})
	if rec.Code != 404 {
		t.Fatalf("missing path got %d, want 404", rec.Code)
	}
	var entry map[string]any
	if err := json.Unmarshal(logBuf.Bytes(), &entry); err != nil {
		t.Fatalf("invalid analytics JSON %q: %v", logBuf.String(), err)
	}
	botFlag, hasBot := entry["bot"].(bool)
	if entry["msg"] != "analytics_pageview" || entry["path"] != "/404" || entry["referer"] != "example.org" || entry["utm_source"] != "gh" || !hasBot || botFlag {
		t.Fatalf("unexpected analytics log entry: %s", logBuf.String())
	}
	if _, hasTrace := entry[site.CloudTraceLogKey]; hasTrace {
		t.Fatalf("analytics_pageview leaked Cloud Trace ID: %s", logBuf.String())
	}
	if strings.Contains(logBuf.String(), "does-not-exist-secret") || strings.Contains(logBuf.String(), "token=secret") {
		t.Fatalf("analytics log leaked sensitive path or referer query: %s", logBuf.String())
	}
}

func TestContentRoutesDiscoveryAndDevMode(t *testing.T) {
	t.Parallel()
	app, _ := getTestApp(t, site.EnvProduction)
	h := app.Handler()

	paths := []string{
		"/health",
		"/security.txt",
		"/.well-known/security.txt",
		app.assets.StylesheetURL(),
		"/sitemap.xml",
		"/articles/feed.xml",
		"/news/feed.xml",
		"/llms.txt",
		"/llms-full.txt",
		"/api/profile",
		"/api/profile/schema.json",
		"/api/news",
		"/api/news/schema.json",
		"/.well-known/api-catalog",
		"/.well-known/agent-skills/index.json",
		site.AgentSkillPath,
		"/.well-known/mcp/server-card.json",
		"/connect.vcf",
		"/agents",
		"/privacy",
		"/connect",
		"/scan",
		"/articles/",
		"/news/",
		"/sites/",
		"/sites/llm-self-hosting/",
		"/sites/mcp-context-cost/",
	}
	for _, p := range paths {
		rec := doReq(t, h, http.MethodGet, p, "www.fmind.dev", nil)
		if rec.Code != http.StatusOK {
			t.Errorf("GET %s = %d, want 200", p, rec.Code)
		}
	}

	// Markdown negotiation on home, article, and news.
	if len(app.pageArticles) == 0 {
		t.Fatal("expected at least one article")
	}
	art := app.pageArticles[0]
	for _, p := range []string{"/", "/articles/" + art.Slug + "/", "/news/"} {
		rec := doReq(t, h, http.MethodGet, p, "www.fmind.dev", map[string]string{"Accept": "text/markdown"})
		if rec.Code != 200 || !strings.HasPrefix(rec.Header().Get("Content-Type"), "text/markdown") {
			t.Errorf("GET %s (markdown) = %d ct=%q", p, rec.Code, rec.Header().Get("Content-Type"))
		}
	}
	rec := doReq(t, h, http.MethodGet, art.MarkdownPath(), "www.fmind.dev", nil)
	if rec.Code != 200 || !strings.HasPrefix(rec.Header().Get("Content-Type"), "text/markdown") {
		t.Errorf("GET %s = %d ct=%q", art.MarkdownPath(), rec.Code, rec.Header().Get("Content-Type"))
	}

	// HEAD returns no body with matching compression headers; non-read methods on non-MCP return 405; /static bare returns 404.
	rec = doReq(t, h, http.MethodHead, "/health", "www.fmind.dev", nil)
	if rec.Code != 200 || rec.Body.Len() != 0 {
		t.Errorf("HEAD /health = %d bodyLen=%d", rec.Code, rec.Body.Len())
	}
	getHome := doReq(t, h, http.MethodGet, "/", "www.fmind.dev", map[string]string{"Accept-Encoding": "br, gzip"})
	headHome := doReq(t, h, http.MethodHead, "/", "www.fmind.dev", map[string]string{"Accept-Encoding": "br, gzip"})
	if headHome.Code != 200 || headHome.Body.Len() != 0 || headHome.Header().Get("Content-Encoding") != "gzip" || getHome.Header().Get("Content-Encoding") != "gzip" {
		t.Errorf("HEAD / compression mismatch: head=%d enc=%q len=%d, get enc=%q", headHome.Code, headHome.Header().Get("Content-Encoding"), headHome.Body.Len(), getHome.Header().Get("Content-Encoding"))
	}
	getMD := doReq(t, h, http.MethodGet, art.MarkdownPath(), "www.fmind.dev", map[string]string{"Accept-Encoding": "gzip"})
	headMD := doReq(t, h, http.MethodHead, art.MarkdownPath(), "www.fmind.dev", map[string]string{"Accept-Encoding": "gzip"})
	if headMD.Header().Get("Content-Encoding") != "gzip" || headMD.Header().Get("Content-Length") != getMD.Header().Get("Content-Length") {
		t.Errorf("HEAD %s mismatch: head=(%q,%q) get=(%q,%q)", art.MarkdownPath(),
			headMD.Header().Get("Content-Encoding"), headMD.Header().Get("Content-Length"),
			getMD.Header().Get("Content-Encoding"), getMD.Header().Get("Content-Length"))
	}
	for _, tc := range []struct{ method, path string }{
		{http.MethodPost, "/articles/"},
		{http.MethodDelete, "/"},
		{http.MethodPut, "/health"},
	} {
		rec = doReq(t, h, tc.method, tc.path, "www.fmind.dev", nil)
		if rec.Code != http.StatusMethodNotAllowed ||
			rec.Header().Get("Allow") != "GET, HEAD" ||
			rec.Header().Get("Content-Type") != "text/plain; charset=utf-8" ||
			rec.Header().Get("Cache-Control") != "no-cache" ||
			rec.Header().Get("X-Robots-Tag") != "noindex" {
			t.Errorf("%s %s = %d Allow=%q CT=%q CC=%q XRT=%q, want 405 GET,HEAD plain no-cache noindex",
				tc.method, tc.path, rec.Code, rec.Header().Get("Allow"), rec.Header().Get("Content-Type"), rec.Header().Get("Cache-Control"), rec.Header().Get("X-Robots-Tag"))
		}
	}
	rec = doReq(t, h, http.MethodGet, "/static", "www.fmind.dev", nil)
	if rec.Code != 404 {
		t.Errorf("GET /static = %d, want 404", rec.Code)
	}
	rec = doReq(t, h, http.MethodGet, "/static/dist/styles.css", "www.fmind.dev", nil)
	if rec.Code != 404 {
		t.Errorf("GET /static/dist/styles.css = %d, want 404", rec.Code)
	}
	// 405 responses must not emit analytics_pageview.
	noLogApp, noLogBuf := getTestApp(t, site.EnvProduction)
	if r405 := doReq(t, noLogApp.Handler(), http.MethodPost, "/", "www.fmind.dev", map[string]string{"Accept": "text/html"}); r405.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST / = %d, want 405", r405.Code)
	}
	if strings.Contains(noLogBuf.String(), "analytics_pageview") {
		t.Errorf("405 response emitted analytics_pageview: %s", noLogBuf.String())
	}

	// Panic recovery returns 500 without leaking panic value, while http.ErrAbortHandler re-panics silently.
	panicHandler := app.middleware(func(_ http.ResponseWriter, _ *http.Request, _ requestMeta) {
		panic("boom")
	})
	rec = doReq(t, panicHandler, http.MethodGet, "/panic-test", "www.fmind.dev", nil)
	if rec.Code != 500 || strings.Contains(rec.Body.String(), "boom") {
		t.Errorf("panic recovery got %d body=%q", rec.Code, rec.Body.String())
	}

	abortApp, abortLog := getTestApp(t, site.EnvProduction)
	abortHandler := abortApp.middleware(func(_ http.ResponseWriter, _ *http.Request, _ requestMeta) {
		panic(http.ErrAbortHandler)
	})
	var abortRecovered any
	func() {
		defer func() { abortRecovered = recover() }()
		_ = doReq(t, abortHandler, http.MethodGet, "/abort-test", "www.fmind.dev", nil)
	}()
	if err, ok := abortRecovered.(error); !ok || !errors.Is(err, http.ErrAbortHandler) {
		t.Errorf("expected http.ErrAbortHandler to re-panic, got %v", abortRecovered)
	}
	if strings.Contains(abortLog.String(), "unhandled request failure") {
		t.Errorf("http.ErrAbortHandler must not log unhandled request failure: %s", abortLog.String())
	}

	// Development environment omits HSTS and accepts IPv6 Host.
	devApp, _ := getTestApp(t, site.EnvDevelopment)
	rec = doReq(t, devApp.Handler(), http.MethodGet, "/", "[::1]:8080", nil)
	if rec.Code != 200 || rec.Header().Get("Strict-Transport-Security") != "" {
		t.Errorf("dev GET / got %d HSTS=%q", rec.Code, rec.Header().Get("Strict-Transport-Security"))
	}
}

func TestDynamicCompressionAndHelpers(t *testing.T) {
	t.Parallel()
	payload := strings.Repeat("hello world ", 100)
	h := withDynamicCompression(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, payload)
	}))

	// Browsers send "br, gzip": dynamic responses use pooled gzip, not pure-Go brotli.
	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", nil)
	req.Header.Set("Accept-Encoding", "br, gzip")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Header().Get("Content-Encoding") != "gzip" {
		t.Fatalf("expected gzip encoding for 'br, gzip', got %q", rec.Header().Get("Content-Encoding"))
	}
	gz, err := gzip.NewReader(bytes.NewReader(rec.Body.Bytes()))
	if err != nil {
		t.Fatalf("gzip reader: %v", err)
	}
	decoded, err := io.ReadAll(gz)
	_ = gz.Close()
	if err != nil || string(decoded) != payload {
		t.Fatalf("gzip decode mismatch: err=%v len=%d", err, len(decoded))
	}

	// Clients accepting only br (without gzip or *) receive uncompressed dynamic responses.
	req = httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", nil)
	req.Header.Set("Accept-Encoding", "br")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Header().Get("Content-Encoding") != "" || rec.Body.String() != payload {
		t.Fatalf("expected identity for br-only dynamic request, got enc=%q len=%d", rec.Header().Get("Content-Encoding"), rec.Body.Len())
	}

	// Wildcard and gzip;q=0 handling.
	req = httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", nil)
	req.Header.Set("Accept-Encoding", "gzip;q=0")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Header().Get("Content-Encoding") != "" {
		t.Fatalf("expected identity for gzip;q=0, got %q", rec.Header().Get("Content-Encoding"))
	}

	// HEAD matches GET Content-Encoding and Content-Length with empty body.
	getReq := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", nil)
	getReq.Header.Set("Accept-Encoding", "gzip")
	getRec := httptest.NewRecorder()
	h.ServeHTTP(getRec, getReq)
	headReq := httptest.NewRequestWithContext(t.Context(), http.MethodHead, "/", nil)
	headReq.Header.Set("Accept-Encoding", "gzip")
	headRec := httptest.NewRecorder()
	h.ServeHTTP(headRec, headReq)
	if headRec.Header().Get("Content-Encoding") != "gzip" ||
		headRec.Header().Get("Content-Length") != getRec.Header().Get("Content-Length") ||
		headRec.Body.Len() != 0 {
		t.Fatalf("dynamic HEAD mismatch: head=(%q,%q,body=%d) get=(%q,%q)",
			headRec.Header().Get("Content-Encoding"), headRec.Header().Get("Content-Length"), headRec.Body.Len(),
			getRec.Header().Get("Content-Encoding"), getRec.Header().Get("Content-Length"))
	}

	// Concurrent pooled gzip safety under -race.
	var wg sync.WaitGroup
	errs := make(chan string, 32)
	for range 32 {
		wg.Go(func() {
			creq := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", nil)
			creq.Header.Set("Accept-Encoding", "br, gzip")
			crec := httptest.NewRecorder()
			h.ServeHTTP(crec, creq)
			if crec.Header().Get("Content-Encoding") != "gzip" {
				errs <- "missing gzip header"
				return
			}
			r, rerr := gzip.NewReader(bytes.NewReader(crec.Body.Bytes()))
			if rerr != nil {
				errs <- rerr.Error()
				return
			}
			got, rerr := io.ReadAll(r)
			_ = r.Close()
			if rerr != nil || string(got) != payload {
				errs <- "payload mismatch"
			}
		})
	}
	wg.Wait()
	close(errs)
	for msg := range errs {
		t.Fatalf("concurrent gzip failure: %s", msg)
	}

	// Pre-existing Content-Encoding and 204 passthrough in compressWriter.
	passthroughH := withDynamicCompression(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	req = httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", nil)
	req.Header.Set("Accept-Encoding", "gzip")
	rec = httptest.NewRecorder()
	passthroughH.ServeHTTP(rec, req)
	if rec.Code != http.StatusNoContent || rec.Header().Get("Content-Encoding") != "" {
		t.Fatalf("204 passthrough got %d enc=%q", rec.Code, rec.Header().Get("Content-Encoding"))
	}

	if got := PreferredEncoding("gzip;q=0.5, br;q=0.8"); got != "br" {
		t.Fatalf("got %q, want br", got)
	}
	if got := PreferredEncoding("br;q=0, gzip;q=0.5"); got != "gzip" {
		t.Fatalf("got %q, want gzip", got)
	}
	if got := PreferredEncoding("br;q=0, gzip;q=0"); got != "" {
		t.Fatalf("got %q, want empty", got)
	}
	if got := PreferredEncoding("br;q=bad, *;q=0.4"); got != "br" {
		t.Fatalf("wildcard fallback got %q, want br", got)
	}
	if got := PreferredDynamicEncoding("br, gzip"); got != "gzip" {
		t.Fatalf("dynamic br,gzip got %q, want gzip", got)
	}
	if got := PreferredDynamicEncoding("br"); got != "" {
		t.Fatalf("dynamic br got %q, want empty", got)
	}
	if got := PreferredDynamicEncoding("*;q=0.5"); got != "gzip" {
		t.Fatalf("dynamic *;q=0.5 got %q, want gzip", got)
	}
	if got := PreferredDynamicEncoding("gzip;q=0, *;q=1"); got != "" {
		t.Fatalf("dynamic gzip;q=0,*;q=1 got %q, want empty", got)
	}
	if got := PreferredDynamicEncoding(""); got != "" {
		t.Fatalf("dynamic empty got %q, want empty", got)
	}
	if !ETagMatches(`W/"abc"`, `"abc"`) {
		t.Fatal("weak comparison should match")
	}
	if !ETagMatches(`*`, `"abc"`) {
		t.Fatal("wildcard ETag should match")
	}
	if ETagMatches(`"x", *`, `"abc"`) {
		t.Fatal("wildcard mixed with tag must not match")
	}
	if StrongETagMatches(`W/"abc"`, `"abc"`) {
		t.Fatal("strong comparison must reject weak validator")
	}
	if !StrongETagMatches(`"abc"`, `"abc"`) {
		t.Fatal("strong comparison should match strong validator")
	}
	if !StrongETagMatches(`*`, `"abc"`) {
		t.Fatal("strong wildcard should match")
	}
	if StrongETagMatches(`"x", *`, `"abc"`) {
		t.Fatal("strong wildcard mixed with tag must not match")
	}
}

func TestNewsArticlesSitesStaticAndMiddlewareEdgeCases(t *testing.T) {
	t.Parallel()
	app, _ := getTestApp(t, site.EnvProduction)
	h := app.Handler()

	// News edition routes: HTML, trailing-slash redirect, encoded slash, .md, markdown negotiation, 404.
	var edSlug string
	for slug := range app.pages.editions {
		edSlug = slug
		break
	}
	if edSlug == "" {
		t.Fatal("expected at least one news edition")
	}
	rec := doReq(t, h, http.MethodGet, "/news/"+edSlug+"/", "www.fmind.dev", map[string]string{"Accept-Encoding": "br, gzip"})
	if rec.Code != 200 || rec.Header().Get("Content-Encoding") != "gzip" {
		t.Fatalf("news edition HTML got %d enc=%q", rec.Code, rec.Header().Get("Content-Encoding"))
	}
	gz, err := gzip.NewReader(bytes.NewReader(rec.Body.Bytes()))
	if err != nil {
		t.Fatalf("news edition HTML gzip reader: %v", err)
	}
	htmlBody, err := io.ReadAll(gz)
	_ = gz.Close()
	if err != nil || !bytes.Contains(htmlBody, []byte("<html")) || !bytes.Contains(htmlBody, []byte(edSlug)) {
		t.Fatalf("news edition HTML body mismatch: err=%v len=%d", err, len(htmlBody))
	}

	// Markdown snapshots compress when Accept-Encoding allows br/gzip.
	art := app.pageArticles[0]
	for _, tc := range []struct {
		path   string
		accept string
		needle string
	}{
		{"/", "text/markdown", "Fmind"},
		{art.MarkdownPath(), "", art.Title},
		{"/news/", "text/markdown", "# News"},
		{"/news/" + edSlug + ".md", "", "# News:"},
	} {
		hdrs := map[string]string{"Accept-Encoding": "br, gzip"}
		if tc.accept != "" {
			hdrs["Accept"] = tc.accept
		}
		mrec := doReq(t, h, http.MethodGet, tc.path, "www.fmind.dev", hdrs)
		enc := mrec.Header().Get("Content-Encoding")
		if mrec.Code != 200 || (enc != "gzip" && enc != "br") {
			t.Errorf("GET %s (markdown compressed) got %d enc=%q, want gzip or br", tc.path, mrec.Code, enc)
			continue
		}
		var raw []byte
		if enc == "br" {
			raw, err = io.ReadAll(brotli.NewReader(bytes.NewReader(mrec.Body.Bytes())))
		} else {
			r, rerr := gzip.NewReader(bytes.NewReader(mrec.Body.Bytes()))
			if rerr != nil {
				t.Errorf("GET %s gzip reader: %v", tc.path, rerr)
				continue
			}
			raw, err = io.ReadAll(r)
			_ = r.Close()
		}
		if err != nil || !bytes.Contains(raw, []byte(tc.needle)) {
			t.Errorf("GET %s decoded markdown missing %q: err=%v", tc.path, tc.needle, err)
		}
	}
	rec = doReq(t, h, http.MethodGet, "/news/"+edSlug, "www.fmind.dev", nil)
	if rec.Code != 301 || rec.Header().Get("Location") != "/news/"+edSlug+"/" {
		t.Fatalf("news edition no-slash got %d Location=%q", rec.Code, rec.Header().Get("Location"))
	}
	rec = doReq(t, h, http.MethodGet, "/news/"+edSlug+"/", "www.fmind.dev", map[string]string{"Accept": "text/markdown"})
	if rec.Code != 200 || !strings.HasPrefix(rec.Header().Get("Content-Type"), "text/markdown") || rec.Header().Get("X-Robots-Tag") != "noindex" {
		t.Fatalf("news edition markdown negotiation got %d ct=%q xrt=%q", rec.Code, rec.Header().Get("Content-Type"), rec.Header().Get("X-Robots-Tag"))
	}
	rec = doReq(t, h, http.MethodGet, "/news/"+edSlug+".md", "www.fmind.dev", nil)
	if rec.Code != 200 || !strings.HasPrefix(rec.Header().Get("Content-Type"), "text/markdown") {
		t.Fatalf("news edition .md got %d ct=%q", rec.Code, rec.Header().Get("Content-Type"))
	}
	rec = doReq(t, h, http.MethodGet, "/news/"+edSlug+".md%2F", "www.fmind.dev", nil)
	if rec.Code != 301 {
		t.Fatalf("news edition encoded slash got %d, want 301", rec.Code)
	}
	for _, missing := range []string{"/news/does-not-exist/", "/news/does-not-exist.md", "/news/a/b"} {
		if r := doReq(t, h, http.MethodGet, missing, "www.fmind.dev", nil); r.Code != 404 {
			t.Errorf("GET %s = %d, want 404", missing, r.Code)
		}
	}

	// Articles & Sites redirects keeping query strings + missing slugs (must return direct 404 without 301 hop).
	rec = doReq(t, h, http.MethodGet, "/articles/"+art.Slug+"?ref=test", "www.fmind.dev", nil)
	if rec.Code != 301 || rec.Header().Get("Location") != "/articles/"+art.Slug+"/?ref=test" {
		t.Fatalf("article redirect got %d Location=%q", rec.Code, rec.Header().Get("Location"))
	}
	rec = doReq(t, h, http.MethodGet, "/articles?tag=agents", "www.fmind.dev", nil)
	if rec.Code != 301 || rec.Header().Get("Location") != "/articles/?tag=agents" {
		t.Fatalf("articles index redirect got %d Location=%q", rec.Code, rec.Header().Get("Location"))
	}
	rec = doReq(t, h, http.MethodGet, "/sites/llm-self-hosting?mode=simple", "www.fmind.dev", nil)
	if rec.Code != 301 || rec.Header().Get("Location") != "/sites/llm-self-hosting/?mode=simple" {
		t.Fatalf("site redirect got %d Location=%q", rec.Code, rec.Header().Get("Location"))
	}
	for _, missing := range []string{
		"/articles/missing", "/articles/missing/", "/articles/missing.md", "/articles/a/b",
		"/news/missing", "/news/missing/", "/news/missing.md",
		"/sites/missing", "/sites/missing/", "/sites/a/b",
	} {
		if r := doReq(t, h, http.MethodGet, missing, "www.fmind.dev", nil); r.Code != 404 {
			t.Errorf("GET %s = %d, want 404", missing, r.Code)
		}
	}
	for _, tc := range []struct {
		src  string
		want string
	}{
		{"/agents/?utm_source=test&utm_medium=social", "/agents?utm_source=test&utm_medium=social"},
		{"/privacy/?utm_source=test&utm_medium=social", "/privacy?utm_source=test&utm_medium=social"},
		{"/connect/?utm_source=test&utm_medium=social", "/connect?utm_source=test&utm_medium=social"},
		{"/scan/?utm_source=test&utm_medium=social", "/scan?utm_source=test&utm_medium=social"},
		{"/contact?utm_source=test&utm_medium=social", "/connect?utm_source=test&utm_medium=social"},
		{"/about?utm_source=test&utm_medium=social", "/?utm_source=test&utm_medium=social"},
		{"/news?utm_source=test&utm_medium=social", "/news/?utm_source=test&utm_medium=social"},
		{"/sites?utm_source=test&utm_medium=social", "/sites/?utm_source=test&utm_medium=social"},
		{"/news/" + edSlug + "?utm_source=test&utm_medium=social", "/news/" + edSlug + "/?utm_source=test&utm_medium=social"},
		{"/articles/" + art.Slug + ".md%2F?utm_source=test&utm_medium=social", art.MarkdownPath() + "?utm_source=test&utm_medium=social"},
		{"/news/" + edSlug + ".md%2F?utm_source=test&utm_medium=social", "/news/" + edSlug + ".md?utm_source=test&utm_medium=social"},
	} {
		r := doReq(t, h, http.MethodGet, tc.src, "www.fmind.dev", nil)
		if r.Code != 301 || r.Header().Get("Location") != tc.want {
			t.Errorf("GET %s = %d Location=%q, want 301 %q", tc.src, r.Code, r.Header().Get("Location"), tc.want)
		}
	}

	// Stylesheet cache header: immutable with valid ?v=, day cache otherwise.
	rec = doReq(t, h, http.MethodGet, site.StylesheetPath+"?v=wrong", "www.fmind.dev", nil)
	if rec.Code != 200 || strings.Contains(rec.Header().Get("Cache-Control"), "immutable") {
		t.Fatalf("bad stylesheet ?v= got %d cc=%q", rec.Code, rec.Header().Get("Cache-Control"))
	}

	// Static path traversal and directory handling return strict 404.
	for _, p := range []string{"/static/img/", "/static/does-not-exist.png", "/static/..%2Fgo.mod"} {
		r := doReq(t, h, http.MethodGet, p, "www.fmind.dev", nil)
		if r.Code != 404 {
			t.Errorf("GET %s = %d, want 404", p, r.Code)
		}
	}

	// Middleware pure helpers.
	if got := AnalyticsPath("/x", 500); got != "/500" {
		t.Errorf("AnalyticsPath(500) = %q", got)
	}
	if got := AnalyticsPath("/x", 200); got != "/x" {
		t.Errorf("AnalyticsPath(200) = %q", got)
	}
	if got := AnalyticsDimension("bad value!"); got != "" {
		t.Errorf("AnalyticsDimension should reject spaces/bang: %q", got)
	}
	if got := AnalyticsDimension(strings.Repeat("a", 129)); got != "" {
		t.Errorf("AnalyticsDimension should reject >128 bytes: %q", got)
	}
	if got := RefererHost("https://127.0.0.1/path"); got != "" {
		t.Errorf("RefererHost should reject IPv4 literal: %q", got)
	}
	if got := RefererHost("ftp://example.com/"); got != "" {
		t.Errorf("RefererHost should reject ftp scheme: %q", got)
	}
	if got := RefererHost("https://Example.ORG/a"); got != "example.org" {
		t.Errorf("RefererHost got %q, want example.org", got)
	}
	if !IsBot("") || !IsBot("curl/8.5") || IsBot("Mozilla/5.0 Safari/605.1") {
		t.Error("IsBot classification mismatch")
	}
	if got := logPath("/" + strings.Repeat("a", maxLogPathLength+20) + "\n\t"); len(got) > maxLogPathLength+20 || strings.Contains(got, "\n") {
		t.Errorf("logPath did not bound/escape: len=%d", len(got))
	}
	if s, m, c := parseUTM("utm_source=gh&utm_medium=link&utm_campaign=launch"); s != "gh" || m != "link" || c != "launch" {
		t.Errorf("parseUTM mismatch: %q %q %q", s, m, c)
	}
	if s, _, _ := parseUTM("foo=bar"); s != "" {
		t.Errorf("parseUTM non-utm should be empty, got %q", s)
	}
	if id := requestTraceID(http.Header{"Traceparent": {"00-00000000000000000000000000000000-0123456789abcdef-01"}}); id != "" {
		t.Errorf("null traceparent must be rejected, got %q", id)
	}
	if id := requestTraceID(http.Header{"X-Cloud-Trace-Context": {"0123456789abcdef0123456789abcdef/42;o=1"}}); id != "0123456789abcdef0123456789abcdef" {
		t.Errorf("cloud trace id mismatch: %q", id)
	}
	sr := &statusRecorder{ResponseWriter: httptest.NewRecorder()}
	if sr.Unwrap() == nil {
		t.Error("statusRecorder.Unwrap returned nil")
	}
	cw := &compressWriter{ResponseWriter: httptest.NewRecorder()}
	if cw.Unwrap() == nil {
		t.Error("compressWriter.Unwrap returned nil")
	}
	if got := sanitizeURIBytes("a b"); got != "a%20b" {
		t.Errorf("sanitizeURIBytes = %q, want a%%20b", got)
	}

	// Explicit static MIME fallbacks cover modern web assets regardless of OS mime.types.
	for ext, wantPrefix := range map[string]string{
		".woff2":       "font/woff2",
		".mp4":         "video/mp4",
		".webp":        "image/webp",
		".svg":         "image/svg+xml",
		".unknownext0": "application/octet-stream",
	} {
		if got := staticContentType(ext); !strings.HasPrefix(got, wantPrefix) {
			t.Errorf("staticContentType(%q) = %q, want prefix %q", ext, got, wantPrefix)
		}
	}
	if got := staticContentType(".ico"); got != "image/x-icon" && got != "image/vnd.microsoft.icon" {
		t.Errorf("staticContentType(.ico) = %q, want image/x-icon or image/vnd.microsoft.icon", got)
	}
	if got := staticMIMEFallbacks[".ico"]; got != "image/x-icon" {
		t.Errorf("staticMIMEFallbacks[.ico] = %q, want image/x-icon", got)
	}

	// Split/multiple Accept and Accept-Encoding header lines follow RFC 9110 §5.3.
	splitAcceptReq := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", http.NoBody)
	splitAcceptReq.Host = "www.fmind.dev"
	splitAcceptReq.Header.Add("Accept", "text/html;q=0.5")
	splitAcceptReq.Header.Add("Accept", "text/markdown;q=1.0")
	splitAcceptRec := httptest.NewRecorder()
	h.ServeHTTP(splitAcceptRec, splitAcceptReq)
	if splitAcceptRec.Code != 200 || !strings.HasPrefix(splitAcceptRec.Header().Get("Content-Type"), "text/markdown") {
		t.Errorf("split Accept markdown negotiation got %d ct=%q", splitAcceptRec.Code, splitAcceptRec.Header().Get("Content-Type"))
	}

	splitEncReq := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/profile", http.NoBody)
	splitEncReq.Host = "www.fmind.dev"
	splitEncReq.Header.Add("Accept-Encoding", "deflate")
	splitEncReq.Header.Add("Accept-Encoding", "br")
	splitEncRec := httptest.NewRecorder()
	h.ServeHTTP(splitEncRec, splitEncReq)
	if splitEncRec.Code != 200 || splitEncRec.Header().Get("Content-Encoding") != "br" {
		t.Errorf("split Accept-Encoding /api/profile got %d enc=%q", splitEncRec.Code, splitEncRec.Header().Get("Content-Encoding"))
	}

	dynEncReq := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/news", http.NoBody)
	dynEncReq.Host = "www.fmind.dev"
	dynEncReq.Header.Add("Accept-Encoding", "deflate")
	dynEncReq.Header.Add("Accept-Encoding", "gzip")
	dynEncRec := httptest.NewRecorder()
	h.ServeHTTP(dynEncRec, dynEncReq)
	if dynEncRec.Code != 200 || dynEncRec.Header().Get("Content-Encoding") != "gzip" {
		t.Errorf("split Accept-Encoding /api/news got %d enc=%q", dynEncRec.Code, dynEncRec.Header().Get("Content-Encoding"))
	}

	// /api/news pagination: unpaginated preserves full archive with total; paginated slices, links, and validates schema.
	unpagedRec := doReq(t, h, http.MethodGet, "/api/news", "www.fmind.dev", nil)
	var unpaged struct {
		Total    int   `json:"total"`
		Limit    *int  `json:"limit"`
		Offset   *int  `json:"offset"`
		Editions []any `json:"editions"`
	}
	if err := json.Unmarshal(unpagedRec.Body.Bytes(), &unpaged); err != nil {
		t.Fatalf("unmarshal unpaginated /api/news: %v", err)
	}
	if unpaged.Total != len(unpaged.Editions) || unpaged.Total < 20 || unpaged.Limit != nil || unpaged.Offset != nil {
		t.Fatalf("unexpected unpaginated /api/news metadata: total=%d len=%d limit=%v offset=%v", unpaged.Total, len(unpaged.Editions), unpaged.Limit, unpaged.Offset)
	}

	pageRec := doReq(t, h, http.MethodGet, "/api/news?limit=5&offset=10", "www.fmind.dev", nil)
	if pageRec.Code != http.StatusOK {
		t.Fatalf("GET /api/news?limit=5&offset=10 got %d", pageRec.Code)
	}
	linkHdr := pageRec.Header().Get("Link")
	if !strings.Contains(linkHdr, `rel="prev"`) || !strings.Contains(linkHdr, `rel="next"`) || !strings.Contains(linkHdr, `rel="describedby"`) {
		t.Errorf("paginated /api/news Link header missing rels: %q", linkHdr)
	}
	var paged struct {
		Total    int   `json:"total"`
		Limit    *int  `json:"limit"`
		Offset   *int  `json:"offset"`
		Editions []any `json:"editions"`
	}
	if err := json.Unmarshal(pageRec.Body.Bytes(), &paged); err != nil {
		t.Fatalf("unmarshal paginated /api/news: %v", err)
	}
	if paged.Total != unpaged.Total || len(paged.Editions) != 5 || paged.Limit == nil || *paged.Limit != 5 || paged.Offset == nil || *paged.Offset != 10 {
		t.Fatalf("unexpected paginated /api/news payload: total=%d len=%d limit=%v offset=%v", paged.Total, len(paged.Editions), paged.Limit, paged.Offset)
	}
	schemaRec := doReq(t, h, http.MethodGet, "/api/news/schema.json", "www.fmind.dev", nil)
	var newsSchema jsonschema.Schema
	if err := json.Unmarshal(schemaRec.Body.Bytes(), &newsSchema); err != nil {
		t.Fatalf("unmarshal /api/news/schema.json: %v", err)
	}
	resolved, err := newsSchema.Resolve(nil)
	if err != nil {
		t.Fatalf("resolve /api/news/schema.json: %v", err)
	}
	var pagedAny any
	if err := json.Unmarshal(pageRec.Body.Bytes(), &pagedAny); err != nil {
		t.Fatalf("unmarshal paginated payload for schema check: %v", err)
	}
	if err := resolved.Validate(pagedAny); err != nil {
		t.Fatalf("paginated /api/news failed schema validation: %v", err)
	}

	emptyRec := doReq(t, h, http.MethodGet, "/api/news?offset=99999", "www.fmind.dev", nil)
	var emptyPage struct {
		Total    int   `json:"total"`
		Editions []any `json:"editions"`
	}
	if err := json.Unmarshal(emptyRec.Body.Bytes(), &emptyPage); err != nil || emptyRec.Code != http.StatusOK || emptyPage.Editions == nil || len(emptyPage.Editions) != 0 || emptyPage.Total != unpaged.Total {
		t.Fatalf("out-of-range offset got code=%d body=%s err=%v", emptyRec.Code, emptyRec.Body.String(), err)
	}
	for _, badQuery := range []string{"?limit=0", "?limit=101", "?limit=abc", "?offset=-1", "?limit=1&limit=2"} {
		badRec := doReq(t, h, http.MethodGet, "/api/news"+badQuery, "www.fmind.dev", nil)
		if badRec.Code != http.StatusBadRequest {
			t.Errorf("GET /api/news%s got %d, want 400", badQuery, badRec.Code)
		}
	}
}
