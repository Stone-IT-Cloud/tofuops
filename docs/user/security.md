# Security

This guide explains how `tofuops` keeps your state backend safe: what the approval contract forbids, why `setup` never deletes anything, what the identity trust policies allow, how a bucket in the wrong region is refused and how a bucket policy that other teams also write is merged.

## The approval contract

`tofuops setup` converges, it does not destroy. It reads live AWS, computes the desired configuration from `tofuops.yaml` and issues only the calls needed to close the gap, so it contains no delete call at all — no bucket delete, no object delete, no policy-statement delete, no KMS key schedule-deletion. The guarantee is enforced twice in every build: the semgrep rule `tofuops-no-delete-outside-approval` fails when a `Delete*` call appears in the setup package, and the AST scan in `internal/backend/setup_ports_test.go` fails when `setup.go`, `policy.go`, `desired.go`, `reconciler.go`, `iam_docs.go` or `setup_identity.go` references a selector whose name starts with `Delete` or `ScheduleKeyDeletion`. `DeleteRolePermissionsBoundary`, `DeleteRole`, `DeleteKey` and `ScheduleKeyDeletion` are never used: `setup` only attaches and never detaches a permissions boundary, a managed policy or an inline policy.

The single exception is the setup lock. `internal/backend/lock.go` writes the object `tofuops/setup.lock` in the state bucket before reconciling and deletes that object — the exact version it wrote — when the run ends. That `DeleteObject` is the only delete call in the package, it targets the version this run wrote, and it is the one selector the AST scan whitelists. A lock write that returned no version refuses to release instead of deleting by key, because that would leave a delete marker that hides a successor's lock.

Every destructive state operation — `state restore`, `lock release` and `teardown` today, `run apply` next — lives behind `internal/state/approval.go`. `Require(a Approval) error` is the only code in the repository that reads `TOFUOPS_ALLOW_DESTROY`:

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

Every run that gets past the account check appends one record to the audit log with `command: "setup"`, the bucket, the account, the region, the caller ARN, the result (`ok`, `drift` or `error`), the exit code and the duration in milliseconds. The record carries no per-resource detail and no secret value: the schema of the audit log has no field a secret payload could land in.
