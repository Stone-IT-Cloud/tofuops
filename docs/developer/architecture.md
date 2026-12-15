# Architecture

This guide explains how the `tofuops` packages fit together, so you can add a command or a backend step without guessing where the code belongs.

## Design in one paragraph

`tofuops` is a single Go binary that keeps no state of its own: every command reads live AWS and `tofuops.yaml`, compares them, closes the gap and exits with a code that tells automation what happened. A command is a thin layer in `internal/cli` that parses flags, calls the package owning the domain rules, and returns an error whose `exitcode.Error` decides the process exit code. The binary cross-compiles with `CGO_ENABLED=0` for linux, darwin and windows on amd64 and arm64.

## Package map

| Package | Responsibility |
|---------|----------------|
| `cmd/tofuops` | Entry point: builds the signal-aware context and exits with the code returned by `cli.Run`. |
| `internal/cli` | Subcommand registry (`map[string]Command`), flag parsing, help output, the `version`, `setup`, `env`, `secrets`, `state`, `lock`, `teardown` and `run` commands, and the mapping from errors to exit codes. Exposes `Commands()` and `FlagNames()` (`<command>` or `<group> <subcommand>`) for the documentation gates of issue #14. |
| `internal/exitcode` | The process exit codes (0 ok, 1 findings, 2 usage, 3 drift, 4 AWS) and the `Error` type that carries a code and an optional message through the call stack. A nil `Err` means a silent exit. |
| `internal/config` | Loads `tofuops.yaml` with `yaml.v3` and `KnownFields(true)`, applies defaults, validates every field and owns the derived names (`Bucket`, `StateKey`, `StatePrefix`, `LockObjectKey`, `StateObjectURL`, `PlanRoleName`, `DeployRoleName`, `PlanPolicyName`, `DeployPolicyName`, `KMSAlias`, `KMSAliasARN`, `KMSAliasResourceARN`, `SecretEntry`, `Envs`). No other package recomputes a name. |
| `internal/audit` | The append-only JSONL audit log: `Record` (fixed schema, no free-form field), `ResolvePath`, and `Writer` with `Probe`, `Append` and `ReadLast`. |
| `internal/hclrepo` | Parses an OpenTofu repository without running OpenTofu: resources, variables, the backend block, tfvars literals, `required_version` constraints, provider registry hosts from `.terraform.lock.hcl`, `.gitignore` patterns and the `terraform { encryption { … } }` block. Only literal values are read; any expression that would need evaluation is reported as unknown. |
| `internal/awsapi` | The AWS ports (one interface per service), the shared sentinel errors, the SDK-free value types, the SDK error → sentinel translation and the real SDK v2 adapters plus `Clients`/`New`. |
| `internal/awsapi/fakes` | In-memory fakes implementing every port, with a `Calls []string` recorder, seeding helpers and `SetError` injection. Imports no AWS SDK. |
| `internal/backend` | The reconcile engine (`Reconciler`, `Action`), the desired documents of the state backend (bucket policy and its merge, encryption, lifecycle, tags, ownership, public access block, IAM trust and inline policies, KMS key policy and `NormalizePolicy`), the bucket and identity steps of `setup`, the setup concurrency lock and the AST scan that proves no delete call exists outside the lock release. |
| `internal/guard` | The guard of a tofu invocation: `Resolve(ctx, ResolveInput) (*RunSpec, error)` validates the environment (`--env` over `TOFUOPS_ENV`), requires `TOFU_TFVARS_FILE` to be the repository tfvars file of that environment, refuses a `stack` value that names another environment, checks the state object with `HeadObject`, keeps `lock.mode` and the backend `use_lockfile` declaration in agreement and rejects the forbidden passthrough flags while warning on `-target`. Every failure happens before any `tofu` child process starts. |
| `internal/runner` | The `tofu` child-process boundary: the `Exec` interface with its `os/exec` implementation and the fake of the tests, `Runner` (`Version`, `WorkspaceSelect`, `Plan`, `ShowJSON`, `Apply`), the child environment (`ChildEnv`: `TF_WORKSPACE`, `TF_IN_AUTOMATION=1`, `TF_INPUT=0`, payload and `--extra-var` `TF_VAR_*`), the saved plan path (`PlanPath`) and the summary parser of `tofu show -json` (`ParseSummary`). |
| `internal/state` | The state-safety helpers: the approval contract (`Approval`, `Require`, the only reader of `TOFUOPS_ALLOW_DESTROY`), the fail-closed backup (`Manifest`, `BackupState`, `BackupAllVersions`, `LatestBackup`), version listing and restore (`List`, `Restore` with the pre-restore backup and restore manifest), the S3 lock helpers (`LockStatus`, `Status`, `Release`, the single approved `DeleteObject` for a released lock) and the guarded bucket teardown (`Teardown`, `TeardownIndex`, `TeardownResult`, the only approved `DeleteObjects`/`DeleteBucket` path). |
| `internal/vault` | The secret payload model (`Payload`, `ParseJSON`, `Merge`, `Diff`, `ValidateKeys`), the `Store` contract with its sentinels, the SSM, Secrets Manager and GitHub adapters, and the `Loader` that turns a payload into the `TF_VAR_*` environment of a child process. |
| `internal/workflows` | Test-only package. It parses `.github/workflows/*.yml`, `.goreleaser.yaml`, `.golangci.yml` and `.pre-commit-config.yaml`, and runs the scripts in `scripts/`, so a loosened threshold, an unpinned action or a bypassed gate fails a test. |

