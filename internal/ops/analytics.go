package ops

import (
	"cmp"
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/fmind/www/internal/site"
)

const (
	// AnalyticsProject is the GCP project holding the BigQuery analytics export.
	AnalyticsProject = "www-fmind-dev"
	// AnalyticsTable is the fully qualified BigQuery table name.
	AnalyticsTable = AnalyticsProject + ".website_analytics.run_googleapis_com_stderr"
	// AnalyticsMaxDays caps each reporting window to stay inside 180 UTC partitions.
	AnalyticsMaxDays = 89
	// AnalyticsMaxRows bounds total rows read in one report run.
	AnalyticsMaxRows = 4_000_000
	// AnalyticsMaxBytes bounds total response bytes read in one report run.
	AnalyticsMaxBytes = int64(3) << 30
	// AnalyticsMaxPages bounds REST pagination calls.
	AnalyticsMaxPages = 1_000
	burstPerMinute    = 20
	burstPerHour      = 60
)

var (
	analyticsEndpoint = "https://bigquery.googleapis.com/bigquery/v2/projects/" + AnalyticsProject + "/datasets/website_analytics/tables/run_googleapis_com_stderr"
	analyticsFields   = []string{"msg", "path", "status", "bot", "referer", "utm_source", "utm_medium", "utm_campaign"}
	analyticsSelect   = "timestamp,insertId,jsonPayload." + strings.Join(analyticsFields, ",jsonPayload.")
)

// AnalyticsEvent stores allowlisted dimensions for one pageview row.
type AnalyticsEvent struct {
	Timestamp   time.Time
	Path        string
	Status      int
	HasBot      bool
	Bot         bool
	Referer     string
	UTMSource   string
	UTMMedium   string
	UTMCampaign string
}

type bqSchemaField struct {
	Name   string          `json:"name"`
	Type   string          `json:"type"`
	Fields []bqSchemaField `json:"fields"`
}

type bqMetadataDoc struct {
	Schema struct {
		Fields []bqSchemaField `json:"fields"`
	} `json:"schema"`
	NumRows          string `json:"numRows"`
	LastModifiedTime string `json:"lastModifiedTime"`
}

type bqCellDoc struct {
	V any `json:"v"`
}

type bqRowDoc struct {
	F []bqCellDoc `json:"f"`
}

type bqPageDoc struct {
	Rows      []bqRowDoc `json:"rows"`
	TotalRows string     `json:"totalRows"`
	PageToken string     `json:"pageToken"`
}

// LocalMidnightUTC returns the UTC instant of midnight on day in loc.
func LocalMidnightUTC(day time.Time, loc *time.Location) time.Time {
	return time.Date(day.Year(), day.Month(), day.Day(), 0, 0, 0, 0, loc).UTC()
}

// Partitions returns UTC dates covering [start, end).
func Partitions(start, end time.Time) []time.Time {
	first := start.UTC()
	firstDay := time.Date(first.Year(), first.Month(), first.Day(), 0, 0, 0, 0, time.UTC)
	last := end.Add(-time.Microsecond).UTC()
	lastDay := time.Date(last.Year(), last.Month(), last.Day(), 0, 0, 0, 0, time.UTC)
	var out []time.Time
	for d := firstDay; !d.After(lastDay); d = d.AddDate(0, 0, 1) {
		out = append(out, d)
	}
	return out
}

// SplitHumanEvents separates non-bot events into human events and rate-burst automation.
func SplitHumanEvents(events []AnalyticsEvent) (humans, bursts []AnalyticsEvent) {
	type bucketKey struct {
		path string
		slot int64
	}
	var flagged []AnalyticsEvent
	for _, ev := range events {
		if ev.HasBot && !ev.Bot {
			flagged = append(flagged, ev)
		}
	}
	minCounts := map[bucketKey]int{}
	hourCounts := map[bucketKey]int{}
	for _, ev := range flagged {
		sec := ev.Timestamp.Unix()
		minCounts[bucketKey{ev.Path, sec / 60}]++
		hourCounts[bucketKey{ev.Path, sec / 3600}]++
	}
	for _, ev := range flagged {
		sec := ev.Timestamp.Unix()
		if minCounts[bucketKey{ev.Path, sec / 60}] > burstPerMinute || hourCounts[bucketKey{ev.Path, sec / 3600}] > burstPerHour {
			bursts = append(bursts, ev)
		} else {
			humans = append(humans, ev)
		}
	}
	return humans, bursts
}

