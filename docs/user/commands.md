# Commands

This manual lists every `tofuops` command, its flags, its exit codes and the JSON document it prints with `--json`, so you can drive the binary from a terminal or from a pipeline.

## Shared behaviour

- Every command accepts `--json`. With `--json`, stdout carries exactly one JSON document and nothing else; progress, warnings and human logs go to stderr. `--json` never changes the exit code.
- Every JSON document carries `"schema_version": 1`.
- `tofuops --help` (or `tofuops -h`) lists every command with a one-line description and exits 0; `tofuops <command> --help` lists the flags of one command.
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

Exit codes: 0 on success; 2 when an unknown flag or a positional argument is passed.

Text output:

```
tofuops 0.1.0 (commit abc1234, built 2026-01-02) — MIT License
```

JSON output:

```json
{"schema_version":1,"version":"0.1.0","commit":"abc1234","date":"2026-01-02","license":"MIT"}
```

The three build fields are set at link time by goreleaser; a binary built from a working tree reports `dev`, `none` and `unknown`.
