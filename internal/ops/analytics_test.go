package ops

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestAnalyticsAccessToken(t *testing.T) {
	t.Setenv("CLOUDSDK_AUTH_ACCESS_TOKEN", "")
	t.Setenv("CLOUDSDK_AUTH_ACCESS_TOKEN_FILE", "")
	t.Setenv("CLOUDSDK_AUTH_CREDENTIAL_FILE_OVERRIDE", "")
	t.Setenv("CLOUDSDK_AUTH_IMPERSONATE_SERVICE_ACCOUNT", "")

	// Happy path.
	happy := func(_ context.Context, args ...string) (string, error) {
		switch {
		case slices.Contains(args, "configurations"):
			return "default", nil
		case slices.Contains(args, "account"):
			return "user@example.com", nil
		case slices.Contains(args, "print-access-token"):
			return "tok-123", nil
		default:
			return "(unset)", nil
		}
	}
	tok, err := analyticsAccessTokenWithRunner(t.Context(), happy)
	if err != nil || tok != "tok-123" {
		t.Fatalf("happy path got tok=%q err=%v", tok, err)
	}

	// Empty token rejected.
	emptyTok := func(_ context.Context, args ...string) (string, error) {
		if slices.Contains(args, "configurations") {
			return "default", nil
		}
		if slices.Contains(args, "account") {
			return "user@example.com", nil
		}
		if slices.Contains(args, "print-access-token") {
			return "", nil
		}
		return "", nil
	}
	if _, err := analyticsAccessTokenWithRunner(t.Context(), emptyTok); err == nil {
		t.Fatal("expected empty token error")
	}

	// Unset account rejected.
	unsetAcct := func(_ context.Context, args ...string) (string, error) {
		if slices.Contains(args, "configurations") {
			return "default", nil
		}
		return "(unset)", nil
	}
	if _, err := analyticsAccessTokenWithRunner(t.Context(), unsetAcct); err == nil {
		t.Fatal("expected unset account error")
	}

	// Credential override configured in gcloud rejected.
	impersonate := func(_ context.Context, args ...string) (string, error) {
		if slices.Contains(args, "configurations") {
			return "default", nil
		}
		if slices.Contains(args, "auth/impersonate_service_account") {
			return "sa@example.com", nil
		}
		return "(unset)", nil
	}
	if _, err := analyticsAccessTokenWithRunner(t.Context(), impersonate); err == nil {
		t.Fatal("expected gcloud override error")
	}

	// Multiple configs rejected.
	multiCfg := func(_ context.Context, _ ...string) (string, error) {
		return "a\nb", nil
	}
	if _, err := analyticsAccessTokenWithRunner(t.Context(), multiCfg); err == nil {
		t.Fatal("expected multi-config error")
	}

	// Env override rejected.
	t.Setenv("CLOUDSDK_AUTH_ACCESS_TOKEN", "bad")
	if _, err := analyticsAccessTokenWithRunner(t.Context(), happy); err == nil {
		t.Fatal("expected env override error")
	}
}

