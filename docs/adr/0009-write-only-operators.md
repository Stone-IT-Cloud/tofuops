# ADR 0009: Write-only operators

## Status

Accepted.

## Context

A least-privilege secret operator may hold write permission without read permission. A merge that always reads the stored payload would fail for that operator and push them towards broader credentials.

## Decision

`tofuops secrets add` merges by default and reads the current payload first; `--replace` writes the whole payload without reading it, so a write-only operator can rotate secrets. When a merge cannot read the entry, the error names the store and environment, suggests `--replace` with the full payload, and never prints a value.

## Consequences

Write-only operators can rotate secrets with a narrow policy. `--replace` overwrites untouched keys by design, so the operator passes the complete payload; the written key names are still reported.
