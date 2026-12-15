#!/usr/bin/env bash
# The repository's one check, which needs no running service and writes nothing. In order:
#   - zed validates the SpiceDB schema against its assertions
#   - each module of $GO_MODULES, with GOWORK=off, passes the Go gates: build, vet, gofmt, fix, tidy,
#     test, lint; vet, fix, and lint take the integration tag, so the tagged suite compiles, and test
#     runs only the unit tier, without it
#   - lint-context and lint-references run
# The first failure stops the check, except that both lints run even when one fails. Run it through
# `mise run check`.
# See architecture/standards/go-elemental/principles/release-and-ci.md
set -euo pipefail
cd "$(dirname "$0")/.."
root=$PWD
export GOWORK=off

require() {
  if ! command -v "$1" >/dev/null; then
    echo "FAIL: $1 is not on PATH; run mise install" >&2
    return 1
  fi
}

require zed
echo "check: schema"
zed validate --fail-on-warn schema/assertions.yaml

require go
require golangci-lint
for mod in $GO_MODULES; do
  echo "check: $mod"
  cd "$root/$mod"
  go build -o /dev/null ./...
  go vet -tags integration ./...
  unformatted=$(gofmt -l .)
  if [ -n "$unformatted" ]; then
    echo "FAIL: unformatted files; run gofmt -w on them:" >&2
    echo "$unformatted" >&2
    exit 1
  fi
  go fix -tags integration -diff ./...
  go mod tidy -diff
  go test -race ./...
  golangci-lint run --build-tags integration ./...
done
cd "$root"

fail=0
for lint in lint-context lint-references; do
  if ! require "$lint"; then
    fail=1
    continue
  fi
  "$lint" || fail=1
done
exit "$fail"
