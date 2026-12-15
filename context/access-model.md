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

The ontology covers how access flows, how a restricted directory stops it, and what an owner above
one can do. The lists show such an owner the directory by name only, and leave it out of everyone
else's pages and totals ([the lists](../docs/lists.md)).

A refusal never reveals an item to a caller who can't already see it. A caller refused an operation
gets a `403` if it may open or manage the item, and otherwise a `404`, the same answer as for an
item that doesn't exist. So an owner above a restricted directory gets a `403` on opening it, or
anything in it, because it manages them; everyone else without access gets a `404`. [Package
items](../internal/items/doc.go) applies the rule to every operation on an item. A create is an
operation on the directory it creates in, and a move is one on the item and one on its new
directory.

One refusal does reveal an item. `blobfs` keeps names unique in a directory, so a create, a rename,
or a move to a name that a hidden item holds is refused as taken.

Planned beyond them:

- An owner above a restricted directory may grant itself access, and the grant is a recorded
  change.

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
   inside itself. [The ontology](../docs/ontology.md#depth) measures the depth behind the limits.
   [Package changes](../internal/changes/doc.go) refuses the create and the move, at a level limit
   that a setting can lower. `sharing` will refuse the groups.
2. Relationships are written with `TOUCH`, with preconditions where order matters.
3. Callers check permissions, never relations, and each operation names its own permission.
4. Every write returns a freshness token, and every check accepts one.
5. Raw relationship reads stay out of the everyday interface.
6. Bulk checks are offered beside single ones, and every lookup takes a limit.
7. IDs are UUIDs. The schema is versioned with the service and tested in the check.
