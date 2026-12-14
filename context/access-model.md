# The access model

The planned model, settled before any of it ran. The task `access-model` tests it, and
`docs/ontology.md`, planned there, replaces the parts it proves.

## Principles

- Identity is shared across an organization, and authority is local to each system of record.
- One authority boundary per system of record, whoever runs the infrastructure. Other systems enter
  only through its public interface, as callers with an identity, and never read its access data.
- The schema lives with the system's code, versioned and reviewed. The assignments, who has which
  role on what, are data that its administrators change through its own interface.
- SpiceDB comes first. OpenFGA is considered only if SpiceDB has no clean way in, which
  `access-model` and `lists` decide before any library is designed.

## Access

- Access only adds, and flows down the tree until a restricted directory, which uses its own grants
  alone. Only a directory can be restricted.
- The owners above a restricted directory manage it and see that it exists, and don't read it by
  default. Such an owner can grant itself access, as a recorded change.
- Anyone else without access gets nothing: it is absent from lists and totals, and opening it is a
  `404`. A name conflict can still reveal it, because `blobfs` keeps names unique in a directory.

The planned schema for a directory:

```
definition directory {
  relation parent: directory
  relation access_parent: directory
  relation owner: user | group#member
  relation editor: user | group#member
  relation viewer: user | group#member

  permission granted = viewer + editor + owner
  permission view    = granted + access_parent->view
  permission edit    = editor + owner + access_parent->edit
  permission manage  = owner + parent->manage
}
```

A restricted directory has no `access_parent`, so a missed write gives too little access. Rejected:
subtracting a `restricted` flag, where a missed write exposes the directory. The fallback, if the
second relation proves awkward, is a flag that inheriting requires, with `&`.

## Lists

- A directory's page is one check on the directory, then SQL.
- "Shared with me" and search ask SpiceDB which directories and files were granted to the caller,
  through `granted`, and SQL expands those over the tree, stopping at a restricted directory.
- The database keeps one `restricted` value per directory, changed with SpiceDB's relationship.
- A few seconds' lag in lists is acceptable. Opening or changing an item checks SpiceDB.
- Assumes a caller has few direct grants: SpiceDB advises keeping a lookup under about 10,000
  results, and preferring bulk checks to lookups. `lists` measures it.

## The API rules

From SpiceDB's [best practices](https://authzed.com/docs/spicedb/best-practices). Each is enforced
in code or proven by a conformance test:

1. A create or a move past 32 directory levels is refused. The limit is configurable. SpiceDB allows
   50 steps in a check by default, which nested groups share.
2. Relationships are written with `TOUCH`, with preconditions where order matters.
3. Callers check permissions, never relations, and each operation names its own permission.
4. Every write returns a freshness token, and every check accepts one.
5. Raw relationship reads stay out of the everyday interface.
6. Bulk checks are offered beside single ones, and every lookup takes a limit.
7. IDs are UUIDs. The schema is versioned with the service and tested in the check.