func topCounts(m map[string]int, limit int) map[string]int {
	type kv struct {
		k string
		v int
	}
	items := make([]kv, 0, len(m))
	for k, v := range m {
		items = append(items, kv{k, v})
	}
	slices.SortFunc(items, func(a, b kv) int {
		if c := cmp.Compare(b.v, a.v); c != 0 {
			return c
		}
		return cmp.Compare(a.k, b.k)
	})
	if len(items) > limit {
		items = items[:limit]
	}
	out := make(map[string]int, len(items))
	for _, it := range items {
		out[it.k] = it.v
	}
	return out
}

func round2(v float64) float64 {
	return math.Round(v*100) / 100
}

func sameSiteHosts() map[string]struct{} {
	u, _ := url.Parse(site.SiteMetadata.SiteURL)
	h := "www.fmind.dev"
	if u != nil && u.Hostname() != "" {
		h = strings.ToLower(u.Hostname())
	}
	return map[string]struct{}{h: {}, strings.TrimPrefix(h, "www."): {}}
}

type campaignKey struct{ s, m, c string }

type campaignRow struct {
	Source   string `json:"source"`
	Medium   string `json:"medium"`
	Campaign string `json:"campaign"`
	Views    int    `json:"views"`
}

func tallyViews(views []AnalyticsEvent, loc *time.Location) (daily, pages, referrers map[string]int, campaigns []campaignRow, tagged int) {
	same := sameSiteHosts()
	daily, pages, referrers = map[string]int{}, map[string]int{}, map[string]int{}
	campCounts := map[campaignKey]int{}
	for _, ev := range views {
		daily[ev.Timestamp.In(loc).Format("2006-01-02")]++
		pages[ev.Path]++
		host := strings.ToLower(ev.Referer)
		if _, ok := same[host]; ok {
			referrers["same-site"]++
		} else if host == "" {
			referrers["direct / unknown"]++
		} else {
			referrers[host]++
		}
		if ev.UTMSource != "" || ev.UTMMedium != "" || ev.UTMCampaign != "" {
			campCounts[campaignKey{ev.UTMSource, ev.UTMMedium, ev.UTMCampaign}]++
		}
	}
	campaigns = make([]campaignRow, 0, len(campCounts))
	for k, v := range campCounts {
		tagged += v
		campaigns = append(campaigns, campaignRow{Source: k.s, Medium: k.m, Campaign: k.c, Views: v})
	}
	slices.SortFunc(campaigns, func(a, b campaignRow) int {
		if c := cmp.Compare(b.Views, a.Views); c != 0 {
			return c
		}
		if c := cmp.Compare(a.Source, b.Source); c != 0 {
			return c
		}
		if c := cmp.Compare(a.Medium, b.Medium); c != 0 {
			return c
		}
		return cmp.Compare(a.Campaign, b.Campaign)
	})
	if len(campaigns) > 10 {
		campaigns = campaigns[:10]
	}
	return daily, pages, referrers, campaigns, tagged
}

