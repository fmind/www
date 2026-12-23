# www

[![CI](https://github.com/fmind/www/actions/workflows/deploy.yml/badge.svg?branch=main)](https://github.com/fmind/www/actions/workflows/deploy.yml) [![License: MIT](https://img.shields.io/badge/license-MIT-174EA6)](LICENSE)

Personal website and portfolio of [Médéric Hurier (Fmind)](https://www.fmind.dev/), freelance AI Architect (AI agents, MLOps, security), publishing technical articles, [daily tech news](https://www.fmind.dev/news/), server-rendered decision tools, and read-only [agent and MCP endpoints](https://www.fmind.dev/agents) (`/mcp`, `/api/profile`, `/api/news`, `/llms.txt`, `/llms-full.txt`).

Built with Go, `net/http`, `templ`, Tailwind CSS, DaisyUI, and `urfave/cli/v3` on Cloud Run (managed with `mise`, `gotestsum`, Playwright, and OpenTofu), with no client framework, database, or runtime CDN.

Server-rendered decision tools (GET forms + MCP):

- [LLM hosting budget tool](https://www.fmind.dev/sites/llm-self-hosting/) ([sources](internal/sites/sources.md)): compares open-weight models on GKE (GPU and Cloud TPU) against managed APIs.
- [MCP context-cost calculator](https://www.fmind.dev/sites/mcp-context-cost/) ([sources](internal/sites/mcp_context_cost/sources.md)): estimates token and input-cost overhead from measured MCP servers (GitHub, Filesystem, Memory, Playwright).

## Development

Requires [mise](https://mise.jdx.dev/) for local development, plus Docker Engine with Buildx for OCI image tasks (`mise run qualify`, `check:image`, `test:image`). No cloud credentials are required (`mise.toml`, `mise.lock`, and `.mise/locks/` pin the toolchain and transitive npm packages).

```bash
mise install && mise run install && mise run watch
```

Open `http://localhost:8080` (`PORT=8081` overrides the port; `HOST=0.0.0.0` opts in to LAN access). `go run ./cmd/www` starts the server (`HOST=127.0.0.1` locally, `0.0.0.0` in the container). See [`.env.example`](.env.example) for runtime variables (`.env` is not auto-loaded; export variables in your shell) and [AGENTS.md](AGENTS.md) for architecture and `.agents/skills/`.

## Tasks

`mise.toml` defines the task contract for local work, hooks, and CI (`mise tasks` lists all tasks).

| Command                                        | Purpose                                                                                             |
| ---------------------------------------------- | --------------------------------------------------------------------------------------------------- |
| `mise run all`                                 | Offline checks, CSS build, Go tests, and local binary build                                         |
| `mise run qualify`                             | Full pre-deploy gate: offline checks, network scans, CSS, tests, OCI image scan/smoke, and Chromium |
| `mise run check`                               | Offline static checks (format, lint, leaks, images, links, tasks, typos, actions)                   |
| `mise run vuln`                                | Online Go (`govulncheck`) and `.mise/locks/` (`trivy fs`) vulnerability scans                       |
| `mise run upgrade`                             | Upgrade Go dependencies within compatible majors and tidy `go.mod`                                  |
| `mise run test`                                | Offline Go tests via `gotestsum` (`-race -count=1 -shuffle=on`)                                     |
| `mise run test:browser` / `test:browser:cross` | Chromium journeys (`:8096`), or Firefox/WebKit smoke (`:8097`, after `install:browser:cross`)       |
| `mise run test:lighthouse:local`               | 18-audit desktop/mobile Lighthouse matrix (`:8098`, `tmp/lighthouse/`; score `1` in every category) |
| `mise run check:tofu`                          | Credential-free OpenTofu validation, `tflint`, and mocked plan tests                                |
| `mise run check:links`                         | Network link check across content, portfolio, and `.agents/skills`                                  |
| `mise run check:image` / `test:image [digest]` | Build and Trivy-scan `tmp/www-image.tar`, or smoke-test the archive/digest                          |
| `mise run deploy <digest-ref> <commit-sha>`    | Cloud Run rollout or rollback of a qualified Artifact Registry digest                               |

Targeting production:

- Set `BROWSER_BASE_URL=https://www.fmind.dev` for browser suites.
- Run `mise run test:lighthouse -- --base-url <origin>` for the 18-audit portfolio matrix (9 core pages, desktop and mobile, verified against `/sitemap.xml`; performance-only misses retry twice for a median of `1`).
- Run `gh workflow run quality.yml -f target=production` ([`quality.yml`](.github/workflows/quality.yml)) for cross-browser and Lighthouse suites on GitHub runners.

## Deployment

Cloud Run serves [www.fmind.dev](https://www.fmind.dev/) in `www-fmind-dev` (`europe-west1`) with scale-to-zero (`min_instance_count = 0` on service and revision, max `5`, request-based CPU, `1` CPU, `256 MiB`, concurrency `64`, `30s` timeout). [`infra/`](infra/) and [www-infra](.agents/skills/www-infra/SKILL.md) manage Cloud Run, Artifact Registry, keyless Workload Identity Federation, alerts, and remote state (`gs://www-fmind-dev-tfstate/infra/state`); OpenTofu ignores the image and CI-managed traffic.

Pushing to `main` runs `mise run qualify`, verifies `main` HEAD before build and rollout, and pushes a non-root image with SBOM and provenance. It then runs `mise run deploy <digest-ref> <commit-sha>`, which gates Trivy, image smoke tests, no-traffic candidate health/digest/commit checks, 100% traffic cutover, tag cleanup, and `test:deployed`:

```bash
mise run deploy europe-west1-docker.pkg.dev/www-fmind-dev/app/www-fmind-dev@sha256:<64-lowercase-hex> <40-lowercase-hex-commit>
```

Authenticate Docker (`gcloud auth configure-docker europe-west1-docker.pkg.dev`) before manual `deploy`. Rollback after promotion is manual:

1. Find the prior revision digest via `gcloud run revisions list --service www-fmind-dev --project www-fmind-dev --region europe-west1`.
1. Redeploy it via `mise run deploy <digest-ref> <commit-sha>`, or if a new advisory blocks its scan, shift traffic directly with `gcloud run services update-traffic www-fmind-dev --project www-fmind-dev --region europe-west1 --to-revisions <revision>=100` while shipping a patched release.
1. Inspect error logs with the owner identity.

See [release](.agents/skills/release/SKILL.md) for semver releases and MCP Registry publication (`server.json`), and [SECURITY.md](SECURITY.md) for vulnerability policy and deployment security.

## Analytics and privacy

[`/privacy`](https://www.fmind.dev/privacy) documents visitor data practices:

- **First-party analytics**: cookieless HTML GET events in BigQuery (180-day expiry; no geography, IPs, raw user agents, full referrers, cookies, sessions, traces, or in-page calculator `fetch()` updates), queried via [website-analytics](.agents/skills/website-analytics/SKILL.md) (`go run ./cmd/www-ops analytics`).
- **Consented GA4**: `G-Z28QKD99V2` loads only on `www.fmind.dev` after explicit consent; footer **Cookie settings** revokes consent and clears `_ga` cookies.
- **Logs and tracing**: private Cloud Run logs expire after 30 days; `GOOGLE_CLOUD_PROJECT` adds Cloud Logging request-trace correlation to operational logs.
- **FinOps**: [finops-analytics](.agents/skills/finops-analytics/SKILL.md) covers cost and budget reviews (`TF_VAR_billing_account` and `TF_VAR_budget_shared_project_numbers` are required for OpenTofu plans and never committed).

## License

Application source code, `infra/`, and `scripts/` are licensed under the [MIT License](LICENSE). Self-hosted font subsets under `static/fonts/` ship under the SIL Open Font License 1.1.

All rights are reserved on authored articles, news editions, and article media (`content/`, `static/img/articles/`), and on personal photographs and Fmind brand assets (`static/portrait.jpg`, `static/logo.png`, `static/banner.png`, `static/favicon.ico`, `static/img/avatar*.*`, `static/img/logo.webp`, `static/img/og-image.jpg`, `static/img/favicons/`): they are excluded from MIT and may not be republished or redistributed without written permission. Third-party logos under `static/img/companies/` and `static/img/certifications/` remain the property of their respective owners and are also excluded from MIT.
