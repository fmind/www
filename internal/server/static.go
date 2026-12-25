package server

import (
	"mime"
	"net/http"
	"path"
	"path/filepath"
	"strings"
	"time"
)

var staticMIMEFallbacks = map[string]string{
	".woff2": "font/woff2",
	".mp4":   "video/mp4",
	".webp":  "image/webp",
	".svg":   "image/svg+xml",
	".ico":   "image/x-icon",
	".png":   "image/png",
	".jpg":   "image/jpeg",
	".jpeg":  "image/jpeg",
	".avif":  "image/avif",
}

func staticContentType(ext string) string {
	lower := strings.ToLower(ext)
	contentType := mime.TypeByExtension(lower)
	if contentType == "" {
		contentType = staticMIMEFallbacks[lower]
	}
	if contentType == "" {
		return "application/octet-stream"
	}
	if strings.HasPrefix(contentType, "text/") && !strings.Contains(strings.ToLower(contentType), "charset=") {
		contentType += "; charset=utf-8"
	}
	return contentType
}

func (a *App) serveStaticAsset(w http.ResponseWriter, r *http.Request, rawAssetPath string) {
	rel := strings.TrimPrefix(rawAssetPath, "/")
	assetURL := "/static/" + rel
	digest, ok := a.assets.Hashes[assetURL]
	if !ok || rel == "" || strings.Contains(rel, "\x00") || path.Clean("/"+rel) != "/"+rel {
		writeStaticBytes(w, r, []byte("404 page not found\n"), "text/plain; charset=utf-8", noCache, http.StatusNotFound, false)
		return
	}

	// Only the canonical content-addressed URL is immutable. Unknown, empty, or duplicated versions revalidate.
	vValues := r.URL.Query()["v"]
	immutable := len(vValues) == 1 && vValues[0] == digest
	cacheControl := dayCache
	if immutable {
		cacheControl = immutableCache
	}
	etag := `"` + digest + `"`

	ifMatch := r.Header.Values("If-Match")
	if len(ifMatch) > 0 {
		if !StrongETagMatches(strings.Join(ifMatch, ","), etag) {
			h := w.Header()
			h.Set("Cache-Control", cacheControl)
			h.Set("ETag", etag)
			w.WriteHeader(http.StatusPreconditionFailed)
			return
		}
	}
	ifNoneMatch := r.Header.Values("If-None-Match")
	if ETagMatches(strings.Join(ifNoneMatch, ","), etag) {
		h := w.Header()
		h.Set("Cache-Control", cacheControl)
		h.Set("ETag", etag)
		w.WriteHeader(http.StatusNotModified)
		return
	}

	f, err := a.staticRoot.Open(rel)
	if err != nil {
		writeStaticBytes(w, r, []byte("404 page not found\n"), "text/plain; charset=utf-8", noCache, http.StatusNotFound, false)
		return
	}
	defer func() { _ = f.Close() }()

	stat, err := f.Stat()
	if err != nil || !stat.Mode().IsRegular() {
		writeStaticBytes(w, r, []byte("404 page not found\n"), "text/plain; charset=utf-8", noCache, http.StatusNotFound, false)
		return
	}

	contentType := staticContentType(filepath.Ext(rel))
	h := w.Header()
	h.Set("Cache-Control", cacheControl)
	h.Set("ETag", etag)
	h.Set("Content-Type", contentType)
	serveReq := r
	if len(ifMatch) > 1 || len(ifNoneMatch) > 1 {
		cloned := *r
		cloned.Header = r.Header.Clone()
		if len(ifMatch) > 1 {
			cloned.Header.Set("If-Match", strings.Join(ifMatch, ", "))
		}
		if len(ifNoneMatch) > 1 {
			cloned.Header.Set("If-None-Match", strings.Join(ifNoneMatch, ", "))
		}
		serveReq = &cloned
	}
	// http.ServeContent handles Range (206), unsatisfiable Range (416), If-Range, Accept-Ranges, and HEAD.
	http.ServeContent(w, serveReq, filepath.Base(rel), time.Time{}, f)
}
