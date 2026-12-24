package www_test

import (
	"encoding/json/v2"
	"net/http"
	"regexp"
	"strings"
	"testing"

	"github.com/fmind/go-claims"
)

var (
	modHTTPSecurity = claims.Module{
		Slug:        "http-security",
		Title:       "HTTP & Security Contracts",
		Description: "Security headers, host canonicalization, static confinement, policy endpoints, and cookieless telemetry.",
	}
	cspNoncePattern = regexp.MustCompile(`'nonce-([A-Za-z0-9_-]+)'`)
)

func TestClaimSecurityHeadersAndCSPNonce(t *testing.T) {
	t.Parallel()
	modHTTPSecurity.Test(t, claims.Spec{
		ID:          "HTTP-HEADERS",
		Title:       "HTML responses carry hardened security headers and unique per-request CSP nonces",
		Description: "Production HTML responses emit a fresh CSP nonce on every request along with HSTS preload, nosniff, DENY framing, and strict referrer and permissions policies.",
		Tags:        []string{"http", "security"},
	}, func(c *claims.C) {
		h := testApp(c).Handler()
		var nonce1, nonce2 string

		c.Step("Request the home page twice and extract per-request CSP nonces", func() {
			r1 := doHTTP(c, h, http.MethodGet, "/", "www.fmind.dev", nil)
			r2 := doHTTP(c, h, http.MethodGet, "/", "www.fmind.dev", nil)
			if r1.Code != http.StatusOK || r2.Code != http.StatusOK {
				c.Fatalf("expected 200 OK, got %d and %d", r1.Code, r2.Code)
			}
			m1 := cspNoncePattern.FindStringSubmatch(r1.Header().Get("Content-Security-Policy"))
			m2 := cspNoncePattern.FindStringSubmatch(r2.Header().Get("Content-Security-Policy"))
			if len(m1) != 2 || len(m2) != 2 {
				c.Fatalf("missing CSP nonce in headers: %q / %q", r1.Header().Get("Content-Security-Policy"), r2.Header().Get("Content-Security-Policy"))
			}
			nonce1, nonce2 = m1[1], m2[1]
			if nonce1 == nonce2 {
				c.Fatalf("CSP nonces must rotate per request, got identical %q", nonce1)
			}
			if !strings.Contains(r1.Body.String(), `nonce="`+nonce1+`"`) {
				c.Fatalf("response HTML missing matching script nonce attribute")
			}

			for header, want := range map[string]string{
				"X-Content-Type-Options":            "nosniff",
				"X-Frame-Options":                   "DENY",
				"Referrer-Policy":                   "strict-origin-when-cross-origin",
				"Cross-Origin-Opener-Policy":        "same-origin-allow-popups",
				"Cross-Origin-Resource-Policy":      "same-origin",
				"X-Permitted-Cross-Domain-Policies": "none",
				"Strict-Transport-Security":         "max-age=63072000; includeSubDomains; preload",
			} {
				if got := r1.Header().Get(header); got != want {
					c.Fatalf("header %s = %q, want %q", header, got, want)
				}
			}
			if !strings.Contains(r1.Header().Get("Permissions-Policy"), "geolocation=()") {
				c.Fatalf("unexpected Permissions-Policy: %q", r1.Header().Get("Permissions-Policy"))
			}
		})

		c.Record("nonces_unique", nonce1 != nonce2)
		c.Record("hsts_preload", true)
	})
}

