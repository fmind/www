package ops

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	xhtml "golang.org/x/net/html"

	"github.com/fmind/www/internal/site"
)

const (
	newsMaxBytes   = 1_200_000
	newsExcerptMax = 1500
	newsUserAgent  = "Mozilla/5.0 (compatible; fmind-news; +https://www.fmind.dev/news/)"
)

var (
	sharedHosts = map[string]struct{}{
		"docs.google.com": {}, "drive.google.com": {}, "dropbox.com": {},
		"www.dropbox.com": {}, "notion.so": {}, "www.notion.so": {},
	}
	shortenerHosts = map[string]struct{}{
		"t.co": {}, "bit.ly": {}, "tinyurl.com": {}, "lnkd.in": {}, "buff.ly": {},
	}
	blockedIPv4Prefixes = mustParsePrefixes(
		"0.0.0.0/8",       // RFC 1122 "this network"
		"100.64.0.0/10",   // RFC 6598 CGNAT (Tailscale, cloud metadata 100.100.100.200)
		"192.0.0.0/24",    // RFC 6890 IETF protocol assignments
		"192.0.2.0/24",    // RFC 5737 TEST-NET-1
		"198.18.0.0/15",   // RFC 2544 benchmarking
		"198.51.100.0/24", // RFC 5737 TEST-NET-2
		"203.0.113.0/24",  // RFC 5737 TEST-NET-3
		"240.0.0.0/4",     // RFC 1112 reserved
		"255.255.255.255/32",
	)
	blockedIPv6Prefixes = mustParsePrefixes(
		"::/96",           // deprecated IPv4-compatible
		"::ffff:0:0/96",   // IPv4-mapped (checked via Unmap above, defense in depth)
		"::ffff:0:0:0/96", // RFC 2765 IPv4-translated
		"64:ff9b::/96",    // RFC 6052 NAT64 well-known
		"64:ff9b:1::/48",  // RFC 8215 NAT64 local-use
		"100::/64",        // RFC 6666 discard-only
		"2001::/32",       // RFC 4380 Teredo
		"2001:2::/48",     // RFC 5180 benchmarking
		"2001:db8::/32",   // RFC 3849 documentation
		"2002::/16",       // RFC 3056 6to4
		"fec0::/10",       // deprecated site-local
	)
)

func mustParsePrefixes(cidrs ...string) []netip.Prefix {
	out := make([]netip.Prefix, len(cidrs))
	for i, c := range cidrs {
		out[i] = netip.MustParsePrefix(c)
	}
	return out
}

// IsPublicAddr reports whether addr is a globally routable unicast IP (blocking CGNAT and special-use ranges).
func IsPublicAddr(addr netip.Addr) bool {
	if !addr.IsValid() || addr.Zone() != "" {
		return false
	}
	addr = addr.Unmap()
	if addr.IsLoopback() || addr.IsPrivate() || addr.IsLinkLocalUnicast() ||
		addr.IsLinkLocalMulticast() || addr.IsMulticast() || addr.IsUnspecified() {
		return false
	}
	if addr.Is4() {
		for _, pfx := range blockedIPv4Prefixes {
			if pfx.Contains(addr) {
				return false
			}
		}
	} else {
		for _, pfx := range blockedIPv6Prefixes {
			if pfx.Contains(addr) {
				return false
			}
		}
	}
	return addr.IsGlobalUnicast()
}

func newPublicHTTPClient() (*http.Client, func()) {
	dialer := &net.Dialer{Timeout: 8 * time.Second}
	tr := &http.Transport{
		Proxy: nil, // Disable ambient HTTP(S)_PROXY to prevent SSRF bypass.
		TLSClientConfig: &tls.Config{
			MinVersion: tls.VersionTLS12,
		},
		DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(address)
			if err != nil {
				return nil, err
			}
			ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
			if err != nil || len(ips) == 0 {
				return nil, fmt.Errorf("DNS lookup failed for %s", host)
			}
			for _, ip := range ips {
				if !IsPublicAddr(ip) {
					return nil, fmt.Errorf("refusing non-global address %s for %s", ip, host)
				}
			}
			var lastErr error
			for _, ip := range ips {
				conn, err := dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
				if err == nil {
					return conn, nil
				}
				lastErr = err
			}
			return nil, lastErr
		},
	}
	client := &http.Client{
		Transport: tr,
		Timeout:   20 * time.Second,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 3 {
				return errors.New("too many redirects")
			}
			return validateHTTPSURL(req.URL)
		},
	}
	return client, tr.CloseIdleConnections
}

func validateHTTPSURL(u *url.URL) error {
	if u.Scheme != "https" {
		return fmt.Errorf("refusing non-HTTPS URL %s", u.String())
	}
	if p := u.Port(); p != "" && p != "443" {
		return fmt.Errorf("refusing non-443 port in %s", u.String())
	}
	if u.User != nil {
		return fmt.Errorf("refusing URL credentials in %s", u.String())
	}
	return nil
}

