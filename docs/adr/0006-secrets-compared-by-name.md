# ADR 0006: Secrets compared by name and never printed

## Status

Accepted.

## Context

Secret values must never leak into terminal output, CI logs, the audit log or an error message, yet the tool still needs to tell an operator which sensitive variables are missing from a payload.

## Decision

Secret checks compare key names only: a `sensitive = true` variable in `variables.tf` must have a matching key in the stored payload. Only key names, store kind, environment and action may appear in output, audit records and errors. Values reach the child process environment of `env exec` and `run` and nowhere else.

## Consequences

Findings and audit records stay safe to paste into an issue. A value cannot be shown for debugging, so operators inspect the store itself when a value is wrong.
