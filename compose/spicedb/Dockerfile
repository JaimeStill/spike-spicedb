# SpiceDB on PostgreSQL: the migrate stage migrates its datastore, and the serve stage serves it.
# See architecture/standards/go-elemental/principles/release-and-ci.md
FROM authzed/spicedb:v1.58.0 AS spicedb

ENV SPICEDB_DATASTORE_ENGINE=postgres \
    SPICEDB_DATASTORE_CONN_URI=postgres://app:app@postgres:5432/spicedb?sslmode=disable

FROM spicedb AS migrate

CMD ["datastore", "migrate", "head"]

FROM spicedb AS serve

ENV SPICEDB_GRPC_PRESHARED_KEY=spike-spicedb \
    SPICEDB_TELEMETRY_ENDPOINT=

CMD ["serve"]

HEALTHCHECK --start-period=30s --start-interval=1s --interval=5s --timeout=3s --retries=5 \
    CMD ["grpc_health_probe", "-addr=127.0.0.1:50051"]
