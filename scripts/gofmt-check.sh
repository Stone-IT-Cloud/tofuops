#!/usr/bin/env bash
# Fail when any of the given Go files is not gofmt-formatted. gofmt -l itself
# exits 0 even when it lists files, so the check reads its output.
set -euo pipefail

if [ "$#" -eq 0 ]; then
  echo "usage: scripts/gofmt-check.sh <file.go>..." >&2
  exit 2
fi

unformatted=$(gofmt -l "$@")
if [ -n "$unformatted" ]; then
  echo "gofmt would change these files:" >&2
  printf '%s\n' "$unformatted"
  echo "run: gofmt -w ." >&2
  exit 1
fi
