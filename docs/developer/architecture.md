# Architecture

This guide explains how the `tofuops` packages fit together, so you can add a command or a backend step without guessing where the code belongs.

## Design in one paragraph

`tofuops` is a single Go binary that keeps no state of its own: every command reads live AWS and `tofuops.yaml`, compares them, closes the gap and exits with a code that tells automation what happened. A command is a thin layer in `internal/cli` that parses flags, calls the package owning the domain rules, and returns an error whose `exitcode.Error` decides the process exit code. The binary cross-compiles with `CGO_ENABLED=0` for linux, darwin and windows on amd64 and arm64.

## Package map

| Package | Responsibility |
|---------|----------------|
| `cmd/tofuops` | Entry point: builds the signal-aware context and exits with the code returned by `cli.Run`. |
| `internal/cli` | Subcommand registry (`map[string]Command`), flag parsing, help output, the `version` command, and the mapping from errors to exit codes. Exposes `Commands()` and `FlagNames()` for the documentation gates of issue #14. |
| `internal/exitcode` | The process exit codes (0 ok, 1 findings, 2 usage, 3 drift, 4 AWS) and the `Error` type that carries a code and an optional message through the call stack. A nil `Err` means a silent exit. |
| `internal/config` | Loads `tofuops.yaml` with `yaml.v3` and `KnownFields(true)`, applies defaults, validates every field and owns the derived names (`Bucket`, `StateKey`, `StatePrefix`, `LockObjectKey`, `StateObjectURL`, `PlanRoleName`, `DeployRoleName`, `KMSAlias`, `KMSAliasARN`, `SecretEntry`, `Envs`). No other package recomputes a name. |
| `internal/audit` | The append-only JSONL audit log: `Record` (fixed schema, no free-form field), `ResolvePath`, and `Writer` with `Probe`, `Append` and `ReadLast`. |
| `internal/hclrepo` | Parses an OpenTofu repository without running OpenTofu: resources, variables, the backend block, tfvars literals, `required_version` constraints, provider registry hosts from `.terraform.lock.hcl`, `.gitignore` patterns and the `terraform { encryption { … } }` block. Only literal values are read; any expression that would need evaluation is reported as unknown. |
| `internal/awsapi` | The AWS ports (one interface per service), the shared sentinel errors, the SDK-free value types, the SDK error → sentinel translation and the real SDK v2 adapters plus `Clients`/`New`. |
| `internal/awsapi/fakes` | In-memory fakes implementing every port, with a `Calls []string` recorder, seeding helpers and `SetError` injection. Imports no AWS SDK. |
| `internal/workflows` | Test-only package. It parses `.github/workflows/*.yml`, `.goreleaser.yaml`, `.golangci.yml` and `.pre-commit-config.yaml`, and runs the scripts in `scripts/`, so a loosened threshold, an unpinned action or a bypassed gate fails a test. |

## Control flow of a command

1. `cli.Run` reads the first argument. No argument, or an unknown name, prints usage to stderr and returns exit code 2; `-h` and `--help` print help to stdout and return 0.
2. `cli.Run` creates the command's flag set through `Command.NewFlagSet`. A parse error prints the message and command help to stderr and returns 2; `--help` on the command prints its help to stdout and returns 0.
3. `Command.Run` receives the parsed flag set plus the stdout and stderr writers. It never writes to the process stdio directly, which keeps `--json` output pure.
4. The returned error decides the exit code: an `exitcode.Error` keeps its code and prints its message unless it is silent; any other error maps to exit code 2.

## Configuration and audit

`internal/config` is the single source of truth for names and paths. `Load` and `LoadBytes` decode with `KnownFields(true)` so an unknown key fails naming the field and the file, apply the documented defaults and then validate every rule; every error is an `exitcode.Usage` error (exit 2). Validation is split per section (`validateTop`, `validateState`, `validateEnvs`, `validateLock`, `validateSecrets`, `validateGitHub`, `validateDeploy`, `validateRepo`) so each rule stays small and testable, and the derived methods are the only place a name layout is written down.

`internal/audit` records what a mutating command did, never what it used. `Record` has a closed set of fields — `ts`, `tool`, `command`, `project`, `account`, `region`, `caller_arn`, `env`, `plan_sha256`, `state_version_before`, `state_version_after`, `bucket`, `result`, `exit_code`, `duration_ms` — with no generic argument map, so a secret value has nowhere to land. `Probe` runs before any mutating work and fails with the path when the log is not writable; `Append` writes one JSON line under a mutex with `O_APPEND|O_CREATE|O_WRONLY` and mode 0600; `ReadLast` skips a line left half-written by an interrupted append and returns no records for a missing file.

## Ports and adapters

`internal/awsapi` is the only package that talks to AWS. Every other package depends on the interfaces in `internal/awsapi/ports.go`, never on an SDK client: the `depguard` rule in `.golangci.yml`, the `tofuops-aws-sdk-only-in-awsapi` semgrep rule and a boundary test in `internal/awsapi` all enforce that no package outside `internal/awsapi/**` imports `github.com/aws/aws-sdk-go-v2/service/*`.

One interface per service, carrying only the methods the roadmap needs:

| Port | Service |
|------|---------|
| `STSAPI` | caller identity |
| `BucketAPI` | bucket existence, versioning, encryption, public access block, ownership controls, policy, lifecycle, tags, location, object get/put/delete, version listing, batch delete, bucket delete |
| `KMSAPI` | key description, creation, rotation, alias lookup and assignment, key policy, tagging |
| `IAMAPI` | OIDC provider, role, trust policy, permissions boundary, inline and attached policies, policy version |
| `DynamoAPI` | table description and creation, PITR, deletion protection |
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

`internal/cli` exposes the `env` command group (`env scaffold`): it renders the tfvars skeleton from the parsed repository, refuses to overwrite without `--force` (keeping a `.bak` copy), supports `--stdout` and `--json`, and records one audit entry.

## Where the rest of v0.1 lands

The later issues of epic #15 add `internal/awsapi` (AWS ports, adapters, in-memory fakes and the call recorder), `internal/secrets`, `internal/backend` (`setup`), `internal/state` (approval, backup and lock), `internal/guard` and `internal/runner` (`run plan` / `run apply`), `internal/check` (read-only catalogue), `internal/importer` (`import`) and `internal/precommit`.

Two boundaries hold for all of them:

- Interfaces are defined by the consumer; adapters implement them.
- Only `internal/awsapi/**` may import `github.com/aws/aws-sdk-go-v2/service/*`. The rule is enforced twice: `depguard` in `.golangci.yml` and `tofuops-aws-sdk-only-in-awsapi` in `.semgrep/rules.yml`.