func TestClaimHostCanonicalizationAndMTASTS(t *testing.T) {
	t.Parallel()
	modHTTPSecurity.Test(t, claims.Spec{
		ID:          "HTTP-HOSTS",
		Title:       "Apex host redirects to canonical www and MTA-STS host serves policy only",
		Description: "Requests to fmind.dev permanently redirect to https://www.fmind.dev preserving path and query, while mta-sts.fmind.dev serves only /.well-known/mta-sts.txt.",
		Tags:        []string{"http", "security"},
	}, func(c *claims.C) {
		h := testApp(c).Handler()

		c.Case(claims.Case{Name: "apex redirect", Params: claims.Params{"host": "fmind.dev", "path": "/articles/?tag=AI"}}, func(sub *claims.C) {
			rec := doHTTP(sub, h, http.MethodGet, "/articles/?tag=AI", "fmind.dev", nil)
			if rec.Code != http.StatusMovedPermanently {
				sub.Fatalf("status = %d, want 301", rec.Code)
			}
			wantLoc := "https://www.fmind.dev/articles/?tag=AI"
			if got := rec.Header().Get("Location"); got != wantLoc {
				sub.Fatalf("Location = %q, want %q", got, wantLoc)
			}
			sub.Record("status", rec.Code)
			sub.Record("location", wantLoc)
		})

		c.Case(claims.Case{Name: "mta-sts policy and isolation", Params: claims.Params{"host": "mta-sts.fmind.dev"}}, func(sub *claims.C) {
			okRec := doHTTP(sub, h, http.MethodGet, "/.well-known/mta-sts.txt", "mta-sts.fmind.dev", nil)
			if okRec.Code != http.StatusOK || !strings.Contains(okRec.Body.String(), "mode: enforce") {
				sub.Fatalf("mta-sts policy got %d: %q", okRec.Code, okRec.Body.String())
			}
			blockRec := doHTTP(sub, h, http.MethodGet, "/", "mta-sts.fmind.dev", nil)
			if blockRec.Code != http.StatusNotFound {
				sub.Fatalf("mta-sts root status = %d, want 404", blockRec.Code)
			}
			sub.Record("policy_status", okRec.Code)
			sub.Record("other_path_status", blockRec.Code)
		})
	})
}

func TestClaimSecurityPolicyRedirectsAndStaticConfinement(t *testing.T) {
	t.Parallel()
	modHTTPSecurity.Test(t, claims.Spec{
		ID:          "HTTP-POLICY",
		Title:       "Security contact, legacy redirects, and os.Root static confinement hold",
		Description: "Both security.txt paths advertise github@fmind.dev, legacy paths redirect with or without trailing slashes, and static file lookups reject path traversal while supporting ETag conditional requests.",
		Tags:        []string{"http", "security"},
	}, func(c *claims.C) {
		h := testApp(c).Handler()

		c.Step("Verify security.txt contact on both canonical paths", func() {
			for _, p := range []string{"/security.txt", "/.well-known/security.txt"} {
				rec := doHTTP(c, h, http.MethodGet, p, "www.fmind.dev", nil)
				if rec.Code != http.StatusOK {
					c.Fatalf("%s status = %d, want 200", p, rec.Code)
				}
				if !strings.Contains(rec.Body.String(), "Contact: mailto:github@fmind.dev") {
					c.Fatalf("%s missing github@fmind.dev contact: %q", p, rec.Body.String())
				}
			}
		})

		c.Step("Verify legacy redirects normalize trailing slashes", func() {
			for src, want := range map[string]string{
				"/contact":   "/connect",
				"/contact/":  "/connect",
				"/support":   "/connect",
				"/support/":  "/connect",
				"/about":     "/",
				"/about/":    "/",
				"/about-us":  "/",
				"/about-us/": "/",
			} {
				rec := doHTTP(c, h, http.MethodGet, src, "www.fmind.dev", nil)
				if rec.Code != http.StatusMovedPermanently || rec.Header().Get("Location") != want {
					c.Fatalf("GET %s = %d (Location %q), want 301 -> %q", src, rec.Code, rec.Header().Get("Location"), want)
				}
			}
		})

		c.Step("Verify static confinement blocks traversal and stylesheet supports 304 ETag", func() {
			for _, bad := range []string{"/static/../go.mod", "/static/%2e%2e/go.mod", "/static"} {
				rec := doHTTP(c, h, http.MethodGet, bad, "www.fmind.dev", nil)
				if rec.Code != http.StatusNotFound {
					c.Fatalf("GET %s = %d, want 404", bad, rec.Code)
				}
			}
			css := doHTTP(c, h, http.MethodGet, "/styles.css", "www.fmind.dev", nil)
			etag := css.Header().Get("ETag")
			if css.Code != http.StatusOK || etag == "" {
				c.Fatalf("GET /styles.css = %d, ETag=%q", css.Code, etag)
			}
			notMod := doHTTP(c, h, http.MethodGet, "/styles.css", "www.fmind.dev", map[string]string{
				"If-None-Match": etag,
			})
			if notMod.Code != http.StatusNotModified {
				c.Fatalf("conditional GET /styles.css = %d, want 304", notMod.Code)
			}
		})

		c.Record("security_contact", "mailto:github@fmind.dev")
		c.Record("legacy_redirect_variants", 8)
		c.Record("traversal_status", http.StatusNotFound)
	})
}

