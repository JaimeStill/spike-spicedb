#!/usr/bin/env bash
# integration runs the integration suite against a PostgreSQL and SpiceDB of its own, under the
# compose project spike-spicedb-test on INTEGRATION_POSTGRES_PORT (default 5447) and
# INTEGRATION_SPICEDB_PORT (default 50052), and removes them and their data whatever the result,
# exiting with the suite's status. It never touches the development stack. Run it through
# `mise run test:integration`.
# See architecture/standards/go-elemental/principles/tests-and-docs.md
set -euo pipefail
cd "$(dirname "$0")/.."
export POSTGRES_PORT="${INTEGRATION_POSTGRES_PORT:-5447}"
export SPICEDB_PORT="${INTEGRATION_SPICEDB_PORT:-50052}"
stack=(docker compose -p spike-spicedb-test)

trap '"${stack[@]}" down -v' EXIT
"${stack[@]}" up -d --wait --build
DATABASE_DSN="postgres://app:app@127.0.0.1:$POSTGRES_PORT/app?sslmode=disable" \
  SPICEDB_ENDPOINT="127.0.0.1:$SPICEDB_PORT" SPICEDB_KEY=spike-spicedb \
  go test -race -tags integration -count=1 -v ./integration/...
