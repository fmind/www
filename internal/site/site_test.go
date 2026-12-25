package site

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/v2"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/google/jsonschema-go/jsonschema"
)

func repoRoot(t *testing.T) string {
	t.Helper()
	abs, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatalf("resolve repo root: %v", err)
	}
	return abs
}

func TestLoadConfig(t *testing.T) {
	t.Parallel()
	cfg, err := LoadConfig(func(string) (string, bool) { return "", false })
	if err != nil {
		t.Fatalf("default LoadConfig failed: %v", err)
	}
	if cfg.Environment != EnvDevelopment || cfg.Port != 8080 || cfg.Host != "127.0.0.1" {
		t.Fatalf("unexpected defaults: %+v", cfg)
	}

	env := map[string]string{
		"ENVIRONMENT":          "production",
		"PORT":                 "9090",
		"HOST":                 "0.0.0.0",
		"GOOGLE_CLOUD_PROJECT": "www-fmind-dev",
	}
	cfg, err = LoadConfig(func(k string) (string, bool) { v, ok := env[k]; return v, ok })
	if err != nil {
		t.Fatalf("prod LoadConfig failed: %v", err)
	}
	if cfg.Environment != EnvProduction || cfg.Port != 9090 || cfg.Host != "0.0.0.0" || cfg.GoogleCloudProject != "www-fmind-dev" {
		t.Fatalf("unexpected prod config: %+v", cfg)
	}

	if _, err := LoadConfig(func(k string) (string, bool) {
		if k == "PORT" {
			return "99999", true
		}
		return "", false
	}); err == nil {
		t.Fatal("expected out-of-range PORT to fail")
	}

	if _, err := LoadConfig(func(k string) (string, bool) {
		if k == "ENVIRONMENT" {
			return "staging", true
		}
		return "", false
	}); err == nil {
		t.Fatal("expected invalid ENVIRONMENT to fail")
	}
}

func TestProductionJSONLogPreservesMsgKey(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer
	logger := ConfigureLogging(Config{Environment: EnvProduction}, &buf)
	ctx := WithCloudTrace(t.Context(), "projects/www-fmind-dev/traces/0123456789abcdef0123456789abcdef")
	logger.InfoContext(ctx, "analytics_pageview", "path", "/articles/", "status", 200, "bot", false)

	var entry map[string]any
	if err := json.Unmarshal(buf.Bytes(), &entry); err != nil {
		t.Fatalf("invalid JSON log %q: %v", buf.String(), err)
	}
	if entry["msg"] != "analytics_pageview" {
		t.Fatalf("expected msg=analytics_pageview, got %v (full=%s)", entry["msg"], buf.String())
	}
	if _, hasMessage := entry["message"]; hasMessage {
		t.Fatalf("unexpected 'message' key in log: %s", buf.String())
	}
	if entry["severity"] != "INFO" {
		t.Fatalf("expected severity=INFO, got %v", entry["severity"])
	}
	if entry[CloudTraceLogKey] != "projects/www-fmind-dev/traces/0123456789abcdef0123456789abcdef" {
		t.Fatalf("missing trace correlation field: %s", buf.String())
	}

	buf.Reset()
	logger.WithGroup("nested").Warn("warn_msg", "level", "custom", "time", "keep-me")
	entry = nil
	if err := json.Unmarshal(buf.Bytes(), &entry); err != nil {
		t.Fatalf("invalid grouped warn JSON log %q: %v", buf.String(), err)
	}
	if entry["severity"] != "WARNING" {
		t.Fatalf("expected severity=WARNING, got %v (full=%s)", entry["severity"], buf.String())
	}
	nested, ok := entry["nested"].(map[string]any)
	if !ok || nested["level"] != "custom" || nested["time"] != "keep-me" {
		t.Fatalf("grouped level/time keys were rewritten: %s", buf.String())
	}
}

func TestSearchBM25AndPluralFolding(t *testing.T) {
	t.Parallel()
	if got := FoldPlural("agents"); got != "agent" {
		t.Fatalf("FoldPlural(agents) = %q, want agent", got)
	}
	if got := FoldPlural("class"); got != "class" {
		t.Fatalf("FoldPlural(class) = %q, want class", got)
	}
	if got := FoldPlural("bus"); got != "bus" {
		t.Fatalf("FoldPlural(bus) = %q, want bus", got)
	}
	articles := []Article{
		{Slug: "agents-101", Title: "AI Agents in Production", Tags: []string{"Agent"}, Description: "Deploying reliable agents", SearchText: "agent loop evaluation"},
		{Slug: "sql-tuning", Title: "SQL Indexing Guide", Tags: []string{"Cloud"}, Description: "Fast queries", SearchText: "btree index scan"},
	}
	idx := NewSearchIndex(articles)
	matches := idx.Search("agent")
	if len(matches) != 1 || matches[0].Slug != "agents-101" {
		t.Fatalf("expected agents-101 for query 'agent', got %+v", matches)
	}
	if q := NormalizeSearchQuery("  hello \t world  "); q != "hello world" {
		t.Fatalf("NormalizeSearchQuery = %q", q)
	}
	if q := NormalizeSearchQuery(strings.Repeat("a", 200)); len([]rune(q)) != SearchQueryLimit {
		t.Fatalf("NormalizeSearchQuery length = %d, want %d", len([]rune(q)), SearchQueryLimit)
	}
}

