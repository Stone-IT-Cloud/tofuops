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
| 3 | drift or destroy detected in a plan |
| 4 | AWS / IO / network error |

## setup

Create or repair the OpenTofu S3 state backend — the bucket and its S3 configuration, one KMS key per environment with rotation and its alias, the GitHub OIDC provider, the plan and deploy roles with their trust and inline policies and managed attachments, and the optional DynamoDB lock table — idempotently, with a dry run, a concurrency lock and a machine-readable action report.

```bash
tofuops setup --config tofuops.yaml [--env <env>] [--dry-run] [--json] [--repo <path>]
```

Flags:

- `--config <path>` — path to `tofuops.yaml`; defaults to `<repo>/tofuops.yaml`.
- `--env <name>` — limit the env-scoped steps (the KMS key and its alias, and the `deploy-<env>` role with its inline policy and attachments) to one environment; it must be one of the configured `envs`. Bucket-level steps, the OIDC provider, the plan role and the lock-mode conflict rule always run. It also selects the tfvars file a `state.sse: aws:kms` run reads its key from and is recorded in the audit log.
- `--repo <path>` — path to the OpenTofu repository; defaults to the current directory. It is read by the lock-mode conflict rule (`lock.mode: dynamodb` against `use_lockfile = true`) and, when `state.sse` is `aws:kms`, to resolve `state_kms_key_arn` from the env tfvars file (the first configured environment when `--env` is omitted).
- `--dry-run` — report the actions the run would take and write nothing, not even the lock object.
- `--json` — emit one JSON document instead of text.

Exit codes: 0 when the backend converged, or when `--dry-run` found nothing to change; 3 when `--dry-run` found at least one `would-create` or `would-update`; 2 when the configuration is invalid, `--env` is not configured, the credentials belong to another AWS account than `account_id`, the bucket lives in another region, the bucket name is taken globally, the existing bucket policy cannot be parsed, `state.sse` is `aws:kms` without a `state_kms_key_arn`, `lock.mode: dynamodb` is configured while the repository declares `use_lockfile = true`, or another run holds a fresh lock; 4 on an AWS, IO or network error, including a KMS key pending deletion and an OIDC provider that lacks the `sts.amazonaws.com` audience.

`setup` loads the configuration, applies the lock-mode conflict rule and stops with exit 2 naming both settings before building any AWS client when `lock.mode: dynamodb` meets `use_lockfile = true`, then builds the AWS clients, reads `STS.CallerIdentity` and stops with exit 2 naming both accounts when the credentials belong to another account than `account_id` — before any write — then probes the audit log. It reconciles the backend in a fixed step order: bucket existence → bucket location (a guard that records no action) → versioning → encryption → public access block → ownership → bucket policy → lifecycle → tags → GitHub OIDC provider → plan role and `deploy-<env>` roles with their managed attachments → KMS key and alias per environment → the managed inline policies of the roles → DynamoDB lock table when `lock.mode` is `dynamodb`. Roles come before the keys and the inline policies after them because KMS rejects a key policy whose role principal does not exist yet and the inline policies name the key ARNs. Every step reads the current value, computes the desired one from `tofuops.yaml`, records `unchanged` when they match and otherwise records `created` or `updated` and issues the call that closes the gap; the run stops at the first failing step. The concurrency lock is taken after the bucket exists and its region matches, and released when the run ends. `setup` issues no delete call except the release of its own lock object: the [security guide](security.md) states the approval contract, the identity rules, the policy merge rule and the lock behaviour.

The identity steps reconcile:

