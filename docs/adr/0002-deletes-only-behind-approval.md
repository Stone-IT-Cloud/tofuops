# ADR 0002: Deletes only behind the approval gate

## Status

Accepted.

## Context

A tool that deletes state versions or lock objects must make an accidental delete impossible, not merely unlikely. Delivering destructive calls from the same paths that create resources is the easiest way to lose state.

## Decision

All destructive paths live in `internal/state/approval.go` and its callers. Non-interactive runs need a typed confirmation of the exact resource name plus `TOFUOPS_ALLOW_DESTROY=1`; interactive runs prompt for the name. Every destructive operation takes a backup first and fails closed when the backup fails. `setup` contains no delete call at all except the release of its own concurrency lock.

## Consequences

The approval contract is exercised by tests, the semgrep rule `tofuops-no-delete-outside-approval` and an AST scan of the setup package. Operators pay one extra confirmation for destructive commands, and every refusal leaves the resources untouched.