func TestNews(t *testing.T) {
	t.Parallel()
	valid := "- [Example Tool](https://example.org/tool): Releases a compact CLI for testing.\n"
	ed, err := ParseEdition("2026-12-22", valid)
	if err != nil || len(ed.Items) != 1 {
		t.Fatalf("ParseEdition valid failed: len=%d err=%v", len(ed.Items), err)
	}
	if _, err := ParseEdition("2026-12-22", "+++\n+++\n"+valid); err == nil {
		t.Fatal("expected empty frontmatter to return error instead of panicking")
	}
	if _, err := ParseEdition("2026-12-22", "+++\nunclosed\n"+valid); err == nil {
		t.Fatal("expected unclosed frontmatter error")
	}
	if _, err := ParseEdition("2026-12-22", "- [Bad](http://example.org): Uses plain HTTP.\n"); err == nil {
		t.Fatal("expected non-HTTPS link error")
	}
	tooLong := strings.Repeat("word ", 35)
	if _, err := ParseEdition("2026-12-22", "- [Long](https://example.org): "+tooLong+"\n"); err == nil {
		t.Fatal("expected >30 word description error")
	}
	q := "compact"
	page, total := SearchNewsPage([]NewsEdition{ed}, &q, "", "", 0, 10)
	if total != 1 || len(page) != 1 {
		t.Fatalf("SearchNewsPage got total=%d len=%d", total, len(page))
	}
}

func TestParseArticleErrors(t *testing.T) {
	t.Parallel()
	badCases := map[string][]byte{
		"no-frontmatter": []byte("# Body\n"),
		"unknown-key":    []byte("+++\ntitle = \"A\"\ndescription = \"B.\"\ndate = \"2026-01-01\"\nslug = \"a\"\ntags = [\"Agent\"]\nextra = true\n+++\n\nBody\n"),
		"ellipsis":       []byte("+++\ntitle = \"A\"\ndescription = \"Ends with...\"\ndate = \"2026-01-01\"\nslug = \"a\"\ntags = [\"Agent\"]\n+++\n\nBody\n"),
		"slug-mismatch":  []byte("+++\ntitle = \"A\"\ndescription = \"Desc.\"\ndate = \"2026-01-01\"\nslug = \"other\"\ntags = [\"Agent\"]\n+++\n\nBody\n"),
		"bad-date":       []byte("+++\ntitle = \"A\"\ndescription = \"Desc.\"\ndate = \"2026-99-99\"\nslug = \"a\"\ntags = [\"Agent\"]\n+++\n\nBody\n"),
	}
	for name, body := range badCases {
		if _, err := ParseArticle("a.md", body, t.TempDir(), nil, map[string]string{}); err == nil {
			t.Errorf("%s: expected error", name)
		}
	}
}

func TestListStaticFilesSymlinkedRootAndAtomicManifest(t *testing.T) {
	t.Parallel()
	realDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(realDir, "hello.txt"), []byte("hi"), 0o600); err != nil {
		t.Fatalf("write hello.txt: %v", err)
	}
	linkDir := filepath.Join(t.TempDir(), "static-link")
	if err := os.Symlink(realDir, linkDir); err != nil {
		t.Fatalf("symlink: %v", err)
	}
	files, err := listStaticFiles(linkDir)
	if err != nil {
		t.Fatalf("listStaticFiles(symlink): %v", err)
	}
	if _, ok := files["/static/hello.txt"]; !ok {
		t.Fatalf("expected /static/hello.txt under symlinked root, got %v", files)
	}

	manifestPath := filepath.Join(t.TempDir(), "static-hashes.json")
	if err := WriteStaticManifest(linkDir, manifestPath); err != nil {
		t.Fatalf("WriteStaticManifest: %v", err)
	}
	var entries map[string]ManifestEntry
	raw, err := os.ReadFile(manifestPath)
	if err != nil {
		t.Fatalf("read manifest: %v", err)
	}
	if err := json.Unmarshal(raw, &entries); err != nil || entries["/static/hello.txt"].Size != 2 {
		t.Fatalf("unexpected manifest: %s (%v)", string(raw), err)
	}
}