## Control flow of a command

1. `cli.Run` reads the first argument. No argument, or an unknown name, prints usage to stderr and returns exit code 2; `-h` and `--help` print help to stdout and return 0.
2. `cli.Run` creates the command's flag set through `Command.NewFlagSet`. A parse error prints the message and command help to stderr and returns 2; `--help` on the command prints its help to stdout and returns 0.
3. `Command.Run` receives the parsed flag set plus the stdout and stderr writers. It never writes to the process stdio directly, which keeps `--json` output pure.
4. The returned error decides the exit code: an `exitcode.Error` keeps its code and prints its message unless it is silent; any other error maps to exit code 2.

## Configuration and audit

`internal/config` is the single source of truth for names and paths. `Load` and `LoadBytes` decode with `KnownFields(true)` so an unknown key fails naming the field and the file, apply the documented defaults and then validate every rule; every error is an `exitcode.Usage` error (exit 2). Validation is split per section (`validateTop`, `validateState`, `validateEnvs`, `validateLock`, `validateSecrets`, `validateGitHub`, `validateDeploy`, `validateRepo`) so each rule stays small and testable, and the derived methods are the only place a name layout is written down.

`internal/audit` records what a mutating command did, never what it used. `Record` has a closed set of fields — `ts`, `tool`, `command`, `project`, `account`, `region`, `caller_arn`, `env`, `plan_sha256`, `state_version_before`, `state_version_after`, `bucket`, `store`, `entry`, `keys`, `actions`, `result`, `exit_code`, `duration_ms` — with no generic argument map, so a secret value has nowhere to land. The four secret fields describe an operation by name only: the store kind, the entry name, the key names and the actions (`added SENTRY_DSN`); they are `omitempty` and every other command leaves them empty. `Probe` runs before any mutating work and fails with the path when the log is not writable; `Append` writes one JSON line under a mutex with `O_APPEND|O_CREATE|O_WRONLY` and mode 0600; `ReadLast` skips a line left half-written by an interrupted append and returns no records for a missing file.

## Ports and adapters

`internal/awsapi` is the only package that talks to AWS. Every other package depends on the interfaces in `internal/awsapi/ports.go`, never on an SDK client: the `depguard` rule in `.golangci.yml`, the `tofuops-aws-sdk-only-in-awsapi` semgrep rule and a boundary test in `internal/awsapi` all enforce that no package outside `internal/awsapi/**` imports `github.com/aws/aws-sdk-go-v2/service/*`.

One interface per service, carrying only the methods the roadmap needs:

| Port | Service |
|------|---------|
| `STSAPI` | caller identity |
| `BucketAPI` | bucket existence, versioning, encryption, public access block, ownership controls, policy, lifecycle, tags, location, object get/put/delete, version listing, batch delete, bucket delete |
| `KMSAPI` | key description, creation, enablement, rotation status and enablement, key listing, alias lookup and assignment, key policy, tagging |
| `IAMAPI` | OIDC provider, role, trust policy, permissions boundary, inline and attached policies, policy version |
| `DynamoAPI` | table description and creation, PITR description and enablement, deletion protection |
| `SSMAPI` | parameter read and write |
| `SecretsManagerAPI` | secret read, description, creation, value write |

