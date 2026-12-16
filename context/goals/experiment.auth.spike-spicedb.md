# goal · experiment.auth.spike-spicedb

- **State:** building
- **Task:** deletes
- **Branch:** deletes

## Tasks

1. [x] foundation
2. [x] access-model
3. [x] lists
4. [x] library-design
5. [x] libraries
6. [x] reliable-writes
7. [x] service
8. [x] sharing
9. [ ] deletes
10. [ ] proof
11. [ ] answer

## Task brief · deletes

**Problem**

The service can't delete a file, a directory, or a group. Removing the records alone would leave
their relationships in SpiceDB, and a replayed event could restore one after its cleanup.

**Behaviors**

*Items*

1. A caller with `delete` on a file or directory can delete it with `DELETE` and the item's version
   in `If-Match`. The answer is 204. Deleting a directory deletes everything in it, restricted
   directories the caller can't open included.
2. Refusals record nothing: 400 for the root, 404 for an item that is missing, already deleted, or
   hidden from the caller, 403 for one the caller can see but not delete, 412 for another version,
   and 428 without `If-Match`.
3. From the commit, the item and everything beneath it are gone from opens, directory pages, `shared`,
   search, totals, and access lists, whether or not SpiceDB has been cleaned.
4. A file's delete also clears its relationships and removes its row, so its name is free at once. If
   that cleanup fails, the answer is still 204, and the sweeper finishes it.
5. A directory's delete wakes the sweeper, which works from the bottom up, clearing each item's
   relationships before removing its row. The directory's name is 409 until its own row goes, last.
6. A create in or a move into a directory being deleted is refused. One that commits first is deleted
   with the rest. Neither leaves an item behind.

*Groups*

7. Owners of the root can delete a group, with its members still in it and with no `If-Match`: 204.
   Others get 403, and a missing group is 404.
8. The commit removes the group and its nesting links, and frees its name. The request then clears
   its members, its grants on items, and its memberships of other groups, imported ones included.
9. If SpiceDB misses that cleanup, the answer is the existing "recorded, not yet applied" 503.
   Members may keep what the group was granted until the sweeper finishes.
10. The sweeper repeats every deleted group's cleanup once the delete is 5 seconds old, then forgets
    the group. This removes a timed-out grant that landed within those 5 seconds.

*Convergence*

11. Replaying any earlier event, such as a create, move, restrict, grant, or membership change, never
    restores a relationship of a deleted item or a deleted group, before or after its row goes.
12. An apply already writing when its item or group is deleted finishes before the cleanup starts.
13. Cleanups are safe to repeat. The sweeper runs at start, when woken, and every 30 seconds, in
    passes of 100 records, one instance at a time. It retries what failed, and finishes lone files
    more than 1 minute old.
14. When SpiceDB stops answering, the sweep ends its pass and tries again at the next interval. When
    SpiceDB refuses one item, that item stays and the pass goes on. Failures are logged.
15. Failed cleanups never hold up the relay's events. A shutdown during a sweep stays within the
    service's shutdown limit, and the next start resumes it.
16. Deletes add no access log entry, and leave earlier entries as they are.

*Library*

17. `go-access` gains one operation that removes every relationship naming an object, as resource or
    as subject. It is safe to repeat, succeeds when there are none, may be partly done after an
    error, and returns a freshness token. The SpiceDB provider implements it, and a conformance case
    covers it.

**Accepted limits**

- A timed-out write that lands after an item's cleanup, or after a group's last one, stays in
  SpiceDB. It gives no access through the service, but a leftover grant counts toward its holder's
  10,000. `answer` names this gap.
- Until the sweep reaches them, a deleted directory's grants count toward that limit too.

**Test seams**

- The HTTP handler over stubs: each route asks for its own permission, and each refusal.
- The HTTP handler over real PostgreSQL and SpiceDB: each delete allowed and refused, every list
  between the delete and the sweep, and SpiceDB holding nothing that names the deleted object.
- Forced interleavings, by observed lock waits and never by sleeping, each shown to fail without its
  protection:
  - a group's delete against a nesting, a removal, and a grant to the group, with no deadlock;
  - a create and a move racing a directory's delete;
  - an apply in flight as its item, or the group it grants to, is deleted.
- Replayed events for a deleted file, directory, and group, before and after the row goes.
- SpiceDB unreachable during each kind of delete and during a sweep: the pass stops early, and all
  converge once it is back.
- The conformance suite, with a defective provider failing the new case.

**Slices**

Each leaves the check passing and corrects the documentation it makes false.

1. **Clearing an object** (17). Demo: the conformance suite passes against SpiceDB, and the defective
   provider fails the new case.