func TestVersionAlignment(t *testing.T) {
	t.Parallel()
	root := repoRoot(t)
	ver, err := ReadServerVersion(filepath.Join(root, "server.json"))
	if err != nil {
		t.Fatalf("ReadServerVersion(server.json): %v", err)
	}
	if !regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+$`).MatchString(ver) {
		t.Fatalf("server.json version %q is not semver X.Y.Z", ver)
	}
	dfRaw, err := os.ReadFile(filepath.Join(root, "Dockerfile"))
	if err != nil {
		t.Fatalf("read Dockerfile: %v", err)
	}
	if !strings.Contains(string(dfRaw), "./cmd/www-ops") || !strings.Contains(string(dfRaw), "www-ops version") {
		t.Fatalf("Dockerfile must derive version via cmd/www-ops version")
	}
	if regexp.MustCompile(`APP_VERSION=[0-9]+\.[0-9]+\.[0-9]+`).Match(dfRaw) {
		t.Fatalf("Dockerfile must not hardcode a duplicate APP_VERSION")
	}
	miseRaw, err := os.ReadFile(filepath.Join(root, "mise.toml"))
	if err != nil {
		t.Fatalf("read mise.toml: %v", err)
	}
	if !strings.Contains(string(miseRaw), "./cmd/www-ops version") {
		t.Fatalf("mise.toml build must derive version via ./cmd/www-ops version")
	}
	if regexp.MustCompile(`main\.version=[0-9]+\.[0-9]+\.[0-9]+`).Match(miseRaw) {
		t.Fatalf("mise.toml must not hardcode a duplicate main.version")
	}

	tmp := t.TempDir()
	badJSON := filepath.Join(tmp, "bad.json")
	if err := os.WriteFile(badJSON, []byte(`{"version":"not-semver"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadServerVersion(badJSON); err == nil {
		t.Fatal("expected invalid semver error from ReadServerVersion")
	}
	if _, err := ReadServerVersion(filepath.Join(tmp, "missing.json")); err == nil {
		t.Fatal("expected missing file error from ReadServerVersion")
	}
}

func TestPublicationsAndSchemaValidation(t *testing.T) {
	t.Parallel()
	root := repoRoot(t)
	staticDir := filepath.Join(root, "static")
	assets, err := LoadApplicationAssets(staticDir)
	if err != nil {
		t.Fatalf("LoadApplicationAssets: %v", err)
	}
	if _, exposed := assets.Hashes["/static/dist/styles.css"]; exposed {
		t.Fatalf("LoadApplicationAssets exposed /static/dist/styles.css in Hashes")
	}
	if _, exposed := assets.Files["/static/dist/styles.css"]; exposed {
		t.Fatalf("LoadApplicationAssets exposed /static/dist/styles.css in Files")
	}
	col, err := LoadArticles(filepath.Join(root, "content/articles"), staticDir, assets.ImageSizes, assets.Files)
	if err != nil {
		t.Fatalf("LoadArticles: %v", err)
	}
	editions, err := LoadNews(filepath.Join(root, "content/news"))
	if err != nil {
		t.Fatalf("LoadNews: %v", err)
	}
	publicArticles := VisibleArticles(col.All, false)
	if len(publicArticles) == 0 || len(editions) == 0 {
		t.Fatalf("expected non-empty content: articles=%d news=%d", len(publicArticles), len(editions))
	}

	summaries := ArticleSummaries(publicArticles)
	profileJSON, err := RenderProfileJSON(summaries)
	if err != nil {
		t.Fatalf("RenderProfileJSON: %v", err)
	}
	profileSchemaJSON, err := RenderProfileSchema()
	if err != nil {
		t.Fatalf("RenderProfileSchema: %v", err)
	}
	validateAgainstSchema(t, profileJSON, profileSchemaJSON)

	newsJSON, err := RenderNewsArchiveJSON(NewsArchiveSnapshot(editions))
	if err != nil {
		t.Fatalf("RenderNewsArchiveJSON: %v", err)
	}
	newsSchemaJSON, err := RenderNewsSchema()
	if err != nil {
		t.Fatalf("RenderNewsSchema: %v", err)
	}
	validateAgainstSchema(t, newsJSON, newsSchemaJSON)

	skillBody, skillIndex, err := PublicSkill()
	if err != nil {
		t.Fatalf("PublicSkill: %v", err)
	}
	sum := sha256.Sum256(skillBody)
	wantDigest := "sha256:" + hex.EncodeToString(sum[:])
	if !strings.Contains(string(skillIndex), wantDigest) {
		t.Fatalf("skill index missing exact digest %s: %s", wantDigest, string(skillIndex))
	}

	nowMod := time.Date(2026, 12, 22, 0, 0, 0, 0, time.UTC)
	if sm := RenderSitemap(publicArticles, &nowMod); !strings.Contains(sm, "/articles/") || !strings.Contains(sm, "/news/") {
		t.Fatal("sitemap missing core archive paths")
	}
	if af := RenderAtomFeed(publicArticles); !strings.Contains(af, "xmlns:media=") || !strings.Contains(af, "<entry>") {
		t.Fatal("articles Atom feed missing expected elements")
	}
	if nf := RenderNewsFeed(editions); strings.Contains(nf, "xmlns:media=") || !strings.Contains(nf, "<entry>") {
		t.Fatal("news Atom feed should omit xmlns:media and contain entries")
	}
	if vcf, err := RenderContactCard(staticDir); err != nil || !strings.HasPrefix(string(vcf), "BEGIN:VCARD\r\n") {
		t.Fatalf("RenderContactCard failed: err=%v prefix=%q", err, string(vcf[:min(20, len(vcf))]))
	}
	if cat, err := RenderAPICatalog(); err != nil || !strings.Contains(string(cat), "linkset") {
		t.Fatalf("RenderAPICatalog failed: err=%v", err)
	}
}

func validateAgainstSchema(t *testing.T, payload, rawSchema []byte) {
	t.Helper()
	var s jsonschema.Schema
	if err := json.Unmarshal(rawSchema, &s); err != nil {
		t.Fatalf("unmarshal schema: %v", err)
	}
	resolved, err := s.Resolve(nil)
	if err != nil {
		t.Fatalf("resolve schema: %v", err)
	}
	var instance any
	if err := json.Unmarshal(payload, &instance); err != nil {
		t.Fatalf("unmarshal payload: %v", err)
	}
	if err := resolved.Validate(instance); err != nil {
		t.Fatalf("payload failed schema validation: %v", err)
	}
}

func TestPrefersMarkdown(t *testing.T) {
	t.Parallel()
	cases := []struct {
		accept string
		want   bool
	}{
		{"", false},
		{"text/html", false},
		{"text/markdown", true},
		{"text/html;q=0.9, text/markdown;q=1.0", true},
		{"text/html;q=0.9, text/markdown;q=0.9", false},
		{"text/markdown;q=0", false},
		{"*/*, text/markdown;q=0.1, text/html;q=0.5", false},
	}
	for _, tc := range cases {
		if got := PrefersMarkdown(tc.accept); got != tc.want {
			t.Errorf("PrefersMarkdown(%q) = %v, want %v", tc.accept, got, tc.want)
		}
	}
}

func TestCSSParityChromaAndBrandColors(t *testing.T) {
	t.Parallel()
	cssBytes, err := os.ReadFile(filepath.Join(repoRoot(t), "assets/css/input.css"))
	if err != nil {
		t.Fatalf("read assets/css/input.css: %v", err)
	}
	cssText := string(cssBytes)

	classPat := regexp.MustCompile(`\.chroma\s+\.([a-z0-9]+)\b`)
	inCSS := map[string]struct{}{}
	for _, m := range classPat.FindAllStringSubmatch(cssText, -1) {
		if m[1] == "line" {
			continue
		}
		inCSS[m[1]] = struct{}{}
	}
	for cls := range styledClasses {
		if _, ok := inCSS[cls]; !ok {
			t.Errorf("styledClasses entry %q missing from assets/css/input.css", cls)
		}
	}
	for cls := range inCSS {
		if _, ok := styledClasses[cls]; !ok {
			t.Errorf("assets/css/input.css .chroma .%s missing from styledClasses", cls)
		}
	}

	companyPat := regexp.MustCompile(`\[data-company='([^']+)'\]\s*\{\s*border-left-color:\s*(#[0-9a-fA-F]{6});`)
	companyColors := map[string]string{}
	for _, m := range companyPat.FindAllStringSubmatch(cssText, -1) {
		companyColors[m[1]] = strings.ToLower(m[2])
	}
	for _, exp := range Experiences {
		got, ok := companyColors[exp.Company]
		if !ok {
			t.Errorf("company %q missing [data-company] rule in assets/css/input.css", exp.Company)
			continue
		}
		if !strings.EqualFold(got, exp.BrandColor) {
			t.Errorf("company %q brand color in CSS = %s, want %s", exp.Company, got, strings.ToLower(exp.BrandColor))
		}
	}
}