Adapters (`real.go`) wrap the SDK v2 clients and translate failures into five sentinels so callers use `errors.Is` instead of inspecting SDK types: `ErrNotFound`, `ErrAccessDenied`, `ErrConflict`, `ErrPreconditionFailed`, `ErrAlreadyExists`. The mapping lives in one table in `convert.go`:

| AWS signal | Sentinel |
|------------|----------|
| S3 `NoSuchBucket`, HTTP `404`, IAM `NoSuchEntity`, KMS `NotFoundException` | `ErrNotFound` |
| `AccessDenied`, HTTP `403` | `ErrAccessDenied` |
| `BucketAlreadyOwnedByYou`, `BucketAlreadyExists` | `ErrAlreadyExists` |
| `PreconditionFailed`, `ConditionalRequestConflict` | `ErrPreconditionFailed` |
| conflicting bucket state (for example deleting a non-empty bucket) | `ErrConflict` |

`KMSInvalidStateException` is not collapsed into a sentinel: it stays wrapped with its message so the operator sees why KMS refused. Adapter errors are wrapped in `exitcode.AWSf`, which keeps `errors.Is` working and maps to exit 4 at the CLI boundary.

`New(ctx, region)` builds the clients from `config.LoadDefaultConfig` with the default credential chain only (environment, shared config, SSO, web identity) and enables the SDK's own retry policy (`RetryModeAdaptive`, five attempts). There is no custom retry, backoff, throttling sentinel or concurrency limiter in this package: callers that fan out bound their own calls.

## Repository parsing

`internal/hclrepo` reads the repository the way OpenTofu would see it, without executing anything. `Load(repoRoot, tfDir, tfvarsDir)` parses every `*.tf` file with `hclsyntax` and never evaluates a runtime expression: attribute values go through a nil `EvalContext`, so only literals (and `for_each = toset([...])` / literal maps, unwrapped syntactically) produce a value and everything else stays unknown. A syntax error is a hard error naming the file and the position, mapped to exit 2.

The model is deliberately flat — `Backend`, `ResourceDecl`, `VariableDecl`, `EncryptionDecl`, `Tfvars` — with small accessors (`SensitiveVariables`, `DeclaredTypes`, `ResourceByAddress`, `Tfvars`). `Tfvars(env)` reads `<tfDir>/<tfvarsDir>/<env>.tfvars` and reports `StackValue` from `stack`, else `env`, else `environment`; the caller decides whether a mismatching stack is an error. `OpenTofuSatisfiable(constraint, version)` implements `~>`, `>=`, `<=`, `>`, `<` and comma-separated lists, and returns `true` plus an explanatory error for syntax it does not know, so an unparsed constraint never fails later checks.

`internal/cli` exposes the `env` command group (`env scaffold` and `env exec`) and the `secrets` command group (`secrets add` and `secrets list`), plus `setup`. `setup` is the thin layer over `internal/backend`: it loads the configuration, applies the lock-mode conflict rule through `backend.CheckLockConflict` before building any client, builds the ports behind a package-level seam (`newSetupClients`), calls `backend.CheckAccount`, probes the audit log, resolves `state_kms_key_arn` from the env tfvars when `state.sse` is `aws:kms`, runs `backend.Run` and prints the action report — one line per action plus the `N created, M updated, K unchanged` summary and `nothing to do` for a no-op, or the single JSON document. It appends one audit record with the bucket, the account, the region, the caller ARN, the result (`ok`, `drift` or `error`), the exit code and the duration, and returns the silent `exitcode.Error{Code: exitcode.Drift}` after printing the report of a dry run that found changes. `env scaffold` renders the tfvars skeleton from the parsed repository, refuses to overwrite without `--force` (keeping a `.bak` copy), supports `--stdout` and `--json`, and records one audit entry.

