# ADR 0005: Destroy counts block apply

## Status

Accepted.

## Context

A plan that destroys or replaces resources is the riskiest thing an apply can do, and a replacement destroys the existing object first. Automation must not apply such a plan by accident.

## Decision

`run plan` exits 3 when the saved plan summary destroys or replaces at least one resource and prints the affected addresses; a replacement is listed as destroyed. `run apply` refuses a destructive plan with exit 3 before the backup and before any `tofu` call unless `--expect-destroy` is given, and with the flag it still requires the approval contract.

## Consequences

Destructive changes need an explicit flag and an approval, so a scheduled pipeline stops at the plan instead of applying the destructive change. The destroy summary is parsed by `internal/runner` from `tofu show -json`.
