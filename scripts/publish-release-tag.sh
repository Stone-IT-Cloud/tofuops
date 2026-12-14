#!/usr/bin/env bash
# Allocate the release tag for the commit under release and publish it.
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
      emit "version=${next}"
      exit 0
    fi
  elif git tag -a "${next}" -m "Release ${next}" "${head_sha}" && git push --quiet origin "${next}"; then
    emit "version=${next}"
    exit 0
  fi
  git tag -d "${next}" >/dev/null 2>&1 || true
  echo "attempt ${attempt}: tag ${next} was taken by a concurrent release; recomputing"
done

echo "::error::could not allocate a release tag after ${attempts} attempts" >&2
exit 1
