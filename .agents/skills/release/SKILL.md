---
name: release
description: Cut and verify an authorized www.fmind.dev semver release through Cloud Run, GitHub, and MCP Registry.
---

# Release

Repo-specific checklist for **explicitly authorized** `www.fmind.dev` releases; deploy-only runs follow [README deployment](../../../README.md#deployment) without tagging, and generic versioning lives in global `git-delivery` (`release`).

## Workflow

1. **Reconcile infra and gate locally**: apply any `infra/` changes via [www-infra](../www-infra/SKILL.md), then pass `mise run qualify`, `mise run check:links`, and relevant browser/Lighthouse checks with zero warnings.
1. **Bump metadata**: update the version `X.Y.Z` in `server.json` (`mise.toml` `build:binary` and `Dockerfile` derive it via `www-ops version`; publish release notes on GitHub Releases rather than a tracked `CHANGELOG.md`).
1. **Deploy and qualify production**: commit `chore(release): vX.Y.Z`, push `main`, watch `deploy.yml` on exact `HEAD`, inspect Cloud Run error logs, probe apex DNS/TLS/redirect + `mta-sts.fmind.dev/.well-known/mta-sts.txt` + `/agents`, `/llms.txt`, `/sitemap.xml`, feeds, and dispatch `gh workflow run quality.yml -f target=production` (fix forward on failure; CI never auto-rolls back).
1. **Tag and publish GitHub Release**: push annotated `vX.Y.Z` without `--force`, run `gh release create vX.Y.Z --verify-tag --notes-file <temp>`, verify, and delete `<temp>`.
1. **Publish MCP Registry**: store a GitHub Fine-grained PAT (Public Repositories read-only, zero extra permissions) in `with-secret --set MCP_GITHUB_TOKEN` (`gh auth token` returns a `gho_` OAuth token rejected with HTTP 401), then run `go run github.com/modelcontextprotocol/registry/cmd/publisher@latest validate server.json`, `with-secret MCP_GITHUB_TOKEN -- go run github.com/modelcontextprotocol/registry/cmd/publisher@latest login github`, and `go run github.com/modelcontextprotocol/registry/cmd/publisher@latest publish server.json`. Confirm the [latest registry entry](https://registry.modelcontextprotocol.io/v0.1/servers/io.github.fmind%2Fportfolio/versions/latest) and skill digest match live output.
