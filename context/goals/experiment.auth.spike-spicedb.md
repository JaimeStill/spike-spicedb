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
6. [x] reliable-writes
7. [x] service
8. [x] sharing
9. [x] deletes
10. [ ] proof
11. [ ] answer

## Decisions

- setup: the libraries graduate from this repository only once the answer is accepted.
- access-model: rejected an `inherits` flag that inheriting requires, with `&`, in place of `access_parent`: it needs a `user:*` wildcard.
- lists: the lists start from `LookupResources` on `granted`; rejected `LookupResources` on `view` (unbounded under a grant on the root), a SQL page filtered by `CheckBulkPermissions` (no exact total), Materialize (AuthZed Dedicated only), and OpenFGA's `ListObjects` (capped).
- lists: rejected a closure table; the recursive query over blobfs's `parent_id` stands unless measurements require one.
- lists: the seeded tree-and-grants generator here replaces spike-access-model's `dataset`, which models units and documents and has no tag; `proof` reuses it.
- sharing: the root's owners administer every group; rejected an owner per group.
- deletes: rejected a scan of SpiceDB for relationships of missing items, which a write landing after the cleanup could leave; `answer` names the gap.
- proof: how long a large directory's sweep takes is not measured. The sweep clears items one after another.
- proof: a page of an access list makes about one SpiceDB call for each directory above the item, one after another; not measured at 32 levels.
- service: rejected an owner grant for an item's creator: each would count toward the creator's 10,000-grant list cap, and PostgreSQL has no record to restore it from.
- service: files are records without bytes; rejected an object store, because no evidence item concerns content.

## Pending edits

- coordinator · context/auth-strategy.md §2 and §4, and docs/auth-strategy.md "The scope pattern": they expect a published SQL scope pattern; `go-access/postgres` publishes none, because `Authority.Gather` is the shared half and each list names its own id sets.
- coordinator · context/auth-strategy.md §9: its commitment that grant writes emit events holds with grants in SpiceDB: each grant's or membership's log entry and its outbox event commit in one PostgreSQL transaction, before SpiceDB is written. But the event names only the item and the holder, not the role, so it can't answer "what can this person do anywhere" by itself. §9 should name the log, which holds the role, and say what neither shows: a grant written straight to SpiceDB, and the end of a grant or a membership when its item or group is deleted, which has no entry and no event.
- coordinator · context/auth-strategy.md §10 and docs/auth-strategy.md "An externalized relationship store": they count a permanent dual write, with a strictly serialized relay and a reconciliation job, against a relationship store. The service's changes to the tree, grants, and groups converge with neither, by writing SpiceDB from PostgreSQL's record under a lock on the item. Its deletes converge through a sweeper, which retries each unfinished cleanup from PostgreSQL's record and never compares the two stores. The exceptions are the cases docs/libraries.md lists under "What remains".
- blobfs · context/deferred.md: add a hook that `Store.Sweep` runs before it removes a file's row, as `OnRemoveDirectory` runs before a directory's. Without one, the service clears a file's relationships in its `ObjectDeleter`, and reads the file's id from the key, which blobfs says is never parsed back. Trigger: a consumer that stores objects and keeps records of its own for each file.
