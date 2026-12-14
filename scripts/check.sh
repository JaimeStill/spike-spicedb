#!/usr/bin/env bash
# The repository's one check: lint-context and lint-references. Both run even when one fails, and
# the check fails if either fails.
set -u
cd "$(dirname "$0")/.." || exit
fail=0
for lint in lint-context lint-references; do
  if ! command -v "$lint" >/dev/null; then
    echo "FAIL: $lint is not on PATH; run mise install" >&2
    fail=1
    continue
  fi
  "$lint" || fail=1
done
exit "$fail"
