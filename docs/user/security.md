# Security

This guide explains how `tofuops` keeps your state backend safe: what the approval contract forbids, why `setup` never deletes anything, what the identity trust policies allow, how a bucket in the wrong region is refused and how a bucket policy that other teams also write is merged.

## Bootstrap permissions

The identity that runs `tofuops setup` needs the IAM actions below, grouped by the resource family the adapters in `internal/awsapi` send them to. The **bootstrap admin** profile is what the first run in the account needs, including the create actions; the **steady state** profile is what a later run needs to repair drift once the resources exist, leaving out the create-only actions the first run alone needs.

Check the caller before running `setup` with `tofuops check --config tofuops.yaml --env <env>`: the `IAM-001` check calls `sts:GetCallerIdentity` and simulates the action set of the configured `--env` (or the first configured environment) with `iam:SimulatePrincipalPolicy`, read-only, and reports the missing actions as a `FAIL`. When the caller lacks `iam:SimulatePrincipalPolicy`, the check emits a `WARN` with `observed: "simulation not permitted"` and the remediation to grant it or run the documented admin check — never a `FAIL` for the refused simulation. The DynamoDB lock table family applies only when `lock.mode` is `dynamodb`, and the SSM or Secrets Manager read family only when `secrets.kind` selects that store (`none` and `github` omit both).

### Bootstrap admin profile

Use this profile for the first `tofuops setup` in the account.

| Resource family | IAM actions |
|-----------------|-------------|
| S3 bucket configuration | `s3:CreateBucket`, `s3:ListBucket`, `s3:GetBucketLocation`, `s3:GetBucketVersioning`, `s3:PutBucketVersioning`, `s3:GetEncryptionConfiguration`, `s3:PutEncryptionConfiguration`, `s3:GetBucketPublicAccessBlock`, `s3:PutBucketPublicAccessBlock`, `s3:GetBucketOwnershipControls`, `s3:PutBucketOwnershipControls`, `s3:GetBucketPolicy`, `s3:PutBucketPolicy`, `s3:GetLifecycleConfiguration`, `s3:PutLifecycleConfiguration`, `s3:GetBucketTagging`, `s3:PutBucketTagging`, `s3:GetObject`, `s3:PutObject`, `s3:DeleteObject` |
| KMS | `kms:CreateKey`, `kms:TagResource`, `kms:DescribeKey`, `kms:EnableKey`, `kms:EnableKeyRotation`, `kms:GetKeyRotationStatus`, `kms:GetKeyPolicy`, `kms:PutKeyPolicy`, `kms:ListKeys`, `kms:ListAliases`, `kms:CreateAlias`, `kms:UpdateAlias` |
| IAM roles, policies and OIDC | `iam:GetOpenIDConnectProvider`, `iam:ListOpenIDConnectProviders`, `iam:CreateOpenIDConnectProvider`, `iam:GetRole`, `iam:CreateRole`, `iam:UpdateAssumeRolePolicy`, `iam:PutRolePermissionsBoundary`, `iam:GetRolePolicy`, `iam:PutRolePolicy`, `iam:ListAttachedRolePolicies`, `iam:AttachRolePolicy` |
| DynamoDB lock table | `dynamodb:DescribeTable`, `dynamodb:DescribeContinuousBackups`, `dynamodb:CreateTable`, `dynamodb:UpdateContinuousBackups`, `dynamodb:UpdateTable` |
| STS | `sts:GetCallerIdentity` |
| SSM read | `ssm:GetParameter` |
| Secrets Manager read | `secretsmanager:GetSecretValue`, `secretsmanager:DescribeSecret` |

### Steady state profile

Use this profile for reruns against a backend whose bucket, keys, OIDC provider, roles and optional lock table already exist; it repairs drift and keeps the setup lock without the create-only actions.

