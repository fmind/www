# Security

Report vulnerabilities privately through GitHub's Security tab ("Report a vulnerability") or [github@fmind.dev](mailto:github@fmind.dev) with the affected URL or commit, reproduction, and impact. Never include credentials or visitor data in public issues.

## Release policy

CI deployment and manual `mise run deploy` enforce identical gates before Cloud Run routes traffic ([README](README.md#deployment)): fixable HIGH/CRITICAL vulnerabilities and secrets block rollout. The deploy job holds the Workload Identity token and reads no BuildKit or Trivy cache writable by other jobs.

Weekly [`security.yml`](.github/workflows/security.yml) scans every serving or tagged revision digest via a separate read-only identity and retains unfiltered HIGH/CRITICAL advisory artifacts for 30 days. `trivy.yaml` blocks fixable findings (`ignore-unfixed: true`) while [`.trivyignore.yaml`](.trivyignore.yaml) records path-scoped exceptions (`DS-0026` on `Dockerfile`, since Cloud Run ignores `HEALTHCHECK` and probes `/health` via `infra/cloud_run.tf`, plus expiring dev-tool lockfile waivers that never apply to production images). Never add unexplained ignores or silence scanners.

## Data and recovery

Analytics omit visitor identifiers (180-day expiry). Private Cloud Run logs may hold IPs, user agents, and full URLs with a 30-day expiry ([README](README.md#analytics-and-privacy)). Portrait masters stay private ([AGENTS.md](AGENTS.md#principles)): `build:portrait` strips EXIF/XMP/comments while keeping orientation and ICC profiles, verified across download URLs and `/connect.vcf`.

`gs://www-fmind-dev-tfstate` is private, versioned, and enforces public-access prevention and uniform bucket-level access. Reverify after migration or recovery. Keep Workload Identity Federation keyless, separate runtime/scanner/deployer roles, and retain the prior qualified digest for rollback. WIF accepts only `main` tokens from GitHub-hosted runners matching numeric repo/owner IDs, and binds each service account to one workflow (`deploy.yml` for deployer, `security.yml` for read-only scanner).