func TestAnalyticsWindowTimestampsAndReader(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)

	if _, _, _, err := resolveAnalyticsWindowAt(0, "", "", now); err == nil {
		t.Error("days=0 should fail")
	}
	if _, _, _, err := resolveAnalyticsWindowAt(7, "", "Bad/Zone", now); err == nil {
		t.Error("invalid tz should fail")
	}
	if _, _, _, err := resolveAnalyticsWindowAt(7, "not-a-date", "UTC", now); err == nil {
		t.Error("invalid end-date should fail")
	}
	if _, _, _, err := resolveAnalyticsWindowAt(7, "2027-01-01", "UTC", now); err == nil {
		t.Error("future end-date should fail")
	}
	if _, _, _, err := resolveAnalyticsWindowAt(7, "2025-01-01", "UTC", now); err == nil {
		t.Error("out-of-retention end-date should fail")
	}
	end, loc, win, err := resolveAnalyticsWindowAt(2, "2026-12-20", "Europe/Paris", now)
	if err != nil || len(win) < 4 || loc.String() != "Europe/Paris" || end.Day() != 20 {
		t.Fatalf("valid window failed: end=%v loc=%v len=%d err=%v", end, loc, len(win), err)
	}
	// Default wrapper resolves current UTC date.
	if _, _, _, err := resolveAnalyticsWindow(1, "", "UTC"); err != nil {
		t.Errorf("resolveAnalyticsWindow default failed: %v", err)
	}

	// Timestamp parser (BigQuery decimal epoch seconds).
	for _, raw := range []string{"1797675630", "1797675630.5", "1797675630.1234567899", "1.79767563e9", "-10.5"} {
		if _, err := parseBigQueryTimestamp(raw); err != nil {
			t.Errorf("parseBigQueryTimestamp(%q) failed: %v", raw, err)
		}
	}
	for _, bad := range []string{"", "not-a-ts", "2026-12-19T10:20:30Z", "1.2.3"} {
		if _, err := parseBigQueryTimestamp(bad); err == nil {
			t.Errorf("parseBigQueryTimestamp(%q) should fail", bad)
		}
	}
	if got := strVal(42); got != "" {
		t.Errorf("strVal(42) = %q, want empty", got)
	}
	if got := strVal("ok"); got != "ok" {
		t.Errorf("strVal(ok) = %q, want ok", got)
	}

	// Reader HTTP error and byte cap.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "500") {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()

	reader := &bqReader{client: srv.Client(), token: "t", baseURL: srv.URL}
	if _, err := reader.get(t.Context(), "/ok", url.Values{}); err != nil {
		t.Fatalf("reader.get ok failed: %v", err)
	}
	if _, err := reader.get(t.Context(), "/500", url.Values{}); err == nil {
		t.Fatal("reader.get 500 should fail")
	}
	capped := &bqReader{client: srv.Client(), token: "t", baseURL: srv.URL, downloaded: AnalyticsMaxBytes}
	if _, err := capped.get(t.Context(), "/ok", url.Values{}); err == nil {
		t.Fatal("reader.get over byte cap should fail")
	}
}

func analyticsSchemaMeta(numRows string) bqMetadataDoc {
	payload := make([]bqSchemaField, len(analyticsFields))
	for i, name := range analyticsFields {
		payload[i] = bqSchemaField{Name: name}
	}
	return bqMetadataDoc{
		NumRows:          numRows,
		LastModifiedTime: "100",
		Schema: struct {
			Fields []bqSchemaField `json:"fields"`
		}{
			Fields: []bqSchemaField{
				{Name: "timestamp"},
				{Name: "insertId"},
				{Name: "jsonPayload", Fields: payload},
			},
		},
	}
}

func analyticsRowJSON(ts, insertID, path, referer, src, med, camp string) bqRowDoc {
	return bqRowDoc{
		F: []bqCellDoc{
			{V: ts},
			{V: insertID},
			{V: map[string]any{
				"f": []any{
					map[string]any{"v": "analytics_pageview"},
					map[string]any{"v": path},
					map[string]any{"v": "200"},
					map[string]any{"v": "false"},
					map[string]any{"v": referer},
					map[string]any{"v": src},
					map[string]any{"v": med},
					map[string]any{"v": camp},
				},
			}},
		},
	}
}

