#!/usr/bin/env bash
# Compute the next tofuops release version for a merge to main.
#
# Environment:
#   GITHUB_REPOSITORY     repository slug, set by GitHub Actions; REPOSITORY is
#                         still accepted for local runs
#   HEAD_SHA              commit whose merged pull request labels are read
#   TOFUOPS_LABELS        newline-separated labels; when set, gh is not called
#   GITHUB_OUTPUT         file that receives version= and skip=
#
# The bump comes from the conventional commits since the last stable tag: a
# breaking change (type!: or a BREAKING CHANGE footer) bumps major, feat bumps
# minor, anything else bumps patch. A release:major or release:minor label on
# the merged pull request overrides that calculation. Only stable tags are bump
# bases, so a prerelease never becomes the arithmetic base. When HEAD already
# carries a version tag the script reports skip=true only if that tag already
# has a published release; a tag without a release is republished, so a failed
# publish is never mistaken for a finished release.
set -euo pipefail

repository=${GITHUB_REPOSITORY:-${REPOSITORY:-}}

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
  gh release view "$1" --repo "${repository}" >/dev/null 2>&1
}

# Tag lookups go through bash regexes rather than `... | grep -q`: under
# pipefail a producer that meets an early-closing reader dies on SIGPIPE.
current=""
while IFS= read -r tag; do
  if [[ "${tag}" =~ ^v[0-9]+\.[0-9]+\.[0-9]+ ]]; then
    current="${tag}"
    break
  fi
done < <(git tag --points-at HEAD 2>/dev/null || true)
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

# bump_from_commits reads the conventional commits after base, or the whole
# history when base is not a tag yet.
bump_from_commits() {
  local base=$1 range=HEAD
  if git rev-parse -q --verify "refs/tags/${base}" >/dev/null 2>&1; then
    range="${base}..HEAD"
  fi
  local subjects bodies nl=$'\n'
  subjects=$(git log --format='%s' "${range}" || true)
  bodies=$(git log --format='%b' "${range}" || true)
  local re_bang="(^|${nl})[a-zA-Z]+(\([^)]*\))?!:"
  local re_feat="(^|${nl})feat(\([^)]*\))?:"
  local re_break="(^|${nl})BREAKING[[:space:]-]+CHANGE:"
  if [[ "${subjects}" =~ $re_bang ]] || [[ "${bodies}" =~ $re_break ]]; then
    echo major
    return
  fi
  if [[ "${subjects}" =~ $re_feat ]]; then
    echo minor
    return
  fi
  echo patch
}

# A prerelease suffix is not a bump base: only vX.Y.Z tags take part.
latest=""
while IFS= read -r tag; do
  if [[ "${tag}" =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]]; then
    latest="${tag}"
    break
  fi
done < <(git tag --list 'v*' --sort=-v:refname || true)

# A commit behind the newest release is superseded: releasing it would publish
# older code under a higher version, because merges can finish CI out of order.
if [ -n "${latest}" ]; then
  latest_commit=$(git rev-list -n1 "${latest}")
  if ! git merge-base --is-ancestor "${latest_commit}" HEAD 2>/dev/null; then
    echo "superseded: ${latest} was already released from a later commit"
    emit "skip=true"
    exit 0
  fi
fi
latest=${latest:-v0.0.0}
IFS=. read -r major minor micro <<< "${latest#v}"

bump=$(bump_from_commits "${latest}")

labels=${TOFUOPS_LABELS:-}
if [ -z "${TOFUOPS_LABELS+x}" ]; then
  labels=$(gh api "repos/${repository}/commits/${HEAD_SHA}/pulls" \
    --jq '.[].labels[].name' 2>/dev/null || true)
fi

if printf '%s\n' "${labels}" | grep -qx 'release:major'; then
  bump=major
elif printf '%s\n' "${labels}" | grep -qx 'release:minor'; then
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
