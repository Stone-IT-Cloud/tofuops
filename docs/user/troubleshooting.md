# Troubleshooting

This page explains the failures you are most likely to hit while configuring secrets and running commands with them, what each message means and what to do next.

Every message is written so that no secret value appears in it: only key names, store kinds, entries, environments and actions. If you paste a message into an issue, check it against that rule first.

## cannot read the current payload for ssm: dev; re-run with --replace and the full payload to rotate without read permission

`tofuops secrets add` (or `--dry-run`) runs a merge by default, which needs to read the stored payload and your credentials answered `AccessDenied`. Nothing was written. Either:

- grant read permission (`ssm:GetParameter` plus `kms:Decrypt` for `ssm`; `secretsmanager:GetSecretValue` plus `kms:Decrypt` for `sm`) and re-run, or
- rotate as a write-only operator: pass `--replace` with the **full** payload, because replace never reads the stored one.

`secrets list` reports the same missing permission as exit code 4 with a message stating that read permission is missing.

## secrets.kind is none

`tofuops.yaml` has no `secrets.kind` (the default is `none`) or sets it to `none`, so no store is configured. Set it to `ssm`, `sm` or `github` and, for `ssm` and `sm`, set `secrets.prefix`. The command names the configuration file and the `secrets.kind` field and exits 2. See [configuration.md](configuration.md) and [secrets.md](secrets.md).

## github store: set GITHUB_TOKEN or GH_TOKEN

The `github` store needs a token to read the environment public key and write the sealed secret. Export `GITHUB_TOKEN` (or `GH_TOKEN` as a fallback) with `secrets: write` on the repository, or run the command from a workflow that provides `GITHUB_TOKEN`. Note that the token must belong to a principal that can also see the environment you name, and that in a workflow `GITHUB_TOKEN` usually cannot write repository secrets: use a token or GitHub App credential with the right scope.

## the github store cannot be read back

GitHub environment secrets are write-only: the API never returns a value, so `tofuops env exec` cannot build the child environment from them. Use `secrets.kind: ssm` or `sm` for values a command must read, and keep `github` for the GitHub Actions side of the pipeline.

## no secret payload exists at ssm /linia/tf/dev

`env exec` read an entry that does not exist yet (and `secrets list` would show `keys=`). Write the payload first:

```bash
tofuops secrets add --env dev --from-file payload.json --config tofuops.yaml
```

## unknown secret keys SENTRY_DSN

The payload contains a key that is not declared `sensitive = true` in the repository's `variables.tf`. Fix the typo, declare the variable sensitive, or pass `--allow-unknown` when the key is intentionally not read by OpenTofu. Nothing was written.

## value for SENTRY_DSN contains a newline, which is not supported by the TF_VAR export container

The payload value contains a ``\n`` or ``\r``. A `TF_VAR_*` environment variable cannot carry one. Store a single-line value (a path to a file, a base64 blob or a certificate reference) and let the consumer read the rest.

## The store refuses the write (AccessDenied)

A write failure exits 4 and keeps the AWS error, naming only the store kind and the entry. Check the write permissions of the secret operator described in [secrets.md](secrets.md#write-only-operators): `ssm:PutParameter` plus `kms:Encrypt`/`kms:GenerateDataKey` for `ssm`; `secretsmanager:PutSecretValue` and, when the secret must be created or replaced without a read, `secretsmanager:DescribeSecret` and `secretsmanager:CreateSecret`, plus `kms:Encrypt` for `sm`.

## lock held

`tofuops lock status --config tofuops.yaml --env dev` reports the lock object `<key>.tflock` with its holder, `since` timestamp, age and body. A lock younger than 30 minutes is fresh: wait for the run holding it to finish, or confirm with its holder before touching anything. A lock older than 30 minutes reports `stale: true` — for example when a `tofu` run or CI job was interrupted. `tofuops lock release --config tofuops.yaml --env dev --confirm=dev` (with `TOFUOPS_ALLOW_DESTROY=1` in a non-interactive shell) prints the body, saves it to the backup directory, and only then deletes that `.tflock` version. When no lock exists the command reports `no lock object at <key>.tflock` and exits 2 without deleting anything.

## restore refused without confirmation

`tofuops state restore` and `tofuops lock release` require a typed confirmation of the environment name before any AWS call. In an interactive terminal the command prompts for it; a mismatch or an empty answer fails with `approval aborted: expected "dev"` and exit 2. In a non-interactive shell set both `--confirm=<env>` and `TOFUOPS_ALLOW_DESTROY=1`; without the environment variable the command fails with `destructive operation requires a TTY confirmation or TOFUOPS_ALLOW_DESTROY=1 with --confirm=<resource>`, and with only the variable it still requires a matching `--confirm`. Nothing was changed and no mutating AWS call was issued. See [security.md](security.md#the-approval-contract) for the full approval contract and [commands.md](commands.md#state-restore) for the restore flow.

## teardown refused without confirmation

`tofuops teardown` requires typed confirmation of the exact state bucket name before any delete. A mismatched `--confirm=<value>` fails with `--confirm="<value>" does not equal the state bucket "<bucket>"` and exit 2 before any AWS call. In an interactive terminal the command prompts for the bucket name; a mismatch or empty answer fails with `approval aborted: expected "<bucket>"` and exit 2. In a non-interactive shell set both `--confirm=<bucket>` and `TOFUOPS_ALLOW_DESTROY=1`; without the environment variable it fails with `destructive operation requires a TTY confirmation or TOFUOPS_ALLOW_DESTROY=1 with --confirm=<resource>` and lists nothing, and with only the variable it still requires a matching `--confirm`. No version and no bucket was deleted. See [security.md](security.md#teardown) for the full contract and recovery procedure and [commands.md](commands.md#teardown) for the flow.

## the AWS credentials belong to another account

`tofuops teardown` compares `STS.CallerIdentity.Account` with `account_id` before listing the state bucket and exits 2 naming both accounts on mismatch, so no listing, backup or delete is issued. Use credentials for the configured account, or fix `account_id` in `tofuops.yaml` and re-run.

## teardown backup failed

`tofuops teardown` exits 4 with the download or write error and issues zero delete calls when any version cannot be downloaded or a backup file cannot be written. The partial `<bucket>-teardown-<timestamp>` directory remains for inspection and has no complete `index.json`. Fix the AWS or filesystem failure (for example missing `s3:GetObject`, a full disk or an unwritable `TOFUOPS_BACKUP_DIR`) and re-run; nothing was deleted.

## state object <key> is empty

The state object exists in S3 but its body is zero bytes. `state backup` and `state restore` refuse to write an empty backup or restore empty content (`state object <key> is empty`, exit 4), so no manifest and no new version is created. Check the bucket version history with `tofuops state list --config tofuops.yaml --env dev` and restore a non-empty version instead.
