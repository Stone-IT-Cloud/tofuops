#!/usr/bin/env bash
# Allocate the release tag for the commit under release and publish it,
# together with the moving major tag of the GitHub Action.
#
# Env: HEAD_SHA (required)  commit whose CI run passed
#      GITHUB_OUTPUT         optional file that receives version= or skip=true
#      TOFUOPS_RELEASE_ATTEMPTS  allocation attempts, default 3
#
# The version is recomputed against freshly fetched tags on every attempt, so
# two green commits that finish CI together never claim the same tag. A tag
# that already points at HEAD_SHA is reused: that is the rerun of a release
# whose tag was pushed but whose artifacts were not published.
set -euo pipefail

head_sha=${HEAD_SHA:?HEAD_SHA is required}
attempts=${TOFUOPS_RELEASE_ATTEMPTS:-3}
script_dir=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)

emit() {
  if [ -n "${GITHUB_OUTPUT:-}" ]; then
    printf '%s\n' "$1" >> "$GITHUB_OUTPUT"
  fi
  printf '%s\n' "$1"
}

# move_major_tag force-moves the moving major tag (v1 for v1.x.y) to the
# released commit, so consumers pinning the action to a major tag follow its
# newest release. A prerelease moves no major tag, and a release whose commit
# is behind the current major tag target (two merges releasing concurrently)
# leaves the major tag where the newer release put it.
move_major_tag() {
  local version=$1
  if [[ ! "${version}" =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]]; then
    echo "not moving a major tag for prerelease ${version}"
    return 0
  fi
  local major=${version%%.*}
  git fetch --tags --quiet --force origin
  local current
  current=$(git rev-parse -q --verify "refs/tags/${major}^{commit}" || true)
  if [ -n "${current}" ]; then
    if [ "${current}" = "${head_sha}" ]; then
      echo "major tag ${major} already points at ${version}"
      return 0
    fi
    if ! git merge-base --is-ancestor "${current}" "${head_sha}" 2>/dev/null; then
      echo "major tag ${major} already points at a newer release; leaving it in place"
      return 0
    fi
  fi
  git tag -f -a "${major}" -m "Release ${major}" "${head_sha}" >/dev/null
  git push --quiet --force origin "refs/tags/${major}"
  echo "moved major tag ${major} to ${version}"
}

for attempt in $(seq 1 "$attempts"); do
  git fetch --tags --quiet --force origin
  output=$(GITHUB_OUTPUT='' "${script_dir}/next-release-version.sh")
  if [[ "${output}" == *"skip=true"* ]]; then
    echo "nothing to publish for ${head_sha}"
    emit "skip=true"
    exit 0
  fi
  next=$(sed -n 's/^version=//p' <<<"${output}")
  if existing=$(git rev-parse -q --verify "refs/tags/${next}^{commit}"); then
    if [ "${existing}" = "${head_sha}" ]; then
      echo "reusing tag ${next} for ${head_sha}"
      move_major_tag "${next}"
      emit "version=${next}"
      exit 0
    fi
  elif git tag -a "${next}" -m "Release ${next}" "${head_sha}" && git push --quiet origin "${next}"; then
    move_major_tag "${next}"
    emit "version=${next}"
    exit 0
  fi
  git tag -d "${next}" >/dev/null 2>&1 || true
  echo "attempt ${attempt}: tag ${next} was taken by a concurrent release; recomputing"
done

echo "::error::could not allocate a release tag after ${attempts} attempts" >&2
exit 1
