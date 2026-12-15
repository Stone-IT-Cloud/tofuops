# Commands

This manual lists every `tofuops` command, its flags, its exit codes and the JSON document it prints with `--json`, so you can drive the binary from a terminal or from a pipeline.

## Shared behaviour

- Every command accepts `--json`. With `--json`, stdout carries exactly one JSON document and nothing else; progress, warnings and human logs go to stderr. `--json` never changes the exit code.
- Every JSON document carries `"schema_version": 1`.
- When a command fails while `--json` is active, stdout still carries exactly one document, the error form `{"schema_version":1,"error":"..."}`, and the exit code stays the same as in text mode.
- `tofuops --help` (or `tofuops -h`) lists every command with a one-line description and exits 0; `tofuops <command> --help` lists the flags of one command. Help never hides a real error: `tofuops version --help --nope` reports the unknown flag and exits 2.
- An unknown command prints `unknown command "<name>"` plus usage to stderr and exits 2.

## Exit codes

| Code | Meaning |
|------|---------|
| 0 | ok |
| 1 | findings / check FAIL |
| 2 | config, usage, validation or guard error |
| 3 | drift or destroy detected in a plan or `check --drift` report |
| 4 | AWS / IO / network error |

## Environment variables

| Variable | Used by | Default | Effect |
|----------|---------|---------|--------|
| `TOFUOPS_ENV` | `run plan`, `run apply` | unset | Environment name used when `--env` is omitted; `--env` always wins. It must be one of the configured `envs`. |
| `TOFU_TFVARS_FILE` | `check --drift --env`, `run plan`, `run apply` | unset | Mandatory repository tfvars file `tf/envs/<env>.tfvars`; never defaulted. `check --drift` without `--env` derives each environment's repository tfvars path and still validates it through the guard. |
| `TOFUOPS_ALLOW_DESTROY` | `state restore`, `lock release`, `teardown`, destructive `run apply` | unset | Set to `1` to approve a destructive run in a non-interactive shell, together with a matching `--confirm=<resource>`. |
| `TOFUOPS_AUDIT_LOG` | every command that records an audit entry | `$XDG_STATE_HOME/tofuops/audit.jsonl`, else `~/.local/state/tofuops/audit.jsonl` (`%LOCALAPPDATA%\tofuops\audit.jsonl` on Windows) | Path of the append-only JSONL audit log. When set to `-`, one JSON object per line streams to stdout, or to stderr when the command runs with `--json` so stdout stays exactly one JSON document; the stream sink needs no filesystem access. |
| `TOFUOPS_BACKUP_DIR` | `state backup`, `state restore`, `lock release`, `teardown`, `run apply` | `.tofuops/backups/<project>` under the working directory | Root directory of state, restore, lock and teardown backups. |
| `GITHUB_TOKEN` | `secrets add`, `secrets list` with `secrets.kind: github` | unset | GitHub token authenticated with `secrets: write` on the repository. |
| `GH_TOKEN` | `secrets add`, `secrets list` with `secrets.kind: github` | unset | Fallback token used when `GITHUB_TOKEN` is unset. |
| `GITHUB_API_URL` | `secrets add`, `secrets list` with `secrets.kind: github` | `https://api.github.com` | Base URL of the GitHub REST API. |
| `GEMINI_API_KEY` | `.github/workflows/code-review.yml` | unset | Repository secret consumed by the Gemini review workflow; the `tofuops` binary never reads it. |

## setup

Create or repair the OpenTofu S3 state backend — the bucket and its S3 configuration, one KMS key per environment with rotation and its alias, the GitHub OIDC provider, the plan and deploy roles with their trust and inline policies and managed attachments, and the optional DynamoDB lock table — idempotently, with a dry run, a concurrency lock and a machine-readable action report.

