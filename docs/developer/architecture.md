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
| `internal/workflows` | Test-only package. It parses `.github/workflows/*.yml`, `.goreleaser.yaml`, `.golangci.yml` and `.pre-commit-config.yaml`, and runs the scripts in `scripts/`, so a loosened threshold, an unpinned action or a bypassed gate fails a test. |

## Control flow of a command

1. `cli.Run` reads the first argument. No argument, or an unknown name, prints usage to stderr and returns exit code 2; `-h` and `--help` print help to stdout and return 0.
2. `cli.Run` creates the command's flag set through `Command.NewFlagSet`. A parse error prints the message and command help to stderr and returns 2; `--help` on the command prints its help to stdout and returns 0.
3. `Command.Run` receives the parsed flag set plus the stdout and stderr writers. It never writes to the process stdio directly, which keeps `--json` output pure.
4. The returned error decides the exit code: an `exitcode.Error` keeps its code and prints its message unless it is silent; any other error maps to exit code 2.

## Where the rest of v0.1 lands

The later issues of epic #15 add `internal/config` (schema and audit log), `internal/hclrepo` (HCL repository parser and `env scaffold`), `internal/awsapi` (AWS ports, adapters, in-memory fakes and the call recorder), `internal/secrets`, `internal/backend` (`setup`), `internal/state` (approval, backup and lock), `internal/guard` and `internal/runner` (`run plan` / `run apply`), `internal/check` (read-only catalogue), `internal/importer` (`import`) and `internal/precommit`.

Two boundaries hold for all of them:

- Interfaces are defined by the consumer; adapters implement them.
- Only `internal/awsapi/**` may import `github.com/aws/aws-sdk-go-v2/service/*`. The rule is enforced twice: `depguard` in `.golangci.yml` and `tofuops-aws-sdk-only-in-awsapi` in `.semgrep/rules.yml`.