func TestClaimCookielessAnalyticsPrivacy(t *testing.T) {
	t.Parallel()
	modHTTPSecurity.Test(t, claims.Spec{
		ID:          "HTTP-ANALYTICS",
		Title:       "Cookieless pageview telemetry omits cookies, IPs, raw User-Agents, and full Referers",
		Description: "HTML GET responses emit one structured aggregate pageview log with referrer host only and never set cookies or log visitor IP addresses, raw user agents, or query paths.",
		Tags:        []string{"privacy", "security"},
	}, func(c *claims.C) {
		app, logs := newLoggedApp(c)
		h := app.Handler()

		const (
			secretUA  = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 UniqueAgentToken99"
			secretRef = "https://news.ycombinator.com/item?id=987654321&token=supersecret"
		)

		var pageviewCount int
		c.Step("Request an HTML page with visitor headers and verify structured log redaction", func() {
			rec := doHTTP(c, h, http.MethodGet, "/privacy?secret_param=1", "www.fmind.dev", map[string]string{
				"Accept":          "text/html",
				"User-Agent":      secretUA,
				"Referer":         secretRef,
				"X-Forwarded-For": "203.0.113.42",
			})
			if rec.Code != http.StatusOK {
				c.Fatalf("GET /privacy = %d, want 200", rec.Code)
			}
			if len(rec.Header().Values("Set-Cookie")) != 0 {
				c.Fatalf("HTML page set unexpected cookies: %v", rec.Header().Values("Set-Cookie"))
			}

			// Silent health check must not emit analytics_pageview.
			health := doHTTP(c, h, http.MethodGet, "/health", "www.fmind.dev", nil)
			if health.Code != http.StatusOK {
				c.Fatalf("GET /health = %d, want 200", health.Code)
			}

			rawLogs := logs.String()
			for _, forbidden := range []string{"UniqueAgentToken99", "987654321", "supersecret", "secret_param", "203.0.113.42"} {
				if strings.Contains(rawLogs, forbidden) {
					c.Fatalf("analytics logs leaked visitor identifier %q:\n%s", forbidden, rawLogs)
				}
			}
			for line := range strings.SplitSeq(strings.TrimSpace(rawLogs), "\n") {
				if line == "" {
					continue
				}
				var entry map[string]any
				if err := json.Unmarshal([]byte(line), &entry); err != nil {
					continue
				}
				if entry["msg"] == "analytics_pageview" {
					pageviewCount++
					if entry["path"] != "/privacy" {
						c.Fatalf("pageview path = %v, want /privacy", entry["path"])
					}
					if entry["referer"] != "news.ycombinator.com" {
						c.Fatalf("pageview referer = %v, want news.ycombinator.com", entry["referer"])
					}
				}
			}
			if pageviewCount != 1 {
				c.Fatalf("expected exactly 1 analytics_pageview record, got %d:\n%s", pageviewCount, rawLogs)
			}
		})

		c.Record("response_cookies_emitted", 0)
		c.Record("pageview_records", pageviewCount)
	})
}