2. **Files** (1–4 for files; 11 and 12 for items; 13–16). The delete, the sweeper, and what an apply
   requires of a deleted item. Demo: delete a file and reuse its name at once; delete one while
   SpiceDB is cut off after the check, and the sweeper finishes it.
3. **Directories** (1–3 for directories; 5, 6). Demo: delete a directory holding a restricted one.
   It vanishes at once, and its name frees after the sweep.
4. **Groups** (7–10; 11, 12, and 16 for groups). Demo: delete a group with members, grants, and
   nesting. Its members lose what it was granted, and replaying its grant changes nothing.

Documentation: the service's routes, errors, and limits; the ontology's write order for deletes; the
libraries page's operation, retries, and remaining gaps; and the capability map.

**Out of scope**

- How long a large directory's sweep takes: `proof`.
- An access log entry, or any other record, of who deleted something.
- Undoing a delete, and showing a sweep's progress.
- Finding leftover relationships by scanning SpiceDB.
- Deleting users, and changes to blobfs or go-database.

**Door**

Two-way. Nothing is released, and the development databases can be rebuilt. A delete itself can't be
undone, but only spike data is at stake.

## Progress

slices 4/4 committed · standards ✓ · spec ✓, one gap closed · editor —

## Decisions

- setup: the libraries graduate from this repository only once the answer is accepted.
- access-model: rejected an `inherits` flag that inheriting requires, with `&`, in place of `access_parent`: it needs a `user:*` wildcard.
- lists: the lists start from `LookupResources` on `granted`; rejected `LookupResources` on `view` (unbounded under a grant on the root), a SQL page filtered by `CheckBulkPermissions` (no exact total), Materialize (AuthZed Dedicated only), and OpenFGA's `ListObjects` (capped).
- lists: rejected a closure table; the recursive query over blobfs's `parent_id` stands unless measurements require one.
- lists: the seeded tree-and-grants generator here replaces spike-access-model's `dataset`, which models units and documents and has no tag; `proof` reuses it.
- sharing: the root's owners administer every group; rejected an owner per group.
- deletes: deleting a directory deletes everything in it: go-database's sweeper runs blobfs's sweep, which clears each item's relationships before removing its row. The sweeper, not the relay, retries it.
- deletes: `changes.State` must require nothing of an item being deleted, or a replayed event could restore a link between its cleanup and its row's removal.
- deletes: `changes.State` requires nothing of a membership in a deleted group, but still applies a logged grant to one, so a replayed event could put a deleted group's grant back.
- deletes: a group is deleted in one request, with its members still in it.
- deletes: changes take the nesting lock, then a group's row `FOR KEY SHARE`, so a delete that needs both takes them in that order. That a delete, whose cascade removes the group's nesting rows, can't deadlock with changes is reasoned, not tested.
- deletes: rejected a scan of SpiceDB for relationships of missing items, which a write landing after the cleanup could leave; `answer` names the gap.
- deletes: the sweeper, from a table of deleted groups, retries a group's missed cleanup; rejected an outbox event, because the relay's order would let one failing group hold up every later change.
- deletes: a file's delete finishes in its request, with the sweeper as backstop; a directory's waits for the sweeper.
- deletes: clearing an object's relationships is a `go-access` operation, not the provider's alone.
- deletes: no access log entry for a delete, because an entry names a holder and a role.
- proof: a page of an access list makes about one SpiceDB call for each directory above the item, one after another; not measured at 32 levels.
- service: rejected an owner grant for an item's creator: each would count toward the creator's 10,000-grant list cap, and PostgreSQL has no record to restore it from.
- service: files are records without bytes; rejected an object store, because no evidence item concerns content.

## Pending edits

- coordinator · context/auth-strategy.md §2 and §4, and docs/auth-strategy.md "The scope pattern": they expect a published SQL scope pattern; `go-access/postgres` publishes none, because `Authority.Gather` is the shared half and each list names its own id sets.
- coordinator · context/auth-strategy.md §9: its commitment that grant writes emit events holds with grants in SpiceDB: each grant's or membership's log entry and its outbox event commit in one PostgreSQL transaction, before SpiceDB is written. But the event names only the item and the holder, not the role, so it can't answer "what can this person do anywhere" by itself. §9 should name the log, which holds the role, and say that neither covers a grant written straight to SpiceDB.
- coordinator · context/auth-strategy.md §10 and docs/auth-strategy.md "An externalized relationship store": they count a permanent dual write, with a strictly serialized relay and a reconciliation job, against a relationship store; the service's changes to the tree, grants, and groups converge with neither, by writing SpiceDB from PostgreSQL's record under a lock on the item, except for the cases docs/libraries.md lists under "What remains".