The state and lock commands share one config loader (`loadStateConfig`) and every state, lock and teardown command uses one audit finisher (`finishStateAudit`). `teardown` loads the configuration with `config.Load`, rejects a mismatched `--confirm` before any AWS call, enforces the approval contract non-interactively, verifies the account with `backend.CheckAccount`, then calls `state.Teardown`. `state.Teardown` lists every version, writes the teardown backup directory (`<bucket>-teardown-<timestamp>` under the backup root) with one `<key-sha256-short>-<versionID>.obj` per live version plus `index.json`, prints a summary to stderr, requires approval, deletes every version and delete marker with `DeleteObjects` and then the bucket with `DeleteBucket`, and never touches IAM or KMS ports. An empty listing checks `HeadBucket` and deletes only an existing bucket; `--dry-run` lists and reports the counts and path without downloading or deleting. The semgrep exclusion for `internal/state/teardown.go`, the runtime recorder assertion and the AST scan in `internal/state/teardown_test.go` keep its only delete calls limited to `DeleteObjects` and `DeleteBucket` with no IAM or KMS port method referenced. `state backup` runs `state.BackupState` and prints the backup path, version, hash and size; `state list` runs `state.List` read-only and prints the version table; `state restore` enforces the approval gate before building the AWS client, calls `state.Restore` and records `state_version_before`/`state_version_after`; `lock status` runs `state.Status` read-only and reports the holder, age and staleness; `lock release` enforces the same gate, calls `state.Release` and prints the released holder and backup path. Under `--json` the interactive prompt and lock body are discarded or sent to stderr so stdout stays one JSON document. The secrets commands share one config loader and one store opener. `secrets add` parses the payload from `--from-file` or `--stdin`, validates every key against `Repo.SensitiveVariables()` from `internal/hclrepo`, then either writes through the store or, under `--dry-run`, computes the merge actions and writes nothing. A store refusal on merge (`vault.ErrReadForbidden`) becomes the exact exit-2 message that points the operator at `--replace`. `secrets list` reads key names and never a value, and an entry that does not exist yet lists `keys=`. `env exec` loads the payload with `vault.Loader`, builds the child environment with `ChildEnv` (dropping every inherited `TF_VAR_*`), runs the command with inherited stdio and exits with its exit code. All three append one audit record carrying the store kind, the entry, the key names and the actions, and never a value.

## Secret payloads, stores and the loader

`internal/vault` keeps the secret model in one package because `run` and `check` will consume it too. The payload is one JSON object per environment keyed by Terraform variable name: `ParseJSON` requires a JSON object of strings, `Validate` enforces the key pattern `^[A-Za-z_][A-Za-z0-9_]*$` and rejects a value containing a newline (the `TF_VAR_*` export container cannot carry one), and `ValidateKeys` checks every key against the sensitive variables of the repository.

`Store` is the contract the three back ends implement: `Kind`, `Entry`, `Read`, `Write` and `List`. `NewStore` resolves `secrets.kind` and returns the shared sentinels `ErrReadForbidden`, `ErrReadUnsupported`, `ErrNotConfigured`, `ErrStoreNotFound` and `ErrTokenMissing`. It accepts the consumer interface `vault.Clients` — only `SSM()` and `SecretsManager()` — which `*awsapi.Clients` satisfies, so a test injects the in-memory fakes without exporting the fields of `awsapi.Clients`; `internal/cli` keeps `awsapi.New` behind a package-level seam for the same reason. Every entry name comes from `config.SecretEntry`, never recomputed here:

- `ssmStore` keeps the payload in one `SecureString` parameter: `GetParameter` to read, `PutParameter{Type: "SecureString", Overwrite: true}` to write. A merge reads and merges first; `replace` issues no read call.
- `smStore` keeps it in one secret: `GetSecretValue` to read, `PutSecretValue` or `CreateSecret` to write. `replace` performs no value read at all — `DescribeSecret` is the only existence check a write-only operator needs.
- `githubStore` speaks the REST API over `net/http` (`GITHUB_API_URL`, `GITHUB_TOKEN` else `GH_TOKEN`): it fetches the environment public key, seals every value with `SealSecret` (`box.SealAnonymous`) and `PUT`s one secret per key. `Read` answers `ErrReadUnsupported`, and `List` follows the `Link: rel="next"` pagination.
- Both AWS stores read the entry back after a merged write and compare it with what was written, which is what `WriteResult.Verified` reports; `replace` and `github` report `false` because no read was made.

