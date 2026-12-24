package server

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/andybalholm/brotli"

	"github.com/fmind/www/internal/site"
)

const (
	dayCache                     = "public, max-age=86400, must-revalidate"
	hourCache                    = "public, max-age=3600, must-revalidate"
	hourCacheWithoutRevalidation = "public, max-age=3600"
	noCache                      = "no-cache"
	immutableCache               = "public, max-age=31536000, immutable"
	precompressMinBytes          = 500
	compressionQualityBrotli     = 4
	compressionLevelGzip         = 4
	maxPooledBufferCap           = 256 << 10
)

var (
	qualityPattern = regexp.MustCompile(`^(?:0(?:\.[0-9]{0,3})?|1(?:\.0{0,3})?)$`)
	gzipWriterPool = sync.Pool{
		New: func() any {
			w, err := gzip.NewWriterLevel(io.Discard, compressionLevelGzip)
			if err != nil {
				panic(err)
			}
			return w
		},
	}
	gzipBufPool = sync.Pool{
		New: func() any {
			return new(bytes.Buffer)
		},
	}
)

func acquireGzipBuf() *bytes.Buffer {
	buf, ok := gzipBufPool.Get().(*bytes.Buffer)
	if !ok {
		return new(bytes.Buffer)
	}
	buf.Reset()
	return buf
}

func releaseGzipBuf(buf *bytes.Buffer) {
	if buf == nil || buf.Cap() > maxPooledBufferCap {
		return
	}
	buf.Reset()
	gzipBufPool.Put(buf)
}

// Snapshot holds an immutable startup body, weak ETag, and optional precompressed variants.
type Snapshot struct {
	Body   []byte
	ETag   string
	Brotli []byte
	Gzip   []byte
}

func newSnapshotWithBrotli(body []byte, etag string, precompress bool, bw *brotli.Writer) Snapshot {
	if etag == "" {
		sum := sha256.Sum256(body)
		etag = `W/"` + hex.EncodeToString(sum[:]) + `"`
	}
	s := Snapshot{Body: body, ETag: etag}
	if precompress && len(body) >= precompressMinBytes {
		if bw != nil {
			s.Brotli = compressBrotliWith(body, bw)
		}
		s.Gzip = compressGzip(body)
	}
	return s
}

func compressBrotliWith(body []byte, bw *brotli.Writer) []byte {
	var buf bytes.Buffer
	bw.Reset(&buf)
	if _, err := bw.Write(body); err != nil {
		return nil
	}
	if err := bw.Close(); err != nil {
		return nil
	}
	if buf.Len() == 0 || buf.Len() >= len(body) {
		return nil
	}
	return bytes.Clone(buf.Bytes())
}

func compressGzipInto(dst *bytes.Buffer, body []byte) bool {
	w, ok := gzipWriterPool.Get().(*gzip.Writer)
	if !ok {
		return false
	}
	w.Reset(dst)
	defer func() {
		w.Reset(io.Discard)
		gzipWriterPool.Put(w)
	}()
	if _, err := w.Write(body); err != nil {
		return false
	}
	if err := w.Close(); err != nil {
		return false
	}
	return dst.Len() > 0 && dst.Len() < len(body)
}

func compressGzip(body []byte) []byte {
	buf := acquireGzipBuf()
	defer releaseGzipBuf(buf)
	if !compressGzipInto(buf, body) {
		return nil
	}
	return bytes.Clone(buf.Bytes())
}

func parseAcceptEncodingEntry(rawEntry string) (coding string, quality float64, ok bool) {
	parts := strings.Split(rawEntry, ";")
	coding = strings.TrimSpace(parts[0])
	if coding == "" {
		return "", 0, false
	}
	quality = 1.0
	for _, param := range parts[1:] {
		k, v, hasEq := strings.Cut(param, "=")
		if !hasEq || strings.TrimSpace(k) != "q" {
			continue
		}
		rawQ := strings.TrimSpace(v)
		if !qualityPattern.MatchString(rawQ) {
			return "", 0, false
		}
		parsed, err := strconv.ParseFloat(rawQ, 64)
		if err != nil {
			return "", 0, false
		}
		quality = parsed
	}
	return coding, quality, true
}

