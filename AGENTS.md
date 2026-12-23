# AGENTS.md

Personal website and portfolio for [Médéric Hurier (Fmind)](https://www.fmind.dev/), publishing technical articles, daily tech news, server-rendered decision tools, and read-only agent/MCP endpoints. Built with Go, `net/http`, `templ`, Tailwind CSS, DaisyUI, `urfave/cli/v3`, `gotestsum`, Playwright, and OpenTofu on Cloud Run, with no JS framework, Node app, database, or runtime CDN.

## Principles

- **Boundary validation and markup trust**: Parse external inputs with wrapped errors and build the startup snapshot once before serving. Keep `templ` autoescaping; only validated HTML and guarded JSON-LD bypass escaping.
- **Self-hosted visual assets**: Keep light-only self-hosted Google Sans/Code fonts (`scripts/build_fonts.py`), one content-addressed `/styles.css?v=<hash>` without inline `<style>`, and small nonce-authorized scripts. Existing shadows, gradients, hover motion, and Tailwind/DaisyUI styling are an approved exception to [DESIGN.md](https://github.com/fmind/theme/blob/main/DESIGN.md) (which governs new components); get owner approval with screenshots before changing layout, styles, or the home page.
- **Content, tools, and CLI contract**: Publish only validated `content/articles/<slug>.md` ([article](.agents/skills/article/SKILL.md)); register decision tools in `internal/site/data.go:SitePages` ([site](.agents/skills/site/SKILL.md)); MCP rejects unknown keys with no fallback defaults. PyPI `fmind` (`github.com/fmind/cli`) consumes `/api/profile`, `/api/news`, `/articles/<slug>.md`, and `/mcp`; update and release `fmind` before renaming or removing them.
- **Analytics, security, and capacity**: Keep first-party analytics cookieless and aggregate; load GA4 only on `www.fmind.dev` after explicit consent, keeping `/privacy` and CSP aligned. Keep the scheduled scanner read-only ([SECURITY.md](SECURITY.md)), keep Cloud Run scale-to-zero unless authorized, and require deploy authority before pushing `main` (which deploys production; tags are immutable).
- **Scratch hygiene**: Tasks write only to ignored paths (`tmp/`, `static/dist/`, `coverage.out`); put ad hoc files in OS temp dirs.

## Commands

- **Fast loop**: `mise run build:css` once, then `go test -race ./internal/<pkg>`; run `mise run format` to format sources, and `check:links`, `test:browser:cross`, or `test:lighthouse:local` when affected.
- **Full gate**: `mise run all` with zero warnings in the foreground (background runs can OOM; copy `mise.local.toml` with `IMAGE_PLATFORM = "linux/arm64"` into ARM64 worktrees so `build:image` avoids QEMU crashes).
- **Deploy**: Pushing `main` deploys production ([README](README.md#deployment)).

## Layout

- **`cmd/` & `internal/`**: Go server (`cmd/www`), ops CLI (`cmd/www-ops`), content/news/discovery engines (`internal/site/`), decision tools (`internal/sites/`), `templ` views (`internal/templates/`), MCP server (`internal/mcpserver/`), HTTP server (`internal/server/`), and ops checks (`internal/ops/`).
- **`tests/`, `content/`, & `assets/`**: Playwright browser tests, authoritative articles and daily news, private portrait masters, and source CSS/media.
- **`scripts/` & `infra/`**: Standalone PEP 723 font/image builders (`build_fonts.py`, `build_images.py`, `build_branding.py`, `build_portrait.py`; excluded from runtime image) and OpenTofu GCP config.
- **`.agents/skills/` & policies**: Repo workflows (`article`, `news`, `site`, `www-infra`, `release`, `website-analytics`, `finops-analytics`), [README.md](README.md), and [SECURITY.md](SECURITY.md).
