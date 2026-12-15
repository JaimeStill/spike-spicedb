# spike-spicedb

This spike tests whether [SpiceDB](https://authzed.com/docs/spicedb) can decide who may do what in a
system that owns its own data, while that system stays independent of SpiceDB's client and keeps its
lists exact. [context/README.md](context/README.md) has the question and the evidence it needs.

The repository starts SpiceDB and PostgreSQL, tests the SpiceDB schema, runs a scenario that checks
who may do what in a tree kept by [blobfs](https://github.com/standards-lab/blobfs), and measures
the lists on a generated tree.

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
SpiceDB keeps its schema and relationships. SpiceDB starts with no schema; the scenario writes it.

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
answers are in [internal/app/scenario.go](internal/app/scenario.go). You can run it again at any
time: it gives the same result, and finishes a run that was interrupted.

If you remove a grant or change the tree in that file, run `mise run db:reset` and `mise run db:up`
first, because the program deletes the one grant it revokes and nothing else.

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

The check tests the SpiceDB schema, builds, vets, and lints the Go code, and lints the repository's
notes and references. It needs no running service:

```sh
mise run check
```

[schema/schema.zed](schema/schema.zed) defines who may read, edit, and manage each directory and
file, as [the access model as tested](docs/ontology.md) records.
[schema/assertions.yaml](schema/assertions.yaml) holds an example tree and the answers the schema
must give for it, allowed and refused.

## Run the integration suite

The suite in [integration](integration) checks the schema against a running SpiceDB: at 32 directory
levels and 10 nested groups, at SpiceDB's depth limit, and past it, and as directories are
restricted and moved, grants change, and items, users, and groups are deleted. It runs on a
developer's machine with Docker; there is no CI. It needs no running stack:

```sh
mise run test:integration
```

The mise task builds and starts a second PostgreSQL and SpiceDB, as the compose project
`spike-spicedb-test` on ports 5447 and 50052 (`INTEGRATION_POSTGRES_PORT` and
`INTEGRATION_SPICEDB_PORT` change them), runs the suite, and removes that stack and its data
whatever the result. It never touches the development stack. The suite prints the depth it measured
and how a shallow grant beside a chain too deep answered; [the ontology](docs/ontology.md) records
them.
