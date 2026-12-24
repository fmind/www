# AGENTS.md

Personal website and portfolio for [Médéric Hurier (Fmind)](https://www.fmind.dev/), publishing technical articles, daily tech news, server-rendered decision tools, and read-only agent and MCP endpoints.

## Principles

### Safety and markup trust

- **Validate at boundaries**: Parse external inputs with wrapped errors and assemble the immutable startup snapshot before serving.
- **Keep autoescaping**: Use `templ` autoescaping everywhere. Only validated startup HTML and guarded JSON-LD bypass escaping.
- **Keep MCP strict**: Reject unknown keys and invalid types on `/mcp` with no fallback defaults.

### Visual assets and design

- **Self-host all assets**: Serve light-only Google Sans/Code fonts (`scripts/build_fonts.py`), one content-addressed `/styles.css?v=<hash>` without inline `<style>`, and small nonce-authorized scripts.
- **Protect existing styling**: Existing shadows, gradients, hover motion, and Tailwind/DaisyUI styling are an approved exception to [DESIGN.md](https://github.com/fmind/theme/blob/main/DESIGN.md) (which governs new components).
- **Confirm visual changes**: Get owner approval with screenshots before changing layout, styles, or the home page.

### Content, contracts, and operations

- **Validate authored content**: Publish only validated `content/articles/<slug>.md` ([article](.agents/skills/article/SKILL.md)) and register decision tools in `internal/site/data.go:SitePages` ([site](.agents/skills/site/SKILL.md)).
- **Preserve CLI consumer endpoints**: `fmind` (`github.com/fmind/cli`) consumes `/api/profile`, `/api/news`, `/articles/<slug>.md`, and `/mcp`. Update and release `fmind` before renaming or removing them.
- **Keep analytics cookieless**: Emit aggregate cookieless pageviews only, and load GA4 exclusively on `www.fmind.dev` after explicit consent while keeping `/privacy` and CSP aligned.
- **Respect production controls**: Keep the scheduled scanner read-only ([SECURITY.md](SECURITY.md)), keep Cloud Run scale-to-zero unless authorized, and require deploy authority before pushing `main` (tags are immutable).
- **Keep scratch isolated**: Tasks write only to ignored paths (`tmp/`, `static/dist/`, `coverage.out`). Place ad hoc files in OS temp dirs.

## Commands

- **Fast loop**: `mise run build:css` once, then `go test -race ./internal/<pkg>`.
- **Format and offline checks**: `mise run format`, `mise run claims` (when changing specs under `claims/`), and `mise run check` (online scans run via `mise run vuln` and `mise run check:network`).
- **Targeted suites**: `mise run check:links`, `mise run test:browser:cross`, or `mise run test:lighthouse:local` when affected.
- **Offline gate**: `mise run all` (offline checks, CSS build, Go tests, and local binary build).
- **Full pre-deploy gate**: `mise run qualify` in the foreground with zero warnings (copy `mise.local.toml` with `IMAGE_PLATFORM = "linux/arm64"` into ARM64 worktrees so `build:image` avoids QEMU crashes).
- **Deploy**: Pushing `main` deploys production ([README](README.md#deployment)).

## Layout

- **`cmd/` & `internal/`**: HTTP server (`cmd/www`), ops CLI (`cmd/www-ops`), site content/news/discovery (`internal/site/`), decision tools (`internal/sites/`), `templ` views (`internal/templates/`), MCP server (`internal/mcpserver/`), HTTP routing/middleware (`internal/server/`), and ops checks (`internal/ops/`).
- **`claims/`, `tests/`, `content/`, & `assets/`**: Executable living specifications (`go-claims`), Playwright browser tests, authoritative articles and daily news, and source CSS/media locks.
- **`scripts/` & `infra/`**: Offline PEP 723 font/image builders (`scripts/build_*.py`, excluded from the runtime image) and OpenTofu GCP configuration.
- **`.agents/skills/` & policies**: Repo workflows (`article`, `news`, `site`, `www-infra`, `release`, `website-analytics`, `finops-analytics`), [README.md](README.md), and [SECURITY.md](SECURITY.md).
