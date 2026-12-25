package ops

import (
	"context"
	"encoding/json/v2"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/google/go-cmp/cmp"

	"github.com/fmind/www/internal/site"
)

func TestDeploymentTargetAndCommands(t *testing.T) {
	t.Parallel()
	target := DeploymentTarget{
		Region:      "europe-west1",
		ProjectID:   "www-fmind-dev",
		Repository:  "www",
		ServiceName: "www",
	}
	if err := target.Validate(); err != nil {
		t.Fatalf("valid target failed: %v", err)
	}
	digest := "sha256:" + strings.Repeat("a", 64)
	img := target.ImageRepository() + "@" + digest
	commit := strings.Repeat("b", 40)
	if _, err := ValidateImageReference(img, target); err != nil {
		t.Fatalf("ValidateImageReference failed: %v", err)
	}
	if _, err := ValidateImageReference("evil/img@"+digest, target); err == nil {
		t.Fatal("expected foreign repository rejection")
	}
	if _, err := ValidateCommit(commit); err != nil {
		t.Fatalf("ValidateCommit failed: %v", err)
	}
	cmds, err := BuildDeployCommands(img, commit, target, "manual-abc123")
	if err != nil || len(cmds) != 3 {
		t.Fatalf("BuildDeployCommands: len=%d err=%v", len(cmds), err)
	}
	if !slices.Contains(cmds[0], "--no-traffic") || !slices.Contains(cmds[1], "--remove-tags=manual-abc123") {
		t.Fatalf("unexpected deploy commands: %+v", cmds)
	}
}

func TestVerifyServiceAndCandidate(t *testing.T) {
	t.Parallel()
	digest := "sha256:" + strings.Repeat("c", 64)
	img := "europe-west1-docker.pkg.dev/www-fmind-dev/www/www@" + digest
	commit := strings.Repeat("d", 40)
	svc := &CloudRunService{
		Metadata: CloudRunObjectMeta{
			Generation:  new(int64(3)),
			Annotations: map[string]string{"run.googleapis.com/minScale": "0", "run.googleapis.com/maxScale": "5"},
		},
		Spec: CloudRunServiceSpec{
			Template: CloudRunTemplate{
				Metadata: CloudRunObjectMeta{
					Labels:      map[string]string{"commit-sha": commit},
					Annotations: map[string]string{"autoscaling.knative.dev/minScale": "0", "autoscaling.knative.dev/maxScale": "5", "run.googleapis.com/cpu-throttling": "true"},
				},
				Spec: CloudRunTemplateSpec{Containers: []CloudRunContainer{{Image: img}}},
			},
		},
		Status: CloudRunServiceStatus{
			LatestReadyRevisionName:   "www-manual-abc123",
			LatestCreatedRevisionName: "www-manual-abc123",
			ObservedGeneration:        new(int64(3)),
			Conditions:                []CloudRunCondition{{Type: "Ready", Status: "True"}},
			Traffic: []CloudRunTrafficTarget{
				{RevisionName: "www-manual-abc123", Percent: 100},
			},
		},
	}
	rev, err := VerifyService(svc, img, commit)
	if err != nil || rev != "www-manual-abc123" {
		t.Fatalf("VerifyService: rev=%q err=%v", rev, err)
	}

	svc.Status.Traffic = []CloudRunTrafficTarget{
		{RevisionName: "www-old", Percent: 100},
		{RevisionName: "www-manual-abc123", Percent: 0, Tag: "manual-abc123", URL: "https://manual-abc123---www-xyz.europe-west1.run.app"},
	}
	crev, curl, err := VerifyCandidate(svc, img, commit, "manual-abc123", "www")
	if err != nil || crev != "www-manual-abc123" || !strings.HasPrefix(curl, "https://manual-abc123---") {
		t.Fatalf("VerifyCandidate: rev=%q url=%q err=%v", crev, curl, err)
	}
}

