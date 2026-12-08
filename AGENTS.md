# AGENTS.md

Personal website and portfolio for [Médéric Hurier (Fmind)](https://www.fmind.dev/), publishing technical articles, daily tech news, server-rendered decision tools, and read-only agent/MCP endpoints. Built with Python, Litestar, strict Jinja, Tailwind CSS, DaisyUI, Granian, Playwright, and OpenTofu on Cloud Run, with no JS framework, Node app, database, or runtime CDN.

## Principles

- **Boundary validation and markup trust**: Parse external inputs with chained errors and build the startup snapshot once before serving. Keep Jinja `StrictUndefined` and autoescape; only `rendering.py` trusts validated HTML or guarded JSON-LD.
- **Self-hosted visual assets**: Keep light-only self-hosted Google Sans/Code fonts (`scripts/build_fonts.py`), one content-addressed `/styles.css?v=<hash>` without inline `<style>`, and small nonce-authorized scripts. Existing shadows, gradients, hover motion, and Tailwind/DaisyUI styling are an approved exception to [DESIGN.md](https://github.com/fmind/theme/blob/main/DESIGN.md) (which governs new components); get owner approval with screenshots before changing layout, styles, or the home page.
- **Content, tools, and CLI contract**: Publish only validated `content/articles/<slug>.md` ([article](.agents/skills/article/SKILL.md)); register decision tools in `data.py:SITE_PAGES` ([site](.agents/skills/site/SKILL.md)); MCP rejects unknown keys with no fallback defaults. PyPI `fmind` (`github.com/fmind/cli`) consumes `/api/profile`, `/api/news`, `/articles/<slug>.md`, and `/mcp`; update and release `fmind` before renaming or removing them.
- **Analytics, security, and capacity**: Keep first-party analytics cookieless and aggregate; load GA4 only on `www.fmind.dev` after explicit consent, keeping `/privacy` and CSP aligned. Keep the scheduled scanner read-only ([SECURITY.md](SECURITY.md)), keep Cloud Run scale-to-zero unless authorized, and require deploy authority before pushing `main` (which deploys production; tags are immutable).
- **Scratch hygiene**: Tasks write only to ignored paths (`tmp/`, `static/dist/`, `.coverage`); put ad hoc files in OS temp dirs.

## Commands

- **Fast loop**: `mise run build:css` once, then `uv run --locked pytest tests/<file>.py`; run `mise run format` to format sources, and `check:links`, `test:browser:cross`, or `test:lighthouse:local` when affected.
- **Full gate**: `mise run all` with zero warnings in the foreground (background runs can OOM; copy `mise.local.toml` with `IMAGE_PLATFORM = "linux/arm64"` into ARM64 worktrees so `build:image` avoids QEMU crashes).
- **Deploy**: Pushing `main` deploys production ([README](README.md#deployment)).

## Layout

- **`src/www/` & `tests/`**: Litestar app, content/news engines, rendering/templates, decision tools (`sites/`), packaged visitor skill (`agent_skills/`), and automated tests.
- **`content/` & `assets/`**: Authoritative articles, daily news, private portrait masters, and source CSS/media.
- **`scripts/` & `infra/`**: Asset generators (excluded from runtime image) and OpenTofu GCP config.
- **`.agents/skills/` & policies**: Repo workflows (`article`, `news`, `site`, `www-infra`, `release`, `website-analytics`, `finops-analytics`), [README.md](README.md), and [SECURITY.md](SECURITY.md).