- one KMS key per environment, described `OpenTofu state encryption <project>/<env>` and tagged `managed-by=tofuops`, `project` and `stack=<env>`, with automatic rotation on, its key policy and the alias `<project>-tfstate-<env>` pointing at it;
- the GitHub Actions OIDC provider: a configured `github.oidc_provider_arn` is read, an existing provider for `https://token.actions.githubusercontent.com` is reused through `ListOpenIDConnectProviders` and `GetOpenIDConnectProvider`, and a missing provider is created with the `sts.amazonaws.com` audience and the two well-known GitHub thumbprints; a provider without `sts.amazonaws.com` in its client IDs fails with no role created;
- the `<project>-tofu-plan` role and one `<project>-tofu-deploy-<env>` role per environment, with the exact trust policies, the inline policies `<project>-tofu-plan-state` and `<project>-tofu-deploy-state`, the `ReadOnlyAccess` plus `deploy.extra_managed_policy_arns` managed attachments, and the optional `deploy.permissions_boundary_arn`;
- the DynamoDB lock table `lock.dynamodb_table` when `lock.mode` is `dynamodb`, created with hash key `LockID`, point-in-time recovery and deletion protection enabled; when `lock.mode` is `s3` no DynamoDB call is issued at all.

Text output: one line per action `<action>  <id>  <resource>`, then the summary `N created, M updated, K unchanged`, then `nothing to do` when no step was created or updated. In a dry run the actions read `would-create`, `would-update` or `unchanged`, and the summary counts them as the steps they stand for. The action ids are `bucket`, `bucket-location` (no action), `versioning`, `encryption`, `public-access-block`, `ownership`, `bucket-policy`, `lifecycle`, `tags`, `oidc`, `role:plan`, `attach:plan`, `role:deploy:<env>`, `attach:deploy:<env>`, `kms:<env>`, `kms-alias:<env>`, `inline:plan`, `inline:deploy:<env>` and `dynamodb`.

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

Every run that gets past the account check appends one audit record with `command: "setup"`, the bucket, the account, the region, the caller ARN, the result (`ok`, `drift` or `error`), the exit code and the duration.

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
- `--config <path>` — path to `tofuops.yaml`. When given, the environment is validated against the configuration, `repo.tf_dir` and `repo.tfvars_dir` are honoured, and the `state_kms_key_arn` placeholder is added.
- `--force` — overwrite an existing tfvars file; the previous content is kept in `<file>.bak`.
- `--stdout` — print the rendered content and write nothing.
- `--json` — emit one JSON document instead of text.

Exit codes: 0 on success; 2 when `--env` is missing, the environment is not configured, the tfvars file already exists without `--force`, or the repository cannot be parsed.

The rendered file always contains the header comment, `stack = "<env>"`, the `state_kms_key_arn` placeholder when `--config` is given, and a commented `# <name> = <default>` line for every non-sensitive variable that has a default. Sensitive variables are never written with a value: their names appear only in the JSON output under `skipped_sensitive`.

```bash
tofuops env scaffold --env dev --repo . --config tofuops.yaml --json
```

```json
{"schema_version":1,"env":"dev","path":"tf/envs/dev.tfvars","written":true,"skipped_sensitive":["sentry_dsn"],"variables":["stack","state_kms_key_arn","lambda_memory_size"]}
```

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

Text output: the header `store=<kind> entry=<entry> env=<env>`, then one `added <KEY>`, `updated <KEY>` or `unchanged <KEY>` line per action sorted by key; when no action is computed (a `--replace` write or the `github` store) one `written <KEY>` line per key written instead.

```
store=ssm entry=/linia/tf/dev env=dev
added SENTRY_DSN
```

JSON output:

```json
{"schema_version":1,"env":"dev","store":"ssm","entry":"/linia/tf/dev","dry_run":false,"actions":[{"key":"SENTRY_DSN","action":"added"}],"written":["SENTRY_DSN"],"verified":true}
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
store=sm entry=linia/tf/dev keys=GRAFANA_AUTH,GRAFANA_URL,SENTRY_DSN
```

JSON output:

```json
{"schema_version":1,"env":"dev","store":"sm","entry":"linia/tf/dev","keys":["GRAFANA_AUTH","GRAFANA_URL","SENTRY_DSN"]}
```

`secrets list` issues no mutating call. The `github` store lists secret names only. Each run appends one audit record with `command: "secrets list"`, the environment, the store kind, the entry, the key names, the result and the exit code.
