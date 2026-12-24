# AGENTS.md

Personal website and portfolio for [Médéric Hurier (Fmind)](https://www.fmind.dev/), publishing technical articles, daily tech news, server-rendered decision tools, and read-only agent and MCP endpoints.

## Principles

### Safety and markup trust

- **Validate at boundaries**: Parse external inputs with wrapped errors and assemble the immutable startup snapshot before serving.
- **Keep autoescaping**: Use `templ` autoescaping everywhere, bypassing it only for validated startup HTML and guarded JSON-LD.
- **Keep MCP strict**: Reject unknown keys and invalid types on `/mcp` with no fallback defaults.

### Visual assets and design

- **Self-host all assets**: Serve light-only Google Sans/Code fonts (`scripts/build_fonts.py`), one content-addressed `/styles.css?v=<hash>` without inline `<style>`, and small nonce-authorized scripts.
- **Protect existing styling**: Existing shadows, gradients, hover motion, and Tailwind/DaisyUI styling are an approved exception to [DESIGN.md](https://github.com/fmind/theme/blob/main/DESIGN.md) (which governs new components).
- **Confirm visual changes**: Get owner approval with screenshots before changing layout, styles, or the home page.

### Content, contracts, and operations

- **Validate authored content**: Publish only validated `content/articles/<slug>.md` ([article](.agents/skills/article/SKILL.md)) and register decision tools in `internal/site/data.go:SitePages` ([site](.agents/skills/site/SKILL.md)).
- **Preserve CLI consumer endpoints**: `fmind` (`github.com/fmind/cli`) consumes `/api/profile`, `/api/news`, `/articles/<slug>.md`, and `/mcp`, so update and release `fmind` before renaming or removing them.
- **Keep analytics cookieless**: Emit aggregate cookieless pageviews only, and load GA4 exclusively on `www.fmind.dev` after explicit consent with aligned `/privacy` and CSP.
- **Respect production controls**: Keep the scheduled scanner read-only ([SECURITY.md](SECURITY.md)), keep Cloud Run scale-to-zero unless authorized, and require deploy authority before pushing `main` (tags are immutable).
- **Keep scratch isolated**: Write task outputs only to ignored paths (`tmp/`, `static/dist/`, `coverage.out`) and place ad hoc files in OS temp dirs.

## Commands

- **Fast loop**: Run `mise run build:css` once, then `go test -race ./internal/<pkg>`.
- **Format and offline checks**: Run `mise run format`, `mise run claims` (when changing `claims/`), and `mise run check`.
- **Online scans**: Run `mise run vuln` and `mise run check:network`.
- **Targeted suites**: Run `mise run check:links`, `mise run test:browser:cross`, or `mise run test:lighthouse:local` when affected.
- **Offline gate**: `mise run all` runs offline checks, CSS build, Go tests, and local binary build.
- **Full pre-deploy gate**: Run `mise run qualify` in the foreground with zero warnings (copy `mise.local.toml` with `IMAGE_PLATFORM = "linux/arm64"` into ARM64 worktrees).
- **Deploy**: Pushing `main` deploys production ([README](README.md#deployment)).

## Layout

- **Core server**: `cmd/www`, `cmd/www-ops`, `internal/site/`, `internal/sites/`, `internal/templates/`, `internal/mcpserver/`, `internal/server/`, and `internal/ops/`.
- **Specs, tests, and content**: `claims/` (`go-claims`), `tests/` (Playwright), `content/` (articles and daily news), and `assets/` (source CSS and media locks).
- **Scripts and infra**: `scripts/build_*.py` (offline PEP 723 font/image builders) and `infra/` (OpenTofu GCP config).
- **Skills and policies**: `.agents/skills/` (`article`, `news`, `site`, `www-infra`, `release`, `website-analytics`, `finops-analytics`), [README.md](README.md), and [SECURITY.md](SECURITY.md).