func TestDeployGateFailureAndScanDeployed(t *testing.T) {
	t.Parallel()
	target := DeploymentTarget{Region: "europe-west1", ProjectID: "www-fmind-dev", Repository: "app", ServiceName: "www-fmind-dev"}
	digest := "sha256:" + strings.Repeat("a", 64)
	img := target.ImageRepository() + "@" + digest
	commit := strings.Repeat("b", 40)

	var seen [][]string
	err := Deploy(t.Context(), img, commit, target, func(_ context.Context, args []string) int {
		seen = append(seen, args)
		return 1
	}, nil)
	if err == nil || len(seen) != 1 {
		t.Fatalf("expected immediate gate failure, err=%v calls=%d", err, len(seen))
	}

	outDir := t.TempDir()
	runner := func(_ context.Context, args []string, _ bool, _ []string) (stdout, stderr string, rc int, err error) {
		switch {
		case args[0] == "gcloud" && args[2] == "services":
			return `{"status":{"traffic":[{"revisionName":"www-fmind-dev-00001","percent":100}]}}`, "", 0, nil
		case args[0] == "gcloud" && args[2] == "revisions":
			return img + "\n", "", 0, nil
		default:
			return "", "", 0, nil
		}
	}
	if err := ScanDeployedRevisions(t.Context(), target, outDir, runner, nil, nil); err != nil {
		t.Fatalf("ScanDeployedRevisions failed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(outDir, "digests.txt")); err != nil {
		t.Fatalf("missing digests.txt: %v", err)
	}
}

func TestProbeAndSmokeContracts(t *testing.T) {
	t.Parallel()
	// Healthy origin passes Probe and ProbeMCP.
	okSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/health":
			_, _ = w.Write([]byte(`{"status":"ok"}`))
		case "/mcp":
			_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":{"serverInfo":{"name":"www"}}}`))
		default:
			_, _ = w.Write([]byte(`{"ok":true}`))
		}
	}))
	defer okSrv.Close()
	if err := Probe(t.Context(), okSrv.URL, 5*time.Second); err != nil {
		t.Fatalf("Probe failed: %v", err)
	}
	if err := ProbeMCP(t.Context(), okSrv.URL, 5*time.Second); err != nil {
		t.Fatalf("ProbeMCP failed: %v", err)
	}

	// Smoke contract rejects JSON-RPC error object on /mcp search_articles.
	badMCPSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/":
			_, _ = w.Write([]byte(`<title>Médéric Hurier (Fmind)</title><link rel="stylesheet" href="/styles.css?v=12345678">`))
		case "/styles.css":
			w.Header().Set("Content-Type", "text/css")
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
			_, _ = w.Write([]byte("/*! tailwindcss */"))
		case "/logo.png", "/banner.png":
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write([]byte("\x89PNG\r\n\x1a\n"))
		case "/static/fonts/GoogleSans-Variable.woff2":
			w.Header().Set("Content-Type", "font/woff2")
			_, _ = w.Write([]byte("wOF2"))
		case "/mcp":
			if r.Method != http.MethodPost {
				w.Header().Set("Allow", "POST")
				w.WriteHeader(http.StatusMethodNotAllowed)
				return
			}
			var req struct {
				ID int `json:"id"`
			}
			_ = json.UnmarshalRead(r.Body, &req)
			w.Header().Set("Content-Type", "application/json")
			if req.ID == 1 {
				_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":{"serverInfo":{"name":"www"}}}`))
				return
			}
			_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":2,"error":{"code":-32602,"message":"Unknown tool"}}`))
		}
	}))
	defer badMCPSrv.Close()
	if err := assertSmokeHTTPContracts(t.Context(), badMCPSrv.URL); err == nil {
		t.Fatal("expected JSON-RPC error on search_articles to fail smoke contract")
	}

	// Truncated stylesheet link returns clean error instead of panicking.
	truncSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`<title>Médéric Hurier (Fmind)</title><link rel="stylesheet" href="/broken`))
	}))
	defer truncSrv.Close()
	if err := assertSmokeHTTPContracts(t.Context(), truncSrv.URL); err == nil || strings.Contains(err.Error(), "%!w(") {
		t.Fatalf("expected clean error on truncated link, got %v", err)
	}
}