func fetchNewsText(ctx context.Context, client *http.Client, rawURL string) (finalURL, body string, err error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return "", "", err
	}
	if err := validateHTTPSURL(u); err != nil {
		return "", "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, http.NoBody)
	if err != nil {
		return "", "", err
	}
	req.Header.Set("User-Agent", newsUserAgent)
	req.Header.Set("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,application/json;q=0.8,*/*;q=0.7")
	resp, err := client.Do(req)
	if err != nil {
		return "", "", err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return resp.Request.URL.String(), "", fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	if ct := strings.TrimSpace(resp.Header.Get("Content-Type")); ct != "" {
		mt, _, parseErr := mime.ParseMediaType(ct)
		if parseErr != nil || !isAllowedNewsContentType(mt) {
			return resp.Request.URL.String(), "", fmt.Errorf("unsupported content type %q", ct)
		}
	}
	rawBody, err := io.ReadAll(io.LimitReader(resp.Body, newsMaxBytes))
	if err != nil {
		return "", "", err
	}
	return resp.Request.URL.String(), string(rawBody), nil
}

func isAllowedNewsContentType(mediaType string) bool {
	mt := strings.ToLower(strings.TrimSpace(mediaType))
	if strings.HasPrefix(mt, "text/") {
		return true
	}
	switch mt {
	case "application/xhtml+xml", "application/xml", "application/json", "application/atom+xml", "application/rss+xml":
		return true
	default:
		return false
	}
}

func cleanHTMLText(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

func truncateRunes(s string, maxRunes int) string {
	if utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	r := []rune(s)
	return string(r[:maxRunes])
}

type newsHTMLFacts struct {
	ogTitle    string
	firstTitle string
	ogDesc     string
	metaDesc   string
	sawTitle   bool
	inTitle    bool
	titleBuf   strings.Builder
	plainBuf   strings.Builder
}

func (f *newsHTMLFacts) visitMeta(n *xhtml.Node) {
	var prop, name, content string
	for _, attr := range n.Attr {
		switch strings.ToLower(attr.Key) {
		case "property":
			prop = strings.ToLower(strings.TrimSpace(attr.Val))
		case "name":
			name = strings.ToLower(strings.TrimSpace(attr.Val))
		case "content":
			content = attr.Val
		}
	}
	cleaned := cleanHTMLText(content)
	if cleaned == "" {
		return
	}
	if prop == "og:title" && f.ogTitle == "" {
		f.ogTitle = cleaned
	}
	if prop == "og:description" && f.ogDesc == "" {
		f.ogDesc = cleaned
	}
	if name == "description" && f.metaDesc == "" {
		f.metaDesc = cleaned
	}
}

func (f *newsHTMLFacts) walk(n *xhtml.Node) {
	if n == nil {
		return
	}
	if n.Type == xhtml.ElementNode {
		tag := strings.ToLower(n.Data)
		switch tag {
		case "script", "style", "noscript":
			return
		case "meta":
			f.visitMeta(n)
			return
		case "title":
			captureTitle := !f.sawTitle && !f.inTitle
			if captureTitle {
				f.inTitle = true
			}
			for c := n.FirstChild; c != nil; c = c.NextSibling {
				f.walk(c)
			}
			if captureTitle {
				f.inTitle = false
				f.sawTitle = true
				f.firstTitle = cleanHTMLText(f.titleBuf.String())
			}
			return
		}
	}
	if n.Type == xhtml.TextNode {
		if f.inTitle {
			f.titleBuf.WriteString(n.Data)
		}
		f.plainBuf.WriteString(n.Data)
		f.plainBuf.WriteByte(' ')
		return
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		f.walk(c)
	}
}

// ExtractNewsFacts extracts title, description, and rune-bounded excerpt from fetched HTML.
func ExtractNewsFacts(rawURL, finalURL, body string) map[string]string {
	var title, desc, plain string
	if root, err := xhtml.Parse(strings.NewReader(body)); err == nil {
		var facts newsHTMLFacts
		facts.walk(root)
		title = facts.ogTitle
		if title == "" {
			title = facts.firstTitle
		}
		desc = facts.ogDesc
		if desc == "" {
			desc = facts.metaDesc
		}
		plain = truncateRunes(cleanHTMLText(facts.plainBuf.String()), newsExcerptMax)
	}
	status := "fetch_error"
	if title != "" && (desc != "" || plain != "") {
		status = "ok"
	}
	out := map[string]string{
		"status":      status,
		"url":         rawURL,
		"title":       title,
		"description": desc,
		"excerpt":     plain,
	}
	if finalURL != "" && finalURL != rawURL {
		out["final_url"] = finalURL
	}
	return out
}

func isSharedHost(rawURL string) bool {
	u, err := url.Parse(rawURL)
	if err != nil {
		return false
	}
	h := strings.ToLower(strings.TrimRight(u.Hostname(), "."))
	_, shared := sharedHosts[h]
	return shared || strings.HasSuffix(h, ".notion.site")
}

func isShortenerHost(rawURL string) bool {
	u, err := url.Parse(rawURL)
	if err != nil {
		return false
	}
	h := strings.ToLower(strings.TrimRight(u.Hostname(), "."))
	_, ok := shortenerHosts[h]
	return ok
}

func checkDuplicateNewsURL(canon string, published, seen map[string]string) map[string]string {
	if ed, ok := published[canon]; ok {
		return map[string]string{"status": "duplicate", "url": canon, "edition": ed}
	}
	if _, ok := seen[canon]; ok {
		return map[string]string{"status": "duplicate", "url": canon, "edition": "this batch"}
	}
	return nil
}

func resolveShortenerFailure(canon, finalURL string, ferr error, published, seen map[string]string) map[string]string {
	if finalURL == "" {
		return map[string]string{"status": "invalid", "url": canon, "error": "shortener redirect failed"}
	}
	fc, cerr := site.CanonicalizeURL(finalURL)
	if cerr != nil {
		return map[string]string{"status": "invalid", "url": canon, "error": "shortener redirected to disallowed or invalid URL"}
	}
	if isShortenerHost(fc) {
		return map[string]string{"status": "invalid", "url": canon, "error": "shortener redirect failed"}
	}
	if dup := checkDuplicateNewsURL(fc, published, seen); dup != nil {
		return dup
	}
	seen[fc] = fc
	res := map[string]string{"status": "fetch_error", "url": fc, "error": ferr.Error()}
	if isSharedHost(fc) {
		res["shared_host"] = "true"
	}
	return res
}

func prepareSingleNewsURL(ctx context.Context, client *http.Client, raw string, published, seen map[string]string) map[string]string {
	canon, err := site.CanonicalizeURL(raw)
	if err != nil {
		return map[string]string{"status": "invalid", "url": raw, "error": err.Error()}
	}
	var finalURL, body string
	fetched := false
	if isShortenerHost(canon) {
		var ferr error
		finalURL, body, ferr = fetchNewsText(ctx, client, canon)
		if ferr != nil {
			return resolveShortenerFailure(canon, finalURL, ferr, published, seen)
		}
		fc, cerr := site.CanonicalizeURL(finalURL)
		if cerr != nil {
			return map[string]string{"status": "invalid", "url": canon, "error": "shortener redirected to disallowed or invalid URL"}
		}
		if isShortenerHost(fc) {
			return map[string]string{"status": "invalid", "url": canon, "error": "shortener redirect failed"}
		}
		canon = fc
		fetched = true
	}
	if dup := checkDuplicateNewsURL(canon, published, seen); dup != nil {
		return dup
	}
	seen[canon] = canon
	if !fetched {
		var ferr error
		finalURL, body, ferr = fetchNewsText(ctx, client, canon)
		if dup := deduplicateRedirectTarget(canon, finalURL, published, seen); dup != nil {
			return dup
		}
		if ferr != nil {
			res := map[string]string{"status": "fetch_error", "url": canon, "error": ferr.Error()}
			if isSharedHost(canon) || (finalURL != "" && isSharedHost(finalURL)) {
				res["shared_host"] = "true"
			}
			return res
		}
	}
	facts := ExtractNewsFacts(canon, finalURL, body)
	if isSharedHost(canon) || (finalURL != "" && isSharedHost(finalURL)) {
		facts["shared_host"] = "true"
	}
	return facts
}

func deduplicateRedirectTarget(canon, finalURL string, published, seen map[string]string) map[string]string {
	if finalURL == "" {
		return nil
	}
	fc, err := site.CanonicalizeURL(finalURL)
	if err != nil {
		return map[string]string{"status": "invalid", "url": canon, "error": "redirected to disallowed or invalid URL"}
	}
	if fc == canon {
		return nil
	}
	if dup := checkDuplicateNewsURL(fc, published, seen); dup != nil {
		return dup
	}
	seen[fc] = fc
	return nil
}

// PrepareNews cleans, deduplicates, and fetches facts for pasted URLs using one shared HTTP client.
func PrepareNews(ctx context.Context, urls []string, newsDir string) ([]map[string]string, error) {
	client, closeIdle := newPublicHTTPClient()
	defer closeIdle()
	return prepareNewsWithClient(ctx, client, urls, newsDir)
}

func prepareNewsWithClient(ctx context.Context, client *http.Client, urls []string, newsDir string) ([]map[string]string, error) {
	editions, err := site.LoadNews(newsDir)
	if err != nil {
		return nil, err
	}
	published := map[string]string{}
	for _, ed := range editions {
		for _, item := range ed.Items {
			if c, cerr := site.CanonicalizeURL(item.URL); cerr == nil {
				published[c] = ed.Slug
			}
		}
	}
	seen := map[string]string{}
	results := make([]map[string]string, 0, len(urls))
	for _, raw := range urls {
		results = append(results, prepareSingleNewsURL(ctx, client, raw, published, seen))
	}
	return results, nil
}
