---
name: release
description: Cut and verify an authorized www.fmind.dev semver release through Cloud Run, GitHub, and MCP Registry.
---

# Release

Repo-specific checklist for **explicitly authorized** `www.fmind.dev` releases.

Deploy-only runs follow [README deployment](../../../README.md#deployment) without tagging, and generic versioning lives in global `git-delivery` (`release`).

## Workflow

### 1. Reconcile infra and gate locally

- Apply any `infra/` changes via [www-infra](../www-infra/SKILL.md).
- Pass `mise run qualify`, `mise run check:links`, and relevant browser and Lighthouse checks with zero warnings.

### 2. Bump metadata

- Update version `X.Y.Z` in `server.json` (`mise.toml` `build` and `Dockerfile` derive it via `www-ops version`).
- Publish release notes on GitHub Releases rather than a tracked `CHANGELOG.md`.

### 3. Deploy and qualify production

- Commit `chore(release): vX.Y.Z`, push `main`, and watch `deploy.yml` on exact `HEAD`.
- Inspect Cloud Run error logs.
- Probe apex DNS, TLS, redirect, `mta-sts.fmind.dev/.well-known/mta-sts.txt`, `/agents`, `/llms.txt`, `/sitemap.xml`, and feeds.
- Dispatch `gh workflow run quality.yml -f target=production` and fix forward on failure (CI never auto-rolls back).

### 4. Tag and publish GitHub Release

- Push annotated `vX.Y.Z` without `--force`.
- Run `gh release create vX.Y.Z --verify-tag --notes-file <temp>`, verify the release, and delete `<temp>`.

### 5. Publish MCP Registry

- Store a GitHub Fine-grained PAT (Public Repositories read-only, zero extra permissions) in `dot secret --set MCP_GITHUB_TOKEN` (`gh auth token` returns a `gho_` token rejected with HTTP 401).
- Verify the pinned `publisher` release tag before bumping it across these commands.
- Validate: `go run github.com/modelcontextprotocol/registry/cmd/publisher@v1.8.42 validate server.json`.
- Login: `dot secret MCP_GITHUB_TOKEN -- go run github.com/modelcontextprotocol/registry/cmd/publisher@v1.8.42 login github`.
- Publish: `go run github.com/modelcontextprotocol/registry/cmd/publisher@v1.8.42 publish server.json`.
- Confirm the [latest registry entry](https://registry.modelcontextprotocol.io/v0.1/servers/io.github.fmind%2Fportfolio/versions/latest) and skill digest match live output.