func breakdownWindow(events, humans, bursts, views []AnalyticsEvent, start time.Time, days int, loc *time.Location) map[string]any {
	eventDays := map[string]struct{}{}
	bots, unknownBot, html4xx, human4xx := 0, 0, 0, 0
	for _, ev := range events {
		eventDays[ev.Timestamp.In(loc).Format("2006-01-02")] = struct{}{}
		if !ev.HasBot {
			unknownBot++
		} else if ev.Bot {
			bots++
		}
		if ev.Status >= 400 && ev.Status < 500 {
			html4xx++
		}
	}
	for _, ev := range humans {
		if ev.Status >= 400 && ev.Status < 500 {
			human4xx++
		}
	}
	daily, pages, referrers, campRows, taggedTotal := tallyViews(views, loc)
	var botShare any
	if len(events) > 0 {
		botShare = round2(100 * float64(bots) / float64(len(events)))
	}
	dailyViews := map[string]int{}
	zeroDays := []string{}
	for i := range days {
		d := start.AddDate(0, 0, i).Format("2006-01-02")
		dailyViews[d] = daily[d]
		if _, ok := eventDays[d]; !ok {
			zeroDays = append(zeroDays, d)
		}
	}
	burstPaths := map[string]int{}
	for _, ev := range bursts {
		burstPaths[ev.Path]++
	}
	return map[string]any{
		"html_events": len(events), "successful_non_bot_views": len(views),
		"daily_average": round2(float64(len(views)) / float64(days)),
		"bot_events":    bots, "bot_share_percent": botShare,
		"burst_events": len(bursts), "burst_paths": topCounts(burstPaths, 5),
		"unknown_bot_events": unknownBot, "html_4xx": html4xx, "non_bot_4xx": human4xx,
		"daily_views": dailyViews, "zero_event_dates": zeroDays,
		"top_pages": topCounts(pages, 10), "referrers": topCounts(referrers, 10),
		"tagged_views": taggedTotal, "campaigns": campRows,
	}
}

type pageChangeRow struct {
	Path     string `json:"path"`
	Current  int    `json:"current"`
	Previous int    `json:"previous"`
	Change   int    `json:"change"`
}

func computePageChanges(curPages, prevPages map[string]int) []pageChangeRow {
	allPaths := map[string]struct{}{}
	for p := range curPages {
		allPaths[p] = struct{}{}
	}
	for p := range prevPages {
		allPaths[p] = struct{}{}
	}
	changes := make([]pageChangeRow, 0, len(allPaths))
	for p := range allPaths {
		changes = append(changes, pageChangeRow{Path: p, Current: curPages[p], Previous: prevPages[p], Change: curPages[p] - prevPages[p]})
	}
	slices.SortFunc(changes, func(a, b pageChangeRow) int {
		ai, aj := max(a.Change, -a.Change), max(b.Change, -b.Change)
		if c := cmp.Compare(aj, ai); c != 0 {
			return c
		}
		return cmp.Compare(a.Path, b.Path)
	})
	if len(changes) > 10 {
		changes = changes[:10]
	}
	return changes
}

func filter2xxCounts(humans []AnalyticsEvent) (views []AnalyticsEvent, counts map[string]int) {
	counts = map[string]int{}
	for _, ev := range humans {
		if ev.Status >= 200 && ev.Status < 300 {
			views = append(views, ev)
			counts[ev.Path]++
		}
	}
	return views, counts
}

func eventTimeBounds(events []AnalyticsEvent) (first, latest *time.Time) {
	for i := range events {
		t := events[i].Timestamp
		if first == nil || t.Before(*first) {
			cp := t
			first = &cp
		}
		if latest == nil || t.After(*latest) {
			cp := t
			latest = &cp
		}
	}
	return first, latest
}

