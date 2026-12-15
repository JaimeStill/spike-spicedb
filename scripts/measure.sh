#!/usr/bin/env bash
# measure runs the measure program against a PostgreSQL and SpiceDB of its own, under the compose
# project spike-spicedb-measure on MEASURE_POSTGRES_PORT (default 5448) and MEASURE_SPICEDB_PORT
# (default 50053), and removes them and their data whatever the result, exiting with the program's
# status. It never touches the development stack. Run it through `mise run measure`.
# See architecture/standards/go-elemental/principles/tests-and-docs.md
set -euo pipefail
cd "$(dirname "$0")/.."
export POSTGRES_PORT="${MEASURE_POSTGRES_PORT:-5448}"
export SPICEDB_PORT="${MEASURE_SPICEDB_PORT:-50053}"
stack=(docker compose -p spike-spicedb-measure)

trap '"${stack[@]}" down -v' EXIT
"${stack[@]}" up -d --wait --build
SPIKE_DATABASE_HOST=127.0.0.1 SPIKE_DATABASE_PORT="$POSTGRES_PORT" SPIKE_DATABASE_NAME=app \
  SPIKE_DATABASE_USER=app SPIKE_DATABASE_PASSWORD=app \
  SPICEDB_ENDPOINT="127.0.0.1:$SPICEDB_PORT" SPICEDB_KEY=spike-spicedb \
  go run ./cmd/measure
