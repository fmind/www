<p align="center">
  <img src="docs/assets/banner.svg" alt="fmind.dev: Portfolio, articles, daily tech news, and MCP server" width="760">
</p>

# fmind.dev

[![CI](https://github.com/fmind/www/actions/workflows/deploy.yml/badge.svg?branch=main)](https://github.com/fmind/www/actions/workflows/deploy.yml) [![License: MIT](https://img.shields.io/badge/license-MIT-174EA6)](LICENSE)

Personal website and portfolio of [Médéric Hurier (Fmind)](https://www.fmind.dev/), freelance AI Architect.

Publishes technical articles, [daily tech news](https://www.fmind.dev/news/), server-rendered decision tools, and read-only [agent and MCP endpoints](https://www.fmind.dev/agents).

Built with Go, `net/http`, `templ`, Tailwind CSS, DaisyUI, and `urfave/cli/v3` on Cloud Run with **no client framework, database, or runtime CDN**.

```mermaid
mindmap
  root((fmind.dev))
    Content
      Articles
      Daily news
      Portfolio
    Tools
      LLM hosting budget
      MCP context cost
    Agents
      /mcp
      /api/profile
      /api/news
      llms.txt
    Platform
      Go + templ
      Cloud Run
      OpenTofu
```

## Features

- **Writing and news**: Technical articles and curated daily tech news with clean static rendering.
- **Interactive tools**: GET-form + MCP [LLM hosting budget tool](https://www.fmind.dev/sites/llm-self-hosting/) ([sources](internal/sites/sources.md)) and [MCP context-cost calculator](https://www.fmind.dev/sites/mcp-context-cost/) ([sources](internal/sites/mcp_context_cost_sources.md)).
- **Agent endpoints**: Read-only `/mcp`, `/api/profile`, `/api/news`, `/llms.txt`, and `/llms-full.txt`.
- **Privacy-first**: Cookieless BigQuery HTML GET analytics (180-day expiry) plus explicit consent for GA4 (`G-Z28QKD99V2`).

## Prerequisites

| Requirement     | Details                                                            |
| :-------------- | :----------------------------------------------------------------- |
| Local dev       | [mise](https://mise.jdx.dev/) (no cloud credentials needed)        |
| OCI image tasks | Docker Engine with Buildx (`qualify`, `check:image`, `test:image`) |

## Install

```bash
mise install && mise run install
```

## Usage

### Local server

```bash
mise run watch
```

Open `http://localhost:8080` (`PORT=8081` overrides the port. `HOST=0.0.0.0` opts in to LAN access).

See [`.env.example`](.env.example) for runtime variables and [AGENTS.md](AGENTS.md) for architecture and `.agents/skills/`.

### Deployment

Cloud Run serves [www.fmind.dev](https://www.fmind.dev/) in `www-fmind-dev` (`europe-west1`) with scale-to-zero (`min_instance_count = 0`, max `5`, `1` CPU, `256 MiB`, concurrency `64`, `30s` timeout).

[`infra/`](infra/) and [www-infra](.agents/skills/www-infra/SKILL.md) manage Cloud Run, Artifact Registry, keyless Workload Identity Federation, alerts, and remote state (`gs://www-fmind-dev-tfstate/infra/state`).

Pushing to `main` runs `mise run qualify`, pushes a non-root image with SBOM and provenance, and runs `mise run deploy <digest-ref> <commit-sha>` (Trivy gate, smoke test, candidate verification, 100% cutover, tag cleanup, and promoted service/public-origin/MCP verification).

```bash
mise run deploy europe-west1-docker.pkg.dev/www-fmind-dev/app/www-fmind-dev@sha256:<64-lowercase-hex> <40-lowercase-hex-commit>
```

To roll back to a ready prior revision, run `mise run rollback <revision>`.

List candidate revisions via `gcloud run revisions list --service www-fmind-dev --project www-fmind-dev --region europe-west1`.

See [release](.agents/skills/release/SKILL.md) for semver releases and MCP Registry publication (`server.json`).

### Analytics and privacy

- **Analytics**: Cookieless BigQuery HTML GET events queried via [website-analytics](.agents/skills/website-analytics/SKILL.md). See [`/privacy`](https://www.fmind.dev/privacy).
- **GA4**: Loads only on `www.fmind.dev` after explicit consent. **Cookie settings** revokes consent and clears `_ga` cookies.
- **Logs**: Private Cloud Run logs expire after 30 days.
- **FinOps**: Covered by [finops-analytics](.agents/skills/finops-analytics/SKILL.md) (`TF_VAR_billing_account`, `TF_VAR_budget_shared_project_numbers`, and off-domain `TF_VAR_fallback_notification_email` stay uncommitted in ignored `mise.local.toml`).

## Development

| Task                             | Purpose                                                                        |
| :------------------------------- | :----------------------------------------------------------------------------- |
| `mise run all`                   | Offline checks, CSS build, Go tests, and local binary build                    |
| `mise run qualify`               | Pre-deploy gate: offline checks, scans, CSS, tests, image scan/smoke, Chromium |
| `mise run check`                 | Offline static checks (format, lint, leaks, links, tasks, typos, actions)      |
| `mise run claims`                | Regenerate living specs under `claims/` via `go-claims`                        |
| `mise run test`                  | Offline Go tests via `gotestsum` and `go-claims check` (`-race -shuffle=on`)   |
| `mise run test:browser`          | Chromium journeys (`:8096`), or `test:browser:cross` for Firefox/WebKit        |
| `mise run test:lighthouse:local` | 18-audit desktop/mobile Lighthouse matrix (`:8098`)                            |
| `mise run check:tofu`            | Credential-free OpenTofu validation, `tflint`, and mocked plan tests           |
| `mise run check:links`           | Network link check across content, portfolio, and `.agents/skills`             |
| `mise run check:image`           | Build and Trivy-scan `tmp/www-image.tar` (or `test:image [digest]`)            |
| `mise run vuln`                  | Online `govulncheck` and `trivy fs` scans                                      |
| `mise run rollback <revision>`   | Shift 100% traffic back to a ready Cloud Run revision                          |
| `mise run upgrade`               | Upgrade Go deps, tools, uv script locks, mise pins, Actions, and dprint        |

Target production with `BROWSER_BASE_URL=https://www.fmind.dev`, `mise run test:lighthouse -- --base-url <origin>`, or `gh workflow run quality.yml -f target=production`.

## Security

Report vulnerabilities via [SECURITY.md](SECURITY.md) or the [security policy](https://github.com/fmind/www/security/policy).

## License

Application source code, `infra/`, and `scripts/` are licensed under the [MIT License](LICENSE).

Self-hosted font subsets under `static/fonts/` ship under the SIL Open Font License 1.1.

All rights are reserved on authored articles, news editions, and article media (`content/`, `static/img/articles/`), and on personal photographs and Fmind brand assets (`static/portrait.jpg`, `static/logo.png`, `static/banner.png`, `static/favicon.ico`, `static/img/avatar*.*`, `static/img/logo.webp`, `static/img/og-image.jpg`, `static/img/favicons/`): they are excluded from MIT and may not be republished or redistributed without written permission.

Third-party logos under `static/img/companies/` and `static/img/certifications/` remain the property of their respective owners and are also excluded from MIT.
