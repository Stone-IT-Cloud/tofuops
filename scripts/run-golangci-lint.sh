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
  installed=$(golangci-lint --version | awk '{print $4}' | sed 's/^v//')
  if [ "$installed" = "$pinned_version" ]; then
    exec golangci-lint run "$@"
  fi
  echo "installed golangci-lint $installed does not match the pinned $pinned_version; skipping local lint. CI runs the pinned version." >&2
  exit 0
fi

echo "golangci-lint is unavailable (no go toolchain, no binary); skipping local lint. CI still runs it." >&2
exit 0