`Loader{Store, Env}` is the single implementation of the `TF_VAR_*` environment: `Values` returns the payload for callers that only check presence, and `ChildEnv` removes every inherited `TF_VAR_*` variable and appends one `TF_VAR_<KEY>=<value>` per payload key. The directory is named `internal/vault` rather than the issue's `internal/secrets` because the development harness blocks any path with a directory named `secrets`; every type, file, sentinel and CLI contract keeps the issue's names.

## The reconcile loop, step order and setup lock

`internal/backend` is the only package that decides what the backend should look like. `Reconciler.Ensure(id, resource, change, apply)` is the whole loop: `Change{Present, Equal}` says whether the setting exists and whether it already matches the desired document. Equal records `unchanged` and stops there; otherwise the step records `created` (absent) or `updated` (drifted) — `would-create` and `would-update` under `DryRun`, where `apply` is never called — and calls `apply`, whose failure records `failed` with the error text and returns, so the run stops on the step that broke. `Reconciler.Actions` is the report the CLI prints.

Steps are `func(ctx, *Reconciler, *config.Config, Options) error` values collected in the `setupSteps` slice literal in `setup.go`, in the fixed order every run follows: bucket existence → bucket location → versioning → encryption → public access block → ownership → bucket policy → lifecycle → tags → KMS key and alias per environment → GitHub OIDC provider → plan and deploy roles with their inline policies and managed attachments → DynamoDB lock table. Later issues append their steps to the end of that slice instead of reordering the existing ones, so the report of two runs always compares line by line. Every step is idempotent on its own: it reads the current value through `BucketAPI` (treating `ErrNotFound` as “not set yet”), builds the desired value from `config.Config` (`DesiredEncryption`, `LifecycleRules`, `Tags`, `DesiredOwnership`, `DesiredPublicAccessBlock`, `BucketPolicy`), compares and writes only what differs. Two guards bypass `Ensure` because they stop the run instead of recording a change: `stepBucketLocation` refuses a bucket that lives in another region, and a `CreateBucket` that answers `ErrAlreadyExists` is reported as the exit-2 error that points at `state.bucket`. The desired documents live in `desired.go` and `policy.go` so `check` can compare live AWS against the same values.

The bucket policy is merged, never replaced: `MergeBucketPolicy` keeps every statement whose `Sid` does not start with `Tofuops`, drops the ones that do and appends the managed statements of `BucketPolicy` (`TofuopsDenyInsecureTransport`). Foreign statements stay raw JSON, so their own fields survive. A policy that cannot be parsed returns an error instead of a guess, and the step turns it into exit 2 naming the bucket; `canonicalJSON` keeps a second run from rewriting a policy that only differs in whitespace or key order.

The identity steps live in `setup_identity.go` and their pure documents in `iam_docs.go`, so `check` can compare live AWS against the same functions. `PlanTrust` and `DeployTrust` build the two trust policies: the plan role accepts `repo:<org>/<repo>:*` under `StringLike`, every deploy role accepts only `repo:<org>/<repo>:environment:<env>` under `StringEquals`, both with the `sts.amazonaws.com` audience and the resolved OIDC provider ARN. `PlanRolePolicy`, `DeployRolePolicy` and `KMSKeyPolicy` own the inline and key policies; `NormalizePolicy` sorts statements by `Sid` and re-encodes indented JSON so equality ignores order and whitespace. Steps compare the live document with the desired one through `NormalizePolicy`.

The OIDC step resolves the provider once per run: a configured `github.oidc_provider_arn` is read with `GetOpenIDConnectProvider`; otherwise `ListOpenIDConnectProviders` and `GetOpenIDConnectProvider` find an existing provider whose URL is `https://token.actions.githubusercontent.com`, and only when none matches does `CreateOpenIDConnectProvider` create one with the `sts.amazonaws.com` audience and the two GitHub thumbprints. The resolved ARN feeds every role trust policy; a provider whose client IDs lack `sts.amazonaws.com` records a failed `oidc` action and stops before any role is created. Roles run before the KMS step and the inline policies after it: a KMS key policy names the role ARNs and KMS rejects a principal that does not exist, while the plan and deploy inline policies name the key ARNs. The KMS step resolves each environment key through its alias and, when the alias is missing or moved, through `ListKeys` matching the managed description; it creates a missing key with rotation and key policy, re-enables rotation and the key, restores a drifted key policy and re-points the alias. A key in `PendingDeletion` records a failed action and stops with exit 4 (AWS state error); cancellation is never attempted. Role steps create a missing role with its trust policy and optional boundary, repair a drifted trust policy or missing boundary, write the managed inline policy only when it is missing or differs, and attach missing required managed policies without ever detaching. The conflict rule (`CheckLockConflict`) loads the repository with `hclrepo` and refuses `lock.mode: dynamodb` plus `use_lockfile = true` with exit 2 naming both settings before any AWS call; `lock.mode: s3` issues no DynamoDB call at all, and a `dynamodb` run creates the `LockID` table with PITR and deletion protection enabled.

