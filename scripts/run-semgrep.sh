#!/usr/bin/env bash
# Run semgrep SAST over the repository with the project rules in .semgrep/.
#
# TOFUOPS_SEMGREP_PACKS=1 adds the p/golang and p/secrets registry packs, which
# is what CI runs; the pre-commit hook uses the local rules only so a commit
# never depends on the network. A missing semgrep binary skips with a message
# so first-time contributors are not blocked locally.
set -euo pipefail

root=$(git rev-parse --show-toplevel 2>/dev/null || pwd)
cd "$root"

if ! command -v semgrep >/dev/null 2>&1; then
  echo "semgrep is not installed; skipping local SAST. CI still runs it. Install: pip install semgrep==1.185.0" >&2
  exit 0
fi

configs=(--config .semgrep/rules.yml)
if [ "${TOFUOPS_SEMGREP_PACKS:-0}" = "1" ]; then
  configs+=(--config p/golang --config p/secrets)
fi

exec semgrep scan "${configs[@]}" --severity=ERROR --metrics=off --exclude testdata --error --quiet "$@"