func TestExtractServingRevisionsAndSmokeParsers(t *testing.T) {
	t.Parallel()
	revs, err := ExtractServingRevisions(&CloudRunService{
		Status: CloudRunServiceStatus{
			Traffic: []CloudRunTrafficTarget{
				{RevisionName: "www-b", Percent: 0, Tag: "canary"},
				{RevisionName: "www-a", Percent: 100},
			},
		},
	})
	if err != nil {
		t.Fatalf("ExtractServingRevisions err = %v", err)
	}
	if diff := cmp.Diff([]string{"www-a", "www-b"}, revs); diff != "" {
		t.Fatalf("ExtractServingRevisions mismatch (-want +got):\n%s", diff)
	}
	if ref, err := ParseLoadedReference("Loaded image: www:latest\n"); err != nil || ref != "www:latest" {
		t.Fatalf("ParseLoadedReference: %q err=%v", ref, err)
	}
	if err := ParseConfiguredUser(`"65532:65532"`); err != nil {
		t.Fatalf("ParseConfiguredUser valid failed: %v", err)
	}
	if err := ParseConfiguredUser(`"0:0"`); err == nil {
		t.Fatal("expected root user rejection")
	}
	if port, err := ParsePublishedPort("127.0.0.1:49152\n"); err != nil || port != 49152 {
		t.Fatalf("ParsePublishedPort: %d err=%v", port, err)
	}
}

func TestSSRFAndNewsProvenance(t *testing.T) {
	t.Parallel()
	blocked := []string{
		"127.0.0.1", "169.254.169.254", "10.0.0.1", "192.168.1.1", "172.16.0.1",
		"100.64.0.1", "100.100.100.200", "::ffff:100.64.0.1", "::ffff:0:127.0.0.1",
		"0.0.0.1", "192.0.0.1", "192.0.2.1", "198.18.0.1", "198.51.100.1", "203.0.113.1", "240.0.0.1",
		"100::1", "2001:db8::1", "2001:2::1", "64:ff9b::1",
	}
	for _, raw := range blocked {
		if IsPublicAddr(netip.MustParseAddr(raw)) {
			t.Errorf("expected %s to be blocked by IsPublicAddr", raw)
		}
	}
	if !IsPublicAddr(netip.MustParseAddr("93.184.216.34")) || !IsPublicAddr(netip.MustParseAddr("2606:2800:220:1:248:1893:25c8:1946")) {
		t.Fatal("public IPv4/IPv6 should be allowed")
	}

	// Rune-safe excerpt truncation.
	facts := ExtractNewsFacts("https://example.org", "https://example.org", "<title>Test</title><p>"+strings.Repeat("é", 2000)+"</p>")
	if !utf8.ValidString(facts["excerpt"]) {
		t.Fatal("excerpt contains invalid UTF-8 after truncation")
	}
	swappedHTML := `<html><head><title>Fallback &amp; Title</title><meta content="OG &amp; Title &amp;amp; Co" property="og:title"><meta content="Meta Desc" name="description"><meta content="OG Desc" property="og:description"><style>.x{color:red}</style><script>alert(1)</script></head><body><p>Hello</p><p>World</p><noscript>Skip</noscript></body></html>`
	swapped := ExtractNewsFacts("https://example.org/a", "https://example.org/a", swappedHTML)
	if swapped["status"] != "ok" || swapped["title"] != "OG & Title &amp; Co" || swapped["description"] != "OG Desc" {
		t.Fatalf("unexpected swapped meta extraction: %+v", swapped)
	}
	fallbackHTML := `<html><head><title>Fallback Title</title><meta name="description" content="Meta Desc"></head><body>Body</body></html>`
	fb := ExtractNewsFacts("https://example.org/b", "https://example.org/b", fallbackHTML)
	if fb["title"] != "Fallback Title" || fb["description"] != "Meta Desc" {
		t.Fatalf("unexpected fallback meta extraction: %+v", fb)
	}
	if strings.Contains(swapped["excerpt"], "alert(1)") || strings.Contains(swapped["excerpt"], "color:red") || strings.Contains(swapped["excerpt"], "Skip") {
		t.Fatalf("excerpt leaked script/style/noscript: %q", swapped["excerpt"])
	}
	if !strings.Contains(swapped["excerpt"], "Hello World") {
		t.Fatalf("excerpt did not preserve block spacing: %q", swapped["excerpt"])
	}
	if !hasControlChars("bad\u202etext") || strings.ContainsRune(safePreviewText("bad\u202etext\u009b", 50), '\u202e') {
		t.Fatal("unicode bidi/C1 control chars must be detected and scrubbed")
	}

	// orderedNewsItems keeps existing line verbatim, rejects invented URLs, accepts unverified entries.
	existing := []site.NewsItem{{Title: "Keep Me", URL: "https://keep.example/a", Description: "Original sentence."}}
	output := &NewsWriterOutput{
		Items: []NewsWriterItem{
			{URL: new("https://keep.example/a"), Title: new("Tampered"), Description: new("Changed.")},
			{URL: new("https://new.example/b"), Title: new("New Tool"), Description: new("Releases v1.")},
		},
		Unverified: []NewsWriterUnverified{
			{URL: new("https://hold.example/c"), Reason: new("thin metadata")},
		},
	}
	items, held, err := orderedNewsItems(output, existing, []string{"https://new.example/b", "https://hold.example/c"})
	if err != nil {
		t.Fatalf("orderedNewsItems valid failed: %v", err)
	}
	if items[0].Title != "Keep Me" || items[0].Description != "Original sentence." {
		t.Fatalf("existing line was modified: %+v", items[0])
	}
	if len(held) != 1 || held[0][0] != "https://hold.example/c" {
		t.Fatalf("unexpected held entries: %+v", held)
	}

	invented := &NewsWriterOutput{
		Items: []NewsWriterItem{
			{URL: new("https://keep.example/a"), Title: new("Keep Me"), Description: new("Original sentence.")},
			{URL: new("https://evil.example/phish"), Title: new("Phish"), Description: new("Bad.")},
		},
	}
	if _, _, err := orderedNewsItems(invented, existing, []string{"https://new.example/b"}); err == nil {
		t.Fatal("expected invented URL to be rejected")
	}
}

