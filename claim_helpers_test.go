package www_test

import (
	"bytes"
	"encoding/json/v2"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"

	"github.com/fmind/go-claims"

	"github.com/fmind/www/internal/server"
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

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

var (
	sharedOnce   sync.Once
	sharedApp    *server.App
	errSharedApp error
)

func testApp(c *claims.C) *server.App {
	c.Helper()
	sharedOnce.Do(func() {
		root, err := filepath.Abs(".")
		if err != nil {
			errSharedApp = err
			return
		}
		cfg := site.Config{
			Environment:        site.EnvProduction,
			Host:               "127.0.0.1",
			Port:               8080,
			GoogleCloudProject: "www-fmind-dev",
		}
		sharedApp, errSharedApp = server.New(cfg, server.Options{
			Version:    "3.0.0",
			StaticDir:  filepath.Join(root, "static"),
			ContentDir: filepath.Join(root, "content/articles"),
			NewsDir:    filepath.Join(root, "content/news"),
			Logger:     site.ConfigureLogging(cfg, io.Discard),
		})
	})
	if errSharedApp != nil {
		c.Fatalf("server.New: %v", errSharedApp)
	}
	return sharedApp
}

func newLoggedApp(c *claims.C) (*server.App, *lockedBuffer) {
	c.Helper()
	root, err := filepath.Abs(".")
	if err != nil {
		c.Fatalf("filepath.Abs: %v", err)
	}
	buf := &lockedBuffer{}
	cfg := site.Config{
		Environment:        site.EnvProduction,
		Host:               "127.0.0.1",
		Port:               8080,
		GoogleCloudProject: "www-fmind-dev",
	}
	app, err := server.New(cfg, server.Options{
		Version:    "3.0.0",
		StaticDir:  filepath.Join(root, "static"),
		ContentDir: filepath.Join(root, "content/articles"),
		NewsDir:    filepath.Join(root, "content/news"),
		Logger:     site.ConfigureLogging(cfg, buf),
	})
	if err != nil {
		c.Fatalf("server.New: %v", err)
	}
	c.Cleanup(func() { _ = app.Close() })
	return app, buf
}

func doHTTP(c *claims.C, h http.Handler, method, target, host string, headers map[string]string) *httptest.ResponseRecorder {
	c.Helper()
	req := httptest.NewRequestWithContext(c.Context(), method, target, nil)
	req.Host = host
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func postMCPJSON(c *claims.C, h http.Handler, origin string, payload map[string]any) (int, map[string]any) {
	c.Helper()
	raw, err := json.Marshal(payload)
	if err != nil {
		c.Fatalf("marshal MCP payload: %v", err)
	}
	req := httptest.NewRequestWithContext(c.Context(), http.MethodPost, "/mcp", bytes.NewReader(raw))
	req.Host = "www.fmind.dev"
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	if origin != "" {
		req.Header.Set("Origin", origin)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	var out map[string]any
	if strings.Contains(rec.Header().Get("Content-Type"), "json") {
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			c.Fatalf("decode MCP JSON (%d): %v (%s)", rec.Code, err, rec.Body.String())
		}
	}
	return rec.Code, out
}
