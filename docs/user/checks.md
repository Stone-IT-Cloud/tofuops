# Check catalogue

This table lists every check `tofuops check` runs, its severity, the condition that fails it and the remediation to apply, so you can go from a finding ID to the next command.

The `SEC-*` checks (`SEC-001`, `SEC-002`, `SEC-004`, `SEC-005`) run only with `tofuops check --secrets`; without it they are skipped.

| ID | Severity | Condition | Remediation |
|----|----------|-----------|-------------|
| AWS-001 | FAIL | `sts:GetCallerIdentity` account ≠ `cfg.account_id` | use credentials for the configured account and re-run `tofuops check` |
| AWS-002 | WARN | caller ARN is the account root (`:root`) | assume an IAM role or use an IAM user instead of root credentials |
| BK-001 | FAIL | `HeadBucket` missing or `GetBucketLocation` ≠ `cfg.region` | run `tofuops setup` or fix `region` and `state.bucket` in `tofuops.yaml` |
| BK-002 | FAIL | versioning not `Enabled` | run `tofuops setup` |
| BK-003 | FAIL | no encryption present, algorithm mismatch with `state.sse`, or bucket key disabled | run `tofuops setup` |
| BK-004 | FAIL | any of the four public access block flags false or block absent | run `tofuops setup` |
| BK-005 | FAIL | ownership controls ≠ `BucketOwnerEnforced` | run `tofuops setup` |
| BK-006 | FAIL | bucket policy (after merge check) lacks the `TofuopsDenyInsecureTransport` statement with the current bucket ARNs | run `tofuops setup` |
| BK-007 | FAIL | lifecycle missing the noncurrent-expiration rule (≥90d) or the abort-MPU rule (≤7d) | run `tofuops setup` |
| BK-008 | WARN | bucket tags missing `managed-by=tofuops` | run `tofuops setup` |
| LK-001 | FAIL | `lock.mode == dynamodb` while repo `Backend.UseLockfile` is true | set `use_lockfile = false` in the backend block or set `lock.mode: s3` in `tofuops.yaml` |
| LK-002 | FAIL | configured DynamoDB table missing, not ACTIVE, PITR off, or deletion protection off | run `tofuops setup` |
| LK-003 | FAIL | `<state key>.tflock` present and older than 30 minutes (name it in the finding) | run `tofuops lock release --env <env> --confirm=<env>` |
| ST-001 | FAIL | state object missing for a configured env | apply the configuration or restore a backed-up state before running tofu |
| ST-002 | FAIL | state object empty (size 0) | restore a non-empty state version with `tofuops state restore` or re-apply the stack |
| ST-003 | WARN | first byte of the state object is `{` (not encrypted client-side) | enable the OpenTofu `encryption` block and migrate the state encryption |
| ST-004 | WARN | fewer than 2 versions on the state object (no recovery point) | run `tofuops setup` and apply again so versioning keeps a second version |
| KM-001 | FAIL | env KMS key missing, disabled or pending deletion | run `tofuops setup` |
| KM-002 | FAIL | env KMS key rotation disabled | run `tofuops setup` |
| KM-003 | FAIL | alias `<project>-tfstate-<env>` missing or pointing at another key | run `tofuops setup` |
| KM-004 | WARN | key policy does not reference the deploy role ARN | run `tofuops setup` |
| ID-001 | FAIL | GitHub OIDC provider missing (per config/discovery) or client id list lacks `sts.amazonaws.com` | run `tofuops setup` or set `github.oidc_provider_arn` in `tofuops.yaml` |
| ID-002 | FAIL | plan role missing, trust policy differs (normalised) from `backend.PlanTrust`, or inline policy differs from `backend.PlanRolePolicy` | run `tofuops setup` |
| ID-003 | FAIL | any `deploy-<env>` role missing, trust `sub` not exactly `repo:<org>/<repo>:environment:<env>`, or inline policy differs | run `tofuops setup` |
| ID-004 | FAIL | configured permissions boundary not attached to a deploy role | run `tofuops setup` |
| ID-005 | FAIL | plan or deploy role inline policy differs from the desired document (normalised JSON) | run `tofuops setup` |
| ID-006 | WARN | managed roles carry inline or attached policies that `tofuops` does not manage | remove or detach the foreign policy manually; `tofuops` never detaches it |
| IAM-001 | FAIL | `iam:SimulatePrincipalPolicy` reports one or more missing actions required by `tofuops setup` (or the caller cannot simulate, which warns) | grant the missing actions listed under Bootstrap permissions in docs/user/security.md#bootstrap-permissions |
| SEC-001 | FAIL | secret source unreachable (per `secrets.kind`; `none` skips) | fix the credentials or store configuration and run `tofuops setup` |
| SEC-002 | FAIL | a `sensitive = true` variable in `variables.tf` has no key in the stored payload (or GitHub environment list) | run `tofuops secrets add --env <env> --replace --from-file payload.json` |
| SEC-004 | FAIL | stored payload (`ssm`/`sm`) is not a JSON object, or `github` lacks the token needed to list names | fix the stored payload with `tofuops secrets add --env <env> --replace --from-file payload.json` or provide a GitHub token |
| SEC-005 | WARN | `github` environment lists secret names that are not declared sensitive (stale) | delete the stale GitHub environment secrets or declare the variables sensitive |
| REPO-001 | FAIL | `tf/state.tf` backend differs from config: `bucket`, `workspace_key_prefix` vs `state.prefix`, `use_lockfile` vs `lock.mode`, `encrypt` true, or backend is `remote`/`cloud` | edit the backend block of the repository to match `tofuops.yaml` |
| REPO-002 | FAIL | `required_version` not satisfiable by the running `tofu` version (e.g. `>= 1.15.8` against 1.13.x) | set `required_version` in `tf/providers.tf` to a range the running tofu satisfies |
| REPO-003 | WARN | `<tf_dir>/.terraform.lock.hcl` lacks `registry.opentofu.org` provider hashes | run `tofu providers lock` for the supported platforms |
| REPO-004 | WARN | repo `.gitignore` does not cover `*.tfstate`, `*.tfplan`, `*.auto.tfvars` literally or scoped to `tf_dir` | add `*.tfstate`, `*.tfplan` and `*.auto.tfvars` to `.gitignore`, literally or prefixed with `<tf_dir>/` |
| REPO-005 | FAIL | `envs/<env>.tfvars` missing, or `stack`/`env` attribute present and ≠ `<env>` | run `tofuops env scaffold --env <env>` or fix the `stack` value |
| REPO-006 | FAIL | `tofu` binary missing or older than `repo.min_tofu_version` | install OpenTofu matching `repo.min_tofu_version` and re-run `tofuops check` |
| REPO-007 | WARN | plan file older than 24h under `.tofuops/plans/` | delete the stale plan files or re-run `tofuops run plan` |
| REPO-008 | WARN | `.pre-commit-config.yaml` missing or differs from the embedded template | tofuops precommit install --repo . |
| REPO-009 | WARN | parsed repo has no `encryption { state … plan … }` block | add an `encryption { state { … } plan { … } }` block to the repository |
| AUD-001 | FAIL | audit log path not writable (`audit.Probe`) | set `TOFUOPS_AUDIT_LOG` to a writable path or fix the audit log permissions |
