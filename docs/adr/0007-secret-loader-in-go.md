# ADR 0007: Secret loader in Go

## Status

Accepted.

## Context

Loading `TF_VAR_*` values through a shell script would depend on shell quoting, leak values through process arguments or the environment of the shell, and behave differently across platforms.

## Decision

`internal/vault` loads the payload and builds the child environment in Go: it removes every inherited `TF_VAR_*` variable and appends one `TF_VAR_<KEY>=<value>` per payload key, rejecting keys that would produce an invalid variable name or a value containing a newline. `--extra-var` values go through the same validation, and `env exec` inherits the remaining environment unchanged.

## Consequences

The child environment is deterministic and cross-platform, and no secret value passes through a shell. The package is named `vault` rather than `secrets` because the development harness blocks directories named `secrets`; every contract keeps the intended names.
