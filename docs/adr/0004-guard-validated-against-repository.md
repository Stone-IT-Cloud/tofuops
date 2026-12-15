# ADR 0004: Guard validated against the repository

## Status

Accepted.

## Context

Passing the wrong tfvars file or environment to `tofu` is the most common way to plan or apply changes against the wrong stack. A flag check alone cannot prove that the file belongs to the environment.

## Decision

`internal/guard` owns the invocation rules. It resolves the environment from `--env` over `TOFUOPS_ENV`, requires `TOFU_TFVARS_FILE` to be the exact repository tfvars file `<repo>/<tf_dir>/<tfvars_dir>/<env>.tfvars`, refuses a `stack` value naming another environment, checks the state object with `HeadObject`, keeps `lock.mode` and the backend `use_lockfile` in agreement and rejects the forbidden passthrough flags. Every failure happens before any `tofu` process starts.

## Consequences

A copied `prod.tfvars` handed to `--env dev` never reaches `tofu`, and the error names both values. The guard depends on the repository parser in `internal/hclrepo` instead of re-parsing HCL itself.