func TestLighthouseAnalyticsDiffAuditAndImages(t *testing.T) {
	t.Parallel()
	origin, err := NormalizeBaseURL("https://www.fmind.dev/")
	if err != nil || origin != "https://www.fmind.dev" {
		t.Fatalf("NormalizeBaseURL: %q err=%v", origin, err)
	}
	if _, err := NormalizeBaseURL("https://www.fmind.dev/path"); err == nil {
		t.Fatal("expected path rejection")
	}
	plan := BuildAuditPlan(origin)
	if len(plan) != len(LighthousePortfolioPaths)*2 {
		t.Fatalf("unexpected audit plan size: %d", len(plan))
	}

	// PinnedLighthouseVersion reads npm:lighthouse directly from mise.toml.
	root, _ := filepath.Abs(filepath.Join("..", ".."))
	lhVersion, err := PinnedLighthouseVersion(filepath.Join(root, DefaultMiseConfigPath))
	if err != nil || lhVersion == "" {
		t.Fatalf("PinnedLighthouseVersion(mise.toml) = %q, err=%v", lhVersion, err)
	}
	badMise := filepath.Join(t.TempDir(), "mise.toml")
	if err := os.WriteFile(badMise, []byte("[tools]\ngo = \"1.27.5\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := PinnedLighthouseVersion(badMise); err == nil {
		t.Fatal("expected error when npm:lighthouse is missing from mise.toml")
	}

	// InspectReport passes when all categories are 1.0 and fails on < 1.0.
	cats := map[string]LighthouseCategory{}
	for _, c := range LighthouseCategories {
		cats[c] = LighthouseCategory{Score: new(1.0)}
	}
	report := &LighthouseReport{
		LighthouseVersion: lhVersion,
		RequestedURL:      plan[0].URL,
		FinalDisplayedURL: plan[0].URL,
		Categories:        cats,
	}
	if errs, _ := InspectReport(report, plan[0], origin, lhVersion); len(errs) != 0 {
		t.Fatalf("InspectReport valid failed: %v", errs)
	}
	cats["performance"] = LighthouseCategory{Score: new(0.99)}
	if errs, _ := InspectReport(report, plan[0], origin, lhVersion); len(errs) == 0 {
		t.Fatal("expected InspectReport failure for performance < 1.0")
	}

	// BigQuery exact sub-second timestamp parsing and analytics summary.
	ts, err := parseBigQueryTimestamp("1766361600.123456789")
	if err != nil || ts.Nanosecond() != 123456789 {
		t.Fatalf("parseBigQueryTimestamp = %v err=%v", ts, err)
	}
	loc, _ := time.LoadLocation("Europe/Paris")
	end := time.Date(2026, 12, 22, 0, 0, 0, 0, loc)
	parts := Partitions(LocalMidnightUTC(end.AddDate(0, 0, -2), loc), LocalMidnightUTC(end, loc))
	if len(parts) < 2 {
		t.Fatalf("expected >= 2 partitions, got %v", parts)
	}
	sum := SummarizeAnalytics([]AnalyticsEvent{{
		Timestamp: end.Add(-time.Hour).UTC(),
		Path:      "/",
		Status:    200,
		HasBot:    true,
		Bot:       false,
	}}, end, 1, loc, 0)
	if sum["retained_events_read"] != 1 {
		t.Fatalf("unexpected analytics summary: %v", sum)
	}

	if err := CheckImageDerivatives(filepath.Join(root, ArticleImageRoot), filepath.Join(root, DerivativeLockPath), nil); err != nil {
		t.Fatalf("CheckImageDerivatives failed on live repo: %v", err)
	}
	if err := CheckTempl(t.Context(), root, DefaultTemplatesDir); err != nil {
		t.Fatalf("CheckTempl failed on live repo: %v", err)
	}

	// CheckTempl rejects drifted, missing, and orphan *_templ.go files without mutating them.
	fakeRoot := t.TempDir()
	fakeTplDir := filepath.Join(fakeRoot, DefaultTemplatesDir)
	if err := os.MkdirAll(fakeTplDir, 0o750); err != nil {
		t.Fatal(err)
	}
	sampleSrc, err := os.ReadFile(filepath.Join(root, DefaultTemplatesDir, "common.templ"))
	if err != nil {
		t.Fatal(err)
	}
	sampleGen, err := os.ReadFile(filepath.Join(root, DefaultTemplatesDir, "common_templ.go"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(fakeTplDir, "common.templ"), sampleSrc, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := CheckTempl(t.Context(), fakeRoot, DefaultTemplatesDir); err == nil || !strings.Contains(err.Error(), "missing") {
		t.Fatalf("CheckTempl missing generated file = %v, want missing error", err)
	}
	if err := os.WriteFile(filepath.Join(fakeTplDir, "common_templ.go"), append(slices.Clone(sampleGen), []byte("\n// drift\n")...), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := CheckTempl(t.Context(), fakeRoot, DefaultTemplatesDir); err == nil || !strings.Contains(err.Error(), "out of date") {
		t.Fatalf("CheckTempl drifted generated file = %v, want out-of-date error", err)
	}
	if err := os.WriteFile(filepath.Join(fakeTplDir, "common_templ.go"), sampleGen, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(fakeTplDir, "orphan_templ.go"), []byte("package templates\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := CheckTempl(t.Context(), fakeRoot, DefaultTemplatesDir); err == nil || !strings.Contains(err.Error(), "orphan") {
		t.Fatalf("CheckTempl orphan generated file = %v, want orphan error", err)
	}
	if err := os.Remove(filepath.Join(fakeTplDir, "orphan_templ.go")); err != nil {
		t.Fatal(err)
	}
	if err := CheckTempl(t.Context(), fakeRoot, DefaultTemplatesDir); err != nil {
		t.Fatalf("CheckTempl synced directory failed: %v", err)
	}
}
