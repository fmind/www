package ops

import (
	"context"
	"encoding/json/v2"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/fmind/www/internal/site"
)

func TestOpsEdgeCasesForCriticalContracts(t *testing.T) {
	t.Parallel()

	// assertSmokeHTTPContracts happy failure checks against minimal fake servers.
	badHome := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/":
			_, _ = w.Write([]byte(`<title>Médéric Hurier (Fmind)</title>`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer badHome.Close()
	if err := assertSmokeHTTPContracts(t.Context(), badHome.URL); err == nil {
		t.Error("expected missing stylesheet error")
	}

	badStatus := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer badStatus.Close()
	if err := assertSmokeHTTPContracts(t.Context(), badStatus.URL); err == nil {
		t.Error("expected non-200 homepage error")
	}

	// parseWriterItem / parseUnverifiedEntry / orderedNewsItems rejection branches.
	allowed := map[string]struct{}{"https://new.example/post": {}}
	expected := map[string]struct{}{"https://new.example/post": {}, "https://old.example/post": {}}
	pub := map[string]site.NewsItem{"https://old.example/post": {Title: "Old", URL: "https://old.example/post", Description: "Existing."}}

	if _, err := parseWriterItem("not-a-map", pub, expected, map[string]struct{}{}); err == nil {
		t.Error("non-map item should fail")
	}
	if _, err := parseWriterItem(map[string]any{"url": "https://new.example/post"}, pub, expected, map[string]struct{}{}); err == nil {
		t.Error("missing title/description should fail")
	}
	if _, err := parseWriterItem(map[string]any{"url": "https://evil.example/post", "title": "T", "description": "D"}, pub, expected, map[string]struct{}{}); err == nil {
		t.Error("invented URL should fail")
	}
	if _, err := parseWriterItem(map[string]any{"url": "https://new.example/post", "title": "Bad [Title]", "description": "D"}, pub, expected, map[string]struct{}{}); err == nil {
		t.Error("bracketed title should fail")
	}
	if _, err := parseWriterItem(map[string]any{"url": "https://new.example/post", "title": "Bad\nTitle", "description": "D"}, pub, expected, map[string]struct{}{}); err == nil {
		t.Error("control char in title should fail")
	}
	// Published item stays verbatim even if writer modifies title/description.
	gotOld, err := parseWriterItem(map[string]any{"url": "https://old.example/post", "title": "Altered", "description": "Altered"}, pub, expected, map[string]struct{}{})
	if err != nil || gotOld.Title != "Old" {
		t.Fatalf("published item must remain verbatim, got %+v err=%v", gotOld, err)
	}

	if _, err := parseUnverifiedEntry("bad", allowed, map[string]struct{}{}); err == nil {
		t.Error("non-map unverified entry should fail")
	}
	if _, err := parseUnverifiedEntry(map[string]any{"url": "https://old.example/post", "reason": "thin"}, allowed, map[string]struct{}{}); err == nil {
		t.Error("published item cannot be held back as unverified")
	}
	if _, err := parseUnverifiedEntry(map[string]any{"url": "https://new.example/post", "reason": "see https://evil.example"}, allowed, map[string]struct{}{}); err == nil {
		t.Error("URL in unverified reason should fail")
	}
	if _, err := parseUnverifiedEntry(map[string]any{"url": "https://new.example/post", "reason": "bad\nreason"}, allowed, map[string]struct{}{}); err == nil {
		t.Error("control char in reason should fail")
	}
	if pair, err := parseUnverifiedEntry(map[string]any{"url": "https://new.example/post", "reason": "paywalled source"}, allowed, map[string]struct{}{}); err != nil || pair[0] != "https://new.example/post" {
		t.Fatalf("valid unverified entry failed: %v %v", pair, err)
	}
	if _, _, err := orderedNewsItems(map[string]any{"items": []any{}, "unverified": "not-a-list"}, nil, []string{"https://new.example/post"}); err == nil {
		t.Error("non-list unverified should fail")
	}
	if _, _, err := orderedNewsItems(map[string]any{"items": []any{}, "unverified": []any{}}, nil, []string{"https://new.example/post"}); err == nil {
		t.Error("missing listed URL should fail")
	}

	// tallyViews with campaigns, referrers, and same-site filtering.
	events := []AnalyticsEvent{
		{Timestamp: time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC), Path: "/", Status: 200, HasBot: true, Bot: false, Referer: "example.org", UTMSource: "hn", UTMMedium: "web", UTMCampaign: "dec"},
		{Timestamp: time.Date(2026, 12, 19, 10, 1, 0, 0, time.UTC), Path: "/articles/", Status: 200, HasBot: true, Bot: false, Referer: "www.fmind.dev"},
		{Timestamp: time.Date(2026, 12, 19, 10, 2, 0, 0, time.UTC), Path: "/404", Status: 404, HasBot: true, Bot: false, Referer: "other.example"},
	}
	summary := SummarizeAnalytics(events, time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC), 1, time.UTC, 0)
	cur, _ := summary["current"].(map[string]any)
	if cur["tagged_views"] != 1 {
		t.Errorf("expected 1 tagged view, got %v", cur["tagged_views"])
	}

	// VerifyService / VerifyCandidate failure modes.
	target := DeploymentTarget{Region: "europe-west1", ProjectID: "www-fmind-dev", Repository: "app", ServiceName: "www"}
	img := target.ImageRepository() + "@sha256:" + strings.Repeat("a", 64)
	commit := strings.Repeat("b", 40)
	doc := sampleServiceDoc(img, commit, "www-00001-abc", "cand", true)
	if _, err := VerifyService(doc, img, strings.Repeat("c", 40)); err == nil {
		t.Error("wrong commit must fail VerifyService")
	}
	if _, err := VerifyService(doc, "other@sha256:"+strings.Repeat("a", 64), commit); err == nil {
		t.Error("wrong image must fail VerifyService")
	}
	candDoc := sampleServiceDoc(img, commit, "www-00001-abc", "cand", false)
	if _, _, err := VerifyCandidate(candDoc, img, commit, "wrong-tag", "www"); err == nil {
		t.Error("wrong tag must fail VerifyCandidate")
	}
	// deployWithDeps gate failure, candidate deploy failure, promotion failure, and describe error.
	if err := deployWithDeps(t.Context(), img, commit, target, func(context.Context, []string) int { return 2 }, nil, nil, nil); err == nil {
		t.Error("gate failure should return error")
	}
	calls := 0
	if err := deployWithDeps(t.Context(), img, commit, target, func(_ context.Context, _ []string) int {
		calls++
		if calls == 3 { // candidate deploy after 2 gates
			return 1
		}
		return 0
	}, nil, nil, nil); err == nil {
		t.Error("candidate deploy failure should return error")
	}
	descErr := func(context.Context, DeploymentTarget) (map[string]any, error) {
		return nil, errors.New("describe boom")
	}
	if err := verifyDeploymentWithDeps(t.Context(), func(k string) string {
		m := map[string]string{
			"REGION": "europe-west1", "PROJECT_ID": "www-fmind-dev", "REPOSITORY": "app",
			"SERVICE_NAME": "www", "IMAGE_REF": img, "GITHUB_SHA": commit,
		}
		return m[k]
	}, descErr, nil); err == nil {
		t.Error("verifyDeploymentWithDeps should surface describe error")
	}

	// VerifyService / VerifyCandidate failure modes (Ready, generation, minScale, cpu-throttling).
	notReady := sampleServiceDoc(img, commit, "www-00001-abc", "cand", true)
	if st, ok := notReady["status"].(map[string]any); ok {
		st["conditions"] = []any{map[string]any{"type": "Ready", "status": "False"}}
	}
	if _, err := VerifyService(notReady, img, commit); err == nil {
		t.Error("Ready=False must fail VerifyService")
	}
	badGen := sampleServiceDoc(img, commit, "www-00001-abc", "cand", true)
	if st, ok := badGen["status"].(map[string]any); ok {
		st["observedGeneration"] = float64(1)
	}
	if _, err := VerifyService(badGen, img, commit); err == nil {
		t.Error("generation mismatch must fail VerifyService")
	}
	badMinScale := sampleServiceDoc(img, commit, "www-00001-abc", "cand", true)
	if md, ok := badMinScale["metadata"].(map[string]any); ok {
		if ann, ok := md["annotations"].(map[string]any); ok {
			ann["run.googleapis.com/minScale"] = "1"
		}
	}
	if _, err := VerifyService(badMinScale, img, commit); err == nil {
		t.Error("minScale!=0 must fail VerifyService")
	}
	noThrottle := sampleServiceDoc(img, commit, "www-00001-abc", "cand", true)
	if sp, ok := noThrottle["spec"].(map[string]any); ok {
		if tpl, ok := sp["template"].(map[string]any); ok {
			if md, ok := tpl["metadata"].(map[string]any); ok {
				if ann, ok := md["annotations"].(map[string]any); ok {
					ann["run.googleapis.com/cpu-throttling"] = "false"
				}
			}
		}
	}
	if _, err := VerifyService(noThrottle, img, commit); err == nil {
		t.Error("cpu-throttling=false must fail VerifyService")
	}
	// deployWithDeps promotion failure + tag cleanup, and replaced-revision check.
	var promoCleaned bool
	promoRev, promoTag := "", ""
	promoCalls := 0
	if err := deployWithDeps(t.Context(), img, commit, target, func(_ context.Context, args []string) int {
		for _, a := range args {
			if after, ok := strings.CutPrefix(a, "--revision-suffix="); ok {
				promoTag = after
				promoRev = target.ServiceName + "-" + promoTag
			}
		}
		if len(args) > 0 && args[0] == "gcloud" && strings.Contains(strings.Join(args, " "), "update-traffic") {
			if strings.Contains(strings.Join(args, " "), "--to-revisions=") {
				return 1
			}
			for _, a := range args {
				if strings.HasPrefix(a, "--remove-tags=") {
					promoCleaned = true
				}
			}
			return 0
		}
		return 0
	}, func(context.Context, DeploymentTarget) (map[string]any, error) {
		promoCalls++
		return sampleServiceDoc(img, commit, promoRev, promoTag, promoCalls > 1), nil
	}, func(context.Context, string, time.Duration) error { return nil }, func(context.Context) error { return nil }); err == nil || !promoCleaned {
		t.Errorf("expected promotion failure with tag cleanup, err=%v cleaned=%v", err, promoCleaned)
	}
	repCalls := 0
	if err := deployWithDeps(t.Context(), img, commit, target, func(_ context.Context, args []string) int {
		for _, a := range args {
			if after, ok := strings.CutPrefix(a, "--revision-suffix="); ok {
				promoTag = after
				promoRev = target.ServiceName + "-" + promoTag
			}
		}
		return 0
	}, func(context.Context, DeploymentTarget) (map[string]any, error) {
		repCalls++
		rev := promoRev
		if repCalls > 1 {
			rev = "www-other-rev"
		}
		return sampleServiceDoc(img, commit, rev, promoTag, repCalls > 1), nil
	}, func(context.Context, string, time.Duration) error { return nil }, func(context.Context) error { return nil }); err == nil || !strings.Contains(err.Error(), "replaced") {
		t.Errorf("expected replaced revision error, got %v", err)
	}
	// Probe invalid JSON and wrong field failures.
	badJSONSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/health" {
			_, _ = w.Write([]byte(`{"status":"bad"}`))
			return
		}
		_, _ = w.Write([]byte(`not-json`))
	}))
	defer badJSONSrv.Close()
	if err := Probe(t.Context(), badJSONSrv.URL, 2*time.Second); err == nil {
		t.Error("Probe should fail on bad health status")
	}
	if err := ProbeMCP(t.Context(), badJSONSrv.URL, 2*time.Second); err == nil {
		t.Error("ProbeMCP should fail on invalid JSON")
	}

	// assertSmokeHTTPContracts full happy path + specific failure modes.
	smokeMode := "ok"
	smokeSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/":
			_, _ = w.Write([]byte(`<title>Médéric Hurier (Fmind)</title><link rel="stylesheet" href="/styles.css?v=abc">`))
		case "/styles.css":
			if smokeMode == "bad-css" {
				w.Header().Set("Content-Type", "text/plain")
				_, _ = w.Write([]byte("nope"))
				return
			}
			w.Header().Set("Content-Type", "text/css; charset=utf-8")
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
			_, _ = w.Write([]byte("/*! tailwindcss v4 */body{}"))
		case "/logo.png", "/banner.png":
			if smokeMode == "compressed-png" {
				w.Header().Set("Content-Encoding", "gzip")
			}
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write([]byte("\x89PNG\r\n\x1a\n"))
		case "/health":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"status":"ok"}`))
		case "/.well-known/mcp/server-card.json":
			w.Header().Set("Content-Type", "application/mcp-server-card+json")
			_, _ = w.Write([]byte(`{"name":"www","serverInfo":{"name":"www"}}`))
		case "/api/profile":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"alternate_name":"Fmind"}`))
		case "/api/news":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"editions":[]}`))
		case "/mcp":
			if r.Method != http.MethodPost {
				if smokeMode == "bad-mcp-method" {
					w.WriteHeader(http.StatusOK)
					return
				}
				w.Header().Set("Allow", "POST")
				w.WriteHeader(http.StatusMethodNotAllowed)
				return
			}
			var reqDoc map[string]any
			_ = json.UnmarshalRead(r.Body, &reqDoc)
			if reqDoc["method"] == "tools/call" {
				if smokeMode == "bad-search" {
					w.Header().Set("Content-Type", "application/json")
					_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":2,"result":{"isError":true}}`))
					return
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":2,"result":{"structuredContent":{"articles":[{"slug":"kubeflow"}]}}}`))
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":{"serverInfo":{"name":"www"}}}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer smokeSrv.Close()
	if err := assertSmokeHTTPContracts(t.Context(), smokeSrv.URL); err != nil {
		t.Errorf("assertSmokeHTTPContracts happy path failed: %v", err)
	}
	for _, mode := range []string{"bad-css", "compressed-png", "bad-mcp-method", "bad-search"} {
		smokeMode = mode
		if err := assertSmokeHTTPContracts(t.Context(), smokeSrv.URL); err == nil {
			t.Errorf("assertSmokeHTTPContracts(%s) expected failure", mode)
		}
	}

	// commitAndPushNewsEditionWithGit rejects multi-file diff-tree.
	if _, err := commitAndPushNewsEditionWithGit(t.Context(), t.TempDir(), strings.Repeat("a", 40), "content/news/2026-12-22.md", "msg", "body", func(_ context.Context, _ []byte, _ []string, args ...string) ([]byte, error) {
		if args[0] == "diff-tree" {
			return []byte("content/news/2026-12-22.md\nREADME.md\n"), nil
		}
		return []byte(strings.Repeat("b", 40) + "\n"), nil
	}); err == nil || !strings.Contains(err.Error(), "refusing to push") {
		t.Errorf("expected multi-file diff-tree rejection, got %v", err)
	}

	// tallyViews with multiple campaigns and unknown-bot event.
	campEvents := []AnalyticsEvent{
		{Timestamp: time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC), Path: "/", Status: 200, HasBot: true, Bot: false, Referer: "example.org", UTMSource: "hn", UTMMedium: "web", UTMCampaign: "c1"},
		{Timestamp: time.Date(2026, 12, 19, 10, 1, 0, 0, time.UTC), Path: "/", Status: 200, HasBot: true, Bot: false, Referer: "other.example", UTMSource: "x", UTMMedium: "social", UTMCampaign: "c2"},
		{Timestamp: time.Date(2026, 12, 19, 10, 2, 0, 0, time.UTC), Path: "/", Status: 200, HasBot: false},
		{Timestamp: time.Date(2026, 12, 19, 10, 3, 0, 0, time.UTC), Path: "/articles/", Status: 200, HasBot: true, Bot: true},
	}
	campSummary := SummarizeAnalytics(campEvents, time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC), 1, time.UTC, 0)
	if cc, _ := campSummary["current"].(map[string]any); cc["tagged_views"] != 2 || cc["unknown_bot_events"] != 1 || cc["bot_events"] != 1 {
		t.Errorf("unexpected campaign/bot breakdown: %+v", cc)
	}

	// runAnalyticsWithDeps exceeding AnalyticsMaxRows.
	bigRowsSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(mustJSON(analyticsSchemaMeta("5000000"))))
	}))
	defer bigRowsSrv.Close()
	bigReader := &bqReader{client: bigRowsSrv.Client(), token: "tok", baseURL: bigRowsSrv.URL + "/tables/t"}
	if err := runAnalyticsWithDeps(t.Context(), bigReader, 1, "2026-12-20", "UTC", time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC), &strings.Builder{}); err == nil || !strings.Contains(err.Error(), "row cap") {
		t.Errorf("expected row cap error, got %v", err)
	}

	// ParseLoadedReference & ParseConfiguredUser error branches.
	if _, err := ParseLoadedReference("no image line"); err == nil {
		t.Error("missing loaded image line should fail")
	}
	if _, err := ParseLoadedReference("Loaded image: a\nLoaded image: b\n"); err == nil {
		t.Error("multiple loaded images should fail")
	}
	if err := ParseConfiguredUser(`""`); err == nil {
		t.Error("empty user should fail")
	}
	if err := ParseConfiguredUser(`"root"`); err == nil {
		t.Error("root user should fail")
	}
	if _, err := ParsePublishedPort("not-a-port"); err == nil {
		t.Error("malformed port should fail")
	}
	// Additional exported wrapper early-validation guards.
	if _, err := PrepareNews(t.Context(), nil, t.TempDir()); err != nil {
		t.Errorf("PrepareNews empty list failed: %v", err)
	}
	if _, err := DraftNews(t.Context(), nil, "", "invalid-date"); err == nil || !strings.Contains(err.Error(), "invalid date") {
		t.Errorf("DraftNews bad date got %v, want invalid date", err)
	}
	if _, err := PublishNews(t.Context(), "bad-id"); err == nil || !strings.Contains(err.Error(), "12-char draft ID") {
		t.Errorf("PublishNews bad id got %v, want 12-char draft ID", err)
	}
	if err := VerifyDeployment(t.Context(), func(string) string { return "" }); err == nil || !strings.Contains(err.Error(), "REGION") {
		t.Errorf("VerifyDeployment empty env got %v, want REGION error", err)
	}
	if err := CheckMainHead(t.Context(), func(string) string { return "" }); err == nil || !strings.Contains(err.Error(), "40-character") {
		t.Errorf("CheckMainHead empty env got %v, want commit SHA error", err)
	}
	if err := RunLighthouse(t.Context(), "ftp://bad", false); err == nil || !strings.Contains(err.Error(), "invalid base URL") {
		t.Errorf("RunLighthouse bad URL got %v, want invalid base URL", err)
	}
	if _, _, _, err := resolveAnalyticsWindowAt(0, "", "UTC", time.Now().UTC()); err == nil || !strings.Contains(err.Error(), "days must be between 1 and 89") {
		t.Errorf("resolveAnalyticsWindowAt days=0 got %v, want range error", err)
	}
	if err := SmokeImage(t.Context(), t.TempDir()+"/missing.tar"); err == nil || !strings.Contains(err.Error(), "is missing") {
		t.Errorf("SmokeImage missing archive got %v, want missing error", err)
	}
}