| Resource family | IAM actions |
|-----------------|-------------|
| S3 bucket configuration | `s3:ListBucket`, `s3:GetBucketLocation`, `s3:GetBucketVersioning`, `s3:PutBucketVersioning`, `s3:GetEncryptionConfiguration`, `s3:PutEncryptionConfiguration`, `s3:GetBucketPublicAccessBlock`, `s3:PutBucketPublicAccessBlock`, `s3:GetBucketOwnershipControls`, `s3:PutBucketOwnershipControls`, `s3:GetBucketPolicy`, `s3:PutBucketPolicy`, `s3:GetLifecycleConfiguration`, `s3:PutLifecycleConfiguration`, `s3:GetBucketTagging`, `s3:PutBucketTagging`, `s3:GetObject`, `s3:PutObject`, `s3:DeleteObject` |
| KMS | `kms:DescribeKey`, `kms:EnableKey`, `kms:EnableKeyRotation`, `kms:GetKeyRotationStatus`, `kms:GetKeyPolicy`, `kms:PutKeyPolicy`, `kms:ListKeys`, `kms:ListAliases`, `kms:CreateAlias`, `kms:UpdateAlias` |
| IAM roles, policies and OIDC | `iam:GetOpenIDConnectProvider`, `iam:ListOpenIDConnectProviders`, `iam:GetRole`, `iam:UpdateAssumeRolePolicy`, `iam:PutRolePermissionsBoundary`, `iam:GetRolePolicy`, `iam:PutRolePolicy`, `iam:ListAttachedRolePolicies`, `iam:AttachRolePolicy` |
| DynamoDB lock table | `dynamodb:DescribeTable`, `dynamodb:DescribeContinuousBackups`, `dynamodb:UpdateContinuousBackups`, `dynamodb:UpdateTable` |
| STS | `sts:GetCallerIdentity` |
| SSM read | `ssm:GetParameter` |
| Secrets Manager read | `secretsmanager:GetSecretValue`, `secretsmanager:DescribeSecret` |

## The approval contract

`tofuops setup` converges, it does not destroy. It reads live AWS, computes the desired configuration from `tofuops.yaml` and issues only the calls needed to close the gap, so it contains no delete call at all — no bucket delete, no object delete, no policy-statement delete, no KMS key schedule-deletion. The guarantee is enforced twice in every build: the semgrep rule `tofuops-no-delete-outside-approval` fails when a `Delete*` call appears in the setup package, and the AST scan in `internal/backend/setup_ports_test.go` fails when `setup.go`, `policy.go`, `desired.go`, `reconciler.go`, `iam_docs.go` or `setup_identity.go` references a selector whose name starts with `Delete` or `ScheduleKeyDeletion`. `DeleteRolePermissionsBoundary`, `DeleteRole`, `DeleteKey` and `ScheduleKeyDeletion` are never used: `setup` only attaches and never detaches a permissions boundary, a managed policy or an inline policy.

The single exception is the setup lock. `internal/backend/lock.go` writes the object `tofuops/setup.lock` in the state bucket before reconciling and deletes that object — the exact version it wrote — when the run ends. That `DeleteObject` is the only delete call in the package, it targets the version this run wrote, and it is the one selector the AST scan whitelists. A lock write that returned no version refuses to release instead of deleting by key, because that would leave a delete marker that hides a successor's lock.

Every destructive state operation — `state restore`, `lock release`, `teardown` and a destructive `run apply` — lives behind `internal/state/approval.go`. `Require(a Approval) error` is the only code in the repository that reads `TOFUOPS_ALLOW_DESTROY`:

- A non-interactive run succeeds only when `TOFUOPS_ALLOW_DESTROY=1` is set **and** `--confirm=<resource>` equals the resource name (`--env` for state and lock commands, the exact bucket name for `teardown`). The environment variable alone without a matching confirmation fails with exit 2, and a non-interactive run without the environment variable fails with `destructive operation requires a TTY confirmation or TOFUOPS_ALLOW_DESTROY=1 with --confirm=<resource>`.
- An interactive run writes the prompt to stdout, reads one line and compares the trimmed answer to the resource name exactly; any mismatch, including an empty line, fails with `approval aborted: expected "<resource>"` and exit 2.
- Every refusal happens before any destructive or mutating AWS call, so a denied restore issues no `PutObject`, a denied lock release issues no `DeleteObject` and a denied teardown issues no `DeleteObjects` or `DeleteBucket`. `teardown` also checks `--confirm` before the account guard and lists nothing in a non-interactive shell without the environment variable.

`internal/state/approval.go` holds the helper; `internal/state/lock.go` releases the lock object and `internal/state/teardown.go` deletes the state bucket's versions and bucket, and those are the only files besides `internal/awsapi/**` and `internal/backend/lock.go` allowed a `Delete*` call. The semgrep rule `tofuops-no-delete-outside-approval` whitelists exactly those four places. The lock release deletes only the current version of `<key>.tflock`, after the approval gate and after writing its backup; it never deletes the state object.

