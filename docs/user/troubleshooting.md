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

## unknown secret keys NOT_A_VARIABLE

The payload contains a key that matches no variable declared `sensitive = true` in the repository's `variables.tf`, even case-insensitively. Payload keys are the variable names as declared in `variables.tf`; keys that only differ by case are accepted and stored under the declared name. Fix the typo, declare the variable sensitive, or pass `--allow-unknown` to keep unknown keys as given when the key is intentionally not read by OpenTofu. Nothing was written.

## value for sentry_dsn contains a newline, which is not supported by the TF_VAR export container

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

## check --drift reports drift

`tofuops check --drift` runs a read-only detailed-exitcode `tofu plan` per environment and exits 3 when at least one resource would be created, updated, deleted or replaced. The report lists each address with its normalized action (`create`, `update`, `delete`, `replace`) and the counts; nothing was applied and no plan file was written. Review the addresses and run `tofuops run plan` to produce a guarded saved plan you can inspect and then `tofuops run apply` to reconcile. `drift: true` with an empty `resources` array means an output-only change. Exit 2 is a configuration or guard error (missing or mismatched `TOFU_TFVARS_FILE`, missing state object, unconfigured environment, forbidden passthrough flag) and happens before any `tofu` call; exit 4 is a tofu, AWS or IO failure. The caller needs only the read-only plan role. See [commands.md](commands.md#drift-report) for the flags, JSON shape and exit-code table.

## environment not set, or the environment is not configured

`tofuops run plan` and `tofuops run apply` take the environment from `--env`, else from `TOFUOPS_ENV`. A missing value exits 2 with `environment not set: pass --env or set TOFUOPS_ENV`; a value that is not listed under `envs` in `tofuops.yaml` exits 2 naming the configured environments. Export `TOFUOPS_ENV` or pass `--env`, and check that the name is one of the configured `envs`. See [commands.md](commands.md#run-plan).

## TOFU_TFVARS_FILE must be set to tf/envs/<env>.tfvars

`TOFU_TFVARS_FILE` is mandatory for `run plan` and `run apply` and is never defaulted, so a run can never pick up a tfvars file by accident. Point it at the repository tfvars file of the environment you are operating:

```bash
export TOFU_TFVARS_FILE=tf/envs/dev.tfvars
```

## tfvars file does not match the environment, or declares another stack

The guard requires the tfvars file to be the repository file of the environment: its base name must be `<env>.tfvars` (`tfvars file <file> does not match environment <env>: expected <env>.tfvars`), it must live in `<repo>/<repo.tf_dir>/<repo.tfvars_dir>/` (`tfvars file <file> is outside the repository tfvars directory <dir>`), and the `stack` value inside it must equal `<env>` (`tfvars file <file> declares stack = "<value>" but the environment is <env>`). A copied `prod.tfvars` handed to `--env dev` is refused with exit 2 before any `tofu` call. Fix `TOFU_TFVARS_FILE`, generate the file with `tofuops env scaffold --env <env>`, or correct the `stack` value.

## state object <key> is missing for env <env>

The guard checks the state object of the environment with `HeadObject` before running `tofu` and exits 2 with `state object <key> is missing for env <env>; import or restore the state before running tofu` and the `s3://` URL of the object. The environment has never been applied, or the state was deleted. Restore a backed-up version (see [commands.md](commands.md#state-restore)) or import the live resources into a fresh state, then re-run. A different AWS failure while reading the object stays exit 4.

## plan <path> does not match any recorded plan for env <env>

`run apply` only applies a plan whose SHA-256 is recorded by a `run plan` of the same environment. The audit log keeps the last 200 records, so the message means the plan file was modified after the plan ran, was produced for another environment, was created by hand, or is stale — its `run plan` record is older than the last 200 audit records. Nothing was applied and no backup was written. Re-run `tofuops run plan` and pass the new plan file it prints. There is no flag to skip this check: the audit log is the only source of truth. See [security.md](security.md#the-run-guard-destroy-gate-and-plan-hash-binding).

## tofu workspace select <env> failed

`run plan` and `run apply` run `tofu workspace select <env>` and surface tofu's message with exit 2 when the workspace does not exist. `tofuops` never creates a workspace, so the workspace list of the state bucket and the configured environment can never drift apart silently. Create the workspace once yourself from the OpenTofu directory (`tofu workspace new <env>`), or check that `TOFU_TFVARS_FILE` and `--env` name the environment you meant.

## forbidden tofu arguments

Only `-target=<address>` and `-refresh=false` are forwarded to `tofu plan`. `-auto-approve`, `-var-file`, `-var`, `-backend-config`, `-upgrade`, `-reconfigure` and `-migrate-state` exit 2 naming the flag, because each of them would let a run escape the environment and tfvars the guard resolved. `run apply` takes no tofu arguments at all.

## check findings

`tofuops check` prints one line per finding and exits 1 when any finding is `FAIL`. The `SEC-*` checks (`SEC-001`, `SEC-002`, `SEC-004`, `SEC-005`) run only with `--secrets`; without it they are skipped. Fix the condition and re-run `tofuops check`; the catalogue in [checks.md](checks.md) lists every ID, severity and condition. The remediation commands per `FAIL` family are:

- **AWS-001** — the credentials belong to another AWS account than `account_id`. Use credentials for the configured account (for example `aws sts assume-role` or switch `AWS_PROFILE`) and re-run `tofuops check`.
- **BK-001, BK-002, BK-003, BK-004, BK-005, BK-006 and BK-007** — the state bucket is missing, in another region, unversioned, unencrypted, public, wrong ownership, missing the managed deny policy or missing a lifecycle rule. Run `tofuops setup` and re-run `tofuops check`.
- **LK-001** — `lock.mode: dynamodb` conflicts with `use_lockfile = true`. Set `use_lockfile = false` in the backend block or set `lock.mode: s3` in `tofuops.yaml`, then run `tofuops setup`.
- **LK-002** — the DynamoDB lock table is missing, not `ACTIVE`, or has PITR or deletion protection off. Run `tofuops setup`.
- **LK-003** — a `.tflock` object is older than 30 minutes. Inspect it with `tofuops lock status --env <env>` and release it with `tofuops lock release --env <env> --confirm=<env>` after confirming no run is active.
- **ST-001 and ST-002** — the state object of a configured env is missing or empty. Apply the stack or restore a non-empty version with `tofuops state restore --env <env> --version-id <id> --confirm=<env>`.
- **KM-001, KM-002 and KM-003** — the env KMS key is missing, disabled or pending deletion, rotation is off, or the alias points at another key. Run `tofuops setup`; a key in `PendingDeletion` needs the scheduled deletion cancelled in KMS first.
- **ID-001, ID-002, ID-003, ID-004 and ID-005** — the GitHub OIDC provider, plan role, deploy role, permissions boundary or managed inline policy differs from the desired document. Run `tofuops setup`.
- **SEC-001** — the secret store is unreachable (credentials, permissions or the GitHub API). Fix the store access and run `tofuops setup` if the role policy is missing.
- **SEC-002 and SEC-004** — a sensitive variable has no stored key, or the stored payload is not a JSON object. Rewrite the payload with `tofuops secrets add --env <env> --replace --from-file payload.json`.
- **REPO-001, REPO-002, REPO-005 and REPO-006** — the backend block differs from `tofuops.yaml`, `required_version` is not satisfied by the installed `tofu`, or `envs/<env>.tfvars` is missing or declares another stack. Edit the backend block or `required_version`, run `tofuops env scaffold --env <env>`, and install OpenTofu matching `repo.min_tofu_version`.
- **AUD-001** — the audit log path is not writable. Set `TOFUOPS_AUDIT_LOG` to a writable path or fix the directory permissions.
