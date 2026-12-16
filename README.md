# spike-spicedb

This spike tests whether [SpiceDB](https://authzed.com/docs/spicedb) can decide who may do what in a
system that owns its own data, while that system stays independent of SpiceDB's client and keeps its
lists exact. [context/README.md](context/README.md) has the question and the evidence it needs.

The repository starts SpiceDB and PostgreSQL, tests the SpiceDB schema, runs a scenario that checks
who may do what in a tree kept by [blobfs](https://github.com/standards-lab/blobfs), serves that
tree over HTTP, and measures the lists on a generated tree. Its code reaches SpiceDB through three
libraries, each a Go module of its own:

- [go-access](go-access) is the common interface.
- [go-access/spicedb](go-access/spicedb) is its SpiceDB provider.
- [go-access/postgres](go-access/postgres) applies a change to SpiceDB from PostgreSQL's record.

Only the programs' composition roots build the SpiceDB provider:
[internal/app](internal/app) for the scenario, [internal/measure](internal/measure) for the
measurement, and [internal/service](internal/service) for the service. Every other package takes
`go-access`'s interface.

[The libraries as designed](docs/libraries.md) records why they are shaped as they are.
[internal/changes](internal/changes) creates, renames, and moves a directory or a file, and
restricts and unrestricts a directory. It applies each change but a rename to SpiceDB through
`go-access/postgres`, and [internal/relay](internal/relay) applies that change again from its event.
The service runs both packages.

## Run the stack

You need Docker and [mise](https://mise.jdx.dev), activated in your shell. From the repository's
root, install the tools, then start PostgreSQL and SpiceDB and wait until both are healthy:

```sh
mise install
mise run db:up
```

| Service | Address | Port variable | Credentials |
|---|---|---|---|
| PostgreSQL | `127.0.0.1:5446` | `POSTGRES_PORT` | user `app`, password `app` |
| SpiceDB, gRPC without TLS | `127.0.0.1:50051` | `SPICEDB_PORT` | preshared key `spike-spicedb` |

The PostgreSQL server has two databases: `app`, for the service's own tree, and `spicedb`, where
SpiceDB keeps its schema and relationships. SpiceDB starts with no schema; the scenario writes it,
and so does the service each time it starts.

`mise run db:down` stops both services and keeps their data. `mise run db:reset` stops them and
deletes it.

## Run the scenario

With the stack running:

```sh
mise run scenario
```

The program in [cmd/scenario](cmd/scenario) creates directories and files through blobfs, writes the
schema, the tree's relationships, and the grants to SpiceDB, then asks SpiceDB who may do what. It
starts with a matrix of each user's permissions on each path, then prints each check's expected and
actual answer. Last, it revokes one grant, which the matrix still shows, and repeats that grant's
check. It exits nonzero if any answer differs from the expected one. The tree and the expected
answers are in [internal/app/scenario.go](internal/app/scenario.go). While only
this program has changed its tree, you can run it again at any time: it gives the same result, and
finishes a run that was interrupted.

Start from an empty stack, with `mise run db:reset` and then `mise run db:up`, in two cases:

- You removed a grant or changed the tree in that file. The program deletes the one grant it revokes
  and nothing else.
- You renamed, moved, restricted, or unrestricted part of its tree, or changed a grant on it,
  through [the service](#run-the-service). The program writes its own links and grants without
  reading what the service changed, so it can open a restricted directory or give back a revoked
  grant.

## Run the service

The service reads the tree over HTTP, lists who has access to its directories and files, grants and
revokes that access, creates, renames, and moves them, and restricts and unrestricts its
directories. In the same process, a relay applies each recorded change to SpiceDB again, so a change
that SpiceDB missed still reaches it. Run the scenario first: it makes `olivia` the root's owner.
Then, with the stack running:

```sh
mise run serve
```

It listens on `127.0.0.1:8086`, and `SERVICE_PORT` changes the port. Stop it with Ctrl-C; it can
take up to 20 seconds to finish the requests and the event in hand. Before it listens, it migrates
PostgreSQL, verifies its SQL statements there, and writes the SpiceDB schema. If a step fails, it
exits 1 and logs the step's name.

**The service doesn't authenticate its callers.** Each request names its own caller in the
`X-Development-Caller` header: 1 to 128 letters, digits, hyphens, or underscores. So the service
starts only when `SPIKE_ALLOW_DEVELOPMENT_CALLERS` is `true`, which the mise task sets, and only on
a loopback address, and it logs a warning.

```sh
curl -H 'X-Development-Caller: olivia' http://127.0.0.1:8086/api/search
```

[The service](docs/service.md) lists its routes, what each returns, and what each error means.

## Run the measurement

The measurement times SpiceDB's lookups and each list on a 100,000-item tree, then checks that the
lists match SpiceDB. It needs no running stack:

```sh
mise run measure
```

The mise task builds and starts its own PostgreSQL and SpiceDB, as the compose project
`spike-spicedb-measure` on ports 5448 and 50053, and removes that stack and its data whatever the
result. It never touches the development stack. `MEASURE_POSTGRES_PORT` and `MEASURE_SPICEDB_PORT`
change the ports.

The program in [cmd/measure](cmd/measure) loads the tree through blobfs and SpiceDB, times the
lookups and lists for readers with 1, 100, 1,000, and 10,000 grants and for the root's viewer, and
prints the table. Last, it prints the verdict: whether every list still matches SpiceDB's checks at
that size. It exits nonzero if one doesn't. A run takes about five minutes;
[the lists at 100,000 items](docs/lists.md) records its figures.

## Run the check

The check tests the SpiceDB schema, then builds, vets, tests, and lints each Go module, and lints
the repository's notes and references. It fails on an import of SpiceDB's client outside the
provider and the integration suite, on an import of the SpiceDB provider outside a composition
root, the provider's own module, and the tests, and on an import of go-messaging in a `go-access`
module. It needs no running service:

```sh
mise run check
```

[schema/schema.zed](schema/schema.zed) defines who may read, edit, and manage each directory and
file, as [the access model as tested](docs/ontology.md) records.
[schema/assertions.yaml](schema/assertions.yaml) holds an example tree and the answers the schema
must give for it, allowed and refused.

## Run the integration suites

Three suites run against a real SpiceDB or PostgreSQL, on a developer's machine with Docker; there
is no CI. They need no running stack:

```sh
mise run test:integration
```

- The conformance suite, [go-access/accesstest](go-access/accesstest), checks that the SpiceDB
  provider behaves as `go-access` says. The provider's other tests against a real SpiceDB, in
  [go-access/spicedb/test](go-access/spicedb/test), run with it.
- The `go-access/postgres` suite, [go-access/postgres/test](go-access/postgres/test), applies
  changes over a real PostgreSQL and a stand-in for SpiceDB that a test can hold or fail. It checks
  that two applies of one item never overlap, and that different items don't wait on each other. It
  checks that a caller who gives up stops waiting for the lock but doesn't cancel a SpiceDB write in
  flight, and that an earlier move's event, handled again, leaves the later move in place. Each test
  creates a database of its own.
- The integration suite, [integration](integration), checks the schema, the changes, the lists, and
  the service. It checks permissions at 32 directory levels and 10 nested groups, at SpiceDB's depth
  limit, and past it. It checks them again as directories are restricted and moved, grants change,
  and items, users, and groups are deleted. It restricts and unrestricts directories through
  [internal/changes](internal/changes), each test in a database of its own, and stalls one request
  while a later one changes the same directory. It runs the relay over events out of order or
  replayed, after an outage, and after a timed-out write lands late. It runs the service and reads a
  tree through it as callers who may and may not see each item, with SpiceDB reachable and cut off.
  It compares each list, who has access included, with SpiceDB's own checks. It grants and revokes
  access, stalls a grant while its revoke commits, and races two removals of the root's owners. It
  creates directories and files down to the level limit, renames and moves them, races moves and
  creates at that limit, restricts and unrestricts directories, changes an item between a request's
  check and its commit, and interrupts the built program while its relay holds an event. It prints
  the depth it measured and how a shallow grant beside a chain too deep answered, which [the
  ontology](docs/ontology.md) records.

The mise task builds and starts two stacks of PostgreSQL and SpiceDB, because the conformance and
integration suites each write a schema, and one replaces the other. The `go-access/postgres` suite
writes none, so it shares the integration suite's stack:

| Suite | Compose project | PostgreSQL port | SpiceDB port |
|---|---|---|---|
| conformance | `spike-spicedb-conformance` | 5449, `CONFORMANCE_POSTGRES_PORT` | 50054, `CONFORMANCE_SPICEDB_PORT` |
| `go-access/postgres`, then integration | `spike-spicedb-test` | 5447, `INTEGRATION_POSTGRES_PORT` | 50052, `INTEGRATION_SPICEDB_PORT` |

Each suite runs at most 4 tests at once, to stay within PostgreSQL's 100 connections, and runs even
when one before it fails. The task removes both stacks and their data whatever the result, and exits
nonzero if any suite fails. It never touches the development stack.
