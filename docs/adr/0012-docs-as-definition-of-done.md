# ADR 0012: Docs as definition of done

## Status

Accepted.

## Context

This is a public project whose manual and developer guide are part of the product. Documentation written as a follow-up drifts from the binary and stops being trusted.

## Decision

A behaviour change updates the affected documents in the same pull request, and a pull request without its documentation is incomplete. `internal/docscheck` turns the rule into tests: README commands, commands and environment-variable coverage, configuration fields and example loading, `docs/user/checks.md` equality with `check --list --markdown`, placeholders, relative links and anchors, the ADR set, the Gemini pin, the release flow and the changelog section. The gates run in `go test ./...`, the CI `docs` job and the pre-commit `docs-gate` hook.

## Consequences

A stale document fails the build instead of passing review. Contributors spend a moment updating the document when they change the binary, and reviewers can trust the manual.
