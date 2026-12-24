---
name: finops-analytics
description: Report www.fmind.dev GCP costs, budgets, trends, and optimizations from billing exports and live config.
---

# FinOps Analytics

Report on project `www-fmind-dev` (`europe-west1`, Cloud Run `www-fmind-dev`).

Compare the last 7 complete UTC days against the prior 7, plus month-to-date separately.

Keep billing data, account IDs, credentials, and reports out of Git and reply in chat unless a private path is requested.

## Collect Evidence

### 1. Pin identity and budgets

- Resolve active `gcloud` configuration, account, and overrides.
- Pin `--configuration`, `--account`, `--project=www-fmind-dev`, and `--billing-project=www-fmind-dev`.
- Keep tokens in memory and never switch identities or widen IAM.
- Run `gcloud billing projects describe www-fmind-dev` and paginate linked budgets (filters, period, currency, credits, actual/forecast thresholds, recipients).
- Note that account-wide budgets span other projects, and thresholds are neither spend nor hard caps.

### 2. Inspect billing export safely

- Check `www-fmind-dev.billing_export` (EU, `infra/billing.tf`) for Google-created `gcp_billing_export_v1_…` and never create it manually.
- If absent, check Console -> Billing -> Billing export (Standard usage cost, up to 5 days backfill) and reuse any existing account export.
- Without export data, state the gap or use an owner-supplied project-filtered CSV, and never infer spend from budgets or missing rows.
- Verify schema and location, filter `project.id = 'www-fmind-dev'`, and bound usage dates and the partition column through the report date.
- Dry-run every BigQuery query first and enforce `maximumBytesBilled = 104857600` (100 MiB).
- Stop if the byte limit is exceeded rather than splitting queries, raising the cap, or adding reservations.

### 3. Read service config

- Inspect Cloud Run, Artifact Registry cleanup/storage, BigQuery/log retention, and Monitoring aggregates without enabling APIs.
- Route changes through [www-infra](../www-infra/SKILL.md) under owner authorization.

## Analyze and Report

### Numbers and accuracy

- Lead with measured net cost and delta (or unavailability), source, currency, windows, latest export timestamp, gaps, and lag.
- Break down by day and service/SKU (absolute and `%`), separating usage-date spend from invoice-month reconciliation and unallocated tax/adjustments.
- Compute `cost + SUM(credits.amount)` per billing row before summing across rows so `UNNEST` never multiplies `cost`.
- Use decimal math, never mix currencies or standard/detailed tables, never treat missing days as zero, and label forecasts with method and limits.

### Recommendations and unit economics

- Recommend at most 3 actions with evidence, expected monthly impact, trade-offs, and next step.
- Check registry cleanup before proposing deletions and preserve recovery/state history.
- Suggest commitments or always-on instances only with sustained demand evidence and owner authority.
- Pair with [website-analytics](../website-analytics/SKILL.md) only on matching windows (pageviews exclude API/MCP/static traffic).
- Claim realized savings only from comparable before/after billing rows.

## Sources

- [Billing API](https://docs.cloud.google.com/billing/docs/reference/rest)
- [Budgets](https://docs.cloud.google.com/billing/docs/how-to/budgets)
- [Billing exports](https://docs.cloud.google.com/billing/docs/how-to/export-data-bigquery)
- [Standard schema](https://docs.cloud.google.com/billing/docs/how-to/export-data-bigquery-tables/standard-usage)
