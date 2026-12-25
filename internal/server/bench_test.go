package server

import (
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/fmind/www/internal/site"
)

func BenchmarkArticlesIndex(b *testing.B) {
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		b.Fatal(err)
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
		b.Fatal(err)
	}
	h := app.Handler()

	for _, tc := range []struct {
		name     string
		encoding string
	}{
		{name: "uncompressed"},
		{name: "gzip", encoding: "gzip"},
	} {
		b.Run(tc.name, func(b *testing.B) {
			req := httptest.NewRequestWithContext(b.Context(), http.MethodGet, "/articles/", nil)
			req.Host = "www.fmind.dev"
			if tc.encoding != "" {
				req.Header.Set("Accept-Encoding", tc.encoding)
			}
			check := httptest.NewRecorder()
			h.ServeHTTP(check, req)
			if check.Code != http.StatusOK {
				b.Fatalf("GET /articles/ = %d, want 200", check.Code)
			}
			b.ReportAllocs()
			b.ResetTimer()
			for b.Loop() {
				rec := httptest.NewRecorder()
				h.ServeHTTP(rec, req)
			}
		})
	}
}

func BenchmarkHome(b *testing.B) {
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		b.Fatal(err)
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
		b.Fatal(err)
	}
	h := app.Handler()

	for _, tc := range []struct {
		name     string
		encoding string
	}{
		{name: "uncompressed"},
		{name: "br", encoding: "br"},
	} {
		b.Run(tc.name, func(b *testing.B) {
			req := httptest.NewRequestWithContext(b.Context(), http.MethodGet, "/", nil)
			req.Host = "www.fmind.dev"
			if tc.encoding != "" {
				req.Header.Set("Accept-Encoding", tc.encoding)
			}
			check := httptest.NewRecorder()
			h.ServeHTTP(check, req)
			if check.Code != http.StatusOK {
				b.Fatalf("GET / = %d, want 200", check.Code)
			}
			b.ReportAllocs()
			b.ResetTimer()
			for b.Loop() {
				rec := httptest.NewRecorder()
				h.ServeHTTP(rec, req)
			}
		})
	}
}

func BenchmarkNewApp(b *testing.B) {
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		b.Fatal(err)
	}
	cfg := site.Config{Environment: site.EnvProduction, Host: "127.0.0.1", Port: 8080, GoogleCloudProject: "www-fmind-dev"}
	opts := Options{
		Version:    "3.0.0",
		StaticDir:  filepath.Join(root, "static"),
		ContentDir: filepath.Join(root, "content/articles"),
		NewsDir:    filepath.Join(root, "content/news"),
		Logger:     site.ConfigureLogging(cfg, io.Discard),
	}
	var last *App
	b.ReportAllocs()
	for b.Loop() {
		app, err := New(cfg, opts)
		if err != nil {
			b.Fatal(err)
		}
		last = app
	}
	b.StopTimer()
	runtime.GC()
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	b.ReportMetric(float64(ms.HeapAlloc)/(1024*1024), "heap-MiB/op")
	runtime.KeepAlive(last)
}
