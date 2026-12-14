#!/usr/bin/env bash
# Compute the next tofuops release version for a merge to main.
#
# Environment:
#   REPOSITORY, HEAD_SHA  look up the merged pull request labels with gh
#   TOFUOPS_LABELS        newline-separated labels; when set, gh is not called
#   GITHUB_OUTPUT         file that receives version= and skip=
#
# Patch by default, release:minor and release:major override. When HEAD already
# carries a version tag the script reports skip=true, so a second run for the
# same commit creates neither a duplicate tag nor a duplicate release.
set -euo pipefail

emit() {
  if [ -n "${GITHUB_OUTPUT:-}" ]; then
    printf '%s\n' "$1" >> "$GITHUB_OUTPUT"
  fi
  printf '%s\n' "$1"
}

if git tag --points-at HEAD 2>/dev/null | grep -qE '^v[0-9]+\.[0-9]+\.[0-9]+$'; then
  echo "already released: HEAD already carries a version tag"
  emit "skip=true"
  exit 0
fi

latest=$(git tag --list 'v*' --sort=-v:refname | head -n1 || true)
latest=${latest:-v0.0.0}
IFS=. read -r major minor micro <<< "${latest#v}"

labels=${TOFUOPS_LABELS:-}
if [ -z "${TOFUOPS_LABELS+x}" ]; then
  labels=$(gh api "repos/${REPOSITORY}/commits/${HEAD_SHA}/pulls" \
    --jq '.[].labels[].name' 2>/dev/null || true)
fi

bump=patch
if printf '%s\n' "$labels" | grep -qx 'release:major'; then
  bump=major
elif printf '%s\n' "$labels" | grep -qx 'release:minor'; then
  bump=minor
fi

case "$bump" in
  major)
    major=$((major + 1))
    minor=0
    micro=0
    ;;
  minor)
    minor=$((minor + 1))
    micro=0
    ;;
  *) micro=$((micro + 1)) ;;
esac

emit "version=v${major}.${minor}.${micro}"
emit "skip=false"