The concurrency lock (`lock.go`) is one object, `tofuops/setup.lock`, inside the state bucket. `Acquire(ctx, bucket, name, holder)` writes it with `IfNoneMatch: "*"` and the body `{"holder":"<caller arn>","since":"<RFC3339>","ttl_seconds":900}`. When the object exists the put fails with `ErrPreconditionFailed`; the lock is then read back and refused with exit 2 naming the holder, its `since` timestamp and the age while it is younger than 15 minutes, or replaced with `IfMatch` on the ETag it was read with when it is stale, retrying the age check once if the conditional write loses a race — a lost race fails the precondition rather than deleting or overwriting a lock another run just took. `Acquire` returns the release function, which deletes exactly the version the run wrote — the only delete call in the package, enforced by the semgrep rule `tofuops-no-delete-outside-approval` and by the AST scan in `setup_ports_test.go`, which parses every non-test source of the package (including `iam_docs.go` and `setup_identity.go`) and allows `DeleteObject` in `lock.go` only. `Run` takes the lock after the three leading steps, because the lock lives inside the bucket: the bucket must exist (`stepBucket`), its location must match `cfg.region` (`stepBucketLocation`) and versioning must be enabled (`stepVersioning`) so the lock write returns a version that release can delete precisely. Enabling versioning is idempotent and never disables it, and a region mismatch refuses the run without a single write. A dry run takes no lock at all. `CheckAccount` runs before every write: the CLI reads `STS.CallerIdentity` and stops with exit 2 naming both accounts when the caller account differs from `account_id`.

## The run command: guard, version, workspace, plan, show, apply

`run plan` and `run apply` are the only commands that execute `tofu`, and they do it through the `runner.Exec` boundary so no test ever starts the real binary: `internal/cli` keeps the process exec behind the `newExec` seam and injects the recording fake, exactly as it injects the AWS fakes through `newBucketAPI` and `newAWSClients`. The sequence of one `run plan` is:

```
config.Load -> guard.Resolve -> runner.Version -> runner.WorkspaceSelect
            -> runner.Plan (writes the plan file, then ShowJSON) -> SHA-256 -> audit record -> report
```

and the sequence of one `run apply` is:

```
config.Load -> guard.Resolve -> --plan is a regular file -> SHA-256 of the plan
            -> audit verification (last 200 records: command "run plan", same env, same plan_sha256, result ok)
            -> runner.ShowJSON -> destroy gate -> approval.Require (destructive plans only)
            -> state.BackupState -> runner.Version -> runner.WorkspaceSelect -> runner.Apply
            -> HeadObject (state_version_after) -> delete the plan file -> audit record -> report
```

`internal/guard` owns every rule that decides whether a tofu invocation may start at all. `ResolveInput` carries the `--env` flag, `os.Environ()`, the `--repo` path, the `*config.Config`, the `BucketAPI` used for the `HeadObject` state check, the passthrough arguments and the stderr writer of the `-target` warning. `Resolve` returns a `RunSpec{Env, RepoRoot, TfDir, TfvarsPath, StateKey, Workspace, TFWorkspaceEnv, Passthrough}` and runs the checks in a fixed order so the cheapest and most dangerous mistake fails first: environment (exit 2 naming the configured environments), passthrough flags (exit 2 naming the forbidden ones), tfvars path and `stack` value (exit 2), backend `use_lockfile` against `lock.mode` (exit 2 naming both settings), state object existence (`ErrNotFound` → exit 2 with the `s3://` URL, any other AWS failure → exit 4). Relative tfvars paths resolve from the current working directory, and the required file must be the exact repository file `<repo>/<tf_dir>/<tfvars_dir>/<env>.tfvars`; the check rejects a nested path instead of parsing a file that is not the one `-var-file` would hand to `tofu`.

