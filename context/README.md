# spike-spicedb

## Question

Can SpiceDB be the access authority for a system of record, behind a provider boundary, with exact
lists and no copy of its relationships?

A system of record owns one focused ontology, its data, and the authority over both. Here it is a
tree of directories and files on `blobfs`. SpiceDB decides who may do what in it, a small service
proves it, and the service reaches SpiceDB only through preliminary versions of three libraries:
`go-access`, the common interface; `go-access/spicedb`, its provider; and `go-access/postgres`, the
reliable writes.

## The decision it changes

The authorization half of go-auth: what `go-access` and its sub-modules look like, and whether
OpenFGA needs a look. The goal it serves is `experiment.auth`'s intake in the standards-lab roadmap,
and the strategy it tests is `context/auth-strategy.md` in
[standards-lab/org](https://github.com/standards-lab/org), sections 2, 3, 9, and 10. Its sub-goal is
`experiment.auth.spike-spicedb`, whose tasks the coordinator's roadmap lists.

A working spike is evidence, not a decision. experiment.auth's intake reads the answer and decides
what the workspace takes from it. Login, tokens, and group sync belong to spike-identity: here a
development-only header names the caller, and the spike writes its own users and groups.

## The evidence

Each item's result gets its own page under `docs/`, linked here when it lands.
[SpiceDB: limits and setup findings](../docs/spicedb-setup.md) is background for them and answers
none: it covers missed writes (item 3) and the delay after a revoke (item 4).
[The libraries as designed](../docs/libraries.md) records the design that items 3 to 6 test, and
what it leaves open.

1. The schema answers every scenario correctly, nested groups and restricted directories included:
   [the access model as tested](../docs/ontology.md).
2. Lists match an independent evaluator exactly, with no copy of SpiceDB's relationships:
   [the lists at 100,000 items](../docs/lists.md).
3. A failure in either store never leaves access wrong for good. This is proved for creating and
   moving directories and files, for granting and revoking access to them, for adding and removing a
   group's members, nested groups included, and for restricting and unrestricting a directory, under
   forced interleavings and a SpiceDB outage. [Derived
   relationships](../docs/libraries.md#derived-relationships) records the tests and the cases that
   remain open. `proof` must still stop real processes and both stores under load, and measure how
   long access stays wrong.
4. A revoke applies the next time an item is opened, and the delay in lists is measured. The first
   half is proved: the service checks every open and every change with full consistency, and
   [a test](../docs/libraries.md#freshness) sees a revoke at the next open. `proof` must still
   measure the delay in lists.
5. The service depends on `go-access` alone; only its composition root imports the SpiceDB provider.
   This is proved, by an import rule in the check and a test of the service's import graph
   ([Modules](../docs/libraries.md#modules)).
6. The API rules in [the access model](access-model.md#the-api-rules) hold, in code or by a
   conformance test. This is proved in part, as [the conformance
   suite](../docs/libraries.md#the-conformance-suite) records. The service enforces rule 1 for
   directories and for nested groups. The suite proves that the SpiceDB
   provider holds rules 2, 4, and 6. Rule 3 is proved in part: the service's tests check that [each
   operation asks for its own permission](../internal/items/doc.go), and the provider fails an
   unknown one, but nothing refuses a relation in place of a permission. The interface holds rule 5
   by keeping its one relationship read apart from its decisions ([Reading
   relationships](../docs/libraries.md#reading-relationships)). The service's item ids and the
   check's schema validation hold rule 7.
7. The cost of running one SpiceDB instance per system of record is known.

## The answer

## Capability map

- **stack** (built): [SpiceDB and PostgreSQL](../README.md#run-the-stack) for development, and
  [a scenario](../README.md#run-the-scenario) over `blobfs`'s tree
- **first schema** (built): the [SpiceDB schema](../schema/schema.zed) for users, nested groups,
  directories, and files, and its [assertions](../schema/assertions.yaml)
- **full schema** (built): the schema that answers every scenario, with one permission for each
  operation, and [the access model as tested](../docs/ontology.md)
- **lists** (built): exact pages and totals from the caller's grants and the tree in SQL, in
  [package lists](../internal/lists/doc.go), and [the lists at 100,000 items](../docs/lists.md)
- **go-access** (built): the [interface](../go-access/doc.go) and its
  [conformance suite](../go-access/accesstest/doc.go)
- **go-access/spicedb** (built): the [SpiceDB provider](../go-access/spicedb/doc.go), which passes
  the suite and which the spike's code runs on
- **go-access/postgres** (built): the [reliable writes](../go-access/postgres/doc.go) alone, with no
  list filter, as [the libraries as designed](../docs/libraries.md#derived-relationships) records;
  the service's changes and its [relay](../internal/relay/doc.go) use it
- **service** (built): [the service](../docs/service.md), which opens, lists, creates, renames, and
  moves directories and files over HTTP, restricts and unrestricts directories, grants and revokes
  access, lists who has access to each, creates and renames groups, changes the users and groups in
  them, and runs the relay; it deletes nothing
- **sharing** (built): [who has access, who is in a group, and the log of changes to
  both](../internal/sharing/doc.go), and [which groups exist and which are inside
  which](../internal/groups/doc.go), with the cap on nesting
- **deletes** (planned): deleting files, directories, and groups through the service
- **proof** (planned): the independent evaluator, the 1M-item run, failures, delay, and operating
  cost

## Prior art

`references.toml` lists the repositories this spike reads. `spike-access-model`, archived, decided
access in SQL alone; its scope predicate may be reused. `go-storage` and `go-messaging` are the
models for a base module with provider sub-modules.
