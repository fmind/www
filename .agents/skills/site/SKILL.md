---
name: site
description: Build source-backed decision tools under /sites/ with server-owned Go formulas and MCP parity.
---

# Decision Pages

Build inside the existing Go/`templ` app with Go as the sole formula owner.

Keep tools minimal: few inputs, one headline answer, all sections open (no `<details>`), setup notes directly above "Method and limitations", and shared API rates from `internal/sites/catalog_apis.go:APIBaselines`.

## Workflow

### 1. Snapshot sources and register

- Verify prices, licenses, and recipes against primary sources.
- Store dated immutable snapshots under `internal/sites/`, separating sourced facts from editable assumptions.
- Add the page to `internal/site/data.go:SitePages` and wire `internal/server/routes.go`, `internal/mcpserver/tools.go`, and `internal/templates/`.

### 2. Implement formulas in Go

- Keep formulas in `internal/sites/` and round up whole billable resources.
- Reject non-finite or out-of-range inputs (HTML shows validation notices on fallback defaults, and MCP fails closed).
- Keep LLM hosting modules at root and independent tools in subpackages or dedicated files (`mcp_context_cost`).
- Frame reference token counts as estimates rather than provider billing.

### 3. Templates and verification

- Use `internal/templates/` components and native GET forms (JS is progressive enhancement only).
- Surface assumptions, units, snapshot dates, capacity limits, and pilot gates.
- Test math, invalid inputs, routes, 404s, metadata, discovery, keyboard/no-JS use, mobile/desktop reflow, and forced light mode.
- Pass `mise run qualify`.

## Boundaries

- Keep assets self-hosted inside the trusted-markup boundary.
- Add no client formula copies, runtime CDNs, tracking, or microsites.