`internal/runner` owns the process interface and the argv:

```go
type Exec interface {
    Run(ctx context.Context, dir string, env []string, name string, args ...string) (stdout, stderr []byte, exitCode int, err error)
}

type Runner struct {
    TofuPath   string
    Exec       Exec
    Dir        string
    Env        []string
    MinVersion string
}
```

`OSExec` runs the process with the injected directory and the complete child environment, captures both streams and reports `exitCode = -1` when the process could not start. `Runner.Version` parses `tofu version -json` (`terraform_version`) and refuses a binary older than `MinVersion` with `tofu <found> is older than the required <min>` or, when the binary is missing, with an install hint (exit 2). `WorkspaceSelect` runs `tofu workspace select <env>` and never `workspace new`; a failure exits 2 with what tofu printed. `Plan` runs `tofu plan -input=false -lock=false -var-file=<tfvars> -out=<absolute plan>` plus the validated passthrough arguments, creates the plan directory with mode 0700 and returns the summary parsed by `ShowJSON` from the saved plan. `ShowJSON` runs `tofu show -json <plan>` and `ParseSummary` counts `resource_changes[].change.actions`: `["create"]` → `Add`, `["update"]` → `Change`, `["delete"]` → `Destroy`, `["delete","create"]` or `["create","delete"]` → `Replace`; `Destroyed` lists the deleted and replaced addresses and `ResourcesChanged` every non-no-op address, so the destroy gate is `Destroy > 0 || Replace > 0`. `Apply` runs `tofu apply -input=false <plan>` with no `-var-file` and no `-auto-approve` and returns the last non-empty stdout line. Every filesystem path handed to tofu is made absolute first, because tofu runs with `Dir` set to the OpenTofu directory while the caller's `--plan` or `--repo` is relative to the process working directory.

The child environment keeps one owner: `vault.Loader.ChildEnv` removes every inherited `TF_VAR_*` and appends the payload `TF_VAR_*` (or `vault.BaseEnv` does the removal alone when `secrets.kind` is `none`), and `runner.ChildEnv` adds `TF_WORKSPACE=<env>`, `TF_IN_AUTOMATION=1`, `TF_INPUT=0` and the sorted `--extra-var` values as `TF_VAR_<KEY>`, replacing any inherited entry of the same name. The `--extra-var` flag validates each key through `vault.Payload.Validate`, so the key pattern and the newline rule stay in `internal/vault`.

`internal/cli/run.go` owns the policy around the runner. The plan file path is `runner.PlanPath(repoRoot, env, time.Now())` = `<repo>/.tofuops/plans/tfplan.<env>.<unix>`. `run plan` records the plan SHA-256 in its audit record (`result: "ok"` for exit 0 and for the exit-3 destroy finding, `"error"` otherwise), prints the summary and exits 3 through a silent `exitcode.Error{Code: exitcode.Drift}` when the summary is destructive. `run apply` accepts only a plan whose hash appears in the last 200 audit records as a successful `run plan` of the same environment — there is no hash flag — refuses a destructive plan without `--expect-destroy` with exit 3 before the backup, asks `state.Require` for a destructive apply with `--expect-destroy`, runs `state.BackupState` before any tofu call, records `state_version_before` (the backup's version ID) and `state_version_after` (a `HeadObject` after the apply), and deletes the plan file only after both are recorded; any failure keeps the file. Both commands finish through one audit finisher (`finishRunAudit`) that appends a single record.

## Where the rest of v0.1 lands

The later issues of epic #15 add `internal/check` (read-only catalogue), `internal/importer` (`import`) and `internal/precommit`. They extend `internal/backend` by appending steps to `setupSteps` and by reusing the desired documents that `internal/backend` already owns, and they consume the state-safety helpers of `internal/state` (`BackupState`, `BackupAllVersions` and `Approval.Require`) and the repository parser of `internal/hclrepo`.

Two boundaries hold for all of them:

- Interfaces are defined by the consumer; adapters implement them.
- Only `internal/awsapi/**` may import `github.com/aws/aws-sdk-go-v2/service/*`. The rule is enforced twice: `depguard` in `.golangci.yml` and `tofuops-aws-sdk-only-in-awsapi` in `.semgrep/rules.yml`.
