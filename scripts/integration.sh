#!/usr/bin/env bash
# integration runs two suites, each against a PostgreSQL and SpiceDB of its own, because writing a
# schema replaces the one before it:
#   - the conformance suite and the SpiceDB provider's other tests against a real SpiceDB, under the
#     compose project spike-spicedb-conformance on CONFORMANCE_POSTGRES_PORT (default 5449) and
#     CONFORMANCE_SPICEDB_PORT (default 50054)
#   - the integration suite, under the compose project spike-spicedb-test on
#     INTEGRATION_POSTGRES_PORT (default 5447) and INTEGRATION_SPICEDB_PORT (default 50052)
# The second runs even when the first fails. It removes both stacks and their data whatever the
# result, and exits nonzero if a suite or a removal fails. It never touches the development stack.
# Run it through `mise run test:integration`.
# See architecture/standards/go-elemental/principles/tests-and-docs.md
set -euo pipefail
cd "$(dirname "$0")/.."

run() {
  local project=$1 module=$2 packages=$3
  export POSTGRES_PORT=$4 SPICEDB_PORT=$5
  echo "integration: $project"
  docker compose -p "$project" up -d --wait --build &&
    SPICEDB_ENDPOINT="127.0.0.1:$SPICEDB_PORT" SPICEDB_KEY=spike-spicedb \
      go -C "$module" test -race -tags integration -count=1 -v "$packages"
}

remove() {
  local status=$?
  for project in spike-spicedb-conformance spike-spicedb-test; do
    docker compose -p "$project" down -v || status=1
  done
  exit "$status"
}

trap remove EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

fail=0
run spike-spicedb-conformance go-access/spicedb ./... \
  "${CONFORMANCE_POSTGRES_PORT:-5449}" "${CONFORMANCE_SPICEDB_PORT:-50054}" || fail=1
integration_postgres_port=${INTEGRATION_POSTGRES_PORT:-5447}
SPIKE_DATABASE_HOST=127.0.0.1 SPIKE_DATABASE_PORT=$integration_postgres_port \
  SPIKE_DATABASE_NAME=app SPIKE_DATABASE_USER=app SPIKE_DATABASE_PASSWORD=app \
  run spike-spicedb-test . ./integration/... \
  "$integration_postgres_port" "${INTEGRATION_SPICEDB_PORT:-50052}" || fail=1
if [ "$fail" -ne 0 ]; then
  echo "FAIL: a suite failed; its output is above" >&2
fi
exit "$fail"