// PreferredEncoding selects "br", "gzip", or "" per RFC 9110 §12.5.3.
func PreferredEncoding(acceptEncoding string) string {
	if acceptEncoding == "" {
		return ""
	}
	qualities := map[string]float64{}
	var wildcard *float64
	for rawEntry := range strings.SplitSeq(strings.ToLower(acceptEncoding), ",") {
		coding, q, ok := parseAcceptEncodingEntry(rawEntry)
		if !ok {
			continue
		}
		switch coding {
		case "*":
			qc := q
			wildcard = &qc
		case "br", "gzip":
			if cur, exists := qualities[coding]; !exists || q > cur {
				qualities[coding] = q
			}
		}
	}
	pick := func(name string) float64 {
		if v, ok := qualities[name]; ok {
			return v
		}
		if wildcard != nil {
			return *wildcard
		}
		return 0
	}
	brQ, gzipQ := pick("br"), pick("gzip")
	if brQ > 0 && brQ >= gzipQ {
		return "br"
	}
	if gzipQ > 0 {
		return "gzip"
	}
	return ""
}

// PreferredDynamicEncoding selects "gzip" or "" per RFC 9110 §12.5.3 for dynamic responses.
func PreferredDynamicEncoding(acceptEncoding string) string {
	if acceptEncoding == "" {
		return ""
	}
	var gzipQ *float64
	var wildcard *float64
	for rawEntry := range strings.SplitSeq(strings.ToLower(acceptEncoding), ",") {
		coding, q, ok := parseAcceptEncodingEntry(rawEntry)
		if !ok {
			continue
		}
		switch coding {
		case "*":
			qc := q
			wildcard = &qc
		case "gzip":
			if gzipQ == nil || q > *gzipQ {
				qc := q
				gzipQ = &qc
			}
		}
	}
	if gzipQ != nil {
		if *gzipQ > 0 {
			return "gzip"
		}
		return ""
	}
	if wildcard != nil && *wildcard > 0 {
		return "gzip"
	}
	return ""
}

// ETagMatches applies weak comparison to an If-None-Match header (RFC 9110 §13.1.2).
func ETagMatches(header, current string) bool {
	value := strings.TrimSpace(header)
	if value == "*" {
		return true
	}
	target := strings.TrimPrefix(current, "W/")
	matched := false
	for raw := range strings.SplitSeq(value, ",") {
		cand := strings.TrimSpace(raw)
		if cand == "" {
			continue
		}
		if cand == "*" {
			return false
		}
		if strings.TrimPrefix(cand, "W/") == target {
			matched = true
		}
	}
	return matched
}

// StrongETagMatches matches one current strong validator in an If-Match header.
func StrongETagMatches(header, current string) bool {
	value := strings.TrimSpace(header)
	if value == "*" {
		return true
	}
	matched := false
	for raw := range strings.SplitSeq(value, ",") {
		cand := strings.TrimSpace(raw)
		if cand == "" {
			continue
		}
		if cand == "*" {
			return false
		}
		if cand == current && !strings.HasPrefix(cand, "W/") {
			matched = true
		}
	}
	return matched
}

func writeStaticBytes(w http.ResponseWriter, r *http.Request, body []byte, contentType, cacheControl string, status int, cors bool) {
	h := w.Header()
	h.Set("Cache-Control", cacheControl)
	h.Set("Content-Type", contentType)
	if cors {
		h.Set("Access-Control-Allow-Origin", "*")
	}
	h.Set("Content-Length", strconv.Itoa(len(body)))
	w.WriteHeader(status)
	if r.Method != http.MethodHead {
		_, _ = w.Write(body)
	}
}

func serveSnapshot(w http.ResponseWriter, r *http.Request, snap Snapshot, contentType, cacheControl string, cors bool, extra map[string]string, precompressed bool) {
	h := w.Header()
	for k, v := range extra {
		h.Set(k, v)
	}
	h.Set("ETag", snap.ETag)
	if ETagMatches(strings.Join(r.Header.Values("If-None-Match"), ","), snap.ETag) {
		h.Set("Cache-Control", cacheControl)
		if cors {
			h.Set("Access-Control-Allow-Origin", "*")
		}
		w.WriteHeader(http.StatusNotModified)
		return
	}
	if !precompressed {
		if cors {
			h.Set("Access-Control-Allow-Origin", "*")
		}
		writeCompressed(w, r, snap.Body, contentType, cacheControl, http.StatusOK)
		return
	}
	body := snap.Body
	if len(snap.Brotli) > 0 || len(snap.Gzip) > 0 {
		switch PreferredEncoding(r.Header.Get("Accept-Encoding")) {
		case "br":
			if len(snap.Brotli) > 0 {
				body = snap.Brotli
				h.Set("Content-Encoding", "br")
			}
		case "gzip":
			if len(snap.Gzip) > 0 {
				body = snap.Gzip
				h.Set("Content-Encoding", "gzip")
			}
		}
	}
	writeStaticBytes(w, r, body, contentType, cacheControl, http.StatusOK, cors)
}