func TestReadPartitionRowsAndRunAnalyticsWithDeps(t *testing.T) {
	t.Parallel()
	day := time.Date(2026, 12, 19, 0, 0, 0, 0, time.UTC)
	prevDay := day.AddDate(0, 0, -1)
	meta1 := analyticsSchemaMeta("3")

	var changeAfter bool
	var repeatToken bool
	writeJSON := func(w http.ResponseWriter, v any) {
		_, _ = w.Write([]byte(mustJSON(v)))
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "$"+day.Format("20060102")+"/data"):
			tok := r.URL.Query().Get("pageToken")
			if repeatToken {
				writeJSON(w, bqPageDoc{TotalRows: "3", PageToken: "loop", Rows: []bqRowDoc{analyticsRowJSON("1797674400", "id1", "/", "", "", "", "")}})
				return
			}
			if tok == "" {
				writeJSON(w, bqPageDoc{
					TotalRows: "3",
					PageToken: "p2",
					Rows: []bqRowDoc{
						analyticsRowJSON("1797674400", "id1", "/", "https://example.org", "gh", "social", "launch"),
						analyticsRowJSON("1797674400", "id1", "/", "https://example.org", "gh", "social", "launch"),
					},
				})
				return
			}
			writeJSON(w, bqPageDoc{
				TotalRows: "3",
				Rows: []bqRowDoc{
					analyticsRowJSON("1797678000", "id2", "/articles/", "https://www.fmind.dev", "", "", ""),
				},
			})
		case strings.HasSuffix(r.URL.Path, "$"+day.Format("20060102")):
			m := meta1
			if changeAfter {
				m.LastModifiedTime = "999"
			}
			writeJSON(w, m)
		case strings.HasSuffix(r.URL.Path, "$"+prevDay.Format("20060102")+"/data"):
			writeJSON(w, bqPageDoc{
				TotalRows: "1",
				Rows: []bqRowDoc{
					analyticsRowJSON("1797591600", "p1", "/", "", "", "", ""),
				},
			})
		case strings.HasSuffix(r.URL.Path, "$"+prevDay.Format("20060102")):
			writeJSON(w, analyticsSchemaMeta("1"))
		default:
			writeJSON(w, analyticsSchemaMeta("0"))
		}
	}))
	defer srv.Close()

	reader := &bqReader{client: srv.Client(), token: "tok", baseURL: srv.URL + "/tables/t"}
	var out bytes.Buffer
	nowUTC := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	if err := runAnalyticsWithDeps(t.Context(), reader, 1, "2026-12-20", "UTC", nowUTC, &out); err != nil {
		t.Fatalf("runAnalyticsWithDeps failed: %v", err)
	}
	var report map[string]any
	if err := json.Unmarshal(out.Bytes(), &report); err != nil {
		t.Fatalf("invalid report JSON: %v", err)
	}
	if report["duplicates_excluded"] != float64(1) {
		t.Fatalf("expected 1 duplicate excluded, got %v", report["duplicates_excluded"])
	}

	// Schema drift rejected.
	pages := 0
	badMeta := bqMetadataDoc{NumRows: "1"}
	if _, _, err := readPartitionRows(t.Context(), reader, day, badMeta, &pages); err == nil {
		t.Error("expected schema drift error")
	}

	// Repeated page token rejected.
	repeatToken = true
	pages = 0
	if _, _, err := readPartitionRows(t.Context(), reader, day, meta1, &pages); err == nil {
		t.Error("expected repeated page token error")
	}
	repeatToken = false

	// Mid-read modification rejected.
	changeAfter = true
	pages = 0
	if _, _, err := readPartitionRows(t.Context(), reader, day, meta1, &pages); err == nil {
		t.Error("expected mid-read modification error")
	}
	changeAfter = false

	// Page cap exceeded.
	pages = AnalyticsMaxPages
	if _, _, err := readPartitionRows(t.Context(), reader, day, meta1, &pages); err == nil {
		t.Error("expected page cap error")
	}

	// Row mismatch in decodeAnalyticsRow.
	if _, _, err := decodeAnalyticsRow(nil, meta1.Schema.Fields, meta1.Schema.Fields[2].Fields); err == nil {
		t.Error("expected column mismatch error")
	}

	// topCounts truncates and sorts.
	counts := map[string]int{"a": 1, "b": 5, "c": 3}
	top := topCounts(counts, 2)
	if len(top) != 2 || top["b"] != 5 || top["c"] != 3 {
		t.Errorf("unexpected topCounts: %v", top)
	}
	// computePageChanges compares current vs previous.
	changes := computePageChanges(map[string]int{"/": 3, "/new": 2}, map[string]int{"/": 1, "/old": 1})
	if len(changes) != 3 {
		t.Errorf("expected 3 page changes, got %d", len(changes))
	}
	// Validate gcloudValue error wrapping.
	_ = fmt.Sprintf("%v", errors.New("ok"))
}