// SummarizeAnalytics compares adjacent complete local-date windows.
func SummarizeAnalytics(events []AnalyticsEvent, end time.Time, days int, loc *time.Location, duplicates int) map[string]any {
	start := end.AddDate(0, 0, -days)
	prevStart := start.AddDate(0, 0, -days)
	bPrev, bStart, bEnd := LocalMidnightUTC(prevStart, loc), LocalMidnightUTC(start, loc), LocalMidnightUTC(end, loc)

	var current, previous []AnalyticsEvent
	for _, ev := range events {
		if !ev.Timestamp.Before(bStart) && ev.Timestamp.Before(bEnd) {
			current = append(current, ev)
		} else if !ev.Timestamp.Before(bPrev) && ev.Timestamp.Before(bStart) {
			previous = append(previous, ev)
		}
	}
	curH, curB := SplitHumanEvents(current)
	prevH, prevB := SplitHumanEvents(previous)
	curV, curPages := filter2xxCounts(curH)
	prevV, prevPages := filter2xxCounts(prevH)
	first, latest := eventTimeBounds(events)
	var firstStr, latestStr any
	historyAfter := true
	if first != nil {
		firstStr = first.UTC().Format(time.RFC3339Nano)
		historyAfter = first.After(bPrev)
	}
	if latest != nil {
		latestStr = latest.UTC().Format(time.RFC3339Nano)
	}
	return map[string]any{
		"source": AnalyticsTable, "retrieved_at": time.Now().UTC().Format(time.RFC3339Nano),
		"timezone": loc.String(), "start_inclusive": start.Format("2006-01-02"),
		"end_exclusive": end.Format("2006-01-02"), "previous_start_inclusive": prevStart.Format("2006-01-02"),
		"retained_events_read": len(events), "duplicates_excluded": duplicates,
		"first_retained_event": firstStr, "latest_retained_event": latestStr,
		"history_starts_after_comparison_start": historyAfter,
		"current":                               breakdownWindow(current, curH, curB, curV, start, days, loc),
		"previous":                              breakdownWindow(previous, prevH, prevB, prevV, prevStart, days, loc),
		"largest_page_changes":                  computePageChanges(curPages, prevPages),
	}
}

type gcloudRunner func(ctx context.Context, args ...string) (string, error)

func defaultGcloudOutput(ctx context.Context, args ...string) (string, error) {
	full := append(slices.Clone(args), "--quiet")
	res, err := runExec(ctx, execSpec{
		name:    "gcloud",
		args:    full,
		timeout: 30 * time.Second,
	})
	if err != nil {
		return "", errors.New("gcloud failed; check the installed CLI and existing account authorization")
	}
	return strings.TrimSpace(string(res.stdout)), nil
}

func analyticsAccessToken(ctx context.Context) (string, error) {
	return analyticsAccessTokenWithRunner(ctx, defaultGcloudOutput)
}

func analyticsAccessTokenWithRunner(ctx context.Context, run gcloudRunner) (string, error) {
	for _, k := range []string{"CLOUDSDK_AUTH_ACCESS_TOKEN", "CLOUDSDK_AUTH_ACCESS_TOKEN_FILE", "CLOUDSDK_AUTH_CREDENTIAL_FILE_OVERRIDE", "CLOUDSDK_AUTH_IMPERSONATE_SERVICE_ACCOUNT"} {
		if os.Getenv(k) != "" {
			return "", errors.New("credential override present; review effective gcloud identity")
		}
	}
	cfg, err := run(ctx, "config", "configurations", "list", "--filter=is_active:true", "--format=value(name)")
	if err != nil || cfg == "" || strings.Contains(cfg, "\n") {
		return "", errors.New("expected one active gcloud configuration")
	}
	base := []string{"--configuration=" + cfg, "--project=" + AnalyticsProject, "--billing-project=" + AnalyticsProject}
	for _, name := range []string{"auth/impersonate_service_account", "auth/access_token_file", "auth/credential_file_override"} {
		v, err := run(ctx, append(slices.Clone(base), "config", "get", name)...)
		if err != nil || (v != "" && v != "(unset)") {
			return "", errors.New("credential override configured; review effective gcloud identity")
		}
	}
	acct, err := run(ctx, append(slices.Clone(base), "config", "get", "account")...)
	if err != nil || acct == "" || acct == "(unset)" {
		return "", errors.New("no gcloud account selected")
	}
	tok, err := run(ctx, append(slices.Clone(base), "--account="+acct, "auth", "print-access-token")...)
	if err != nil || tok == "" {
		return "", errors.New("gcloud returned no access token")
	}
	return tok, nil
}

type bqReader struct {
	client     *http.Client
	token      string
	baseURL    string
	downloaded int64
}

