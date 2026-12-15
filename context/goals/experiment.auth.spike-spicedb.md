# goal · experiment.auth.spike-spicedb

- **State:** idle
- **Task:** none
- **Branch:** none

## Tasks

1. [x] foundation
2. [x] access-model
3. [x] lists
4. [x] library-design
5. [x] libraries
6. [ ] service
7. [ ] proof
8. [ ] answer

## Decisions

- setup: the libraries graduate from this repository only once the answer is accepted.
- access-model: rejected an `inherits` flag that inheriting requires, with `&`, in place of `access_parent`: it needs a `user:*` wildcard.
- lists: the lists start from `LookupResources` on `granted`; rejected `LookupResources` on `view` (unbounded under a grant on the root), a SQL page filtered by `CheckBulkPermissions` (no exact total), Materialize (AuthZed Dedicated only), and OpenFGA's `ListObjects` (capped).
- lists: rejected a closure table; the recursive query over blobfs's `parent_id` stands unless measurements require one.
- lists: the seeded tree-and-grants generator here replaces spike-access-model's `dataset`, which models units and documents and has no tag; `proof` reuses it.
- libraries: `go-access/postgres` (the outbox, the relay, the new write order, and the list filter) moves to a new task, `reliable-writes`, between this one and `service`; a `plan` session adds it to the roadmap before the next `start`.
- libraries: for `reliable-writes`, go-database's `Config` takes a host, name, user, and password, not a DSN, so adopting it changes every program's configuration; found by reading the code, not tested.

## Pending edits
