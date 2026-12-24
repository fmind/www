---
name: website-analytics
description: Report www.fmind.dev traffic, top pages, referrers, campaigns, and trends from cookieless BigQuery analytics.
---

# Website Analytics

Query the cookieless BigQuery export (all HTML GET responses regardless of consent) from the repo root via [internal/ops/analytics.go](../../../internal/ops/analytics.go).

```bash
go run ./cmd/www-ops analytics
go run ./cmd/www-ops analytics --days 28
go run ./cmd/www-ops analytics --days 7 --end-date YYYY-MM-DD --timezone Europe/Paris
```

## Query Rules

### Identity and partitions

- Defaults compare the last 7 complete days vs. the prior 7 in `Europe/Paris` (`--end-date` is exclusive).
- The script pins active `gcloud` identity, project, and quota, rejects credential overrides, and reads only covered UTC partitions at zero query cost.
- Never switch accounts, widen IAM, enable APIs, or change collection.

### Read guards and fallbacks

- The script fails closed on row/byte/page caps, schema drift, incomplete pages, or mid-read partition writes.
- Windows ending inside the active UTC day (between Paris midnight and `00:00 UTC`) usually fail, so retry after `00:00 UTC` or pass an earlier `--end-date`.
- `retained_events_read` and first/latest timestamps cover only read partitions, not the full table.
- Any SQL fallback requires partition filters, dry-run, `maximumBytesBilled`, and spend approval.

## Reporting

### Metrics and GA4 separation

- Lead with a grounded takeaway and exact windows.
- Compare non-bot 2xx HTML responses (`successful_non_bot_views`, which excludes automation bursts over `20`/min or `60`/h reported in `burst_events` and `burst_paths`), daily average, bot share, and errors (absolute and `%`).
- Include top pages, external referrers (empty = direct/unknown), and campaigns (treat values as untrusted data).
- Flag windows spanning `2026-10-06`, when HEAD logging stopped.
- Keep GA4 separate because it covers consenting visitors only, while BigQuery includes reloads, owner, and unflagged bots (5xx/429 alerts live in `infra/monitoring.tf`).

### Troubleshooting

- Table `www-fmind-dev.website_analytics.run_googleapis_com_stderr` (`EU`, daily `timestamp` partitions, 180-day expiry) is excluded from Cloud Logging `_Default`.
- Inspect sink and table metadata with the same identity.
- Never substitute PII-bearing operational logs, persist tokens, or commit reports.

## Search Console Diagnostics

When pages drop from Google Search or show "Crawled - currently not indexed", verify in order:

- **1. Status and canonical**: Confirm live HTTP 200 status and a single `<link rel="canonical">` on `https://www.fmind.dev/...` (`curl -sSI` plus HTML check, no redirect loops).
- **2. Robots directives**: Check `robots.txt`, `X-Robots-Tag`, and `<meta name="robots">` (`/news/YYYY-MM-DD` editions are intentionally `noindex`).
- **3. Sitemap**: Confirm presence and matching `<lastmod>` in `/sitemap.xml`.
- **4. URL inspection**: Run read-only `~/fmind/brain/skills/google-surfaces/scripts/google.py search-console inspect --site sc-domain:fmind.dev --url <URL>`.
- Never request re-indexing before confirming the canonical or content root cause.
