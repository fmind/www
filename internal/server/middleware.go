package server

import (
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/fmind/www/internal/site"
)

const (
	analyticsLogName       = "analytics_pageview"
	mtaSTSPath             = "/.well-known/mta-sts.txt"
	mtaSTSPolicy           = "version: STSv1\nmode: enforce\nmx: smtp.google.com\nmax_age: 604800\n"
	gaScripts              = "https://*.googletagmanager.com"
	gaImages               = "https://*.google-analytics.com https://*.googletagmanager.com"
	gaConnect              = "https://*.google-analytics.com https://*.analytics.google.com https://*.googletagmanager.com"
	cspTemplate            = "default-src 'self'; base-uri 'none'; object-src 'none'; frame-ancestors 'none'; form-action 'self'; script-src 'self' 'nonce-%s' 'strict-dynamic' " + gaScripts + "; style-src 'self'; img-src 'self' data: " + gaImages + "; font-src 'self'; connect-src 'self' " + gaConnect + ";"
	strictTransportHeader  = "max-age=63072000; includeSubDomains; preload"
	permissionsPolicyValue = "accelerometer=(), autoplay=(self), camera=(), display-capture=(), encrypted-media=(), fullscreen=(), geolocation=(), gyroscope=(), magnetometer=(), microphone=(), midi=(), payment=(), sync-xhr=(), usb=()"
	maxRefererLength       = 2048
	maxLogPathLength       = 512
	nullTraceID            = "00000000000000000000000000000000"
)

