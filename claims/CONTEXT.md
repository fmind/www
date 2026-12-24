# Context & Operational Budgets

Agreed defaults, non-goals, and operational budgets for `www` that sit alongside the executable specs in [README.md](README.md). Fast HTTP, security, MCP, and content invariants live in the generated claim files; browser journeys, Lighthouse audits, and Cloud Run infrastructure budgets live here and in dedicated qualification suites.

## Operational Budgets & Defaults

| Setting                   | Value                                                                      | Where verified                                                                |
| ------------------------- | -------------------------------------------------------------------------- | ----------------------------------------------------------------------------- |
| Canonical origin          | `https://www.fmind.dev` (`fmind.dev` redirects 301; `mta-sts` isolated)    | Claim (`HTTP-HOSTS`), unit (`internal/server/server_test.go`)                 |
| Security headers & CSP    | Strict per-request nonce CSP, HSTS preload, `X-Frame-Options: DENY`        | Claim (`HTTP-HEADERS`), unit (`internal/server/server_test.go`)               |
| Security contact          | `mailto:github@fmind.dev` on `/security.txt` and `/.well-known/security.txt` | Claim (`HTTP-POLICY`), `SECURITY.md`                                          |
| Analytics telemetry       | Cookieless aggregate HTML GET logs only; zero cookies, IPs, or raw UAs     | Claim (`HTTP-ANALYTICS`), `/privacy`                                          |
| MCP transport             | POST-only Streamable HTTP at `/mcp`, 1 MiB body cap, strict arg decoding   | Claims (`MCP-TRANSPORT`, `MCP-STRICT`, `MCP-TOOLS`)                           |
| Static asset confinement  | `os.Root` anchored under `static/`; versioned `/styles.css?v=<hash>`       | Claim (`HTTP-POLICY`), unit (`internal/server/server_test.go`)                |
| Cloud Run runtime budget  | `min=0`, `max=5`, `1` CPU, `256 MiB`, concurrency `64`, `30s` timeout      | OpenTofu (`infra/`), `mise run check:tofu`                                    |
| Lighthouse portfolio gate | `100` (`1.0`) in all five categories across 9 core pages (desktop/mobile)  | Qualification (`mise run test:lighthouse:local`, `quality.yml`)               |
| Go runtime floor          | `>= 1.27` (single binary with precompiled `templ` + self-hosted assets)    | Module metadata (`go.mod`, `Dockerfile`, `mise.toml`)                         |

## Scope & Non-Goals

- **No database or runtime CDN**: Articles, news, feeds, schemas, and precompressed snapshots assemble once into an immutable startup graph.
- **No client framework**: Pages render server-side with `templ` autoescaping, self-hosted WOFF2 fonts, and minimal nonce-authorized scripts.
- **Read-only public agent surface**: `/mcp`, `/api/profile`, `/api/news`, `/llms.txt`, and Markdown endpoints expose published data only and never mutate state.
