# ADR 0010: Import command machine-first

## Status

Accepted.

## Context

Rebuilding a lost state has to be reviewable by a human and scriptable by an agent. Guessing an import id or emitting an unordered report would make the result impossible to trust or diff.

## Decision

`tofuops import audit` emits a deterministic JSON document with `schema_version: 1`, ordered lists, confidence, evidence and `needs_review` flags. `tofuops import generate` renders sorted `import { to = ... id = "..." }` blocks, comments out every candidate that needs review behind `# REVIEW: <address> ...`, and never guesses an import id. Every type maps to a documented read-only discovery call and import id in `internal/importer/ids.go`.

## Consequences

An agent can consume the audit JSON directly and a human can review the generated blocks before applying them. Ambiguous matches require an operator decision; the command never invents one.
