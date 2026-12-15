# Configuration

This reference describes every field of `tofuops.yaml`, the derived names tofuops computes from it and the environment variables that change where it writes, so you can write a valid configuration without reading the source.

`tofuops.yaml` lives at the root of the OpenTofu repository. Unknown fields are rejected and the error names both the field and the file, so a typo never passes silently. `schema_version` is required and must be `1`; any other value fails with `schema_version <n> is not supported by this build`.

## Full example

```yaml
# tofuops.yaml — the single configuration file of a tofuops project.
schema_version: 1
project: tofuops
account_id: "123456789012"
region: us-east-1

state:
  prefix: tofuops
  bucket: tofuops-tfstate-123456789012
  key: terraform.tfstate
  sse: aws:kms

envs: [dev, staging, prod]

lock:
  mode: dynamodb
  dynamodb_table: tofuops-state-locks

secrets:
  kind: ssm
  prefix: tofuops

backups:
  keep_last: 20
  max_age_days: 30

github:
  org: Stone-IT-Cloud
  repo: tofuops

deploy:
  extra_managed_policy_arns:
    - arn:aws:iam::123456789012:policy/read-only-extras
  extra_deploy_managed_policy_arns:
    - arn:aws:iam::123456789012:policy/deploy-extras

repo:
  tf_dir: tf
  tfvars_dir: envs
  min_tofu_version: "1.13.0"
  pre_commit:
    tflint_config: .tflint.hcl
```

## Schema

| Field | Type | Required | Default | Validation |
|-------|------|----------|---------|------------|
| `schema_version` | int | yes | — | must be `1` |
| `project` | string | yes | — | `^[a-z0-9][a-z0-9-]{1,30}$` |
| `account_id` | string | yes | — | 12 digits |
| `region` | string | yes | — | `^[a-z]{2}(-[a-z]+)+-\d$` |
| `state.bucket` | string | no | `<project>-tfstate-<account_id>` | lowercase S3 DNS name `^[a-z0-9][a-z0-9.-]{1,61}[a-z0-9]$` |
| `state.prefix` | string | yes | — | `^[a-z0-9][a-z0-9/_-]*$`, no trailing `/` |
| `state.key` | string | no | `terraform.tfstate` | relative path, no `..` |
| `state.sse` | enum | no | `AES256` | `AES256` or `aws:kms` |
| `envs` | []string | yes | — | at least one, each `^[a-z0-9-]+$`, unique |
| `lock.mode` | enum | no | `s3` | `s3`, `dynamodb` or `none` |
| `lock.dynamodb_table` | string | only when `lock.mode` is `dynamodb` | — | `^[A-Za-z0-9_.-]{3,255}$` |
| `secrets.kind` | enum | no | `none` | `ssm`, `sm`, `github` or `none` |
| `secrets.prefix` | string | only when `secrets.kind` is `ssm` or `sm` | — | no leading `/` |
| `backups.keep_last` | int | no | `20` | non-negative; `0` disables this bound |
| `backups.max_age_days` | int | no | `30` | non-negative; `0` disables this bound |
| `github.org` | string | yes | — | non-empty |
| `github.repo` | string | yes | — | non-empty |
| `github.oidc_provider_arn` | string | no | empty | empty or `^arn:aws:iam::\d{12}:oidc-provider/` |
| `deploy.permissions_boundary_arn` | string | no | empty | empty or an ARN |
| `deploy.extra_managed_policy_arns` | []string | no | empty | each an ARN |
| `deploy.extra_deploy_managed_policy_arns` | []string | no | empty | each an ARN |
| `repo.tf_dir` | string | no | `tf` | non-empty |
| `repo.tfvars_dir` | string | no | `envs` | non-empty, relative to `tf_dir` |
| `repo.pre_commit.tflint_config` | string | no | `.tflint.hcl` | non-empty |
| `repo.min_tofu_version` | string | no | `1.13.0` | semver `MAJOR.MINOR.PATCH` |

