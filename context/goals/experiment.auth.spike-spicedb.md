# goal · experiment.auth.spike-spicedb

- **State:** building
- **Task:** libraries
- **Branch:** libraries

## Tasks

1. [x] foundation
2. [x] access-model
3. [x] lists
4. [x] library-design
5. [ ] libraries
6. [ ] service
7. [ ] proof
8. [ ] answer

## Task brief · libraries

**Problem**

The spike reaches SpiceDB through an internal client whose types run through its changes, loader,
lists, and programs. `go-access` has an interface but no provider, and nothing proves a provider
correct. The service can't be built on `go-access` alone until a provider exists, a conformance
suite proves it, and the spike's own code runs on it.

**Behaviors**

The provider, `go-access/spicedb`:

1. It implements `go-access`'s read and write interfaces. Each freshness choice reaches SpiceDB as
   `minimize_latency`, `at_least_as_fresh` with the token, or `fully_consistent`.
2. Constructing it makes no call to SpiceDB, so it succeeds while SpiceDB is down. It refuses an
   empty endpoint.
3. Writing the schema is a step of its own. Each program and suite runs it before its first read or
   write, and running it again changes nothing.
4. Evaluations past SpiceDB's 10,000-item cap are answered in request order, split into batches.
   Every batch after the first reads at the exact snapshot of the first batch's answer.
5. A write whose precondition doesn't hold changes nothing and fails with a named `go-access` error.
   No other failure matches that error, including an unknown permission, which shares its gRPC code.
6. A native import, outside the standard tier, takes any number of relationships. It returns a token
   and whether it imported or touched them, and repeating it converges.

The conformance suite, in the base module on the standard library alone:

7. One call runs every case against a provider: `TOUCH` and preconditions; a token from every write,
   and a read that reflects it; bulk answers in order past the cap; a search followed at one limit;
   an unknown permission as an error; a mistyped id as a refusal; and a wrong key as an error.
8. The provider's test supplies what the suite can't know: a constructor, a second one with a wrong
   key, and a bulk size past the provider's cap.
9. `mise run test:integration` runs the conformance suite and the spike's integration suite, each on
   a fresh stack of its own. It removes both and exits nonzero if either fails.

The spike's code, moved onto `go-access`:

10. The scenario prints the same output as before the task, byte for byte, and exits 0.
11. Every existing integration test passes with its assertions unchanged except for their types.
12. The measure program passes with the same verdict lines and the same result sizes as before. Its
    timings may differ.
13. "Shared with me" and search refuse a caller exactly when today's lists do: directories and files
    count together against the cap, and owned directories count apart. A caller at the cap lists
    whole, even when directories alone fill it.
14. A directory with more than 5,000 restricted children lists whole, which fails today.
15. Restrict and unrestrict keep today's write order and return the write's token.
16. The internal SpiceDB client is gone. Only the provider module and the root integration test
    package import SpiceDB's client, its API types, or gRPC, and `mise run check` fails on any other
    import.
    - The integration package keeps a direct client for what `go-access` doesn't offer: reading
      relationships back, recognizing the depth error, and checking answers independently of the
      provider under test.
    - The code under test there still reaches SpiceDB only through the provider.

Module wiring:

17. Each module requires its unpublished siblings at `v0.0.0` through a relative `replace`. With the
    workspace off, the check passes for every module, `go mod tidy -diff` is empty, and
    `mise run currency` reports no sibling module and exits 0.

The documentation:

18. The library design page records:
    - the `replace` decision, and that `go-access/postgres` moves to `reliable-writes`;
    - that a request applying its own change after the commit can overwrite a later change for good,
      once the relay has finished both. It is marked as found by reading the code, not tested;
    - that one id-set pattern can't serve the lists, since a pattern's parameter names are fixed and
      every list binds two or more sets;
    - the suite's inputs, the schema step, and the bulk split as built.
19. The ontology page names `reliable-writes` as the task that replaces today's write order. The
    lists page drops the 5,000-child limit. The capability map shows the provider and the suite as
    built.

**Test seams**

- `go-access`'s reader and writer interfaces, which unit tests stub and the conformance suite drives.
- The provider's endpoint. A stand-in gRPC server in the unit tier shows the requests it sends,
  including the snapshot each batch reads at.

**Slices**

Each slice leaves `mise run check` passing.

1. **The provider module.** Reads, writes, the schema step, the bulk split, and the
   unmet-precondition error, proven against the stand-in server. It confirms `replace` at `v0.0.0`
   under the check, tidy, and currency before anything builds on it.
2. **The conformance suite.** The suite, the provider's run of it against SpiceDB on its own stack,
   and the native import.
3. **The scenario and the changes.** Both move onto `go-access`, with the restriction test. The root
   module takes its first sibling requirements, and currency is confirmed there too.
4. **The loader, the lists, and the measure program.** They move together because they share the
   load's token. The internal client is deleted, the import rule joins the check, and the large
   restricted directory is tested.
5. **The documentation.** The corrections above, checked against the code as built.

**Out of scope**

- `go-access/postgres`: the outbox, the relay, the new write order, and the list filter. They belong
  to `reliable-writes`, a new task between `libraries` and `service`. The coordinator's roadmap gains
  it in a `plan experiment.auth.spike-spicedb` session after this task ships and before any `start`.
- Fixing the apply-after-commit race, which this task only records.
- Sizing the connection pool through go-database. The tree keeps its own pool.
- Create and move as operations, and the caps on depth and group nesting, which are `service`'s.
- TLS to SpiceDB. The provider connects in plaintext with a preshared key, as today.

**Door**

Two-way. Nothing is tagged or released, and only this repository uses the modules.

## Progress

slices 5/5 committed · standards done · spec done, no gaps · editor —

## Decisions

- setup: the domain is directories and files on `blobfs`; rejected the units and documents of `spike-access-model`, which carry its model's shape.
- setup: the libraries start as nested modules of this repository and graduate only once the answer is accepted.
- foundation: PostgreSQL stays at its latest, 19.0, although 18 is the latest SpiceDB v1.57.2 lists as tested.
- access-model: rejected an `inherits` flag that inheriting requires, with `&`, in place of `access_parent`: it needs a `user:*` wildcard.
- lists: "shared with me" and search start from `LookupResources` on `granted`; rejected `LookupResources` on `view` (unbounded under a grant on the root), a SQL page filtered by `CheckBulkPermissions` (no exact total), Materialize (AuthZed Dedicated only), and OpenFGA's `ListObjects` (capped).
- lists: rejected a closure table; the recursive query over blobfs's `parent_id` stands unless measurements require one.
- lists: the seeded tree-and-grants generator here replaces spike-access-model's `dataset`, which models units and documents and has no tag; `proof` reuses it.
- lists: exactness here is checked against SpiceDB's own bulk checks; the independent evaluator and the 1M-item scale are left to `proof`.
- lists: the stop is exactness or an error or truncation at 10,000 grants, never latency.
- libraries: `go-access/postgres` (the outbox, the relay, the new write order, and the list filter) moves to a new task, `reliable-writes`, between this one and `service`; a `plan` session adds it to the roadmap before the next `start`.
- libraries: modules require unpublished siblings at `v0.0.0` through a relative `replace`; rejected nested tags, which must be pushed before a provider can build and can't be re-cut.
- libraries: sizing the pool through go-database waits for `reliable-writes`.

## Pending edits
