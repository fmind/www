---
name: release
description: Cut and verify an authorized www.fmind.dev semver release through Cloud Run, GitHub, and MCP Registry.
license: MIT
metadata:
  kind: task
  author: Médéric HURIER (Fmind)
  source: github.com/fmind/www/tree/main/.agents/skills/release
  created: "2026-08-02"
  updated: "2026-11-29"
---

# Release

Repo-specific checklist for **explicitly authorized** `www.fmind.dev` releases; deploy-only runs follow [README deployment](../../../README.md#deployment) without tagging, and generic versioning lives in global `git-delivery` (`release`).

## Workflow

1. **Reconcile infra and gate locally**: apply any `infra/` changes via [www-infra](../www-infra/SKILL.md), then pass `mise run all`, `mise run check:links`, and relevant browser/Lighthouse checks with zero warnings.
1. **Bump metadata and changelog**: run `uv version X.Y.Z` (`pyproject.toml` + `uv.lock`), update `server.json`, and prepend `CHANGELOG.md` once (`mise exec -- git-cliff --config ~/.config/git-cliff/cliff.toml --unreleased --tag vX.Y.Z --prepend CHANGELOG.md`; never `-o CHANGELOG.md`, which restores redacted history).
1. **Deploy and qualify production**: commit `chore(release): vX.Y.Z`, push `main`, watch `deploy.yml` on exact `HEAD`, inspect Cloud Run error logs, probe apex DNS/TLS/redirect + `mta-sts.fmind.dev/.well-known/mta-sts.txt` + `/agents`, `/llms.txt`, `/sitemap.xml`, feeds, and dispatch `gh workflow run quality.yml -f target=production` (fix forward on failure; CI never auto-rolls back).
1. **Tag and publish GitHub Release**: push annotated `vX.Y.Z` without `--force`, run `gh release create vX.Y.Z --verify-tag --notes-file <temp>`, verify, and delete `<temp>`.
1. **Publish MCP Registry**: run `mise install --locked github:modelcontextprotocol/registry`, `mise exec -- mcp-publisher validate server.json`, `MCP_GITHUB_TOKEN="$(gh auth token)" mise exec -- mcp-publisher login github`, and `mise exec -- mcp-publisher publish server.json`. Confirm the [latest registry entry](https://registry.modelcontextprotocol.io/v0.1/servers/io.github.fmind%2Fportfolio/versions/latest) and skill digest match live output.
