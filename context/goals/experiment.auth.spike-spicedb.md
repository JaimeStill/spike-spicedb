# goal · experiment.auth.spike-spicedb

- **State:** building
- **Task:** service
- **Branch:** service

## Tasks

1. [x] foundation
2. [x] access-model
3. [x] lists
4. [x] library-design
5. [x] libraries
6. [x] reliable-writes
7. [ ] service
8. [ ] proof
9. [ ] answer

## Task brief · service

**Problem**

No program serves the access model, the lists, or the reliable writes. Evidence items 5 and 6 need a
service that reaches SpiceDB only through the libraries and keeps the API rules, and `proof` needs
one to measure.

**Behaviors**

1. One process serves the HTTP API and runs the relay. Before listening, it migrates and verifies
   PostgreSQL, the applier's lock statement included, and writes the SpiceDB schema. Any failure
   stops startup and names the step. Liveness and readiness probes need no caller.
2. Shutdown has 20 s: requests drain first, then the relay finishes its event in hand, then the
   stores close. Each request is limited to 10 s.
3. A development header names the caller: exactly one value, 1 to 128 letters, digits, `-`, or `_`.
   Anything else is 401. The service starts only when a setting explicitly allows this header and
   the listen address is loopback, and it logs a warning that callers aren't authenticated.
4. Every route's check is fully consistent and names that operation's own permission. Lists take the
   fastest answer. A refused operation is 403 if the caller can open or manage the item, else 404. An
   item that is missing, pending, or being deleted is 404, and a malformed id is 400.
5. A check that fails with an error is 503, and nothing is recorded.
6. Opening a directory or file returns its record: id, parent, name, and version, plus a directory's
   restriction or a file's type and size.
7. Three lists, a directory's page, shared with me, and search, return entries, an exact total, and a
   cursor. A directory's page follows behavior 4; the others are empty for a caller with no grants. A
   name-only entry has its id, name, kind, and a name-only mark, and counts in the total. A bad
   cursor or size is 400. A caller past the grant cap gets 409, never a partial list.
8. Creating a directory or file checks `create` on the parent. A new directory inherits access.
   Nobody gets a grant, the creator included.
9. A file is a record without bytes. Its row is inserted, made available, and recorded with its event
   in one transaction. The caller must give its type, and its size is 0.
10. A rename checks `rename`. It changes no relationship, so it records no event and writes
    nothing to SpiceDB.
11. A move checks `move` on the item and `create` on the destination, and keeps the name. Its event
    names the old `parent` and, for a directory, the old `access_parent`, read under the tree lock.
    A move to the item's current directory is 400. A cycle or a taken name is 409.
12. Restrict and unrestrict check their own permissions and keep their present results, including
    when repeated. The root can't be renamed, moved, restricted, or unrestricted.
13. Each change compares versions in its transaction, under a lock held until commit:
    - Rename and move require the item's version in `If-Match`: 428 when missing, 412 when stale.
    - Create guards the parent, move also guards the destination, and restrict and unrestrict guard
      the directory. Each uses the version read before its check, and a difference is 409.
14. When a create, move, restrict, or unrestrict commits but isn't applied, the answer is 503 with a
    problem type of its own that gives the item's id and says the change is recorded and will be
    applied. The relay applies it.
15. The state function requires `parent` alone for a file. A directory's rule is unchanged, and a
    missing item requires nothing.
16. A create or move that would put a directory below the level limit is 409, with nothing recorded.
    The limit is a setting from 1 to 32, 32 by default. A move counts the destination's level, the
    directory, and the deepest directory beneath it. Files add no level. Directory
    creates and moves take one tree lock, so concurrent ones can't pass the limit together.
17. The check refuses an import of the SpiceDB provider outside composition roots, the provider's own
    module, and tests.

**What the version guard covers**

At commit, each guarded item has not been moved, renamed, or marked for deletion since its check.
Documented as remaining, because these can still change in between:

- a grant or group membership revoked;
- an ancestor moved or restricted;
- the item or the destination itself restricted, which doesn't change its version.

So a request past its check can finish under access just lost. The next check sees a revoke at once,
and a tree change once it is applied.

**Test seams**

- The HTTP handler over stub access interfaces, with no SpiceDB. Each route asks for exactly its
  permissions, never a relation (API rule 3).
- The HTTP handler over a real PostgreSQL and SpiceDB, with grants written through `go-access`: every
  operation, allowed and refused, on inheriting and restricted directories and their files; each 503;
  and each version conflict, forced between the check and the commit.
