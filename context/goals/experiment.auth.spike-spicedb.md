# goal · experiment.auth.spike-spicedb

- **State:** building
- **Task:** library-design
- **Branch:** library-design

## Tasks

1. [x] foundation
2. [x] access-model
3. [x] lists
4. [ ] library-design
5. [ ] libraries
6. [ ] service
7. [ ] proof
8. [ ] answer

## Task brief · library-design

**Problem**

The first three tasks reached SpiceDB through a spike-internal client that exposes authzed's own types, and the lists and changes each declared their own narrow interface over it. Before `libraries` builds `go-access`, `go-access/spicedb`, and `go-access/postgres`, their interfaces and the decisions behind them must be fixed:

- what a service checks, looks up, and writes
- how freshness, reliable writes, the list filter, bulk-check splitting, and pool sizing work
- what the conformance suite proves

The `go-access` base module carries them compiled and tested, and a design page records everything the providers and the suite will build against.

**Behaviors**

1. `go-access` is a nested module of this repository:
   - It has its own module path beneath the root's and its own `go.mod` at go 1.27.
   - It depends on the standard library alone and imports nothing from the spike.
   - The check runs it as its own entry in the module list, with `GOWORK=off`.
   - Nothing requires it yet, so it needs no `replace` and no workspace.
   - The root module's packages do not include it.
2. The read interface follows AuthZEN Authorization API 1.0's model, in Go types:
   - A subject has a type, an id, and an optional relation, such as a group's members.
   - An action is a permission's name.
   - A resource has a type and an id.
   - Evaluate returns one decision.
   - Evaluations returns one decision per request, in request order.
   - Resource Search returns the ids of one resource type on which the subject may take the action, a page at a time, by a limit and an opaque token.
3. Every read carries a freshness choice:
   - the provider's fastest answer, which is the zero value
   - at least as fresh as a given opaque token
   - fully consistent
4. Some reads are refused before any provider call:
   - an Evaluations call with no requests
   - a Resource Search whose limit is outside 1 to the provider's stated maximum
   - a Resource Search continued with a token under a different subject, action, resource type, limit, or freshness than its first page used
5. The write interface takes relationship updates, each a TOUCH or a DELETE, and optional preconditions, and returns the write's freshness token. It refuses a write before any provider call when the write:
   - holds no update
   - names one relationship twice
   - carries more updates or more preconditions than the provider's stated per-call maximum

   A refused write is never split.
6. The gather follows Resource Search along its token until the token runs out, at one fixed limit. It returns each id once, as a capped id set, and it is refused with a sentinel error once its count passes the cap. At exactly the cap it returns the whole set.
7. The refusals in behaviors 4–6 are distinct sentinel errors, matchable with `errors.Is`.
8. A design page records the libraries as designed. The capability map's go-access entry and the evidence list link to it. It states, with each decision's rejected alternatives:
   - **Schema:** the schema is a spicedb-provider step that the composition root runs before serving, like a migration. The standard tier has no schema operation.
   - **Freshness:** opening or changing an item checks fully consistent, and lists use the fastest answer. `proof` measures the cost.
   - **Derived relationships:** `parent` and `access_parent` go through go-messaging's outbox in the tree's transaction. They are applied right after commit, with one in-order relay as the backstop. The SpiceDB-first write order is marked superseded, and `libraries` rewrites the ontology page.
   - **List filter:** the gather lives in `go-access`, and `go-access/postgres` publishes the sqlate pattern that binds an id set as one array parameter. The hierarchy walk stays the service's. The Postgres FDW is rejected.
   - **Bulk checks:** the spicedb provider splits a bulk check past SpiceDB's 10,000-item cap into ordered batches. Each batch after the first reads at the first batch's exact snapshot.
   - **Connection pools:** the libraries take a sqlate session and open no pool. The composition root sizes it through go-database's `Config`, and the load uses at least 32 idle connections.
   - **Conformance suite:** `accesstest.Run(t, ctor)` runs over a small model that each provider writes in its own schema language, in the integration tier. Each case is named with the API rule it proves.
   - **No in-memory provider:** consumers stub the interfaces.
   - **Bulk import** stays native.

