# Changelog

All notable changes to this project are documented in this file. The format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/) and the project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html). Versions are released automatically on every merge to `main`: the release notes are generated from the commit history, while this file is curated manually for milestones.

## [Unreleased]

### Added

- `tofuops setup`: idempotent reconciliation of the S3 state bucket (versioning, encryption, public access block, ownership, bucket policy, lifecycle, tags), one KMS key and alias per environment, the GitHub OIDC provider, the plan and deploy IAM roles and the optional DynamoDB lock table, with a dry run, a concurrency lock, account and region guards and a machine-readable action report.
- `tofuops check`: the read-only check catalogue (`AWS-*`, `BK-*`, `LK-*`, `ST-*`, `KM-*`, `ID-*`, `SEC-*`, `REPO-*`, `AUD-001`), text and JSON reporting, `--list [--markdown]` and the generated `docs/user/checks.md`.
- `tofuops check --drift`: read-only detailed-exitcode plan per environment without writing a plan file, a per-resource drift report (`add`, `change`, `destroy`, `replace`, `resources`) as a JSON array with one block per environment, exit 3 on drift, the action `drift` input and a documented scheduled drift workflow template.
- `tofuops run plan` and `tofuops run apply`: guarded OpenTofu execution behind the environment and tfvars guard, plan hash binding through the audit log, the destroy gate, typed approval for destructive applies and an automatic pre-apply state backup.
- `tofuops state backup`, `state list` and `state restore`: fail-closed backups with manifests, version listing and guarded state restoration.
- `tofuops lock status` and `lock release`: S3 lock inspection with stale detection and guarded lock release backed up before deletion.
- `tofuops secrets add`, `secrets list` and `env exec`: one JSON payload per environment stored in SSM, Secrets Manager or GitHub environment secrets, with merge, replace, dry run, write-only rotation and `TF_VAR_*` child environments.
- `tofuops env scaffold`: environment tfvars skeleton generated from the repository variables without values for sensitive variables.
- `tofuops import audit` and `import generate`: read-only discovery, deterministic matching with confidence and evidence, and import block rendering that comments entries needing review.
- `tofuops precommit install` and `precommit template`: the embedded shared pre-commit template with pinned hook revisions and git hook installation.
- `tofuops teardown`: full version backup, then guarded deletion of the state versions and the bucket.
- The complete documentation set under `docs/` (`docs/user/`, `docs/developer/`, `docs/adr/`), `CONTRIBUTING.md`, `SECURITY.md`, `AGENTS.md`, `CODEOWNERS` and the documentation-drift gates in `internal/docscheck`.
- The published composite GitHub Action (`action.yml` at the repository root) that wraps `tofuops check --json`, `tofuops run plan` and an opt-in `plan-apply`, never passes `-auto-approve`, never accepts AWS credentials and never handles secret values, with the moving major tag (`v1` for the latest `v1.x.y`) published by the release pipeline and the usage guide in `docs/user/github-action.md`.
- CI `docs` job and the pre-commit `docs-gate` hook that fail a pull request when a document drifts from the binary.
- `tofuops setup` fills the audit record `actions` field with one `<verb> <step> <resource>` entry per reported action in report order, including the planned actions of a dry run and the completed actions plus the `failed` entry of a failed run, without recording any detail or secret value.
- `tofuops run plan` and `tofuops run apply` stream the complete raw OpenTofu stdout and stderr in text mode before their summary lines, expose an agent-ready `--json` document with `ok`, optional `error`, parsed `diagnostics` and raw `output` (also on tofu failures), and parse OpenTofu `Error:`/`Warning:` blocks in `internal/runner/diagnostics.go`.
- `deploy.extra_deploy_managed_policy_arns` in `tofuops.yaml`: extra managed policies attached only to the deploy roles (`<project>-tofu-deploy-<env>`), while `deploy.extra_managed_policy_arns` keeps applying to both roles; `tofuops setup` attaches each role's declared set and `ID-006` compares each role against its own expected set so configured attachments are not reported as foreign.

### Changed

- Configuration is validated by `tofuops.yaml` schema version 1 with unknown fields rejected and derived names owned by `internal/config`.
- `run plan` and `run apply` tofu failure messages report the parsed diagnostic summaries instead of only the trimmed stderr tail, keeping exit code 4; `--json` keeps raw tofu output off stdout and inside the document.
- Every JSON document carries `"schema_version": 1` and `--json` never changes the exit code.
- The Gemini code review action is pinned to v1.8.2 (`367db566763cdbd187af5f81443c524b85740ac2`), which fixes unparseable reviews.