### Teardown

`teardown` is the only command that deletes the state bucket. Its contract is:

- The backup completes before any delete: `ListObjectVersions` lists every key and version, every non-delete-marker version is downloaded verbatim into `$TOFUOPS_BACKUP_DIR/<bucket>-teardown-<UTC timestamp>/` (or `.tofuops/backups/<bucket>-teardown-<UTC timestamp>/`), and `index.json` records the bucket, region, timestamps and every object with its key, version ID, ETag, size, SHA-256 and delete-marker flag. Delete markers are indexed with `delete_marker: true` and no file. A download failure exits 4, writes no complete index and issues zero delete calls, leaving the partial backup directory for inspection.
- Approval names the exact bucket: `--confirm=<bucket>` must equal `state.bucket` and a non-interactive run also needs `TOFUOPS_ALLOW_DESTROY=1`. The account guard compares `STS.CallerIdentity.Account` with `account_id` before listing and exits 2 on mismatch.
- Only the bucket's versions and the bucket itself are deleted, with `DeleteObjects` and then `DeleteBucket`; an empty listing deletes the bucket only when `HeadBucket` reports it exists, still behind approval. `--dry-run` lists and reports the counts and backup path without downloading, writing or deleting anything.
- Nothing else is deleted or modified: IAM roles, inline policies, the GitHub OIDC provider, KMS keys and the DynamoDB lock table are never touched. The command prints `note: IAM roles and KMS keys are not deleted by teardown`.

Recovery after a teardown uses the backup directory: read `index.json`, recreate the bucket with `tofuops setup` (which provisions the bucket, policy and identity again), and upload each `.obj` body back to its `key` with `aws s3api put-object --bucket <bucket> --key <key> --body <file>` or your own upload tooling; the recorded SHA-256 verifies each body before you upload it. `tofuops state restore` restores an older S3 version while the bucket still exists; after a teardown there are no S3 versions left, so recovery starts from the local backup. Keep the backup directory outside the repository and never upload it to a public location: state objects can contain sensitive outputs.

### Fail-closed state backup

No command overwrites or deletes state or a lock without a verified local backup first. `state.BackupState` downloads the newest state object, rejects an empty body with `state object <key> is empty`, computes the SHA-256 and size, and writes the `.tfstate` copy, its `.json` manifest and the `latest.json` pointer. Any read or write failure — a refused `GetObject`, a full disk, an unwritable directory — returns exit 4 and the caller does not continue: a failed pre-restore backup issues no `PutObject`, and a failed lock backup issues no `DeleteObject`.

The backup root is `$TOFUOPS_BACKUP_DIR` when set, otherwise `.tofuops/backups/<project>` relative to the current working directory. Backups live under `<backupDir>/<env>/` and are named `<UTC RFC3339Nano compact>-<versionID>.tfstate` with the same base name and `.json` manifest; `latest.json` always points at the newest backup. Restored content is recorded as `<backupDir>/<env>/restore-<timestamp>.tfstate` plus its `.json` manifest with the verified SHA-256 and the requested version ID. Lock backups live at `<backupDir>/<env>/locks/<timestamp>.lock.json` and carry the lock body and the object metadata (bucket, key, version ID, ETag, size, last-modified time, holder). Backup files are created with mode 0600 inside directories created with mode 0700. The backup root and the lock bodies are local operator data; `tofuops` never uploads a backup and never prints a secret value, only lock information and hashes.

**Backup retention**: local backups stay bounded by `backups.keep_last` (default 20) and `backups.max_age_days` (default 30) in `tofuops.yaml`. After a successful `BackupState` write — `state backup`, the pre-restore backup of `state restore` and the pre-apply backup of `run apply` — `internal/state.PruneBackups` removes the backup pairs of the environment directory that are outside both bounds: a backup survives when it is the file just written, when it is among the newest `keep_last` backups by filename timestamp, or when its filename timestamp is newer than `max_age_days`. A zero `keep_last` disables only the count bound, a zero `max_age_days` disables only the age bound, and both zero is rejected by configuration validation because it would mean no retention at all. Pruning removes only a regular `.tfstate` file matching the `backupBase` naming pattern together with its matching `.json` manifest; it never deletes the file just written, never touches `locks/`, `latest.json`, `index.json`, any `*-teardown-*` directory, `restore-<timestamp>` files, files of any other name or an unpaired `.tfstate` or `.json` file. The same retention defaults apply to the pre-restore backup, which has no configuration section of its own.

