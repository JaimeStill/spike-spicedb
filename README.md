# spike-spicedb

This spike tests whether [SpiceDB](https://authzed.com/docs/spicedb) can decide who may do what in a
system that owns its own data, while that system stays independent of SpiceDB's client and keeps its
lists exact. [context/README.md](context/README.md) has the question and the evidence it needs.

So far it starts SpiceDB and PostgreSQL, and tests the SpiceDB schema.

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
SpiceDB keeps its schema and relationships. SpiceDB starts with no schema. Write this repository's:

```sh
zed schema write schema/schema.zed --endpoint 127.0.0.1:50051 --token spike-spicedb --insecure
```

`mise run db:down` stops both services and keeps their data. `mise run db:reset` stops them and
deletes it.

## Test the schema

[schema/schema.zed](schema/schema.zed) defines who may read, edit, and manage each directory and
file, as [the access model](context/access-model.md) plans.
[schema/assertions.yaml](schema/assertions.yaml) holds an example tree and the answers the schema
must give for it, allowed and refused. The check tests them without a running service:

```sh
mise run check
```
