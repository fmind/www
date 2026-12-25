package ops

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLighthouseHelpersAndRunWithDeps(t *testing.T) {
	t.Parallel()
	if got, err := NormalizeBaseURL("https://www.fmind.dev/"); err != nil || got != "https://www.fmind.dev" {
		t.Fatalf("NormalizeBaseURL = %q %v", got, err)
	}
	if _, err := NormalizeBaseURL("ftp://example.com"); err == nil {
		t.Error("non-http URL should fail")
	}
	if got := median3([]float64{0.9, 1.0, 0.95}); got != 0.95 {
		t.Errorf("median3 = %v, want 0.95", got)
	}
	miss := AuditResult{Scores: map[string]float64{"performance": 0.9, "accessibility": 1, "best-practices": 1, "seo": 1, "agentic-browsing": 1}, Errors: []string{"perf"}}
	if !isPerfOnlyMiss(miss) {
		t.Error("expected isPerfOnlyMiss=true")
	}
	miss.Scores["seo"] = 0.9
	if isPerfOnlyMiss(miss) {
		t.Error("expected isPerfOnlyMiss=false when SEO fails")
	}

	// requireSitemapPaths against httptest server.
	var xmlBuf strings.Builder
	xmlBuf.WriteString("<urlset>")
	for _, p := range LighthousePortfolioPaths {
		xmlBuf.WriteString("<url><loc>https://www.fmind.dev" + p + "</loc></url>")
	}
	xmlBuf.WriteString("</urlset>")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/sitemap.xml":
			_, _ = w.Write([]byte(xmlBuf.String()))
		case "/health":
			_, _ = w.Write([]byte(`{"status":"ok"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	if err := requireSitemapPaths(t.Context(), srv.URL); err != nil {
		t.Fatalf("requireSitemapPaths failed: %v", err)
	}
	done := make(chan struct{})
	waitErrCh := make(chan error, 1)
	var stderr bytes.Buffer
	if err := waitLocalHealth(t.Context(), srv.URL+"/health", done, waitErrCh, &stderr); err != nil {
		t.Fatalf("waitLocalHealth failed: %v", err)
	}
	waitErrCh <- errors.New("exited")
	close(done)
	if err := waitLocalHealth(t.Context(), srv.URL+"/missing", done, waitErrCh, &stderr); err == nil {
		t.Error("waitLocalHealth should fail when server exits")
	}
	// Closing srvDone broadcasts completion so a subsequent stop() wait never deadlocks.
	select {
	case <-done:
	default:
		t.Fatal("expected broadcast close on srvDone so stop() does not deadlock")
	}

	// runAuditWithMedianFn retry passes on median 1.0.
	call := 0
	audit := AuditSpec{Index: 1, Path: "/", URL: srv.URL + "/", FormFactor: "mobile", Artifact: "a.json"}
	runEnv := lighthouseRunEnv{baseURL: srv.URL, outputDir: t.TempDir(), chromePath: "/bin/true", expectedVersion: "13.5.0"}
	res := runAuditWithMedianFn(t.Context(), audit, runEnv, func(context.Context, AuditSpec, string, lighthouseRunEnv) AuditResult {
		call++
		if call == 1 {
			return AuditResult{Scores: map[string]float64{"performance": 0.9, "accessibility": 1, "best-practices": 1, "seo": 1, "agentic-browsing": 1}, Errors: []string{"perf"}}
		}
		return AuditResult{Passed: true, Scores: map[string]float64{"performance": 1, "accessibility": 1, "best-practices": 1, "seo": 1, "agentic-browsing": 1}}
	})
	if !res.Passed || res.PerformanceMedian == nil || *res.PerformanceMedian != 1.0 {
		t.Fatalf("expected median retry pass, got %+v", res)
	}

	// runLighthouseWithDeps happy path and failure path.
	misePath := filepath.Join(t.TempDir(), "mise.toml")
	if err := os.WriteFile(misePath, []byte("[tools]\n\"npm:lighthouse\" = \"13.5.0\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	deps := lighthouseDeps{
		outDir:       filepath.Join(t.TempDir(), "lh"),
		misePath:     misePath,
		startLocalFn: func(context.Context) (string, func(), error) { return srv.URL, func() {}, nil },
		discoverFn:   func(context.Context, string) (string, string, error) { return "1.65.1", "/bin/true", nil },
		sitemapFn:    func(context.Context, string) error { return nil },
		runSingleFunc: func(_ context.Context, a AuditSpec, _ string, _ lighthouseRunEnv) AuditResult {
			return AuditResult{Index: a.Index, Path: a.Path, Passed: true, Scores: map[string]float64{"performance": 1, "accessibility": 1, "best-practices": 1, "seo": 1}}
		},
	}
	if err := runLighthouseWithDeps(t.Context(), "", true, deps); err != nil {
		t.Fatalf("runLighthouseWithDeps happy path failed: %v", err)
	}
	deps.runSingleFunc = func(_ context.Context, a AuditSpec, _ string, _ lighthouseRunEnv) AuditResult {
		return AuditResult{Index: a.Index, Path: a.Path, Passed: false, Errors: []string{"bad"}}
	}
	if err := runLighthouseWithDeps(t.Context(), srv.URL, false, deps); err == nil {
		t.Fatal("expected failure when audits fail")
	}

	// Failing to write summary.json must return an error instead of being silently ignored.
	badSummaryDir := filepath.Join(t.TempDir(), "lh-blocked")
	if err := os.MkdirAll(filepath.Join(badSummaryDir, "summary.json"), 0o750); err != nil {
		t.Fatal(err)
	}
	deps.outDir = badSummaryDir
	deps.runSingleFunc = func(_ context.Context, a AuditSpec, _ string, _ lighthouseRunEnv) AuditResult {
		return AuditResult{Index: a.Index, Path: a.Path, Passed: true, Scores: map[string]float64{"performance": 1, "accessibility": 1, "best-practices": 1, "seo": 1, "agentic-browsing": 1}}
	}
	if err := runLighthouseWithDeps(t.Context(), srv.URL, false, deps); err == nil {
		t.Fatal("expected error when writing summary.json fails")
	}
}
