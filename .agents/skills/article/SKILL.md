---
name: article
description: Publish, revise, or retire www.fmind.dev articles under content/articles/.
---

# Articles

`content/articles/<slug>.md` is authoritative.

Publish, revise, or retire articles only with owner authorization.

## Workflow

### 1. Validate frontmatter and markdown

- Match the filename and `slug`.
- Require quoted ISO string dates (`YYYY-MM-DD`) and boolean `draft`.
- Reject unknown keys, including retired `canonical` and `syndicated`.
- Start the body with the cover image and descriptive alt text (reused for social cards and JSON-LD captions).
- Use unique tags from `internal/site/tags.go` (new tags need a matching CSS rule and at least 1 article).
- Use language-tagged code fences.

### 2. Build and verify media

- Keep source images near 2.4MP, upright without EXIF rotation, with case-insensitively unique stems per folder (`<stem>-<width>.webp`).
- Use static `cover.{webp,gif,png,jpg,jpeg}` for covers and keep other animated sources at most 800px wide.
- Place body images and MP4s under `/static/img/articles/` with non-empty alt text.
- Run `mise run build:images` and commit derivatives plus `assets/image-derivatives.json` (`mise run check` verifies hashes and recipes read-only).

### 3. Inspect layout and diagrams

- Check both desktop and mobile viewports.
- Confirm figures fit the 1280px column without horizontal scroll, with diagram labels at least 12px and height at most 1300px.
- Fix unreadable diagrams at source.

### 4. Run gates and release

- Pass `mise run qualify` and `mise run check:links` locally, and run `vale content/articles/<slug>.md` as an optional host prose check when installed (add only legitimate exceptions to `.typos.toml`).
- Follow [release](../release/SKILL.md) when authorized.

## Rendering Behavior

- `internal/site/markdown.go` disables raw HTML and normalizes section anchors.
- It folds a following paragraph into `<figcaption>` only when it matches image alt text.
- It keeps `FigureSizes` aligned with CSS and exposes H2 rail navigation at `>=1920px` when at least 2 H2s exist (verify long labels and no-JS links).
