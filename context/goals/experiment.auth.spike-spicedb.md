# goal · experiment.auth.spike-spicedb

- **State:** building
- **Task:** reliable-writes
- **Branch:** reliable-writes

## Tasks

1. [x] foundation
2. [x] access-model
3. [x] lists
4. [x] library-design
5. [x] libraries
6. [ ] reliable-writes
7. [ ] service
8. [ ] proof
9. [ ] answer

## Task brief · reliable-writes

**Problem**

A change to the tree spans PostgreSQL and SpiceDB, which share no transaction. Today a request that
stalls between its two writes can undo a later change, and a directory PostgreSQL records as
restricted stays open for good. Evidence item 3 needs writes that always converge, and `service`
builds its create, move, and delete on them.

**Behaviors**

1. Every program and suite opens PostgreSQL through go-database, from separate host, port, name, user,
   and password settings. `DATABASE_DSN` is gone, and a missing required setting is an error that says
   how to run the program. The measure program allows 32 open and 32 idle connections; everything else
   takes go-database's 25 and 5. The scenario's output is byte-identical.
2. `go-access/postgres` is a module of its own. It names no table, relation, program, or SpiceDB type,
   and has no migration. The caller supplies a state function, which reads an item in the transaction
   it is given and returns a touch for each relationship that must exist and a delete for each that
   must not.
3. Applying a change locks the item, then reads its state in a separate statement, then makes at most
   one SpiceDB write, then releases the lock. Two applies of one item never overlap; two items don't
   wait on each other.
4. A change names its item and the relationships the item left. Apply deletes each of those unless the
   state still requires it. A relationship of any other item is refused.
5. An item that no longer exists has no state. Apply deletes what the change says it left, or writes
   nothing, and succeeds, so the relay never sticks on a deleted item.
6. Restrict and unrestrict commit the tree's change and one outbox event in one transaction, even when
   the directory is already as asked, then apply it. Success returns the write's token, and a read at
   that token reflects this change or a later one. The root is still refused, and a missing directory
   is still not found; neither leaves an event.
7. When the commit succeeds and the apply fails, the caller gets a distinct "recorded, not yet
   applied" error that wraps the cause, and no token.
8. The relay applies every event through the same path, and waits until an event is older than a delay
   longer than the SpiceDB write's timeout. No PostgreSQL or SpiceDB failure is marked permanent, so
   none is quarantined; only an event that can't be decoded is.
9. A caller that gives up stops waiting for the lock, but never cancels a SpiceDB write in flight. The
   state read and the write share one timeout.
10. Wiring the relay over a pool limited to one open connection is an error that names the minimum,
    two.
11. After each of these, SpiceDB's links match PostgreSQL's record:
    - a request that stalls after its commit while a later change is applied;
    - two changes whose events commit in the opposite order to their insertion;
    - an event replayed after a later change, with the directory never reopened in between;
    - a restrict racing an unrestrict, whichever commits last;
    - SpiceDB unreachable for the request, then reachable for the relay;
    - an item moved twice, with the first move's event replayed, in the library's tests;
    - a timed-out write that lands after a newer one, once the relay's pass has run.
12. The check refuses an import of go-messaging inside the `go-access` modules.

**Test seams**

- The library's apply and event handler, over a real PostgreSQL and a stub `access.Writer` that the
  test can hold, fail, or release late.
- Restrict and unrestrict, over a real PostgreSQL and SpiceDB, with the relay run one pass at a time.
- Every case in behavior 11 is forced by channels and observed lock waits, never by sleeping. Each is
  shown able to fail: the ordering cases against a writer that applies the recorded change, the outage
  case with no relay pass, and the late write with the relay's delay at zero.

**Slices**

Each slice leaves `mise run check` passing and corrects the documentation it makes false.

1. **The pool.** go-database's settings replace the DSN in both programs, the suites, and their tasks,
   and the tree takes its pool from the composition root. Demo: the scenario's output is unchanged.
2. **The library.** The module joins the module list the check and currency share, at `v0.0.0` through
   `replace`, with behaviors 2 to 5 and 9, the import rule, and the double-move case. Its PostgreSQL
   tests join the integration task.
