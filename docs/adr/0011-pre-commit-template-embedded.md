# ADR 0011: Pre-commit template from an embedded template

## Status

Accepted.

## Context

Each repository that tofuops manages needs the same pinned OpenTofu pre-commit hook set. Downloading it at install time would make the result depend on the network and on moving tags.

## Decision

`internal/precommit` embeds `.pre-commit-config.yaml.tmpl` with `//go:embed` and holds every upstream revision as a constant. Rendering is deterministic (LF, trailing newline, no timestamps); `tofuops precommit install` writes a missing file, leaves an equal file untouched, backs up a drifted file before `--force` replaces it and installs the git hooks; `tofuops precommit template` prints the same bytes, and check `REPO-008` compares a repository against it.

## Consequences

The configured hook set is reproducible offline and upgrades happen in one place. Projects gain the pinned hooks with one command, and drift is detectable without network access.
