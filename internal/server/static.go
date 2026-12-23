package server

import (
	"mime"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"
)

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

	if ifMatch, exists := r.Header["If-Match"]; exists && len(ifMatch) > 0 {
		if !StrongETagMatches(ifMatch[0], etag) {
			h := w.Header()
			h.Set("Cache-Control", cacheControl)
			h.Set("ETag", etag)
			w.WriteHeader(http.StatusPreconditionFailed)
			return
		}
	}
	if ETagMatches(r.Header.Get("If-None-Match"), etag) {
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

	contentType := mime.TypeByExtension(strings.ToLower(filepath.Ext(rel)))
	if contentType == "" {
		contentType = "application/octet-stream"
	} else if strings.HasPrefix(contentType, "text/") && !strings.Contains(strings.ToLower(contentType), "charset=") {
		contentType += "; charset=utf-8"
	}
	h := w.Header()
	h.Set("Cache-Control", cacheControl)
	h.Set("ETag", etag)
	h.Set("Content-Type", contentType)
	// http.ServeContent handles Range (206), unsatisfiable Range (416), If-Range, Accept-Ranges, and HEAD.
	http.ServeContent(w, r, filepath.Base(rel), time.Time{}, f)
}

func openStaticRoot(staticDir string) (*os.Root, error) {
	return os.OpenRoot(staticDir)
}
