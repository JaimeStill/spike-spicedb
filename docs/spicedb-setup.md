# SpiceDB: limits and setup findings

This page records what SpiceDB v1.58.0 allows in an object ID and a write, what a check returns
around a write, and what running SpiceDB on PostgreSQL 19.0 showed. Each entry is marked:

- **Documented**: SpiceDB's documentation or source says so, at the link.
- **Observed**: this stack did it on 2026-12-14.

## Object IDs

- **Documented:** an ID is one or more of `a-z A-Z 0-9 / _ | - = +`, or `*` alone, the wildcard
  ([pattern][zanzibar]), and at most 1,024 characters ([migration overview][migrate]). So `.`, `@`,
  `:`, `#`, a space, and any accented letter are refused: a file name or an email address can't be
  an ID as it stands.
- **Observed:** a relationship whose resource and subject were both random 1,024-character IDs was
  written. At 1,025, on either side, the write failed with `InvalidArgument`: `must be at most 1024
  bytes`. IDs holding `.`, `@`, `:`, `#`, a space, `é`, or `a*`, and an empty ID, failed the same
  way on the pattern.
- **Observed:** blobfs's UUIDs fit, at 36 characters of hex and `-`. So does its root,
  `directory:00000000-0000-0000-0000-000000000000`, which the scenario writes and checks.

## Write batches

| Limit on one `WriteRelationships` call | Default | Flag on `spicedb serve` |
|---|---|---|
| Updates | 1,000 | `--write-relationships-max-updates-per-call` |
| Preconditions | 1,000 | `--update-relationships-max-preconditions-per-call` |

- **Documented:** the source sets both defaults and flags ([serve.go][serve]). The precondition
  limit also covers `DeleteRelationships`. `ImportBulkRelationships` has no such cap ([bulk
  operations][bulk]).
- **Observed:** 1,000 updates succeeded and 1,001 failed with `InvalidArgument`: `too many updates
  (1001) for WriteRelationships call (maximum: 1000)`. 1,000 preconditions succeeded and 1,001
  failed with `InvalidArgument`.
- **Observed:** naming one relationship twice in a call fails with `InvalidArgument`, and an unmet
  precondition fails with `FailedPrecondition`.

## A missed write can leave a directory open

- **Observed:** `TOUCH` only adds. A directory was written with `parent` and `access_parent`, and a
  reader of the directory above could view it. Writing it again as a restricted directory, with
  `TOUCH` on `parent` alone, changed nothing: the reader was still allowed. Deleting its
  `access_parent` refused the reader.
- **Observed:** what a missed write does depends on its direction. A directory with no
  `access_parent` refuses the readers above it, so a missed addition gives too little access. A
  missed delete gives too much: the directory being restricted stays open to them, and when the
  scenario ran without the revoke's delete, the grant still worked.
- **Observed:** deleting a relationship that is already gone succeeds, so a delete can be retried.

## Freshness

- **Documented:** a check that names no consistency uses `minimize_latency` ([consistency][]), which
  reads a recent snapshot and can miss a write. The window is mainly
  `--datastore-revision-quantization-interval`, 5 seconds by default. A check with
  `at_least_as_fresh` and a write's token reflects that write ([read after write][raw]).
- **Observed:** a grant was written, left for 12 seconds, checked with `minimize_latency`, and
  revoked, 10 times. Right after the revoke, `minimize_latency` still allowed the check all 10
  times, and the check carrying the revoke's token was refused all 10 times. Without the check just
  before the revoke, `minimize_latency` refused all 15 times.
- **Observed:** the same lag can hide a new grant. With grants written and checked back to back,
  `minimize_latency` refused 9 of 10 right after the write. After 6 seconds with no checks, it
  refused none of 9.
- **Observed:** in these runs, `minimize_latency` missed a write only when another check had run
  moments before. That isn't a guarantee: only the token was right every time.

## Errors and refused checks

- **Observed:** a check on a mistyped user ID or resource ID is refused with no error. An unknown
  object type or permission fails with `FailedPrecondition`.
- **Observed:** a wrong preshared key fails with `PermissionDenied`, not `Unauthenticated`. It is a
  broken configuration, not a refused check: a refused check is a successful response.
  **Documented:** only a missing or malformed key gives `Unauthenticated` ([presharedkey.go][psk]).