An ARN matches `^arn:aws[a-z-]*:[a-z0-9-]+:[a-z0-9-]*:([0-9]{12}|aws):.+$`: the account field is either 12 digits or the AWS-managed literal `aws`, so AWS-managed policies such as `arn:aws:iam::aws:policy/AdministratorAccess` and `arn:aws:iam::aws:policy/service-role/...` are accepted in `deploy.permissions_boundary_arn`, `deploy.extra_managed_policy_arns` and `deploy.extra_deploy_managed_policy_arns` (partitions `aws-cn` and `aws-us-gov` included); a placeholder or malformed ARN is still rejected. `deploy.extra_managed_policy_arns` is attached to both the plan role and every deploy role, while `deploy.extra_deploy_managed_policy_arns` is attached only to the deploy roles (`<project>-tofu-deploy-<env>`) so the plan role can stay read-only; both lists are deduplicated in order on top of `ReadOnlyAccess`. The `backups` section bounds the local state backups kept under the backup root: defaults apply when the section or a field is absent, `keep_last: 0` disables only the count bound and `max_age_days: 0` disables only the age bound, and `keep_last: 0` together with `max_age_days: 0` is rejected because it would mean no retention at all. Every backup pair older than both bounds is pruned after each successful backup; [security.md](security.md#fail-closed-state-backup) states exactly what is kept and never pruned.

## Derived names

Every later command uses these names; none of them is recomputed anywhere else.

| Derived value | Rule | Example (`dev`) |
|---------------|------|-----------------|
| State bucket | `state.bucket`, or `<project>-tfstate-<account_id>` | `tofuops-tfstate-123456789012` |
| State prefix | `<state.prefix>/<env>/` | `tofuops/dev/` |
| State key | `<state.prefix>/<env>/<state.key>` | `tofuops/dev/terraform.tfstate` |
| State URL | `s3://<bucket>/<state key>` | `s3://tofuops-tfstate-123456789012/tofuops/dev/terraform.tfstate` |
| Lock object key | `<state key>.tflock` | `tofuops/dev/terraform.tfstate.tflock` |
| Plan role | `<project>-tofu-plan` | `tofuops-tofu-plan` |
| Deploy role | `<project>-tofu-deploy-<env>` | `tofuops-tofu-deploy-dev` |
| KMS alias | `<project>-tfstate-<env>` | `tofuops-tfstate-dev` |
| KMS alias ARN | `alias/<alias>` | `alias/tofuops-tfstate-dev` |
| Secret entry (`ssm`) | `/<secrets.prefix>/<env>` | `/tofuops/dev` |
| Secret entry (`sm`) | `<secrets.prefix>/<env>` | `tofuops/dev` |
| Secret entry (`github`) | `<env>` | `dev` |
| Secret entry (`none`) | empty | — |

## Secret payloads

A secret payload is one JSON object per environment, stored at the secret entry above; the object maps variable names to values and `tofuops env exec` turns them into `TF_VAR_*` variables for the child process. The keys are the variable names exactly as declared in `variables.tf`; a key that only differs by case is accepted and stored under the declared name. Only the key names ever appear in output, in the audit log or in an error message — never a value.

## Environment variables

| Variable | Effect |
|----------|--------|
| `TOFUOPS_AUDIT_LOG` | Absolute or relative path of the JSONL audit log. When set to `-`, records stream as JSONL to stdout, or to stderr when the command runs with `--json` so stdout stays one JSON document. When unset, the log goes to `$XDG_STATE_HOME/tofuops/audit.jsonl`, else `~/.local/state/tofuops/audit.jsonl` (`%LOCALAPPDATA%\tofuops\audit.jsonl` on Windows). |
| `GITHUB_TOKEN` | Token the `github` secret store authenticates with. Needs `secrets: write` on the repository. |
| `GH_TOKEN` | Fallback token used when `GITHUB_TOKEN` is unset. |
| `GITHUB_API_URL` | Base URL of the GitHub REST API for the `github` store; defaults to `https://api.github.com`. |

## Audit record

Every mutating command appends one JSON object per line to the audit log with these fields: `ts` (RFC3339, UTC), `tool` (`tofuops/<version>`), `command`, `project`, `account`, `region`, `caller_arn`, `env`, `plan_sha256`, `state_version_before`, `state_version_after`, `bucket`, `store`, `entry`, `keys`, `actions`, `result` (`ok` or `error`), `exit_code`, `duration_ms`. Only `ts`, `tool`, `command`, `result` and `exit_code` are always present; the rest is omitted when empty, and no field can carry a secret value.

The secret commands (`secrets add`, `secrets list`, `env exec`) fill `store` (the store kind: `ssm`, `sm` or `github`), `entry` (the store-specific entry name), `keys` (the key names written or listed, sorted) and `actions` (one `<action> <key>` per action, such as `added sentry_dsn`). A key name is the only thing a secret operation records: the value never leaves the process except into a child environment.

`setup` fills `actions` with one `<verb> <step> <resource>` entry per reported step action, in report order (for example `created bucket s3://tofuops-tfstate-123456789012` or `updated kms:dev arn:aws:kms:us-east-1:123456789012:alias/tofuops-tfstate-dev`). A dry run records the planned actions as reported (`would-create`, `would-update`, `unchanged`) and a failed run records the actions completed before the failure plus the `failed <step> <resource>` entry. The step id, the resource string and the verb are the only values `setup` records in `actions`; no detail, error text or secret value reaches the field.