## The `run` guard, destroy gate and plan hash binding

`tofuops run plan` and `tofuops run apply` operate OpenTofu behind a guard that finishes before any `tofu` child process starts:

- **Environment**: `--env` wins over `TOFUOPS_ENV`. A missing value exits 2 with `environment not set: pass --env or set TOFUOPS_ENV`, and a value that is not one of the configured `envs` exits 2 naming the configured environments.
- **Tfvars**: `TOFU_TFVARS_FILE` is mandatory and never defaulted (`TOFU_TFVARS_FILE must be set to tf/envs/<env>.tfvars`). The path is resolved to an absolute path, its base name must equal `<env>.tfvars`, it must be the repository tfvars file `<repo>/<repo.tf_dir>/<repo.tfvars_dir>/<env>.tfvars` (an absolute path inside the repository or a path resolved from the current directory), the file must exist, and a `stack` value that differs from `<env>` exits 2 naming both values. A copied `prod.tfvars` handed to `--env dev` can therefore never reach `tofu`.
- **State**: `HeadObject` on the state key of the environment must succeed. `ErrNotFound` exits 2 with `state object <key> is missing for env <env>; import or restore the state before running tofu` and the `s3://` URL of the object; any other AWS failure stays exit 4.
- **Backend lock mode**: a repository whose `backend "s3"` block declares `use_lockfile` differently from `lock.mode` — `lock.mode: s3` needs `use_lockfile = true`, `dynamodb` and `none` need it off — exits 2 naming both settings before any tofu call. A remote or cloud backend is not subjected to the lockfile rule.
- **Passthrough flags**: arguments after `--` are forwarded to `tofu plan` except `-auto-approve`, `-var-file`, `-var`, `-backend-config`, `-upgrade`, `-reconfigure` and `-migrate-state`, which exit 2 naming them. `-target=<address>` is allowed and prints `WARNING: -target narrows the plan` to stderr; `-refresh=false` is allowed. `run apply` accepts no tofu arguments after `--` at all.
- **Child environment isolation**: the child environment is built by the same `vault.Loader` as `env exec`: every inherited `TF_VAR_*` is dropped, the payload keys become `TF_VAR_<KEY>`, then `TF_WORKSPACE=<env>`, `TF_IN_AUTOMATION=1` and `TF_INPUT=0` are set, replacing any inherited value of those three names, and `--extra-var KEY=VALUE` adds further `TF_VAR_<KEY>` values. No `TF_VAR_*` value is ever printed, logged or recorded in the audit log.
- **Version and workspace**: `tofu version -json` must satisfy `repo.min_tofu_version` (lower exits 2 with `tofu <found> is older than the required <min>`; a missing binary exits 2 with an install hint), and `tofu workspace select <env>` must succeed. The runner never calls `workspace new`, so a missing workspace exits 2 with what tofu printed.

**Destroy gate**: a plan whose summary (`tofu show -json`) destroys or replaces at least one resource makes `run plan` print the affected addresses and exit 3. `run apply` re-reads the plan with `tofu show -json` and refuses a destructive plan with exit 3 before the backup and before any `tofu` call unless `--expect-destroy` is given; with `--expect-destroy` it requires the approval contract (`TOFUOPS_ALLOW_DESTROY=1` plus `--confirm=<env>` in a non-interactive shell, or a typed `<env>` at a TTY). A destructive apply therefore needs both the flag and the approval, and a replace (`["delete","create"]`) counts as destructive and is listed with the destroyed addresses.

**Plan hash binding**: `run plan` records the SHA-256 of the saved plan file as `plan_sha256` in its audit record. When a file audit log is configured, `run apply` reads the last 200 audit records and proceeds only when the most recent `run plan` record with the same environment, the same `plan_sha256` and `result: ok` exists; otherwise it exits 2 with `plan <path> does not match any recorded plan for env <env>; re-run "tofuops run plan"`. There is no flag to pass a hash: the audit record is the authority when a file log is configured.