func (r *bqReader) get(ctx context.Context, suffix string, params url.Values) ([]byte, error) {
	base := r.baseURL
	if base == "" {
		base = analyticsEndpoint
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+suffix+"?"+params.Encode(), http.NoBody)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+r.token)
	req.Header.Set("X-Goog-User-Project", AnalyticsProject)
	resp, err := r.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("BigQuery HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, AnalyticsMaxBytes-r.downloaded+1))
	if err != nil {
		return nil, err
	}
	r.downloaded += int64(len(body))
	if r.downloaded > AnalyticsMaxBytes {
		return nil, errors.New("analytics read exceeded 3 GiB cap")
	}
	return body, nil
}

func appendPageRows(rows []bqRowDoc, fields, payloadFields []bqSchemaField, seen map[bqDupKey]struct{}, events []AnalyticsEvent) ([]AnalyticsEvent, int, error) {
	duplicates := 0
	for _, row := range rows {
		ev, insertID, err := decodeAnalyticsRow(row.F, fields, payloadFields)
		if err != nil {
			return nil, 0, err
		}
		if insertID != "" {
			k := bqDupKey{ev.Timestamp.UnixNano(), insertID}
			if _, dup := seen[k]; dup {
				duplicates++
				continue
			}
			seen[k] = struct{}{}
		}
		events = append(events, ev)
	}
	return events, duplicates, nil
}

type bqDupKey struct {
	ts int64
	id string
}

func buildPartitionQuery(pageToken string) url.Values {
	q := url.Values{"selectedFields": {analyticsSelect}, "maxResults": {"10000"}}
	if pageToken != "" {
		q.Set("pageToken", pageToken)
	}
	return q
}

func verifyPartitionUnchanged(ctx context.Context, reader *bqReader, suffix string, rawCount, expected int64, meta bqMetadataDoc) error {
	afterRaw, err := reader.get(ctx, suffix, url.Values{"selectedFields": {analyticsSelect}})
	if err != nil {
		return err
	}
	var after bqMetadataDoc
	if err := json.Unmarshal(afterRaw, &after); err != nil {
		return err
	}
	if rawCount != expected || after.NumRows != meta.NumRows || after.LastModifiedTime != meta.LastModifiedTime {
		return errors.New("analytics read incomplete or table changed")
	}
	return nil
}

func readPartitionRows(ctx context.Context, reader *bqReader, day time.Time, meta bqMetadataDoc, pages *int) (events []AnalyticsEvent, duplicates int, err error) {
	suffix := "$" + day.Format("20060102")
	expected, _ := strconv.ParseInt(meta.NumRows, 10, 64)
	fields := meta.Schema.Fields
	var payloadFields []bqSchemaField
	for _, f := range fields {
		if f.Name == "jsonPayload" {
			payloadFields = f.Fields
		}
	}
	if len(fields) != 3 || len(payloadFields) != len(analyticsFields) {
		return nil, 0, errors.New("analytics table schema changed")
	}
	var rawCount int64
	pageToken := ""
	seen := map[bqDupKey]struct{}{}
	for expected > 0 {
		*pages++
		if *pages > AnalyticsMaxPages {
			return nil, 0, errors.New("analytics exceeds page cap")
		}
		raw, err := reader.get(ctx, suffix+"/data", buildPartitionQuery(pageToken))
		if err != nil {
			return nil, 0, err
		}
		var pg bqPageDoc
		if err := json.Unmarshal(raw, &pg); err != nil {
			return nil, 0, err
		}
		rawCount += int64(len(pg.Rows))
		if tot, _ := strconv.ParseInt(pg.TotalRows, 10, 64); tot != expected || rawCount > expected {
			return nil, 0, errors.New("analytics table changed during read")
		}
		var pageDups int
		events, pageDups, err = appendPageRows(pg.Rows, fields, payloadFields, seen, events)
		if err != nil {
			return nil, 0, err
		}
		duplicates += pageDups
		if pg.PageToken == "" {
			break
		}
		if pg.PageToken == pageToken {
			return nil, 0, errors.New("repeated analytics page token")
		}
		pageToken = pg.PageToken
	}
	if err := verifyPartitionUnchanged(ctx, reader, suffix, rawCount, expected, meta); err != nil {
		return nil, 0, err
	}
	return events, duplicates, nil
}