3. **The new order.** go-messaging's migrations run between blobfs's and the spike's, in every
   database. The tree's methods take the caller's transaction, and restrict and unrestrict follow
   behaviors 6 and 7. Demo: the stalled request.
4. **The relay.** Its handler, its wiring with the connection guard, and the remaining cases of
   behavior 11. Demo: a restrict recorded while SpiceDB is unreachable closes on the next pass.

Documentation corrected with the slices:

- **The libraries as designed:** the derived relationships as built, which gaps closed, and what
  remains: a SpiceDB write that lands later than the relay's margin, which a long change transaction
  shortens. No list filter is published, and why; the pools; and the new module.
- **The access model as tested:** the new write order. A restrict stopped partway now leaves more
  access until the relay runs, not less. `service` builds create and move on the same path.
- **The lists at 100,000 items:** the measure program's pool. Its figures stand unless a rerun changes
  them.
- **The capability map:** `go-access/postgres` is built, as the reliable writes alone.
- **Evidence item 3:** proved here, for restrict and unrestrict, that each forced interleaving and a
  SpiceDB outage converge. `proof` must still stop real processes and both stores under load, and
  measure how long access stays wrong.

**Out of scope**

- The create, move, and delete operations, and a long-running process for the relay: `service`.
- Removing the grants of a deleted item, and deleting old outbox rows.
- A published list filter, and any change to the lists.
- A fence inside SpiceDB against a write that lands later than the relay's margin.

**Door**

Two-way. Nothing is released, and the new tables live in databases the spike's tasks can rebuild.

## Progress

slices 4/4 committed · standards done · spec done · editor —

## Decisions

- setup: the libraries graduate from this repository only once the answer is accepted.
- access-model: rejected an `inherits` flag that inheriting requires, with `&`, in place of `access_parent`: it needs a `user:*` wildcard.
- lists: the lists start from `LookupResources` on `granted`; rejected `LookupResources` on `view` (unbounded under a grant on the root), a SQL page filtered by `CheckBulkPermissions` (no exact total), Materialize (AuthZed Dedicated only), and OpenFGA's `ListObjects` (capped).
- lists: rejected a closure table; the recursive query over blobfs's `parent_id` stands unless measurements require one.
- lists: the seeded tree-and-grants generator here replaces spike-access-model's `dataset`, which models units and documents and has no tag; `proof` reuses it.
- reliable-writes: SpiceDB is written from the item's current PostgreSQL state under a lock on that item; rejected applying the recorded change, which is safe only through one relay under a lock shared by every change.
- reliable-writes: the request writes SpiceDB after its commit, then the relay repeats it; rejected the relay alone, under which a restrict returns while the directory is still open.
- reliable-writes: go-messaging's outbox carries the change; rejected a table of `go-access/postgres`'s own, which adds a migration and a retry loop to prove.
- reliable-writes: `go-access/postgres` publishes no list filter; rejected one pattern binding several named sets, which would be merged into search's recursive query to save one line.
- reliable-writes: proposed a 2 s SpiceDB write timeout and a 5 s relay delay, so the relay corrects a timed-out write that lands late; the delay counts from when the event is recorded, not its commit.
- reliable-writes, build: `State func(ctx, sqlate.Session, access.Resource) ([]access.Update, error)`, `Change{Item, Left}`, and an `Applier` with `Apply` and `Handle`, on go-core, sqlate, and `go-access`; the composition root builds the recorder over the outbox.
- reliable-writes, build: the item lock is `pg_advisory_xact_lock` in a read-committed transaction begun on `context.WithoutCancel`, with the caller's context on the lock statement alone, because `database/sql` rolls back when the begin context ends.
- reliable-writes, build: one relay pass is `Receive` on a cancelled context with a positive `Drain`; each test takes its own database through sqlate's `pgtest`; the commit-order case is an unrestrict of an inheriting directory that enqueues first and commits last.
- reliable-writes, build: go-database reads its environment only under a prefix and has no `sslmode` variable; the pool guard reads `sql.DB.Stats().MaxOpenConnections`, where 0 is unlimited.

## Pending edits

- coordinator · context/auth-strategy.md §2 and §4: they expect a published SQL scope pattern; `go-access/postgres` publishes none, because `Authority.Gather` is the shared half and each list names its own id sets.