## Running SpiceDB in this stack

- **Documented:** the source names PostgreSQL 15 as the minimum and 18 as the latest tested
  ([version.go][version]), and the documentation asks for 15 or newer for the best performance
  ([datastores][]). **Observed:** 19.0 worked for the migrations, the schema, writes, deletes, and
  checks.
- **Documented:** the Watch API needs `track_commit_timestamp=on` ([datastores][]). **Observed:**
  with it off, SpiceDB logs `watch API disabled` as a warning and serves everything else used here.
- **Observed:** the first migration logs `relation "alembic_version" does not exist` twice as an
  error, then succeeds.
- **Observed:** SpiceDB holds 30 connections while idle, of PostgreSQL's default 100. Its
  configuration log shows why: a pool of 20 for reads and one of 10 for writes, each with its
  minimum equal to its maximum.
- **Observed:** SpiceDB writes while idle: the revision heartbeat added 2 transactions in 13
  seconds. Its log gives a 5-second interval. **Documented:** it is on by default, and
  `--enable-revision-heartbeat=false` turns it off ([serve.go][serve]).
- **Observed:** with no container limit, SpiceDB set its Go memory limit to 27.7 GiB on a 30.8 GiB
  host.
- **Documented:** SpiceDB sends telemetry to `telemetry.authzed.com` every hour unless
  `--telemetry-endpoint=""` ([reporter.go][telemetry]). This stack turns it off.
- **Observed:** `serve` and `datastore migrate` each look up the latest release at start.
  **Documented:** `--skip-release-check` stops that ([cli.go][releases]).
- **Observed:** the image has no shell but carries `grpc_health_probe`, which this stack's health
  check runs.

## Schema and client

- **Observed:** `zed schema read` returns the definitions sorted by name, with `schema.zed`'s header
  comment moved to `definition user`, the one it preceded. The stored schema can't be compared with
  the file as text.
- **Documented:** authzed-go v1.11.0 dials `grpc.authzed.com:443` when its endpoint is empty
  ([client.go][client]). The [SpiceDB provider](../go-access/spicedb/client.go) refuses an empty
  one.
- **Observed:** adding authzed's `grpcutil` module at its latest,
  `v0.0.0-20261112214214-9968d92209a5`, raised this repository's `go` directive to 1.27.4, and
  `go mod tidy` failed on an ambiguous import of `cloud.google.com/go/compute/metadata`. The
  provider supplies the preshared key itself.

## blobfs beside SpiceDB

- **Observed:** the tree and the relationships share no transaction. A run stopped after writing the
  tree and before the relationships left a file whose reader SpiceDB refused, and the next run
  finished it.
- **Documented:** blobfs v0.9.0's `Store.EnsureFile` takes the file's ID from its caller, and its
  `OnComplete` never runs for a file it finds already available ([protocols.go][blobfs]). A retry
  can't rely on that hook to write relationships.

[zanzibar]: https://authzed.com/docs/spicedb/concepts/zanzibar
[migrate]: https://authzed.com/docs/spicedb/migrate-to-spicedb/overview
[bulk]: https://authzed.com/docs/spicedb/ops/data/bulk-operations
[consistency]: https://authzed.com/docs/spicedb/concepts/consistency
[raw]: https://authzed.com/docs/spicedb/concepts/read-after-write
[datastores]: https://authzed.com/docs/spicedb/concepts/datastores
[serve]: https://github.com/authzed/spicedb/blob/v1.58.0/pkg/cmd/serve.go
[psk]: https://github.com/authzed/spicedb/blob/v1.58.0/internal/auth/presharedkey.go
[version]: https://github.com/authzed/spicedb/blob/v1.58.0/internal/datastore/postgres/version/version.go
[telemetry]: https://github.com/authzed/spicedb/blob/v1.58.0/internal/telemetry/reporter.go
[releases]: https://github.com/authzed/spicedb/blob/v1.58.0/pkg/releases/cli.go
[client]: https://github.com/authzed/authzed-go/blob/v1.11.0/v1/client.go
[blobfs]: https://github.com/standards-lab/blobfs/blob/v0.9.0/data/protocols.go