The identity that runs `setup` needs the bootstrap admin IAM permissions for the first run and the steady state profile for reruns; [Bootstrap permissions](security.md#bootstrap-permissions) lists the exact actions grouped by resource family. Verify the caller first with `tofuops check`: the `IAM-001` check simulates the configured environment's action set with `iam:SimulatePrincipalPolicy` and reports the missing actions.

```bash
tofuops setup --config tofuops.yaml [--env <env>] [--dry-run] [--json] [--repo <path>]
```

Flags:

- `--config <path>` — path to `tofuops.yaml`; defaults to `<repo>/tofuops.yaml`.
- `--env <name>` — limit the env-scoped steps (the KMS key and its alias, and the `deploy-<env>` role with its inline policy and attachments) to one environment; it must be one of the configured `envs`. Bucket-level steps, the OIDC provider, the plan role and the lock-mode conflict rule always run. When `state.sse` is `aws:kms`, it also selects the environment whose KMS alias ARN becomes the bucket default encryption key (the first configured environment when `--env` is omitted), and it is recorded in the audit log.
- `--repo <path>` — path to the OpenTofu repository; defaults to the current directory. It is read by the lock-mode conflict rule (`lock.mode: dynamodb` against `use_lockfile = true`). `setup` never reads `state_kms_key_arn` from the repository tfvars: that value is for the repository's own OpenTofu HCL.
- `--dry-run` — report the actions the run would take and write nothing, not even the lock object.
- `--json` — emit one JSON document instead of text.

Exit codes: 0 when the backend converged, or when `--dry-run` found nothing to change; 3 when `--dry-run` found at least one `would-create` or `would-update`; 2 when the configuration is invalid, `--env` is not configured, the credentials belong to another AWS account than `account_id`, the bucket lives in another region, the bucket name is taken globally, the existing bucket policy cannot be parsed, the KMS key identifier of the default encryption is invalid, `lock.mode: dynamodb` is configured while the repository declares `use_lockfile = true`, or another run holds a fresh lock; 4 on an AWS, IO or network error, including a KMS key pending deletion and an OIDC provider that lacks the `sts.amazonaws.com` audience.

`setup` loads the configuration, applies the lock-mode conflict rule and stops with exit 2 naming both settings before building any AWS client when `lock.mode: dynamodb` meets `use_lockfile = true`, then builds the AWS clients, reads `STS.CallerIdentity` and stops with exit 2 naming both accounts when the credentials belong to another account than `account_id` — before any write — then probes the audit log. It reconciles the backend in a fixed step order: bucket existence → bucket location (a guard that records no action) → versioning → public access block → ownership → bucket policy → lifecycle → tags → GitHub OIDC provider → plan role and `deploy-<env>` roles with their managed attachments → KMS key and alias per environment → bucket default encryption → the managed inline policies of the roles → DynamoDB lock table when `lock.mode` is `dynamodb`. Roles come before the keys because KMS rejects a key policy whose role principal does not exist yet; encryption comes after the keys so a fresh account with `state.sse: aws:kms` converges in one run by pointing the bucket default encryption at the environment alias ARN; and the inline policies come after the keys because they name the key ARNs. Every step reads the current value, computes the desired one from `tofuops.yaml`, records `unchanged` when they match and otherwise records `created` or `updated` and issues the call that closes the gap; the run stops at the first failing step. The concurrency lock is taken after the bucket exists and its region matches, and released when the run ends. `setup` issues no delete call except the release of its own lock object: the [security guide](security.md) states the approval contract, the identity rules, the policy merge rule and the lock behaviour.

The identity steps reconcile:

- one KMS key per environment, described `OpenTofu state encryption <project>/<env>` and tagged `managed-by=tofuops`, `project` and `stack=<env>`, with automatic rotation on, its key policy and the alias `<project>-tfstate-<env>` pointing at it. `setup` creates and uses its own per-environment key: when `state.sse` is `aws:kms`, the bucket default encryption is set to the full alias ARN `arn:aws:kms:<region>:<account_id>:alias/<project>-tfstate-<env>` of the environment in scope (the first configured environment when `--env` is omitted) with the bucket key enabled. The `state_kms_key_arn` value in the env tfvars is for the repository's own OpenTofu HCL and is never read by `setup`;
- the GitHub Actions OIDC provider: a configured `github.oidc_provider_arn` is read, an existing provider for `https://token.actions.githubusercontent.com` is reused through `ListOpenIDConnectProviders` and `GetOpenIDConnectProvider` (the URL comparison ignores scheme, case and trailing slash, so the host-only URL IAM returns matches), and a missing provider is created with the `sts.amazonaws.com` audience and the two well-known GitHub thumbprints; a provider without `sts.amazonaws.com` in its client IDs fails with no role created;
- the `<project>-tofu-plan` role and one `<project>-tofu-deploy-<env>` role per environment, with the exact trust policies, the inline policies `<project>-tofu-plan-state` and `<project>-tofu-deploy-state`, the `ReadOnlyAccess` plus `deploy.extra_managed_policy_arns` managed attachments on every role with `deploy.extra_deploy_managed_policy_arns` added on the deploy roles only, and the optional `deploy.permissions_boundary_arn`;
- the DynamoDB lock table `lock.dynamodb_table` when `lock.mode` is `dynamodb`, created with hash key `LockID`, point-in-time recovery and deletion protection enabled; when `lock.mode` is `s3` no DynamoDB call is issued at all.

Text output: one line per action `<action>  <id>  <resource>`, then the summary `N created, M updated, K unchanged`, then `nothing to do` when no step was created or updated. In a dry run the actions read `would-create`, `would-update` or `unchanged`, and the summary counts them as the steps they stand for. The action ids are `bucket`, `bucket-location` (no action), `versioning`, `public-access-block`, `ownership`, `bucket-policy`, `lifecycle`, `tags`, `oidc`, `role:plan`, `attach:plan`, `role:deploy:<env>`, `attach:deploy:<env>`, `kms:<env>`, `kms-alias:<env>`, `encryption`, `inline:plan`, `inline:deploy:<env>` and `dynamodb`.

```
created  bucket  s3://linia-tfstate-454334563305
created  oidc  arn:aws:iam::454334563305:oidc-provider/token.actions.githubusercontent.com
created  role:deploy:dev  arn:aws:iam::454334563305:role/linia-tofu-deploy-dev
created  kms:dev  arn:aws:kms:us-east-1:454334563305:alias/linia-tfstate-dev
created  inline:plan  arn:aws:iam::454334563305:role/linia-tofu-plan
17 created, 0 updated, 0 unchanged
```

JSON output:

```json
{"schema_version":1,"ok":true,"dry_run":false,"account":"454334563305","region":"us-east-1","actions":[{"id":"bucket","resource":"s3://linia-tfstate-454334563305","action":"created"},{"id":"oidc","resource":"arn:aws:iam::454334563305:oidc-provider/token.actions.githubusercontent.com","action":"created"},{"id":"kms:dev","resource":"arn:aws:kms:us-east-1:454334563305:alias/linia-tfstate-dev","action":"created"}]}
```

When reconciliation fails after it already created or updated something, `--json` still prints the report with `"ok":false` and the actions recorded so far, the failed action carrying its `detail`; the failure message goes to stderr and stdout keeps exactly one JSON document. A run that failed before making any change prints no report.

Every run that gets past the account check appends one audit record with `command: "setup"`, the bucket, the account, the region, the caller ARN, `actions`, the result (`ok`, `drift` or `error`), the exit code and the duration. `actions` carries one `<verb> <step> <resource>` entry per reported action in report order, for example `created bucket s3://linia-tfstate-454334563305`, `updated kms:dev arn:aws:kms:us-east-1:454334563305:alias/linia-tfstate-dev` or `unchanged encryption s3://linia-tfstate-454334563305`; a dry run records the planned actions as reported (`would-create`, `would-update`, `unchanged`) and a failed run records the completed actions plus the `failed <step> <resource>` entry. The list carries only the verb, the step id and the resource string — never a detail, an error text or a secret value.

## check

Audit the backend, the OpenTofu repository and the secret configuration read-only, so you can see every drift as a finding ID with its observed value, expected value and remediation.

```bash
tofuops check --config tofuops.yaml [--env <env>] [--repo <path>] [--secrets] [--json] [--list [--markdown]]
tofuops check --drift --config tofuops.yaml [--env <env>] [--repo <path>] [--json]
```

Flags:

- `--config <path>` — path to `tofuops.yaml`; defaults to `<repo>/tofuops.yaml` when `--repo` is set, else `tofuops.yaml` in the working directory.
- `--env <name>` — limit env-scoped checks to one configured environment; without it they iterate every configured env.
- `--repo <path>` — path to the OpenTofu repository; enables the `REPO-*` checks. Without it those checks are replaced by the single INFO finding `REPO-000 repo checks skipped (no --repo)`.
- `--secrets` — enable the `SEC-*` checks against the configured secret store; without it those checks are skipped.
- `--json` — emit one JSON document instead of text.
- `--list` — print the check catalogue and exit 0 without reading the configuration or building an AWS client.
- `--markdown` — with `--list`, print the catalogue as the Markdown document shared with [checks.md](checks.md).
- `--drift` — run a read-only detailed-exitcode `tofu plan` per environment instead of the static catalogue; mutually exclusive with `--list` and `--markdown`. With `--env` it checks one environment, without it every configured environment runs sequentially. It needs the read-only plan role (`<project>-tofu-plan`), the guard's tfvars validation and an existing state object; it never writes a plan file, never calls `apply` and issues no mutating AWS call.

Exit codes: 0 when no finding has severity `FAIL`, or with `--drift` when no environment drifted; 1 when at least one finding is `FAIL` (`--json` still prints its one document); 3 when `--drift` detects drift (the report is still printed); 2 when the configuration is invalid, the file is missing, `--env` is not configured, or a `--drift` guard check fails before any `tofu` call; 4 on an AWS, IO, network or tofu execution error that prevents the run. A port error that only affects one static check becomes a `FAIL` finding carrying the error text in `observed`, not exit 4.

`check` is strictly read-only: it issues no mutating AWS call, and every AWS port failure is reported as a finding instead of aborting the rest of the catalogue. The catalogue covers the AWS account and profile (`AWS-*`), the state bucket (`BK-*`), the lock mode and DynamoDB table (`LK-*`), the state object and its versions (`ST-*`), the KMS keys and aliases (`KM-*`), the GitHub OIDC provider and IAM roles (`ID-*`), the caller's bootstrap permissions (`IAM-001`), secret stores and payload keys (`SEC-*`), the OpenTofu repository (`REPO-*`) and the audit log path (`AUD-001`). The `SEC-*` checks (`SEC-001`, `SEC-002`, `SEC-004`, `SEC-005`) run only with `--secrets`; without it they are skipped. [checks.md](checks.md) is generated from `tofuops check --list --markdown` and lists every ID, severity, condition and remediation; the secret checks never print a payload value. Findings are sorted by ID and then resource.

Text output groups findings by severity, one line per finding, followed by the summary line:

```
[FAIL] BK-002 s3://linia-tfstate-454334563305 — observed: versioning=Suspended expected: versioning=Enabled — fix: run `tofuops setup`
[FAIL] KM-002 arn:aws:kms:us-east-1:454334563305:alias/linia-tfstate-dev — observed: rotation=disabled expected: rotation=enabled — fix: run `tofuops setup`
[INFO] REPO-000 repo — observed: repo checks skipped (no --repo) expected: run with --repo <path> to enable the REPO-* checks — fix: pass --repo <path> to run the repository checks
2 fail, 0 warn, 1 info
```

JSON output:

```json
{"schema_version":1,"project":"linia","account":"454334563305","region":"us-east-1","findings":[{"id":"BK-002","severity":"FAIL","resource":"s3://linia-tfstate-454334563305","observed":"versioning=Suspended","expected":"versioning=Enabled","remediation":"run `tofuops setup`"}],"summary":{"fail":1,"warn":0,"info":0}}
```

### Drift report

`tofuops check --drift` answers whether the live infrastructure of an environment still matches the declared state, without applying anything and without writing a plan file. Drift is separate from the static check catalogue: the catalogue verifies the backend, repository and secret configuration (`AWS-*`, `BK-*`, `LK-*`, `ST-*`, `KM-*`, `ID-*`, `SEC-*`, `REPO-*`, `IAM-001`, `AUD-001` in [checks.md](checks.md)), while `--drift` runs a read-only detailed-exitcode `tofu plan` per environment and reports the resources that would change.

The identity that runs `check --drift` needs the read-only plan role (`<project>-tofu-plan`) and no write permission. The command loads `--config` once, then for every processed environment runs the guard: with `--env` it validates `TOFUOPS_ENV`/`TOFU_TFVARS_FILE` (the mandatory `tf/envs/<env>.tfvars` of the repository, its location, existence and declared `stack`); without `--env` it processes every configured environment sequentially and derives each environment's repository tfvars path for the same guard validation. The guard also verifies that the state object exists (`HeadObject`). Any guard or configuration failure exits 2 before a single `tofu` process starts.

The plan invocation is `tofu plan -detailed-exitcode -lock=false -input=false -var-file=<tfvars> [passthrough]` through `internal/runner`: exit code 0 means no changes, 2 means changes and 1 is an error. It never passes `-out`, writes no plan file, never calls `apply` and issues no mutating AWS call. Per-resource actions are parsed from the plan's human output (`# <address> will be created`, `will be updated in-place`, `will be destroyed`, `must be replaced`); the normalized `actions` values are `create`, `update`, `delete` and `replace`. A replaced resource counts in `replace`, not in `destroy`, and an output-only change reports `drift: true` with an empty `resources` array.

Text output for one environment:

```
env dev: drift
1 to add, 1 to change, 2 to destroy, 0 to replace
aws_s3_bucket.new: create
aws_lambda_function.api: update
aws_instance.a: delete
aws_instance.b: delete
```

JSON output is always an array with one block per processed environment, in configuration order (a single block under `--env`):

```json
[{"schema_version":1,"env":"dev","drift":true,"add":1,"change":1,"destroy":2,"replace":0,"resources":[{"address":"aws_s3_bucket.new","actions":["create"]},{"address":"aws_lambda_function.api","actions":["update"]},{"address":"aws_instance.a","actions":["delete"]},{"address":"aws_instance.b","actions":["delete"]}]}]
```

Exit codes for `--drift`: 0 when no processed environment drifted; 3 when at least one did (the report is printed and stderr stays empty); 2 on a configuration or guard error; 4 on a tofu execution, AWS, IO or network error. `--drift` cannot be combined with `--list` or `--markdown` (exit 2).

## import audit

Audit the live AWS resources against the resources the OpenTofu repository declares, read-only, and report every match with its confidence, evidence and the next action.

```bash
tofuops import audit --config tofuops.yaml --repo <path> [--env <env>] [--json]
```

Flags:

- `--config <path>` — path to `tofuops.yaml`; defaults to `<repo>/tofuops.yaml` when `--repo` is set, else `tofuops.yaml` in the working directory.
- `--repo <path>` — path to the OpenTofu repository; defaults to the current directory.
- `--env <name>` — limit the state check to this environment; without it the state object of every configured environment is read.
- `--json` — emit one JSON document instead of text.

Exit codes: 0 when every declared supported type was discovered; 2 on a configuration or repository error; 4 when a discovery call failed, while the document is still printed with `partial: true`.

`import audit` runs discovery only for the resource types the repository declares, matches live resources by identity attribute equality or `Name` tag evidence, and never guesses: ambiguous pairs become `match: "candidate"` with `needs_review: true`. Live resources without a declaration are listed in `unmapped[]`, declarations without a live resource in `missing[]`, declared types without an adapter in `unsupported_types[]` and declarations that never have an import id in `not_importable[]`. Both commands are strictly read-only: no mutating AWS call and no write to the state bucket. [import.md](import.md) documents the JSON fields, the confidence rules and the supported-type table.

Text output groups the lists and ends with the summary:

```
matched:
  aws_s3_bucket.site -> www.example.com (high, bucket=www.example.com)
summary: 1 targets, 1 matched, 0 needs review, 0 unmapped, 0 missing
```

JSON output:

```json
{"schema_version":1,"project":"linia","account":"454334563305","region":"us-east-1","partial":false,"errors":[],"resources":[{"address":"aws_s3_bucket.site","resource_type":"aws_s3_bucket","import_id":"www.example.com","match":"unique","confidence":"high","evidence":["bucket=www.example.com"],"needs_review":false}],"already_in_state":[],"unmapped":[],"missing":[],"unsupported_types":[],"not_importable":[],"next_actions":[],"summary":{"targets":1,"matched":1,"needs_review":0,"unmapped":0,"missing":0}}
```

## import generate

Render one `import { to = … id = "…" }` block per matched resource, sorted by address, with the entries that need review commented out, so an agent or an operator can rebuild the state and then prove it with `tofuops run plan`.

```bash
tofuops import generate --config tofuops.yaml --repo <path> [--write <file>] [--force] [--json]
```

Flags:

- `--config <path>` — path to `tofuops.yaml`; defaults to `<repo>/tofuops.yaml` when `--repo` is set, else `tofuops.yaml` in the working directory.
- `--repo <path>` — path to the OpenTofu repository; defaults to the current directory.
- `--write <file>` — write the blocks to this file instead of stdout; refuses to overwrite an existing file without `--force`.
- `--force` — allow `--write` to overwrite an existing file.
- `--json` — emit one JSON document instead of the HCL.

Exit codes: 0 on success; 2 when `--write` names an existing file without `--force` or the configuration is invalid; 4 when a discovery call failed while the rendered blocks are still reported.

`import generate` never uses the `identity` attribute: OpenTofu up to 1.13 supports `id` only. A resource with `needs_review: true` is emitted behind `# REVIEW: <address> (candidate match needs review)` with every block line prefixed `# `, so applying the file never imports a guessed id.

Text output:

```
# Generated by tofuops import generate — review before applying.

import {
  to = aws_s3_bucket.site
  id = "www.example.com"
}
```

JSON output:

```json
{"schema_version":1,"blocks":1,"review_blocks":0,"written_path":"tf/imports.tf","dry_run":false}
```

## precommit install

Write or compare the shared `.pre-commit-config.yaml` template — pinned pre-commit-hooks v5.0.0, pre-commit-terraform v1.108.1 and pre-commit-trivy v0.18.0 with `--hook-config=--tf-path=tofu` and the configured tflint path — and install the `pre-commit` and `commit-msg` git hooks, so every repository runs the same OpenTofu hook set.

```bash
tofuops precommit install [--repo <path>] [--config tofuops.yaml] [--check] [--force] \
                          [--with-linters] [--no-install-hook] [--json]
```

Flags:

- `--repo <path>` — path to the OpenTofu repository; defaults to the current directory.
- `--config <path>` — optional `tofuops.yaml` read only for `repo.pre_commit.tflint_config`; without it the template renders `.tflint.hcl`.
- `--check` — compare `.pre-commit-config.yaml` with the template, print `up to date` and exit 0 when equal; on a missing or drifted file exit 1 naming the first missing hook or changed revision; writes nothing and installs no hook.
- `--force` — back up an existing drifted file to `.pre-commit-config.yaml.bak` and replace it; without it a drifted file is refused with exit 2 after printing the unified diff.
- `--with-linters` — add the optional adrienverge/yamllint v1.35.1 and igorshubovych/markdownlint-cli v0.42.0 repositories.
- `--no-install-hook` — skip `pre-commit install --hook-type pre-commit --hook-type commit-msg`.
- `--json` — emit one JSON document instead of text.

Exit codes: 0 on written, unchanged, updated or a `--check` match, including when the `pre-commit` binary is absent (a warning goes to stderr and the file is still written); 1 when `--check` finds a missing or drifted file; 2 when an existing file differs without `--force`, a positional argument is passed or `--config` is invalid; 4 on an IO error or when `pre-commit install` fails.

An existing file equal to the template is left untouched (`action: "unchanged"`, no write). `--check` never writes and installs no hook. `precommit install` is a local file operation: it makes no AWS call and appends no audit record.

Text output: `<action> <path>`, or `up to date` under `--check`.

JSON output:

```json
{"schema_version":1,"path":".pre-commit-config.yaml","action":"written","hook_install":"installed","check":false}
```

`hook_install` is `installed`, `not_requested` (with `--no-install-hook` or `--check`) or `skipped (pre-commit not found on PATH)`.

## precommit template

Print the rendered `.pre-commit-config.yaml` template to stdout without creating or modifying any file, so you can review the pinned hook set or pipe it into another repository.

```bash
tofuops precommit template [--tflint-config <path>] [--with-linters]
```

Flags:

- `--tflint-config <path>` — tflint configuration path rendered into the `terraform_tflint` hook as `--args=--config=__GIT_WORKING_DIR__/<path>`; defaults to `.tflint.hcl`.
- `--with-linters` — add the optional adrienverge/yamllint v1.35.1 and igorshubovych/markdownlint-cli v0.42.0 repositories.

Exit codes: 0 on success; 2 when a positional argument is passed or the template cannot be rendered; 4 when stdout cannot be written.

The output is deterministic YAML (LF, trailing newline, no timestamps) with `default_install_hook_types: [pre-commit, commit-msg]` and the generated-file comment; every repository revision is pinned as a constant in the template owner.

## version

Print the version, the commit and the build date of the binary you are running, so you can confirm which release you have before scripting it or reporting a problem.

Flags:

- `--json` — emit one JSON document instead of the text line.

Exit codes: 0 on success; 2 when an unknown flag or a positional argument is passed; 4 when stdout cannot be written.

With `--json`, a failed invocation still prints one document, the error form:

```json
{"schema_version":1,"error":"version takes no arguments, got \"extra\""}
```

Text output:

```
tofuops 0.1.0 (commit abc1234, built 2026-01-02) — MIT License
```

JSON output:

```json
{"schema_version":1,"version":"0.1.0","commit":"abc1234","date":"2026-01-02","license":"MIT"}
```

The three build fields are set at link time by goreleaser; a binary built from a working tree reports `dev`, `none` and `unknown`.

## env scaffold

Generate the `envs/<env>.tfvars` skeleton of one environment from the variables the OpenTofu repository declares, so a new environment starts from the real variable list and never from a copied secret.

Flags:

- `--env <name>` — environment to scaffold; required. With `--config` it must be one of the configured `envs`.
- `--repo <path>` — path to the OpenTofu repository; defaults to the current directory.
- `--config <path>` — path to `tofuops.yaml`. When given, the environment is validated against the configuration, `repo.tf_dir` and `repo.tfvars_dir` are honoured, and the `state_kms_key_arn` placeholder is added when the repository declares a variable with that name.
- `--force` — overwrite an existing tfvars file; the previous content is kept in `<file>.bak`.
- `--stdout` — print the rendered content and write nothing.
- `--json` — emit one JSON document instead of text.

Exit codes: 0 on success; 2 when `--env` is missing, the environment is not configured, the tfvars file already exists without `--force`, or the repository cannot be parsed.

The rendered file always contains the header comment, `stack = "<env>"`, the `state_kms_key_arn` placeholder when `--config` is given and the repository declares a variable named `state_kms_key_arn`, and a commented `# <name> = <default>` line for every non-sensitive variable that has a default. A repository without that variable gets no placeholder, so `tofu` never warns about an undeclared variable. The `state_kms_key_arn` value is for the repository's own OpenTofu HCL; `tofuops setup` never reads it and always uses the KMS alias ARN it manages. Sensitive variables are never written with a value: their names appear only in the JSON output under `skipped_sensitive`.

```bash
tofuops env scaffold --env dev --repo . --config tofuops.yaml --json
```

```json
{"schema_version":1,"env":"dev","path":"tf/envs/dev.tfvars","written":true,"skipped_sensitive":["sentry_dsn"],"variables":["stack","lambda_memory_size"]}
```

When the repository declares `state_kms_key_arn`, the placeholder and its variable name appear between `stack` and the defaulted variables.

Every run appends one audit record with `command: "env scaffold"`, because this is a local file operation rather than a cloud call.

## env exec

Run a command with the `TF_VAR_*` environment of an environment's secret payload, so the child sees the stored values and never a value inherited from your shell.

```bash
tofuops env exec --env <env> --config <path> [--repo <path>] -- <command> [args...]
```

Flags:

- `--env <name>` — environment whose payload is loaded; required, and it must be one of the configured `envs`.
- `--config <path>` — path to `tofuops.yaml`; required.
- `--repo <path>` — path to the OpenTofu repository, used only to resolve the default config path; defaults to the current directory.

`env exec` loads the payload with the same loader `run` uses, drops every inherited `TF_VAR_*` variable, adds one `TF_VAR_<KEY>=<value>` per payload key, leaves every other variable untouched and runs the command with inherited stdin, stdout and stderr in the current working directory. The command's exit code becomes the exit code of `tofuops`.

Exit codes: the child's exit code on a completed run (0 on success); 2 when `--env`, `--config` or the command after `--` is missing, the environment is not configured, `secrets.kind` is `none`, the store is `github` (values cannot be read back), the entry does not exist or read permission is missing; 4 when the command cannot be spawned or the store answers an AWS/HTTP error.

`env exec` prints nothing of its own: stdout and stderr belong to the child. It appends one audit record with `command: "env exec"`, the environment, the store kind, the entry, the result and the exit code — never a value.

## run plan

Plan one environment behind the hard environment and tfvars guard and save the plan file, so `run apply` applies exactly the plan you reviewed.

```bash
tofuops run plan --config tofuops.yaml --env <env> [--repo <path>] [--json] \
                 [--extra-var KEY=VALUE]... [-- <tofu plan arguments>]
```

Flags:

- `--env <name>` — environment to plan; defaults to `TOFUOPS_ENV`. It is required and must be one of the configured `envs`.
- `--config <path>` — path to `tofuops.yaml`; defaults to `<repo>/tofuops.yaml`.
- `--repo <path>` — path to the OpenTofu repository; defaults to the current directory.
- `--extra-var KEY=VALUE` — extra `TF_VAR_<KEY>` for the child environment, repeatable and never required; the key must match `^[A-Za-z_][A-Za-z0-9_]*$`.
- `--json` — emit one JSON document instead of text.
- arguments after `--` — forwarded to `tofu plan`. `-target=<address>` is allowed and prints `WARNING: -target narrows the plan` to stderr, and `-refresh=false` is allowed. `-auto-approve`, `-var-file`, `-var`, `-backend-config`, `-upgrade`, `-reconfigure` and `-migrate-state` are refused with exit 2 naming them.

`TOFU_TFVARS_FILE` is **mandatory** and never defaulted: it must name `tf/envs/<env>.tfvars` inside the repository (an absolute path inside the repository or a path resolved from the current directory), its base name must be `<env>.tfvars`, the file must exist, and a `stack` value that differs from `<env>` is refused naming both values.

Exit codes: 0 when the plan succeeded with no destroy or replace; 3 when the plan destroys or replaces at least one resource (the report is printed and `destroyed: <address>` lines list them); 2 when the environment is missing or not configured, `TOFU_TFVARS_FILE` is missing, mismatched or outside the repository, the tfvars declares another stack, the state object does not exist, the backend `use_lockfile` disagrees with `lock.mode`, a passthrough flag is forbidden, `tofu` is missing or older than `repo.min_tofu_version`, or the workspace does not exist; 4 on a tofu execution or AWS/IO error.

`run plan` loads the configuration, runs the guard (environment → passthrough flags → tfvars file → backend lock mode → state object existence), builds the child environment from the secret loader, checks `tofu version -json` against `repo.min_tofu_version`, selects the workspace with `tofu workspace select <env>` (it never creates one), runs `tofu plan -input=false -lock=false -var-file=<tfvars> -out=<plan>` and reads the saved plan back with `tofu show -json`. The plan file is `<repo>/.tofuops/plans/tfplan.<env>.<unix>` in a directory created with mode 0700. The child environment carries `TF_WORKSPACE=<env>`, `TF_IN_AUTOMATION=1`, `TF_INPUT=0`, the `TF_VAR_*` of the secret payload and the `--extra-var` values; every inherited `TF_VAR_*` is dropped.

In text mode the full raw stdout of the `tofu plan` invocation goes to the command's stdout and its full raw stderr goes to the command's stderr as OpenTofu produces it, without truncation, so the operator sees the complete plan diff, every `Error:`/`Warning:` block and any header such as `OpenTofu planned the following actions, but then encountered a problem:`. The tofuops summary lines are printed after the streamed output. On a tofu failure the error message reports the parsed diagnostic summaries (or the stderr tail when the output carries no diagnostic block) and the exit code stays 4. With `--json` the raw streams never reach stdout or stderr; they are returned inside the document's `output` object.

Every run appends one audit record with `command: "run plan"`, the environment, the project, the bucket, the region, the plan file SHA-256 (`plan_sha256`), the result (`ok` for a completed plan, including one that exits 3, and `error` otherwise), the exit code and the duration. When `TOFUOPS_AUDIT_LOG=-`, every successful plan — including a destructive plan that exits 3 — also writes a digest sidecar next to the plan file at `<plan>.sha256.json` with mode 0600 holding `{"env":"<env>","plan_sha256":"<hex>"}`; with a file audit log no sidecar is written and the audit record stays the authority for `run apply`.

Text output (the complete raw `tofu plan` output comes first, then the summary):

```
OpenTofu will perform the following actions:
  ...
Plan: 1 to add, 0 to change, 2 to destroy, 1 to replace.

plan: 1 to add, 0 to change, 2 to destroy, 1 to replace
plan file: .tofuops/plans/tfplan.dev.1765000000
destroyed: aws_instance.a
destroyed: aws_instance.b
```

A replaced address also appears under `destroyed`, because applying the plan destroys the existing object first.

JSON output (one document on stdout with `schema_version` 1):

```json
{"schema_version":1,"env":"dev","ok":true,"plan_file":".tofuops/plans/tfplan.dev.1765000000","plan_sha256":"<hex>","add":1,"change":0,"destroy":2,"replace":1,"destroyed":["aws_instance.a","aws_instance.b"],"diagnostics":[{"severity":"error","summary":"the Grafana client is required for this resource","detail":"The Grafana provider needs a configured client.","resource":"grafana_data_source.cloudwatch[0]","file":"grafana.tf","line":108}],"output":{"stdout":"OpenTofu will perform the following actions:\n...\nPlan: 1 to add, 0 to change, 2 to destroy, 1 to replace.\n","stderr":""}}
```

The document keeps the plan fields and adds `ok` (boolean outcome), `error` (failure message, omitted when `ok` is true), `diagnostics` and `output`. `output.stdout` and `output.stderr` carry the complete raw streams of the `tofu plan` invocation. `diagnostics` is always an array (`[]` when OpenTofu emitted none) in emission order; each entry has `severity` (`error` or `warning`), `summary` (the first line after the severity), `detail` (the remaining lines, omitted when empty) and the optional `resource` address, `file` and `line` when the block names a location. A failing `tofu plan` still writes one JSON document with `ok: false`, `error`, the parsed `diagnostics` and the available `output` before exiting with code 4; guard failures keep their generic `schema_version`/`error` document and exit 2.

## run apply

Apply a saved plan produced by `run plan`, after the guard, the plan hash check, the destroy gate and an automatic backup of the state.

```bash
tofuops run apply --config tofuops.yaml --env <env> --plan <file> [--repo <path>] \
                  [--expect-destroy] [--confirm <env>] [--json] [--extra-var KEY=VALUE]...
```

Flags:

- `--env <name>` — environment to apply; defaults to `TOFUOPS_ENV`. It is required and must be one of the configured `envs`.
- `--config <path>` — path to `tofuops.yaml`; defaults to `<repo>/tofuops.yaml`.
- `--repo <path>` — path to the OpenTofu repository; defaults to the current directory.
- `--plan <file>` — saved plan file produced by `tofuops run plan`; required, and it must be an existing regular file.
- `--expect-destroy` — allow applying a plan that destroys or replaces resources; without it such a plan exits 3 before any backup and before any `tofu` call.
- `--confirm <env>` — confirm a destructive apply with the exact environment name; a non-interactive shell also needs `TOFUOPS_ALLOW_DESTROY=1`.
- `--extra-var KEY=VALUE` — extra `TF_VAR_<KEY>` for the child environment, repeatable and never required.
- `--json` — emit one JSON document instead of text.
- `run apply` takes no tofu arguments after `--`: any positional argument exits 2.

Exit codes: 0 when the plan was applied; 3 when the plan destroys or replaces resources and `--expect-destroy` is missing; 2 when `--plan` is missing, unreadable or not a regular file, the guard refuses the invocation, the plan SHA-256 does not match any recorded `run plan` of the environment (or, with `TOFUOPS_AUDIT_LOG=-`, its digest sidecar is missing, unparsable, names another environment or records another hash), or the approval gate refuses a destructive apply; 4 on a tofu execution or AWS/IO error, including a failed pre-apply backup.

`run apply` never plans: it applies only the saved plan file. The flow is guard → `--plan` is a regular file → SHA-256 of the plan → verify the plan against its authority: with a file audit log, look in the last 200 audit records for a `run plan` record with the same environment, the same `plan_sha256` and `result: ok`; with `TOFUOPS_AUDIT_LOG=-`, read `<plan>.sha256.json` and require the same environment and the exact `plan_sha256` — a missing, mismatched or unparsable sidecar exits 2 telling the operator to re-run `tofuops run plan` → `tofu show -json` summary → destroy gate → approval (`TOFUOPS_ALLOW_DESTROY=1` plus `--confirm=<env>` in a non-interactive shell, or a typed `<env>` at a TTY) → `state backup` → `tofu version -json` → `tofu workspace select <env>` → `tofu apply -input=false <plan>` → read the state version → delete the plan file. The apply argv carries no `-var-file` and no `-auto-approve`; it always passes `-input=false` and the exact plan path.

`run apply` follows the same output rule as `run plan`: text mode streams the complete raw stdout and stderr of the `tofu apply` invocation to the command's streams before the summary lines, and a tofu failure reports the parsed diagnostic summaries with exit code 4. Under `--json` the streams are discarded from stdout and embedded in the document's `output` object; the failure path still writes one document with `ok: false`, `error`, `diagnostics` and the available `output`.

The pre-apply backup writes the `.tfstate` copy, its `.json` manifest and `latest.json` under `$TOFUOPS_BACKUP_DIR/<env>/` (or `.tofuops/backups/<project>/<env>/`) and prunes old backup pairs under the configured `backups` retention bounds, so a failed backup exits 4 before any `tofu` invocation. The digest sidecar, when used, stays next to the plan file it describes; with `TOFUOPS_AUDIT_LOG=-` the plan and its sidecar must travel together for `run apply` to verify them. On success the plan file is deleted after `state_version_after` is recorded; on any failure the plan file is kept for inspection. The audit record carries `command: "run apply"`, the environment, the project, the bucket, the region, `plan_sha256`, `state_version_before`, `state_version_after`, the result, the exit code and the duration.

Text output (the complete raw `tofu apply` output comes first, then the summary):

```
Apply complete! Resources: 1 added, 0 changed, 0 destroyed.

apply complete: Apply complete! Resources: 1 added, 0 changed, 0 destroyed.
backup .tofuops/backups/linia/dev/20260102T150405.000000000Z-v1.tfstate
```

The `apply complete:` line carries the last non-empty line tofu printed, or `apply complete: 0 resources` when tofu printed nothing.

JSON output (one document on stdout with `schema_version` 1):

```json
{"schema_version":1,"env":"dev","ok":true,"plan_sha256":"<hex>","applied":true,"backup_path":".tofuops/backups/linia/dev/20260102T150405.000000000Z-v1.tfstate","state_version_before":"v1","state_version_after":"v2","diagnostics":[],"output":{"stdout":"Apply complete! Resources: 1 added, 0 changed, 0 destroyed.\n","stderr":""}}
```

The document keeps the apply fields and adds `ok`, `error` (omitted when `ok` is true), `diagnostics` (the same shape as `run plan`, `[]` when none) and `output` with the complete raw stdout and stderr of the `tofu apply` invocation. A failing `tofu apply` still writes one JSON document with `ok: false`, `error`, `diagnostics` and `output`, keeps the plan file and exits 4.

## secrets add

Write a secret payload to the store `tofuops.yaml` selects, merging it into the stored payload or replacing it, with a dry run that reports the actions and writes nothing.

```bash
tofuops secrets add --env <env> --from-file <json>|--stdin [--merge|--replace] \
                    [--config <path>] [--repo <path>] [--allow-unknown] [--dry-run] [--json]
```

Flags:

- `--env <name>` — environment to write; required, and it must be one of the configured `envs`.
- `--from-file <path>` — JSON file holding the payload; exactly one of `--from-file` and `--stdin` is required.
- `--stdin` — read the JSON payload from standard input.
- `--merge` — merge the payload into the stored one; the default.
- `--replace` — replace the whole stored payload and never read it, so a write-only operator can rotate; mutually exclusive with `--merge`.
- `--config <path>` — path to `tofuops.yaml`; defaults to `<repo>/tofuops.yaml`.
- `--repo <path>` — path to the OpenTofu repository whose `variables.tf` declares the sensitive variables; defaults to the current directory.
- `--allow-unknown` — accept payload keys that are not declared `sensitive = true` in the repository.
- `--dry-run` — compute and print the actions and write nothing.
- `--json` — emit one JSON document instead of text.

Exit codes: 0 on success and on `--dry-run`; 2 when a flag is missing or contradictory, the environment is not configured, `secrets.kind` is `none`, the repository cannot be parsed, the payload is invalid, a key is unknown without `--allow-unknown`, or a merge cannot read the entry (`cannot read the current payload for <store>: <env>; re-run with --replace and the full payload to rotate without read permission`); 4 on an AWS/HTTP error, including a refused write.

Payload keys are the variable names exactly as declared in `variables.tf`; a key that only differs by case is accepted and canonicalized to the declared name before validation and merge.

Text output: the header `store=<kind> entry=<entry> env=<env>`, then one `added <key>`, `updated <key>` or `unchanged <key>` line per action sorted by key; when no action is computed (a `--replace` write or the `github` store) one `written <key>` line per key written instead.

```
store=ssm entry=/linia/tf/dev env=dev
added sentry_dsn
```

JSON output:

```json
{"schema_version":1,"env":"dev","store":"ssm","entry":"/linia/tf/dev","dry_run":false,"actions":[{"key":"sentry_dsn","action":"added"}],"written":["sentry_dsn"],"verified":true}
```

`written` is `[]` on `--dry-run`. `verified` is `true` when the payload was read back after the write and equals what was written; it is `false` for a `--replace` write and for `github`. No value ever appears in stdout, stderr or the audit record: the record carries `command: "secrets add"`, the environment, the store kind, the entry, the key names, the actions, the result and the exit code.

## secrets list

Print the key names stored for an environment without reading a value for display.

```bash
tofuops secrets list --env <env> [--config <path>] [--json]
```

Flags:

- `--env <name>` — environment to list; required, and it must be one of the configured `envs`.
- `--config <path>` — path to `tofuops.yaml`; defaults to `tofuops.yaml` in the working directory.
- `--json` — emit one JSON document instead of text.

Exit codes: 0 on success, including an entry that does not exist yet (`keys=`); 2 when `--env` is missing, the environment is not configured or `secrets.kind` is `none`; 4 on an AWS/HTTP error, with a message stating that read permission is missing when the credentials can write but not read.

Text output:

```
store=sm entry=linia/tf/dev keys=grafana_auth,grafana_url,sentry_dsn
```

JSON output:

```json
{"schema_version":1,"env":"dev","store":"sm","entry":"linia/tf/dev","keys":["grafana_auth","grafana_url","sentry_dsn"]}
```

`secrets list` issues no mutating call. The `github` store lists secret names only. Each run appends one audit record with `command: "secrets list"`, the environment, the store kind, the entry, the key names, the result and the exit code.

## state backup

Download the current state object with its manifest and update the `latest.json` pointer, failing closed so a failed backup never leaves a manifest behind.

```bash
tofuops state backup --config tofuops.yaml --env <env> [--json]
```

Flags:

- `--env <name>` — environment whose state object is backed up; required, and it must be one of the configured `envs`.
- `--config <path>` — path to `tofuops.yaml`; defaults to `tofuops.yaml` in the working directory.
- `--json` — emit one JSON document instead of text.

Exit codes: 0 on success; 2 when `--env` is missing, the configuration is invalid or the environment is not configured; 4 when the state read fails, the body is empty (`state object <key> is empty`) or a backup file cannot be written.

`state backup` downloads the newest version of `s3://<bucket>/<prefix>/<env>/<key>`, computes its SHA-256 and size, and writes `<backupDir>/<env>/<timestamp>-<versionID>.tfstate`, the matching `.json` manifest and `<backupDir>/<env>/latest.json`. `backupDir` is `$TOFUOPS_BACKUP_DIR` when set, otherwise `.tofuops/backups/<project>` relative to the current working directory. Backup directories are created with mode 0700 and files with mode 0600. After a successful write it prunes old backup pairs under the configured `backups.keep_last` (default 20) and `backups.max_age_days` (default 30) bounds, never deletes the file just written and never touches `locks/`, `latest.json`, `index.json`, teardown directories or files outside the backup naming pattern; it prints `pruned N backups` and reports `pruned: N` in JSON. The command issues no mutating AWS call. Each run appends one audit record with `command: "state backup"`, the environment, the bucket, the result and the exit code.

Text output:

```
backup .tofuops/backups/linia/dev/20260102T150405.000000000Z-v1.tfstate version=v1 sha256=<hex> size=1234
pruned 0 backups
```

JSON output:

```json
{"schema_version":1,"env":"dev","bucket":"linia-tfstate-454334563305","key":"tofuops/dev/terraform.tfstate","version_id":"v1","sha256":"<hex>","size":1234,"path":".tofuops/backups/linia/dev/20260102T150405.000000000Z-v1.tfstate","pruned":0}
```

## state list

List the stored S3 versions of one environment's state object, newest first, without issuing a mutating call.

```bash
tofuops state list --config tofuops.yaml --env <env> [--json]
```

Flags:

- `--env <name>` — environment whose state versions are listed; required, and it must be one of the configured `envs`.
- `--config <path>` — path to `tofuops.yaml`; defaults to `tofuops.yaml` in the working directory.
- `--json` — emit one JSON document instead of text.

Exit codes: 0 on success, including an object with no versions; 2 when `--env` is missing, the configuration is invalid or the environment is not configured; 4 on an AWS read error.

`state list` lists only versions of the exact state key, never the sibling `.tflock` or other keys under the prefix. It issues no mutating AWS call. Each run appends one audit record with `command: "state list"`, the environment, the bucket, the result and the exit code.

Text output:

```
VERSION_ID  LAST_MODIFIED  SIZE  LATEST
v2  2026-01-02T15:04:05Z  1234  true
v1  2026-01-01T10:00:00Z  1180  false
```

JSON output:

```json
{"schema_version":1,"env":"dev","key":"tofuops/dev/terraform.tfstate","versions":[{"version_id":"v2","last_modified":"2026-01-02T15:04:05Z","size":1234,"latest":true,"delete_marker":false}]}
```

## state restore

Restore a previous state version as a new S3 version, after first backing up the current state and behind the approval gate.

```bash
tofuops state restore --config tofuops.yaml --env <env> --version-id <id> --confirm=<env> [--json]
```

Flags:

- `--env <name>` — environment whose state is restored; required, and it must be one of the configured `envs`.
- `--config <path>` — path to `tofuops.yaml`; defaults to `tofuops.yaml` in the working directory.
- `--version-id <id>` — the version ID to restore; required and it must exist for the state key.
- `--confirm <env>` — confirm the destructive overwrite with the exact environment name.
- `--json` — emit one JSON document instead of text.

Exit codes: 0 on success; 2 when `--env` or `--version-id` is missing, the environment is not configured, the version ID does not exist for the key (`state version "<id>" does not exist for <key>`), or the approval gate refuses the run — a non-interactive run needs both `--confirm=<env>` and `TOFUOPS_ALLOW_DESTROY=1`, and an interactive mismatch answers `approval aborted: expected "<env>"`; 4 on an AWS read or write error, including a failed pre-restore backup or an empty state body.

`state restore` validates the approval before any AWS call, verifies the version ID exists, backs up the current state with `state backup` (fail-closed: if the backup fails, no `PutObject` is issued), downloads the requested version, records its SHA-256 in `<backupDir>/<env>/restore-<timestamp>.tfstate` plus `<backupDir>/<env>/restore-<timestamp>.json`, and writes the body back with `PutObject` as a new version so the version lineage is preserved. The approval contract is described in [security.md](security.md#the-approval-contract). Each run appends one audit record with `command: "state restore"`, `state_version_before`, `state_version_after`, the environment, the bucket, the result and the exit code.

Text output:

```
restored tofuops/dev/terraform.tfstate from v1 to new version v3 (backup .tofuops/backups/linia/dev/20260102T150405.000000000Z-v2.tfstate)
```

JSON output:

```json
{"schema_version":1,"env":"dev","from_version_id":"v1","new_version_id":"v3","backup_path":".tofuops/backups/linia/dev/20260102T150405.000000000Z-v2.tfstate","sha256":"<hex>"}
```

## teardown

Back up every version of the state bucket, then delete every version and the bucket itself behind the approval gate, leaving IAM roles, the OIDC provider and KMS keys untouched.

```bash
tofuops teardown --config tofuops.yaml --confirm=<bucket> [--dry-run] [--json]
```

Flags:

- `--config <path>` — path to `tofuops.yaml`; defaults to `tofuops.yaml` in the working directory.
- `--confirm <bucket>` — confirm the teardown with the exact state bucket name (`state.bucket`, or the derived `<project>-tfstate-<account_id>`). A mismatched value exits 2 before any AWS call; a non-interactive run also needs `TOFUOPS_ALLOW_DESTROY=1`.
- `--dry-run` — list the versions, print the counts and the backup path that would be used, and download, write and delete nothing.
- `--json` — emit one JSON document instead of text.

Exit codes: 0 on a completed teardown, including an empty bucket and `--dry-run`; 2 when the configuration is invalid, `--confirm` does not equal the bucket name, the approval gate refuses the run, or the credentials belong to another AWS account than `account_id`; 4 on an AWS read, backup write or delete error, including a download failure (no delete call is issued and the partial backup directory remains).

`teardown` verifies the AWS account with `CallerIdentity` before listing, lists every version and delete marker of the state bucket, creates the backup directory `$TOFUOPS_BACKUP_DIR/<bucket>-teardown-<UTC timestamp>/` (or `.tofuops/backups/<bucket>-teardown-<UTC timestamp>/` when `TOFUOPS_BACKUP_DIR` is unset) with mode 0700, and downloads every live version verbatim to `<key-sha256-short>-<versionID>.obj` with mode 0600. It writes `index.json` with `schema_version: 1`, the bucket, the region, `started_at`, `finished_at` and one `objects` entry per version (`key`, `version_id`, `etag`, `size`, `sha256`, `delete_marker`); a delete marker appears in the index with `delete_marker: true`, no file and an empty `sha256`. The backup and `index.json` complete before the approval gate and before any delete call. An empty listing deletes the bucket only when `HeadBucket` reports it exists. The command prints a summary (versions, delete markers, bytes, backup path) to stderr so stdout stays one document under `--json`, and prints `note: IAM roles and KMS keys are not deleted by teardown`. It deletes every version and delete marker with `DeleteObjects` and then the bucket with `DeleteBucket`; it never touches IAM roles, inline policies, the OIDC provider or KMS keys. The approval contract and recovery procedure are described in [security.md](security.md#teardown). Each run appends one audit record with `command: "teardown"`, the bucket, the result and the exit code, with no per-object detail.

Text output:

```
deleted bucket linia-tfstate-454334563305: 12 versions, 2 delete markers (backup .tofuops/backups/linia-tfstate-454334563305-teardown-20260102T150405.000000000Z)
```

Dry-run text output prints the counts and the backup path that would be used without creating it:

```
dry-run linia-tfstate-454334563305: would delete 12 versions and 2 delete markers (backup .tofuops/backups/linia-tfstate-454334563305-teardown-20260102T150405.000000000Z)
```

JSON output:

```json
{"schema_version":1,"bucket":"linia-tfstate-454334563305","backup_path":".tofuops/backups/linia-tfstate-454334563305-teardown-20260102T150405.000000000Z","versions_deleted":12,"delete_markers_deleted":2,"bucket_deleted":true,"dry_run":false}
```

## lock status

Report whether the S3 state lock object is held, by whom, for how long and whether it is stale, without mutating anything.

```bash
tofuops lock status --config tofuops.yaml --env <env> [--json]
```

Flags:

- `--env <name>` — environment whose lock is inspected; required, and it must be one of the configured `envs`.
- `--config <path>` — path to `tofuops.yaml`; defaults to `tofuops.yaml` in the working directory.
- `--json` — emit one JSON document instead of text.

Exit codes: 0 on success, including no lock object; 2 when `--env` is missing, the configuration is invalid or the environment is not configured; 4 on an AWS read error.

`lock status` reads `<key>.tflock` with `HeadObject` and `GetObject`. The holder and timestamp come from the lock body (`holder`/`since` or the OpenTofu `Who`/`Created` fields), falling back to the object's last-modified time. A lock older than 30 minutes reports `stale: true`. It issues no mutating AWS call. Each run appends one audit record with `command: "lock status"`, the environment, the bucket, the result and the exit code.

Text output with no lock:

```
no lock
```

Text output with a lock includes its body:

```
lock held since 2026-01-02T15:04:05Z (31m0s) by alice
{"holder":"alice","since":"2026-01-02T15:04:05Z"}
```

JSON output:

```json
{"schema_version":1,"env":"dev","present":true,"holder":"alice","since":"2026-01-02T15:04:05Z","age_seconds":1860,"stale":true,"body":"{\"holder\":\"alice\",\"since\":\"2026-01-02T15:04:05Z\"}"}
```

## lock release

Back up the lock body and object metadata, then delete only the current `.tflock` object, behind the same approval gate as `state restore`.

```bash
tofuops lock release --config tofuops.yaml --env <env> --confirm=<env> [--json]
```

Flags:

- `--env <name>` — environment whose lock is released; required, and it must be one of the configured `envs`.
- `--config <path>` — path to `tofuops.yaml`; defaults to `tofuops.yaml` in the working directory.
- `--confirm <env>` — confirm the release with the exact environment name.
- `--json` — emit one JSON document instead of text.

Exit codes: 0 on success; 2 when `--env` is missing, the environment is not configured, the approval gate refuses the run, or no lock exists (`no lock object at <key>.tflock`); 4 on an AWS read or delete error, including a failed backup (which leaves the lock untouched).

`lock release` enforces the approval contract before any AWS call, reads the lock, prints its body in text mode, saves the body and object metadata to `<backupDir>/<env>/locks/<timestamp>.lock.json` before deleting anything, and then deletes only the current version of `<key>.tflock` — never the state object and never another lock. The backup file is mode 0600 in a 0700 directory. Each run appends one audit record with `command: "lock release"`, the environment, the bucket, the result and the exit code.

Text output starts with the lock body, then:

```
released lock held by alice (backup .tofuops/backups/linia/dev/locks/20260102T150405.000000000Z.lock.json)
```

JSON output:

```json
{"schema_version":1,"env":"dev","released":true,"lock_backup_path":".tofuops/backups/linia/dev/locks/20260102T150405.000000000Z.lock.json","holder":"alice"}
```
