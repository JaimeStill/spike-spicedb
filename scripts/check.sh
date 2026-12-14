#!/usr/bin/env bash
# The repository's one check: zed validates the SpiceDB schema against its assertions, with no
# running service, then lint-context and lint-references run. A failed validation stops the check.
# Both lints run even when one fails, and the check fails if either fails.
# See architecture/standards/go-elemental/principles/release-and-ci.md
set -u
cd "$(dirname "$0")/.." || exit

require() {
  if ! command -v "$1" >/dev/null; then
    echo "FAIL: $1 is not on PATH; run mise install" >&2
    return 1
  fi
}

require zed || exit
echo "check: schema"
zed validate --fail-on-warn schema/assertions.yaml || exit

fail=0
for lint in lint-context lint-references; do
  if ! require "$lint"; then
    fail=1
    continue
  fi
  "$lint" || fail=1
done
exit "$fail"
