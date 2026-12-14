#!/usr/bin/env bash
# Compute the next tofuops release version for a merge to main.
#
# Environment:
#   REPOSITORY, HEAD_SHA  look up the merged pull request labels with gh
#   TOFUOPS_LABELS        newline-separated labels; when set, gh is not called
#   GITHUB_OUTPUT         file that receives version= and skip=
#
# Patch by default, release:minor and release:major override. Only stable tags
# are bump bases, so a prerelease never becomes the arithmetic base. When HEAD
# already carries a version tag the script reports skip=true only if that tag
# already has a published release; a tag without a release is republished, so a
# failed publish is never mistaken for a finished release.
set -euo pipefail

emit() {
  if [ -n "${GITHUB_OUTPUT:-}" ]; then
    printf '%s\n' "$1" >> "$GITHUB_OUTPUT"
  fi
  printf '%s\n' "$1"
}

# release_exists reports whether the tag already has a published release.
# TOFUOPS_RELEASE_EXISTS overrides the lookup so tests never touch the network.
release_exists() {
  if [ -n "${TOFUOPS_RELEASE_EXISTS+x}" ]; then
    [ "${TOFUOPS_RELEASE_EXISTS}" = "true" ]
    return
  fi
  gh release view "$1" --repo "${REPOSITORY}" >/dev/null 2>&1
}

current=$(git tag --points-at HEAD 2>/dev/null | grep -E '^v[0-9]+\.[0-9]+\.[0-9]+' | head -n1 || true)
if [ -n "${current}" ]; then
  if release_exists "${current}"; then
    echo "already released: ${current} is tagged and published"
    emit "skip=true"
    exit 0
  fi
  echo "${current} is tagged without a published release; publishing it"
  emit "version=${current}"
  emit "skip=false"
  exit 0
fi

# A prerelease suffix is not a bump base: only vX.Y.Z tags take part.
latest=$(git tag --list 'v*' --sort=-v:refname | grep -E '^v[0-9]+\.[0-9]+\.[0-9]+$' | head -n1 || true)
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