func serveMarkdownSnapshot(w http.ResponseWriter, r *http.Request, snap Snapshot, canonicalURL string, negotiated, noindex bool) {
	extra := map[string]string{
		"Link": `<` + canonicalURL + `>; rel="canonical"`,
	}
	if negotiated {
		extra["Vary"] = "Accept"
	}
	if noindex {
		extra["X-Robots-Tag"] = "noindex"
	}
	serveSnapshot(w, r, snap, "text/markdown; charset=utf-8", hourCache, true, extra, false)
}

// SecurityPolicy builds the RFC 9116 security.txt body expiring 364 days from now.
func SecurityPolicy() []byte {
	timestamp := site.UTCStamp(time.Now().UTC().Add(364 * 24 * time.Hour))
	host := strings.TrimPrefix(site.SiteMetadata.SiteURL, "https://")
	return []byte(strings.Join([]string{
		"# Security contact information for " + host + " (" + site.SiteMetadata.Name + ")",
		"# Spec: https://www.rfc-editor.org/rfc/rfc9116",
		"",
		"Contact: mailto:" + site.SecurityEmail,
		"Expires: " + timestamp,
		"Preferred-Languages: en,fr",
		"Canonical: " + site.SiteMetadata.SiteURL + "/.well-known/security.txt",
		"Canonical: " + site.SiteMetadata.SiteURL + "/security.txt",
		"",
	}, "\n"))
}

// writeCompressed writes a dynamic response body (HTML, MCP JSON, non-precompressed Markdown),
// applying pooled Gzip l4 when Accept-Encoding allows and len(body) >= 500 bytes.
func writeCompressed(w http.ResponseWriter, r *http.Request, body []byte, contentType, cacheControl string, status int) {
	h := w.Header()
	h.Set("Cache-Control", cacheControl)
	h.Set("Content-Type", contentType)
	out := body
	var gzBuf *bytes.Buffer
	if len(body) >= precompressMinBytes && h.Get("Content-Encoding") == "" {
		if PreferredDynamicEncoding(r.Header.Get("Accept-Encoding")) == "gzip" {
			cand := acquireGzipBuf()
			if compressGzipInto(cand, body) {
				gzBuf = cand
				out = cand.Bytes()
				h.Set("Content-Encoding", "gzip")
			} else {
				releaseGzipBuf(cand)
			}
		}
	}
	if gzBuf != nil {
		defer releaseGzipBuf(gzBuf)
	}
	h.Set("Content-Length", strconv.Itoa(len(out)))
	w.WriteHeader(status)
	if r.Method != http.MethodHead {
		_, _ = w.Write(out)
	}
}

// compressMiddleware compresses dynamic responses written by wrapped handlers (e.g. MCP JSON).
type compressWriter struct {
	http.ResponseWriter

	req         *http.Request
	status      int
	buf         bytes.Buffer
	wroteHead   bool
	passthrough bool
}

func (cw *compressWriter) Unwrap() http.ResponseWriter {
	return cw.ResponseWriter
}

func (cw *compressWriter) WriteHeader(code int) {
	if cw.wroteHead {
		return
	}
	cw.status = code
	cw.wroteHead = true
	if cw.Header().Get("Content-Encoding") != "" || code == http.StatusNoContent || code == http.StatusNotModified {
		cw.passthrough = true
		cw.ResponseWriter.WriteHeader(code)
	}
}

func (cw *compressWriter) Write(p []byte) (int, error) {
	if !cw.wroteHead {
		cw.WriteHeader(http.StatusOK)
	}
	if cw.passthrough {
		return cw.ResponseWriter.Write(p)
	}
	return cw.buf.Write(p)
}

func (cw *compressWriter) finish() {
	if cw.passthrough {
		return
	}
	if !cw.wroteHead {
		cw.status = http.StatusOK
	}
	body := cw.buf.Bytes()
	h := cw.Header()
	var gzBuf *bytes.Buffer
	if len(body) >= precompressMinBytes && h.Get("Content-Encoding") == "" {
		if PreferredDynamicEncoding(cw.req.Header.Get("Accept-Encoding")) == "gzip" {
			cand := acquireGzipBuf()
			if compressGzipInto(cand, body) {
				gzBuf = cand
				body = cand.Bytes()
				h.Set("Content-Encoding", "gzip")
			} else {
				releaseGzipBuf(cand)
			}
		}
	}
	if gzBuf != nil {
		defer releaseGzipBuf(gzBuf)
	}
	h.Set("Content-Length", strconv.Itoa(len(body)))
	cw.ResponseWriter.WriteHeader(cw.status)
	if cw.req.Method != http.MethodHead && len(body) > 0 {
		_, _ = io.Copy(cw.ResponseWriter, bytes.NewReader(body))
	}
}

func withDynamicCompression(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cw := &compressWriter{ResponseWriter: w, req: r, status: http.StatusOK}
		next.ServeHTTP(cw, r)
		cw.finish()
	})
}
