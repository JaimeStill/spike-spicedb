# The access model

This note holds what is still planned or open in the access model.
[The ontology](../docs/ontology.md) records the model as tested: its types and permissions, the
rules they give, the write order for each change, and the depth a check can reach.

## Principles

- Identity is shared across an organization, and authority is local to each system of record.
- One authority boundary per system of record, whoever runs the infrastructure. Other systems enter
  only through its public interface, as callers with an identity, and never read its access data.
- The schema lives with the system's code, versioned and reviewed. The assignments, who has which
  role on what, are data that its administrators change through its own interface.
- SpiceDB comes first. OpenFGA is considered only if SpiceDB has no clean way in, which
  `access-model` and `lists` decide before any library is designed.

## Access

The ontology covers how access flows, how a restricted directory stops it, and what an owner above
one can do. Planned beyond it:

- The owners above a restricted directory see that it exists, though they don't read it. Such an
  owner's grant to itself is a recorded change.
- Anyone else without access gets nothing: it is absent from lists and totals, and opening it is a
  `404`. A name conflict can still reveal it, because `blobfs` keeps names unique in a directory.

## Lists

- A directory's page is one check on the directory, then SQL.
- "Shared with me" and search ask SpiceDB which directories and files were granted to the caller,
  through `granted`, and SQL expands those over the tree, stopping at a restricted directory.
- The database keeps one `restricted` value per directory, changed with SpiceDB's relationship.
- Open: `granted` merges `viewer`, `editor`, and `owner`, so showing the owners above a restricted
  directory that it exists needs their `owner` grants looked up apart.
- A few seconds' lag in lists is acceptable. Opening or changing an item checks SpiceDB.
- Assumes a caller has few direct grants: SpiceDB advises keeping a lookup under about 10,000
  results, and preferring bulk checks to lookups. `lists` measures it.

## The API rules

From SpiceDB's [best practices](https://authzed.com/docs/spicedb/best-practices). Each is enforced
in code or proven by a conformance test:

1. A create or a move past 32 directory levels is refused, as are an 11th nested group and a group
   inside itself. The limits are configurable; [the ontology](../docs/ontology.md#depth) measures
   the depth behind them.
2. Relationships are written with `TOUCH`, with preconditions where order matters.
3. Callers check permissions, never relations, and each operation names its own permission.
4. Every write returns a freshness token, and every check accepts one.
5. Raw relationship reads stay out of the everyday interface.
6. Bulk checks are offered beside single ones, and every lookup takes a limit.
7. IDs are UUIDs. The schema is versioned with the service and tested in the check.