### Fixed

- `tofuops` accepts AWS-managed policy ARNs whose account field is the literal `aws` (`arn:aws:iam::aws:policy/AdministratorAccess`, `arn:aws:iam::aws:policy/service-role/...`, and the `aws-cn`/`aws-us-gov` partitions) in `deploy.permissions_boundary_arn`, `deploy.extra_managed_policy_arns` and `deploy.extra_deploy_managed_policy_arns`, while placeholders and malformed ARNs are still rejected with the same message shape.
- `ST-004` counts the live versions of the state object again: `aws-sdk-go-v2/service/s3` v1.119.0 mis-parses a `ListObjectVersions` response that interleaves `Version` and `DeleteMarker` elements (it keeps only the last of each, so the state key looked like it had zero versions); the module is pinned to v1.118.1 and a stub-transport regression test guards the SDK parse path.
- `tofuops run plan` and `tofuops run apply` run `tofu workspace select <env>` without `TF_WORKSPACE`, so OpenTofu no longer rejects the workspace step with the override error; `plan`, `show`, `apply` and `version` keep `TF_WORKSPACE=<env>`.
- `tofuops setup` retries `kms:PutKeyPolicy` with a bounded exponential backoff only when AWS answers `MalformedPolicyDocumentException` naming invalid principals, covering IAM eventual consistency right after role creation; every other KMS error is attempted once.
- `tofuops env scaffold --config` writes the `state_kms_key_arn` placeholder only when the repository declares a variable with that name, so `tofu` no longer warns about an undeclared variable.
- `REPO-003` reads `.terraform.lock.hcl` from `<tf_dir>` instead of the repository root, so a lock file under `tf/` with `registry.opentofu.org` hashes satisfies the check.
- `REPO-004` accepts `*.tfstate`, `*.tfplan` and `*.auto.tfvars` in `.gitignore` literally or scoped to the configured `tf_dir`, such as `tf/*.auto.tfvars`.
- Secret payload keys are canonicalized to the declared sensitive variable names case-insensitively in `secrets add` and when the loader exports `TF_VAR_*`; colliding keys with different values fail with exit 2, unknown keys state the declared-name rule, and the secret documentation uses lowercase examples.
- `NormalizePolicy` canonicalizes policy statement elements, principal members, condition values, `Statement` object versus one-element array and statement order (by `Sid` then canonical JSON), so `tofuops setup` and `tofuops check` compare an AWS-round-tripped policy equal and `setup` no longer rewrites an identical policy.
- `tofuops setup` reuses an existing GitHub Actions OIDC provider by comparing the normalized URL (scheme, case and trailing slash ignored), so a provider created outside tofuops no longer fails with `EntityAlreadyExists`; `check` uses the same normalized comparison.
- `tofuops setup` no longer reads `state_kms_key_arn` from the env tfvars and refuses an invalid KMS key identifier with exit 2 naming the value. For `state.sse: aws:kms`, it creates the per-environment key and alias before setting the bucket default encryption to the environment alias ARN, converging a fresh account in one run, and writes the setup lock object with explicit `AES256` server-side encryption so a bucket whose default encryption points at a nonexistent key can still be locked and repaired.
- Release tag publication retries a rejected push and never reuses a tag that points at another commit.
- `run apply` refuses a plan whose SHA-256 is not recorded by a `run plan` of the same environment instead of applying a modified or stale plan file.
- The release workflow is bound to the verified commit of the successful CI run, so a moving `main` tip cannot change what is tagged.

### Security

- Destructive operations live only behind the approval gate of `internal/state/approval.go`: typed confirmation plus `TOFUOPS_ALLOW_DESTROY=1` for non-interactive runs, a backup first and fail-closed behaviour when the backup fails.
- `setup`, `check`, `import`, `secrets list`, `state list` and `lock status` issue no mutating AWS call, and `setup` contains no delete call except the release of its own lock object.
- Secret values never appear in stdout, stderr, the audit log or an error message; only key names, store kind, environment and action are recorded.
- The guard checks the environment against the repository tfvars file, the declared backend lock mode, the state object and the forbidden tofu arguments before any `tofu` process starts.
