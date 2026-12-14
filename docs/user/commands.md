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
