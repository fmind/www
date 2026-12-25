---
name: www-infra
description: Change www.fmind.dev GCP resources under infra/ with OpenTofu while preserving state, cost, and WIF gates.
---

# Infrastructure

`infra/` owns Cloud Run, custom domain mappings, Artifact Registry, keyless CI identities, monitoring, billing budget/export, and aggregate analytics (`gs://www-fmind-dev-tfstate/infra/state`).

The bootstrap bucket and the dedicated `fmind.dev` Cloud DNS zone live outside this repository.

CI owns the serving image and traffic while OpenTofu ignores both, so keep resource addresses stable.

## Workflow

### 1. Check invariants and run local gates

- Preserve scale-to-zero and limits in [README](../../../README.md#deployment) (enforced by `infra/tests/website.tftest.hcl`) unless the owner authorizes changes.
- Pass `mise run qualify` (runs backend-free `check:tofu` in `tmp/tofu-check` with `tflint` and mocked plan tests, needing no cloud credentials).

### 2. Pin identity and review a saved plan

- Verify the active account and pin `www-fmind-dev`, `europe-west1`, and quota project.
- Export `TF_VAR_billing_account` from `gcloud billing projects describe www-fmind-dev` and preserve `TF_VAR_budget_shared_project_numbers` and off-domain `TF_VAR_fallback_notification_email` in `mise.local.toml`.
- Never commit or print billing values or private fallback email addresses.
- Write the plan to an OS temp directory and inspect every action (provider bumps require a no-op or explained plan).
- Stop on unexpected replacement, deletion, IAM expansion, or spend.

### 3. Resolve CI revision conflicts

- If a template change hits `409 Revision named ... with different configuration already exists`, temporarily drop `template[0].revision` from `ignore_changes`.
- Verify the saved plan shows only the intended diff plus `revision -> null`, apply it, restore `ignore_changes`, and verify a no-op plan.

### 4. Apply and verify

- Apply only the reviewed plan within owner authorization.
- Read back state, readiness, traffic, scaling, IAM, and logs, then delete temp plan files.

```bash
plan="$(mktemp "${TMPDIR:-/tmp}/www-infra.XXXXXX.tfplan")" && chmod 600 "$plan"
tofu -chdir=infra init -input=false
tofu -chdir=infra plan -input=false -out="$plan"
tofu -chdir=infra show "$plan"
tofu -chdir=infra apply "$plan"
rm -f "$plan"
```

## Security and Retention

- See [SECURITY.md](../../../SECURITY.md#data-and-recovery) for state-bucket recovery checks and WIF trust rules.
- Each SA trusts one workflow via `attribute.workflow_ref` (`deploy.yml` or `security.yml`).
- Apply WIF updates before renaming workflows while no run is active, and never create SA keys.
- Template applies create no-traffic revisions until the next CI deploy promotes a verified image.
- Registry cleanup retains at least 30 versions and 30 days for rollback.
- Refs: [OpenTofu CLI](https://opentofu.org/docs/cli/) and [Cloud Run scaling](https://docs.cloud.google.com/run/docs/configuring/min-instances).