When `TOFUOPS_AUDIT_LOG=-` streams the audit log, the audit file does not exist to read back, so `run plan` also writes a digest sidecar next to the plan file at `<plan>.sha256.json` with mode 0600 holding the environment and `plan_sha256`, and `run apply` verifies the plan against that sidecar instead of the audit records. The sidecar must exist, parse, name the same environment and record the exact SHA-256 of the plan file; a missing, mismatched, unparsable or wrong-environment sidecar exits 2 telling the operator to re-run `tofuops run plan`, before any `tofu` call. The guarantee level matches a local file next to the plan: the sidecar and plan share the same filesystem trust boundary, so it catches a stale plan, another environment's plan, a modified plan file or a hand-crafted plan with no matching sidecar, but it is not an append-only history — anyone who can write the plan directory can also alter or delete the sidecar, unlike the audit log file. Archive the streamed audit lines with the plan and sidecar in CI, because the stream itself is not stored by `tofuops`.

**Backup before apply and plan file policy**: `run apply` calls `state.BackupState` before `tofu version`, `tofu workspace select` and `tofu apply`, and a failed backup exits 4 with no apply. On success the state version before (the backup's version ID) and after (from `HeadObject`) are recorded as `state_version_before` and `state_version_after`, and the plan file is deleted only after the apply and after `state_version_after` is recorded. Any failure keeps the plan file for inspection. `run apply` never passes `-auto-approve` or `-var-file`: it applies only the saved plan with `tofu apply -input=false <plan>`.

## Identity: trust policies, KMS keys and roles

`setup` provisions least-privilege GitHub Actions identity and never deletes or detaches it.

- **Plan trust**: `repo:<org>/<repo>:*` with `StringLike` on `token.actions.githubusercontent.com:sub` and `StringEquals` on `token.actions.githubusercontent.com:aud` = `sts.amazonaws.com`. The plan role can run from any branch or pull request of the repository, so it may only read.
- **Deploy trust**: `StringEquals` on `token.actions.githubusercontent.com:sub` = `repo:<org>/<repo>:environment:<env>`, exact and without a wildcard, plus the same audience. One deploy role exists per environment and only the GitHub environment with that exact name can assume it; a widened `repo:<org>/<repo>:*` trust is rewritten back to the exact subject on the next run.
- **Plan role least privilege**: the inline policy `<project>-tofu-plan-state` grants only `s3:GetObject` and `s3:ListBucket` on the state bucket and the configured state prefix, `kms:Decrypt` and `kms:DescribeKey` on the environment keys, and the read action of the configured secret store (`ssm:GetParameter`, `secretsmanager:GetSecretValue` and `secretsmanager:DescribeSecret`, or nothing for `github`/`none`). It never carries `s3:PutObject`, `s3:DeleteObject`, `s3:DeleteBucket`, `kms:Encrypt`, `kms:GenerateDataKey`, `iam:*` write actions, `ssm:PutParameter` or `secretsmanager:PutSecretValue`.
- **Deploy role least privilege**: the inline policy `<project>-tofu-deploy-state` grants read, write and delete of the state objects of its own environment prefix, the four `kms:Decrypt`/`Encrypt`/`GenerateDataKey`/`DescribeKey` actions on that environment's key, and the same secret-read action, restricted to its own environment.
- **One KMS key per environment**: each environment has a symmetric key with automatic rotation enabled and the alias `<project>-tfstate-<env>`. Its key policy delegates administration to the account root, lets the plan role decrypt and describe the key, and lets the deploy role of that environment encrypt, decrypt, generate data keys and describe it. No wildcard principal is granted decrypt. A key in `PendingDeletion` stops the run with a `failed` action and exit 4 telling the operator to cancel the deletion: `setup` never schedules a deletion and never attempts to cancel one.
- **Permissions boundary and attachments**: when `deploy.permissions_boundary_arn` is set, every plan and deploy role must carry it; when a role lacks it, `setup` attaches it and reports the role `updated`. When the setting is empty an existing boundary is left alone — `setup` never detaches a boundary. Both roles carry `arn:aws:iam::aws:policy/ReadOnlyAccess` plus `deploy.extra_managed_policy_arns` (deduplicated); missing required policies are attached and extra policies found attached are reported by `check` but never detached.
- **OIDC provider reuse**: when `github.oidc_provider_arn` is set, `setup` reads that provider; otherwise it lists the account providers and reads each one to find `https://token.actions.githubusercontent.com`. An existing provider is reused, never duplicated. If the resolved provider does not list `sts.amazonaws.com` in its client IDs, the `oidc` action is `failed`, the run stops and no role is created.
- **Foreign inline policies**: `setup` reads and writes only its own inline policy names (`<project>-tofu-plan-state` and `<project>-tofu-deploy-state`); any other inline policy on a role is left untouched.

## DynamoDB lock table

The DynamoDB lock table is created only when `lock.mode` is `dynamodb`. `setup` creates it with hash key `LockID` and enables point-in-time recovery and deletion protection, re-enabling either when it is off; it never deletes the table or changes its billing mode. When `lock.mode` is `s3`, `setup` issues no DynamoDB call at all. Configuring `lock.mode: dynamodb` while the OpenTofu repository declares `use_lockfile = true` is refused with exit 2 naming both settings, before any AWS client or call is made, so the two lock mechanisms never race silently.

## Nothing foreign is overwritten

- **Bucket policy**: statements whose `Sid` does not start with `Tofuops` are kept in their original order, and statements whose `Sid` starts with `Tofuops` belong to tofuops and are replaced by the managed set. A policy tofuops cannot parse is never overwritten: the run stops with exit 2 naming the bucket and issues no `PutBucketPolicy` call.
- **Bucket tags**: tofuops writes `managed-by=tofuops`, `project=<project>` and `component=opentofu-state`; every other tag on the bucket is preserved.
- **Version history**: `setup` only ever sets versioning to `Enabled`. It never suspends versioning, because that would stop the version history of your state.

## Region mismatch

An S3 bucket cannot be moved between regions. When the state bucket already exists and `GetBucketLocation` reports a region other than `region` in `tofuops.yaml`, `setup` aborts with exit 2 naming the bucket and both regions, before it writes anything — not even the lock object, because the lock lives inside the state bucket and is taken only after the location check. The fix is a configuration whose `region` matches where the bucket lives, or a new `state.bucket`; the default bucket name already carries the account id, so two accounts never collide.

A bucket name that is already taken globally — another account owns it — makes the create call fail with `BucketAlreadyExists`. `setup` reports it as a configuration error (exit 2) naming the bucket and `state.bucket` and does not retry.

## Policy merge rule

`tofuops` manages exactly one bucket policy statement in this release:

```json
{"Sid":"TofuopsDenyInsecureTransport","Effect":"Deny","Principal":"*","Action":"s3:*","Resource":["arn:aws:s3:::<bucket>","arn:aws:s3:::<bucket>/*"],"Condition":{"Bool":{"aws:SecureTransport":"false"}}}
```

`MergeBucketPolicy(existing, desired)` keeps every statement whose `Sid` does not start with `Tofuops` in its original order, drops the existing statements whose `Sid` starts with `Tofuops` and appends the managed statements. The merged document is written only when its canonical JSON differs from the policy the bucket already holds, so a second run issues no write. Use a `Sid` that does not start with `Tofuops` for every statement you add yourself: a statement with that prefix is treated as tofuops-owned and replaced.

## Concurrency lock

Two `setup` runs against the same bucket must not interleave. Before reconciling the remaining steps — and after the bucket exists in the configured region with versioning enabled, so the lock always carries a version — `setup` writes `tofuops/setup.lock` with `IfNoneMatch: "*"` and the document `{"holder":"<caller arn>","since":"<RFC3339>","ttl_seconds":900}`. When the object already exists, `setup` reads it and refuses with exit 2 naming the holder, its `since` timestamp and the age of the lock while the lock is younger than 15 minutes. A lock older than 15 minutes is stale: `setup` replaces it with `IfMatch` on the ETag it read, so a writer that lost the race fails the precondition instead of replacing a lock another run just took, and retries the age check once when the object changed in between. A takeover never deletes the lock: the only delete is the release of the version the run itself wrote. `--dry-run` takes no lock and writes nothing at all.

## Audit record

Every run that gets past the account check appends one record to the audit log with `command: "setup"`, the bucket, the account, the region, the caller ARN, the result (`ok`, `drift` or `error`), the exit code and the duration in milliseconds. The record carries no per-resource detail and no secret value: the schema of the audit log has no field a secret payload could land in. When `TOFUOPS_AUDIT_LOG=-`, records stream as JSONL instead of being written to a file: to stdout in text mode and to stderr when the command runs with `--json`, so stdout stays exactly one JSON document; the stream probe succeeds without touching the filesystem; streaming `run apply` verifies the plan against the `<plan>.sha256.json` sidecar written by `run plan` instead of reading back audit records, as described under plan hash binding.