func resolveAnalyticsWindowAt(days int, endDate, tzName string, nowUTC time.Time) (end time.Time, loc *time.Location, window []time.Time, err error) {
	if days < 1 || days > AnalyticsMaxDays {
		return time.Time{}, nil, nil, fmt.Errorf("days must be between 1 and %d", AnalyticsMaxDays)
	}
	if tzName == "" {
		tzName = "Europe/Paris"
	}
	loc, err = time.LoadLocation(tzName)
	if err != nil {
		return time.Time{}, nil, nil, fmt.Errorf("invalid timezone %q: %w", tzName, err)
	}
	today := nowUTC.In(loc)
	todayDate := time.Date(today.Year(), today.Month(), today.Day(), 0, 0, 0, 0, loc)
	end = todayDate
	if endDate != "" {
		parsed, err := time.Parse("2006-01-02", endDate)
		if err != nil {
			return time.Time{}, nil, nil, fmt.Errorf("invalid end-date %q: %w", endDate, err)
		}
		end = time.Date(parsed.Year(), parsed.Month(), parsed.Day(), 0, 0, 0, 0, loc)
	}
	first := LocalMidnightUTC(end.AddDate(0, 0, -2*days), loc).Add(-time.Microsecond)
	window = Partitions(first, LocalMidnightUTC(end, loc))
	floor := time.Date(nowUTC.Year(), nowUTC.Month(), nowUTC.Day(), 0, 0, 0, 0, time.UTC).AddDate(0, 0, -179)
	if end.After(todayDate) || window[0].Before(floor) {
		return time.Time{}, nil, nil, errors.New("both complete reporting windows must be within the last 180 UTC days")
	}
	return end, loc, window, nil
}

// RunAnalytics reads BigQuery day partitions with free metadata/data GET calls and prints JSON report.
func RunAnalytics(ctx context.Context, days int, endDate, tzName string, out io.Writer) error {
	if out == nil {
		out = os.Stdout
	}
	nowUTC := time.Now().UTC()
	if _, _, _, err := resolveAnalyticsWindowAt(days, endDate, tzName, nowUTC); err != nil {
		return err
	}
	token, err := analyticsAccessToken(ctx)
	if err != nil {
		return err
	}
	reader := &bqReader{
		client: &http.Client{
			Timeout:       30 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error { return errors.New("BigQuery returned unexpected redirect") },
		},
		token: token,
	}
	return runAnalyticsWithDeps(ctx, reader, days, endDate, tzName, nowUTC, out)
}

func runAnalyticsWithDeps(ctx context.Context, reader *bqReader, days int, endDate, tzName string, nowUTC time.Time, out io.Writer) error {
	end, loc, window, err := resolveAnalyticsWindowAt(days, endDate, tzName, nowUTC)
	if err != nil {
		return err
	}
	params := url.Values{"selectedFields": {analyticsSelect}}
	initial := make([]bqMetadataDoc, len(window))
	var totalRows int64
	for i, day := range window {
		raw, err := reader.get(ctx, "$"+day.Format("20060102"), params)
		if err != nil {
			return err
		}
		if err := json.Unmarshal(raw, &initial[i]); err != nil {
			return err
		}
		n, err := strconv.ParseInt(initial[i].NumRows, 10, 64)
		if err != nil || n < 0 {
			return errors.New("invalid partition row count")
		}
		totalRows += n
	}
	if totalRows > AnalyticsMaxRows {
		return fmt.Errorf("analytics exceeds %d row cap", AnalyticsMaxRows)
	}
	var events []AnalyticsEvent
	duplicates, pages := 0, 0
	for i, day := range window {
		evs, dups, err := readPartitionRows(ctx, reader, day, initial[i], &pages)
		if err != nil {
			return err
		}
		events = append(events, evs...)
		duplicates += dups
	}
	report := SummarizeAnalytics(events, end, days, loc, duplicates)
	raw, err := json.Marshal(report, json.Deterministic(true), jsontext.WithIndent("  "))
	if err != nil {
		return err
	}
	_, err = out.Write(append(raw, '\n'))
	return err
}

