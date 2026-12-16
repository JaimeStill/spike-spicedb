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
- SpiceDB comes first. OpenFGA is considered only if SpiceDB has no clean way in, and
  [the lists' verdict](../docs/lists.md#the-verdict) found nothing that stops the spike for it.

## Access

[The ontology](../docs/ontology.md#rules) covers how access flows, how a restricted directory stops
it, and what an owner above one can do. [The service](../docs/service.md#what-a-refusal-reveals)
says what a refused caller learns. The lists show an owner above a restricted directory that
directory by name only, and leave it out of everyone else's pages and totals ([the
lists](../docs/lists.md)). An owner above one can grant itself access. Every grant and revoke, and
every change to a group's members, made through the service is [logged in
PostgreSQL](../docs/libraries.md#grants-and-the-access-log). An owner of the root administers
[groups](../docs/service.md#groups), nested ones included, and any owner can grant to them.

**Open:** a nesting made while another's removal isn't applied yet can [make some requests
fail](../docs/ontology.md#a-removal-not-yet-applied) until it is.

## Lists

[The lists at 100,000 items](../docs/lists.md) records how each list is computed, how exact it is,
and how long it takes. Planned beyond it:

- A few seconds' lag in lists is acceptable, and `proof` measures the lag after a revoke.
  [The libraries as designed](../docs/libraries.md#freshness) records each read's freshness.
- Assumes a caller holds at most about 10,000 direct grants, the most SpiceDB advises for one
  lookup. The lists refuse a caller past that count, and a caller at it lists exactly.

## The API rules

From SpiceDB's [best practices](https://authzed.com/docs/spicedb/best-practices). Each is to be
enforced in code or proven by a conformance test.
[The conformance suite](../docs/libraries.md#the-conformance-suite) records what holds the rules
after the first:

1. A create or a move past 32 directory levels is refused, as are an 11th nested group and a group
   inside itself. [The ontology](../docs/ontology.md#depth) measures the depth behind the limits,
   and records that each is refused. The groups counted are those [PostgreSQL
   records](../docs/libraries.md#nested-groups), so an import records its own.
2. Relationships are written with `TOUCH`, with preconditions where order matters.
3. Callers check permissions, never relations, and each operation names its own permission.
4. Every write returns a freshness token, and every check accepts one.
5. Raw relationship reads stay out of the everyday interface. `go-access` offers one, through a
   front of its own ([Reading relationships](../docs/libraries.md#reading-relationships)), and only
   the list of who has access, the list of a group's members, and the rule that the root keeps an
   owner use it.
6. Bulk checks are offered beside single ones, and every lookup takes a limit.
7. IDs are UUIDs. The schema is versioned with the service and tested in the check.
