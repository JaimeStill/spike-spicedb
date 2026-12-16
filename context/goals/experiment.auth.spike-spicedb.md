# goal · experiment.auth.spike-spicedb

- **State:** brief ready
- **Task:** sharing
- **Branch:** sharing

## Tasks

1. [x] foundation
2. [x] access-model
3. [x] lists
4. [x] library-design
5. [x] libraries
6. [x] reliable-writes
7. [x] service
8. [ ] sharing
9. [ ] deletes
10. [ ] proof
11. [ ] answer

## Task brief · sharing

**Problem**

The service can't change who has access: grants and groups are written by test and scenario programs
straight to SpiceDB. Nobody can see who has access to an item, nothing enforces the group half of API
rule 1, and a timed-out grant can land after its revoke with nothing to correct it.

**Behaviors**

1. A caller with `share` on a directory or file can grant `viewer`, `editor`, or `owner` on it to a
   user or a group, and can revoke access. An owner above a restricted directory can grant itself
   access this way.
2. A user or group holds at most one role on an item. A new grant replaces the old role in one
   SpiceDB write. A revoke names the user or group, not a role.
3. Repeating a grant or a revoke succeeds and applies it again.
4. Each change to a grant, a membership, or a nesting commits one log entry (who, what, when) and one
   outbox event in one transaction, then is applied to SpiceDB. Log entries are never updated.
5. A change that commits but isn't applied answers the service's existing "recorded, not yet applied"
   503, and the relay applies it. Applying writes the newest recorded state, so a late, repeated, or
   reordered event does no harm.
6. A grant or membership with no log entry, such as an imported one, stays until it is changed
   through the service.
7. No access decision and no list reads the log.
8. The root's last direct user owner can't be revoked or given a lower role: 409. An owner through a
   group doesn't count. A removal recorded but not yet applied counts as removed. Changes to the
   root's owners run one at a time.
9. A caller with `share` on an item can list its access in pages: each grant's user or group, role,
   and the item or directory it was made on. Grants above a restricted directory appear only for
   owners, marked as able to manage and not open.
10. Owners of the root can create and rename groups and change their members, through a permission of
    its own checked on the root. Others get 403.
11. Owners of the root can list a group's direct members, users and groups, in pages. Any caller can
    list groups' ids and names.
12. A group inside itself, directly or through others, is 409. So is a nesting that would make a
    chain of more than 10 groups, counting groups above and below. Concurrent nestings can't pass
    either limit together.
13. Granting to a group that doesn't exist, or adding a member to one, is refused with nothing
    recorded. An item being deleted can't be granted on.
14. The access list and the member list are fully consistent, so each shows an applied change at once.
15. `go-access` gains one paged read of a resource's own relationships, apart from its decision
    reads. The SpiceDB provider implements it, and the conformance suite covers its paging, limit,
    and freshness.

**Test seams**

- The HTTP handler over stub access interfaces: each route asks for exactly its own permission.
- The HTTP handler over real PostgreSQL and SpiceDB: each change allowed and refused, and each list.
- Forced interleavings, by observed lock waits and never by sleeping: a late grant landing after its
  revoke, two racing nestings, and two removals of the root's owners. Each is shown to fail without
  its protection.
- A SpiceDB outage during a grant, a revoke, a membership change, and a nesting: all converge.
- The conformance suite, with a defective provider failing each new case.
- The schema's assertions for the new permission.

**Slices**

Each leaves `mise run check` passing and corrects the documentation it makes false.

1. **Who has access.** The new `go-access` read, its provider and conformance cases, and the item's
   access list. Demo: run the scenario, then list access on an inheriting and a restricted directory.
2. **Granting and revoking.** The log, the apply and relay path, one role per item, and the last-owner
   rule. Demo: an owner grants itself access to a restricted directory; a grant that SpiceDB misses
   is applied later.
3. **Groups.** The new permission, groups, user members, and the group and member lists. Demo: adding
   a person to a group opens what the group was granted.
4. **Nesting.** Group links derived from PostgreSQL, both refusals, and the races. Demo: an 11th
   nested group is refused.

Documentation: the service's routes and errors; the ontology's write order, which says that grants
live in SpiceDB alone; the libraries page; API rules 1 and 5; the standard against copying
relationships, with the log's exception; and the evidence and capability map, with `deletes` as its
own entry.

**Out of scope**

- Deleting files, directories, and groups, and the sweeper: `deletes`.
- Expanding groups into every person with access.
- A route that reads the log, and deleting old log or outbox rows.
- Filling groups from an identity provider, and checking that a user id exists.
- Measurements: `proof`.

**Door**

Two-way. Nothing is released, and the databases can be rebuilt.

## Progress

slices 4/4 committed · standards ✓ · spec ✓, no gaps · editor ✓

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
- proof: a page of an access list makes about one SpiceDB call for each directory above the item, one after another; not measured at 32 levels.
- service: rejected an owner grant for an item's creator: each would count toward the creator's 10,000-grant list cap, and PostgreSQL has no record to restore it from.
- service: files are records without bytes; rejected an object store, because no evidence item concerns content.

## Pending edits

- coordinator · context/auth-strategy.md §2 and §4, and docs/auth-strategy.md "The scope pattern": they expect a published SQL scope pattern; `go-access/postgres` publishes none, because `Authority.Gather` is the shared half and each list names its own id sets.
- coordinator · context/auth-strategy.md §9: its commitment that grant writes emit events holds with grants in SpiceDB: each grant's or membership's log entry and its outbox event commit in one PostgreSQL transaction, before SpiceDB is written. But the event names only the item and the holder, not the role, so it can't answer "what can this person do anywhere" by itself. §9 should name the log, which holds the role, and say that neither covers a grant written straight to SpiceDB.
- coordinator · context/auth-strategy.md §10 and docs/auth-strategy.md "An externalized relationship store": they count a permanent dual write, with a strictly serialized relay and a reconciliation job, against a relationship store; the service's changes to the tree, grants, and groups converge with neither, by writing SpiceDB from PostgreSQL's record under a lock on the item, except for the cases docs/libraries.md lists under "What remains".