**Test seams**

- The `go-access` base module's exported API: its types, interfaces, validation, and the gather. Unit tests exercise it over a stub that implements the read interface and records each call.

**Slices**

1. **The base module and the read interface.** The nested module joins the check's module list, with the subject, action, resource, decision, and freshness types and the read interface, validated per behaviors 2–4 and 7. The tests cover:
   - an empty Evaluations call is refused
   - a limit of 0, a limit above the maximum, and a limit changed along a token are each refused
   - the freshness zero value is the fastest answer
   - the check passes with both modules
2. **The write interface.** Relationship updates, preconditions, and the write interface returning a token, validated per behaviors 5 and 7. The tests cover:
   - an empty write, a relationship named twice, and updates or preconditions one past the maximum are each refused with their own sentinel
   - a write at exactly the maximum passes
3. **The gather**, per behavior 6. The tests against the stub cover:
   - pages across several tokens at the same limit
   - a duplicate id returned once
   - refusal past the cap
   - exactly the cap returned whole
   - a stub error returned wrapped
4. **The design page**, per behavior 8, linked from the capability map and the evidence list. The check's context and reference lints pass.

**Out of scope**

- In `libraries`:
  - the `spicedb` and `postgres` sub-modules, `accesstest`, the outbox wiring, bulk-check splitting, and the schema step
  - moving the internal client, the lists' gathering, and the changes onto `go-access`; until then the lists keep their own gathering
  - rewriting the ontology page's write order and dropping its planned repair
- Later tasks: the service, the independent evaluator, and any measurement.
- Never: AuthZEN's Subject Search, Action Search, and HTTP wire format.

**Door**

Two-way. The module is unpublished and nothing depends on it, so `libraries` can still change any interface.

## Progress

slices 4/4 committed · standards done · spec done · editor —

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
- lists: a directory page's bulk check stays unbatched, failing past 5,000 restricted children (SpiceDB's 10,000-item cap); `library-design` decides batching, and the tree's idle-pool size.
- library-design: the design ships as a page plus the `go-access` base module (interfaces, types, validation, unit-tested). `libraries` adds the providers, the suite, and the migration.
- library-design: `go-access` reads follow AuthZEN 1.0 (Evaluate, Evaluations, Resource Search by limit and opaque token) in Go types, with a freshness field. Rejected: SpiceDB's own vocabulary, and Subject and Action Search.
- library-design: relationship writes (TOUCH, DELETE, preconditions, token returned) are in the standard tier. A write over the provider's per-call maximum is refused, never split. Typed operations and group-nesting limits are the service's.
- library-design: the SpiceDB schema is a provider step that the composition root runs like a migration. The standard tier has no schema operation.
- library-design: opening or changing an item checks fully consistent, and lists use `minimize_latency`. Rejected: per-item and latest-write stored tokens.
- library-design: derived `parent` and `access_parent` go through go-messaging's outbox in the tree's transaction, applied after commit, with one relay as the backstop. Rejected: ordered writes plus a repair.
- library-design: the gather (a capped id set along a cursor) lives in `go-access`. `go-access/postgres` publishes the array-binding pattern, and the hierarchy walk stays the service's. Rejected: SpiceDB's Postgres FDW (experimental).
- library-design: the spicedb provider splits bulk checks past 10,000 items into ordered batches at the first batch's exact snapshot.
- library-design: the libraries open no pool. The composition root sizes it through go-database's `Config`, with at least 32 idle for the load.
- library-design: the conformance suite is `accesstest.Run(t, ctor)` over a small model in each provider's schema language, one case per API rule, in the integration tier.
- library-design: there is no in-memory provider. Consumers stub the interfaces, and the independent evaluator stays `proof`'s.
- library-design: the internal client, the lists' gathering, and the changes move onto the libraries in `libraries`, which also rewrites the ontology's write order.

## Pending edits