var (
	canonicalTarget = site.SiteMetadata.SiteURL
	canonicalHost   = func() string {
		u, _ := url.Parse(site.SiteMetadata.SiteURL)
		if u == nil {
			return "www.fmind.dev"
		}
		return strings.ToLower(u.Hostname())
	}()
	canonicalApex = strings.TrimPrefix(canonicalHost, "www.")
	mtaSTSHost    = "mta-sts." + canonicalApex

	botTokens = []string{
		"bot", "crawler", "spider", "slurp", "bingpreview", "facebookexternalhit", "linkedinbot",
		"googleother", "google-inspectiontool", "google-extended", "google-read-aloud", "googlestackdrivermonitoring",
		"chatgpt-user", "claude-user", "claude-web", "mistralai-user", "perplexity-user", "meta-externalagent", "meta-externalfetcher",
		"headlesschrome", "chrome-lighthouse", "playwright", "curl/", "wget/",
		"python-requests", "python-httpx", "python-urllib", "aiohttp/", "go-http-client",
		"node-fetch", "undici", "axios/", "okhttp/",
		"preview", "whatsapp/",
	}
	silentPaths = map[string]struct{}{
		"/health": {}, "/favicon.ico": {}, "/styles.css": {}, "/robots.txt": {},
		"/sitemap.xml": {}, "/llms.txt": {}, "/humans.txt": {}, "/security.txt": {},
		"/.well-known/security.txt": {},
	}
	publicMediaPaths = map[string]struct{}{
		"/favicon.ico": {}, "/logo.png": {}, "/banner.png": {}, "/portrait.jpg": {},
	}
	mcpPaths = map[string]struct{}{"/mcp": {}, "/mcp/": {}}

	repeatedSlashes   = regexp.MustCompile(`/{2,}`)
	leadingSlashes    = regexp.MustCompile(`^/+`)
	dnsLabelPattern   = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$`)
	traceparentPat    = regexp.MustCompile(`^00-([0-9a-f]{32})-[0-9a-f]{16}-[0-9a-f]{2}$`)
	cloudTracePattern = regexp.MustCompile(`^([0-9a-f]{32})/[0-9]{1,20}(?:;o=[0-9])?$`)
)

type requestMeta struct {
	nonce        string
	path         string
	encodedSlash bool
	rawQuery     string
	cloudTrace   string
	host         string
}

type statusRecorder struct {
	http.ResponseWriter

	status      int
	sizeBytes   int
	wroteHeader bool
	path        string
	nonce       string
	env         site.Environment
}

func (sr *statusRecorder) Unwrap() http.ResponseWriter {
	return sr.ResponseWriter
}

func (sr *statusRecorder) WriteHeader(code int) {
	if sr.wroteHeader {
		return
	}
	sr.status = code
	sr.wroteHeader = true
	h := sr.Header()
	crossOrigin := h.Get("Access-Control-Allow-Origin") != ""
	if !crossOrigin && (code == http.StatusOK || code == http.StatusPartialContent || code == http.StatusNotModified) {
		if _, ok := publicMediaPaths[sr.path]; ok || strings.HasPrefix(sr.path, "/static/img/") {
			crossOrigin = true
		}
	}
	applySecurityHeaders(h, sr.nonce, sr.env, crossOrigin)
	if _, isMCP := mcpPaths[sr.path]; isMCP {
		h.Set("Cache-Control", "no-cache, no-transform")
	}
	sr.ResponseWriter.WriteHeader(code)
}

func (sr *statusRecorder) Write(p []byte) (int, error) {
	if !sr.wroteHeader {
		sr.WriteHeader(http.StatusOK)
	}
	n, err := sr.ResponseWriter.Write(p)
	sr.sizeBytes += n
	return n, err
}

func generateNonce() string {
	var b [18]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(fmt.Errorf("generate CSP nonce: %w", err))
	}
	return base64.RawURLEncoding.EncodeToString(b[:])
}

func applySecurityHeaders(h http.Header, nonce string, env site.Environment, crossOriginResource bool) {
	h.Set("Content-Security-Policy", fmt.Sprintf(cspTemplate, nonce))
	h.Set("Referrer-Policy", "strict-origin-when-cross-origin")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("X-Frame-Options", "DENY")
	h.Set("Cross-Origin-Opener-Policy", "same-origin-allow-popups")
	h.Set("X-Permitted-Cross-Domain-Policies", "none")
	h.Set("X-XSS-Protection", "0")
	h.Set("Permissions-Policy", permissionsPolicyValue)
	if env == site.EnvProduction {
		h.Set("Strict-Transport-Security", strictTransportHeader)
	}
	if crossOriginResource {
		h.Set("Cross-Origin-Resource-Policy", "cross-origin")
	} else {
		h.Set("Cross-Origin-Resource-Policy", "same-origin")
	}
	ensureVaryAcceptEncoding(h)
}

func ensureVaryAcceptEncoding(h http.Header) {
	for _, existing := range h.Values("Vary") {
		for tok := range strings.SplitSeq(existing, ",") {
			if strings.EqualFold(strings.TrimSpace(tok), "accept-encoding") {
				return
			}
		}
	}
	h.Add("Vary", "Accept-Encoding")
}

func extractRequestHost(rawHost string) string {
	h := strings.TrimSpace(rawHost)
	if host, _, err := net.SplitHostPort(h); err == nil {
		return strings.ToLower(strings.TrimRight(host, "."))
	}
	if strings.HasPrefix(h, "[") && strings.HasSuffix(h, "]") {
		h = h[1 : len(h)-1]
	}
	return strings.ToLower(strings.TrimRight(h, "."))
}

func requestTraceID(h http.Header) string {
	if m := traceparentPat.FindStringSubmatch(h.Get("Traceparent")); len(m) == 2 && m[1] != nullTraceID {
		return m[1]
	}
	if m := cloudTracePattern.FindStringSubmatch(h.Get("X-Cloud-Trace-Context")); len(m) == 2 && m[1] != nullTraceID {
		return m[1]
	}
	return ""
}

// AnalyticsPath maps error paths to /404 or /500 so attacker URLs are never logged.
func AnalyticsPath(requestPath string, status int) string {
	if status >= 500 {
		return "/500"
	}
	if status >= 400 {
		return "/404"
	}
	return requestPath
}

// AnalyticsDimension allows only short safe campaign tokens.
func AnalyticsDimension(value string) string {
	if len(value) > 128 {
		return ""
	}
	for i := range len(value) {
		c := value[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') ||
			c == '.' || c == '_' || c == '~' || c == '+' || c == '-' {
			continue
		}
		return ""
	}
	return value
}

// RefererHost reduces a web or Android-app referrer to a bounded, IP-free DNS hostname.
func RefererHost(referer string) string {
	if len(referer) > maxRefererLength {
		return ""
	}
	u, err := url.Parse(referer)
	if err != nil {
		return ""
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" && scheme != "android-app" {
		return ""
	}
	host := strings.ToLower(strings.TrimRight(u.Hostname(), "."))
	if len(host) < 1 || len(host) > 253 || !strings.Contains(host, ".") {
		return ""
	}
	labels := strings.Split(host, ".")
	last := labels[len(labels)-1]
	allDigits := len(last) > 0
	for i := range len(last) {
		if last[i] < '0' || last[i] > '9' {
			allDigits = false
			break
		}
	}
	if allDigits {
		return ""
	}
	for _, label := range labels {
		if !dnsLabelPattern.MatchString(label) {
			return ""
		}
	}
	return host
}

// IsBot classifies common crawler/automation user agents without retaining the raw UA string.
func IsBot(userAgent string) bool {
	norm := strings.ToLower(strings.TrimSpace(userAgent))
	if norm == "" {
		return true
	}
	for _, tok := range botTokens {
		if strings.Contains(norm, tok) {
			return true
		}
	}
	return false
}

func sanitizeURIBytes(raw string) string {
	var b strings.Builder
	b.Grow(len(raw))
	for i := range len(raw) {
		c := raw[i]
		if c >= 0x21 && c <= 0x7E {
			b.WriteByte(c)
		} else {
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	return b.String()
}

func logPath(p string) string {
	runes := []rune(p)
	if len(runes) > maxLogPathLength {
		p = string(runes[:maxLogPathLength])
	}
	var b strings.Builder
	for _, r := range p {
		if (r >= 0x20 && r < 0x7F) || r >= 0xA0 {
			b.WriteRune(r)
		} else {
			raw := string(r)
			for i := range len(raw) {
				fmt.Fprintf(&b, "%%%02X", raw[i])
			}
		}
	}
	return b.String()
}

func parseUTM(rawQuery string) (source, medium, campaign string) {
	if !strings.Contains(strings.ToLower(rawQuery), "utm_") {
		return "", "", ""
	}
	vals, err := url.ParseQuery(rawQuery)
	if err != nil {
		return "", "", ""
	}
	return AnalyticsDimension(vals.Get("utm_source")),
		AnalyticsDimension(vals.Get("utm_medium")),
		AnalyticsDimension(vals.Get("utm_campaign"))
}

func (a *App) serveMTASTS(w http.ResponseWriter, r *http.Request, nonce string) {
	rawPath := r.URL.EscapedPath()
	encodedSlash := strings.Contains(strings.ToLower(rawPath), "%2f")
	exactPath := r.URL.Path == mtaSTSPath && !encodedSlash
	h := w.Header()
	applySecurityHeaders(h, nonce, a.cfg.Environment, false)
	h.Set("Content-Type", "text/plain; charset=utf-8")
	var body []byte
	var status int
	switch {
	case exactPath && (r.Method == http.MethodGet || r.Method == http.MethodHead):
		status = http.StatusOK
		body = []byte(mtaSTSPolicy)
		h.Set("Cache-Control", dayCache)
	case exactPath:
		status = http.StatusMethodNotAllowed
		body = []byte("Method Not Allowed\n")
		h.Set("Allow", "GET, HEAD")
		h.Set("Cache-Control", noCache)
		h.Set("X-Robots-Tag", "noindex")
	default:
		status = http.StatusNotFound
		body = []byte("404 page not found\n")
		h.Set("Cache-Control", noCache)
		h.Set("X-Robots-Tag", "noindex")
	}
	h.Set("Content-Length", strconv.Itoa(len(body)))
	w.WriteHeader(status)
	if r.Method != http.MethodHead {
		_, _ = w.Write(body)
	}
}

func (a *App) redirectApex(w http.ResponseWriter, r *http.Request, nonce string) {
	rawTarget := r.URL.RawPath
	if rawTarget == "" {
		rawTarget = r.URL.Path
	}
	var targetPath string
	if strings.HasPrefix(rawTarget, "/") {
		targetPath = leadingSlashes.ReplaceAllString(sanitizeURIBytes(rawTarget), "/")
	} else {
		targetPath = "/"
	}
	location := canonicalTarget + targetPath
	if r.URL.RawQuery != "" {
		location += "?" + sanitizeURIBytes(r.URL.RawQuery)
	}
	h := w.Header()
	applySecurityHeaders(h, nonce, a.cfg.Environment, false)
	h.Set("Location", location)
	h.Set("Content-Length", "0")
	status := http.StatusPermanentRedirect // 308 preserves method/body for POST /mcp
	if r.Method == http.MethodGet || r.Method == http.MethodHead {
		status = http.StatusMovedPermanently
	}
	w.WriteHeader(status)
}

func (a *App) buildRequestMeta(r *http.Request, nonce, host string) (*http.Request, requestMeta) {
	collapsedPath := repeatedSlashes.ReplaceAllString(r.URL.Path, "/")
	if collapsedPath == "" {
		collapsedPath = "/"
	}
	rawPath := r.URL.RawPath
	if rawPath == "" {
		rawPath = r.URL.EscapedPath()
	}
	encodedSlash := strings.Contains(strings.ToLower(rawPath), "%2f")
	var cloudTrace string
	if a.cfg.GoogleCloudProject != "" {
		if traceID := requestTraceID(r.Header); traceID != "" {
			cloudTrace = fmt.Sprintf("projects/%s/traces/%s", a.cfg.GoogleCloudProject, traceID)
			r = r.WithContext(site.WithCloudTrace(r.Context(), cloudTrace))
		}
	}
	return r, requestMeta{
		nonce:        nonce,
		path:         collapsedPath,
		encodedSlash: encodedSlash,
		rawQuery:     r.URL.RawQuery,
		cloudTrace:   cloudTrace,
		host:         host,
	}
}

func (a *App) logPanic(r *http.Request, rec *statusRecorder, path string, pv any) {
	a.logger.ErrorContext(r.Context(), "unhandled request failure",
		"method", r.Method,
		"path", logPath(path),
		"panic", fmt.Sprint(pv),
	)
	if !rec.wroteHeader {
		rec.Header().Set("Content-Type", "text/plain; charset=utf-8")
		rec.Header().Set("Cache-Control", noCache)
		rec.WriteHeader(http.StatusInternalServerError)
		_, _ = rec.Write([]byte("Internal Server Error\n"))
	}
}

func (a *App) middleware(next func(http.ResponseWriter, *http.Request, requestMeta)) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		nonce := generateNonce()
		host := extractRequestHost(r.Host)
		if host == mtaSTSHost {
			a.serveMTASTS(w, r, nonce)
			return
		}
		if a.cfg.Environment == site.EnvProduction && host == canonicalApex {
			a.redirectApex(w, r, nonce)
			return
		}

		r, meta := a.buildRequestMeta(r, nonce, host)
		rec := &statusRecorder{
			ResponseWriter: w,
			status:         http.StatusOK,
			path:           meta.path,
			nonce:          nonce,
			env:            a.cfg.Environment,
		}
		startedAt := time.Now()
		defer func() {
			if pv := recover(); pv != nil {
				if err, ok := pv.(error); ok && errors.Is(err, http.ErrAbortHandler) {
					panic(pv)
				}
				a.logPanic(r, rec, meta.path, pv)
			}
			a.emitRequestLogs(r, meta, rec, startedAt)
		}()

		next(rec, r, meta)
	})
}

func (a *App) emitRequestLogs(r *http.Request, meta requestMeta, rec *statusRecorder, startedAt time.Time) {
	if a.cfg.Environment == site.EnvDevelopment && !strings.HasPrefix(meta.path, "/static/") {
		if _, silent := silentPaths[meta.path]; !silent {
			a.logger.InfoContext(r.Context(), "http request processed",
				"method", r.Method,
				"path", logPath(meta.path),
				"status", rec.status,
				"size_bytes", rec.sizeBytes,
				"duration_ms", float64(time.Since(startedAt).Microseconds())/1000.0,
			)
		}
	}
	// Preserve "msg":"analytics_pageview" for infra/analytics.tf BigQuery log sink!
	ct := strings.ToLower(rec.Header().Get("Content-Type"))
	if (a.cfg.Environment != site.EnvProduction || meta.host == canonicalHost) &&
		r.Method == http.MethodGet &&
		strings.HasPrefix(ct, "text/html") &&
		(rec.status < 300 || rec.status >= 400) &&
		!strings.EqualFold(strings.TrimSpace(r.Header.Get("X-Requested-With")), "fetch") {
		utmSource, utmMedium, utmCampaign := parseUTM(meta.rawQuery)
		a.logger.InfoContext(site.WithoutCloudTrace(r.Context()), analyticsLogName,
			"path", AnalyticsPath(meta.path, rec.status),
			"status", rec.status,
			"referer", RefererHost(r.Header.Get("Referer")),
			"utm_source", utmSource,
			"utm_medium", utmMedium,
			"utm_campaign", utmCampaign,
			"bot", IsBot(r.Header.Get("User-Agent")),
		)
	}
}
