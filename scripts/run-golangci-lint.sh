#!/usr/bin/env bash
# Run golangci-lint at the version pinned by CI, so pre-commit, the Makefile and
# the pipeline judge the code with the same binary and .golangci.yml.
set -euo pipefail

pinned_version="2.16.0"
module="github.com/golangci/golangci-lint/v2/cmd/golangci-lint"

if command -v go >/dev/null 2>&1; then
  exec go run "${module}@v${pinned_version}" run "$@"
fi

if command -v golangci-lint >/dev/null 2>&1; then
  exec golangci-lint run "$@"
fi

echo "golangci-lint is unavailable (no go toolchain, no binary); skipping local lint. CI still runs it." >&2
exit 0