func decodeAnalyticsRow(cells []bqCellDoc, fields, payloadFields []bqSchemaField) (AnalyticsEvent, string, error) {
	if len(cells) != len(fields) {
		return AnalyticsEvent{}, "", errors.New("analytics row column mismatch")
	}
	vals := map[string]any{}
	for i, f := range fields {
		vals[f.Name] = cells[i].V
	}
	payloadMap, ok := vals["jsonPayload"].(map[string]any)
	if !ok {
		return AnalyticsEvent{}, "", errors.New("analytics payload missing")
	}
	pSlice, ok := payloadMap["f"].([]any)
	if !ok || len(pSlice) != len(payloadFields) {
		return AnalyticsEvent{}, "", errors.New("analytics payload mismatch")
	}
	dims := map[string]any{}
	for i, f := range payloadFields {
		cellMap, _ := pSlice[i].(map[string]any)
		dims[f.Name] = cellMap["v"]
	}
	if dims["msg"] != "analytics_pageview" {
		return AnalyticsEvent{}, "", errors.New("unexpected event in analytics-only table")
	}
	tsStr, _ := vals["timestamp"].(string)
	parsedTS, err := parseBigQueryTimestamp(tsStr)
	if err != nil {
		return AnalyticsEvent{}, "", errors.New("invalid timestamp in analytics data")
	}
	statusStr, _ := dims["status"].(string)
	statusF, err := strconv.ParseFloat(statusStr, 64)
	if err != nil || statusF != float64(int(statusF)) || statusF < 100 || statusF > 599 {
		return AnalyticsEvent{}, "", errors.New("invalid status in analytics data")
	}
	ev := AnalyticsEvent{
		Timestamp:   parsedTS,
		Path:        strVal(dims["path"]),
		Status:      int(statusF),
		Referer:     strVal(dims["referer"]),
		UTMSource:   strVal(dims["utm_source"]),
		UTMMedium:   strVal(dims["utm_medium"]),
		UTMCampaign: strVal(dims["utm_campaign"]),
	}
	if b, ok := dims["bot"].(string); ok {
		if b != "true" && b != "false" {
			return AnalyticsEvent{}, "", errors.New("invalid bot flag in analytics data")
		}
		ev.HasBot = true
		ev.Bot = b == "true"
	}
	insertID, _ := vals["insertId"].(string)
	return ev, insertID, nil
}

func parseBigQueryTimestamp(raw string) (time.Time, error) {
	s := strings.TrimSpace(raw)
	if s == "" || strings.ContainsAny(s, "eE") {
		f, err := strconv.ParseFloat(s, 64)
		if err != nil {
			return time.Time{}, err
		}
		sec := int64(f)
		return time.Unix(sec, int64(math.Round((f-float64(sec))*1e9))).UTC(), nil
	}
	neg := strings.HasPrefix(s, "-")
	if neg {
		s = s[1:]
	}
	secStr, fracStr, _ := strings.Cut(s, ".")
	sec, err := strconv.ParseInt(secStr, 10, 64)
	if err != nil {
		return time.Time{}, err
	}
	if len(fracStr) > 9 {
		fracStr = fracStr[:9]
	} else {
		fracStr += strings.Repeat("0", 9-len(fracStr))
	}
	nsec, err := strconv.ParseInt(fracStr, 10, 64)
	if err != nil {
		return time.Time{}, err
	}
	if neg {
		sec = -sec
		nsec = -nsec
	}
	return time.Unix(sec, nsec).UTC(), nil
}

func strVal(v any) string {
	s, _ := v.(string)
	return s
}