- Level limit (API rule 1's directory half): a create racing a move, and two racing moves, forced by
  observed lock waits, never by sleeping. Each case is shown to fail without the lock.
- Creates and moves of both kinds converge after a SpiceDB outage and after an earlier move's event
  is replayed.
- Evidence item 5: the import graph of every service package below the composition root holds neither
  the provider, SpiceDB's client, nor gRPC. The composition root's holds the provider, which shows
  the test can fail.
- The process stops cleanly while the relay holds an event, and that event is applied.

**Slices**

Each slice leaves `mise run check` passing and corrects the documentation it makes false.

1. **Reading.** The process, the development header, opening, the three lists, the import rule, and
   its test. blobfs's migration creates the root, and the scenario program grants its first owner.
   Demo: run the scenario, then read its tree through the service as owner, viewer, and stranger.
2. **Restricting.** Restrict and unrestrict with their guards, both 503s, the relay in the process,
   and the drain. Demo: a restrict that SpiceDB misses answers 503, and the relay closes the
   directory.
3. **Creating.** Directories and files, the state function for files, and the level limit. Demo: a
   33rd level is refused.
4. **Renaming and moving.** Both kinds, with the guards, the subtree's height, and the races. Demo: a
   moved directory changes who can read it.

Documentation:

- **README:** how to run the service and its relay.
- **The libraries as designed:** the running relay, the applier's verification, files' state, and
  what the version guard leaves open.
- **The access model as tested:** create and move as built, and who enforces each cap.
- **The access model note:** the 403 and 404 rule, and API rule 1's group half moving to `sharing`.
- **Evidence and capability map:** items 3, 5, and 6 as far as proved, and the service as built.

**Out of scope**

- Grants, revokes, groups, and deletes: `sharing`.
- File bytes and changing contents.
- Authentication, and an OpenAPI document.
- Deleting old outbox rows, and measurements.

**Door**

Two-way. Nothing is released, and the databases can be rebuilt.

## Progress

slices 4/4 committed · standards done · spec done, 4 gaps: 3 closed, 1 kept as built · editor —

## Decisions

- setup: the libraries graduate from this repository only once the answer is accepted.
- access-model: rejected an `inherits` flag that inheriting requires, with `&`, in place of `access_parent`: it needs a `user:*` wildcard.
- lists: the lists start from `LookupResources` on `granted`; rejected `LookupResources` on `view` (unbounded under a grant on the root), a SQL page filtered by `CheckBulkPermissions` (no exact total), Materialize (AuthZed Dedicated only), and OpenFGA's `ListObjects` (capped).
- lists: rejected a closure table; the recursive query over blobfs's `parent_id` stands unless measurements require one.
- lists: the seeded tree-and-grants generator here replaces spike-access-model's `dataset`, which models units and documents and has no tag; `proof` reuses it.
- reliable-writes: `go-access/postgres` doesn't prepare its lock statement against the live database at startup, as the DSL-driven-services standard asks, because `Applier` has no `Verify`; deferred to `service`, whose composition root would call it.
- reliable-writes: `service` must set a drain timeout that lets a stopping relay finish the event in hand: a wait of up to 5 s, then an apply of up to 2 s once it holds the item's lock (`Applier.HandleBound`).
- service: grants, revokes, groups with their nesting cap, and deletes are a task of their own, `sharing`, which a `plan` session adds before `proof`. It settles how the group cap sees the nesting, whether a deleted item's grants are removed, and whether a grant leaves a record in PostgreSQL.
- service: rejected an owner grant for an item's creator: each would count toward the creator's 10,000-grant list cap, and PostgreSQL has no record to restore it from.
- service: files are records without bytes; rejected an object store, because no evidence item concerns content.

## Pending edits

- coordinator · context/auth-strategy.md §2 and §4, and docs/auth-strategy.md "The scope pattern": they expect a published SQL scope pattern; `go-access/postgres` publishes none, because `Authority.Gather` is the shared half and each list names its own id sets.
- coordinator · context/auth-strategy.md §9: it has grant writes emit events through go-messaging's outbox; with grants in SpiceDB alone, no PostgreSQL transaction commits a grant with its event, so §9 must have the service record each grant in PostgreSQL too, or drop the commitment.
- coordinator · context/auth-strategy.md §10 and docs/auth-strategy.md "An externalized relationship store": they count a permanent dual write, with a strictly serialized relay and a reconciliation job, against a relationship store; restrict and unrestrict converge with neither, by writing SpiceDB from PostgreSQL's record under a lock on the item, except for the cases docs/libraries.md lists under "What remains".
