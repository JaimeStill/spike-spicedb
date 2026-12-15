# The libraries as designed

This page records the design of the three libraries the service reaches SpiceDB through:
`go-access`, the common interface, called the standard tier; `go-access/spicedb`, its SpiceDB
provider; and `go-access/postgres`, the reliable writes and the list filter. `go-access`'s
interfaces and types are built, and its [package documentation](../go-access/doc.go) lists them.
The later task `libraries` builds both providers and the conformance suite, and moves the spike's
code onto them. Each section states its decisions and the alternatives they reject, and marks its
evidence:

- **Documented**: a specification, or SpiceDB's documentation or source, says so, at the link.
- **Observed**: a page of this repository records it, at the link.

## The standard tier

- `go-access` follows [OpenID AuthZEN Authorization API 1.0][authzen], Final since 11 January
  2026, in Go types, not its HTTP wire. A subject asks to take an action on a resource, and the
  answer is a decision. The tier offers three reads: Evaluate; Evaluations, which answers in
  request order; and Resource Search, which pages by a limit and an opaque token. Every read
  carries a freshness choice, which AuthZEN lacks. Subject Search and Action Search are left out,
  because nothing here uses them.
- Writes are a second interface, since AuthZEN has none. A write applies `TOUCH` and `DELETE`
  updates atomically under preconditions and returns the provider's token. A write over the
  provider's per-call maximum of updates or preconditions is refused, never split, so a caller
  never sees half of one applied.
- Typed operations, such as a move or a restrict, and the caps on depth and group nesting are the
  service's, built on the tier.
- Rejected: SpiceDB's own vocabulary, renamed to be neutral. It would carry one engine's shape
  into every consumer; AuthZEN is an engine-neutral standard.

## The schema

- Writing the schema is a step on the `spicedb` provider that the composition root runs before
  serving, as it runs a migration. **Documented:** SpiceDB's [best practices][best] say to treat a
  schema update as a database migration: keep it in the codebase, test it, and write it on deploy.
- The standard tier has no schema operation, because each engine's schema language is its own.
- The step always writes the schema and never compares it first. **Observed:** reading the schema
  back sorts its definitions by name and moves its comments, so the stored schema can't be compared
  with the file as text ([Schema and client](spicedb-setup.md#schema-and-client)).
- The step is [`Client.WriteSchema`](../go-access/spicedb/client.go). Each program and suite runs it
  once, before its first read or write.

## Freshness

- Opening or changing an item checks fully consistent. Lists take the fastest answer,
  `minimize_latency`.
- **Observed:** right after a revoke, `minimize_latency` still allowed the check 10 times of 10,
  and the check carrying the revoke's token refused it 10 times of 10
  ([Freshness](spicedb-setup.md#freshness)).
- Rejected: a token stored with each item. It misses a revoke on an ancestor directory or on a
  group, whose token the item never carries.
- Rejected: one latest-write token stored in PostgreSQL. Under concurrent writes it goes backwards,
  unless every write is serialized.
- **Documented:** SpiceDB advises `at_least_as_fresh` with a stored token for the best caching
  ([best practices][best], [consistency][consistency]). The later task `proof` measures what
  `fully_consistent` costs.

## Derived relationships

- `parent` and `access_parent` derive from the tree. They are written through go-messaging's
  outbox, in the same transaction as the tree's change. The request that made the change applies
  them right after the commit. One relay applies them in sequence order as the backstop for a
  request that stops before it does.
- The updates converge, because applying one again changes nothing: `TOUCH` writes a relationship
  whether or not it exists, and **Observed:** deleting a relationship that is already gone succeeds
  ([A missed write can leave a directory open](spicedb-setup.md#a-missed-write-can-leave-a-directory-open)).
  This is the design that evidence item 3 tests ([the evidence](../context/README.md#the-evidence)).
- There is one relay, because two relays taking rows with `SKIP LOCKED` could apply one item's
  updates out of order.
- `context/auth-strategy.md` §9, in standards-lab/org, already commits grant writes to the same
  outbox.
- This supersedes the SpiceDB-first write order in
  [the access model as tested](ontology.md#the-write-order-for-each-change), and the repair planned
  there. `libraries` rewrites that page and drops the repair.
- Rejected: the ordered writes plus a repair. Each change needs its own order, and a change stopped
  partway stays wrong, with too much access after a missed delete, until someone runs the repair.

## The list filter

- The gather lives in `go-access`: [`Authority.Gather`](../go-access/gather.go) follows a Resource
  Search along its cursor, at one fixed limit, and returns the ids once each, refusing past a cap.
- `go-access/postgres` publishes the sqlate pattern that binds an id set as one array parameter.
- The hierarchy walk, the recursive query over blobfs's `parent_id`, stays the service's. This
  matches `context/auth-strategy.md` §2: the library publishes the universal half, and each service
  builds the containment half over its own hierarchy.
- Rejected: SpiceDB's [Postgres Foreign Data Wrapper][fdw]. **Documented:** it is experimental and
  runs as a proxy server. It adds a server to run, and it makes the same SpiceDB calls.
- Until `libraries` moves the lists onto `go-access`, [package lists](../internal/lists/doc.go)
  keeps its own gathering.

## Bulk checks

- The `spicedb` provider splits a bulk check past SpiceDB's 10,000-item cap into ordered batches.
  Each batch after the first reads at the exact snapshot of the first batch's `checked_at` token, so
  one page reflects one revision.
- Today a directory page fails past 5,000 restricted children, two checks each
  ([How the lists are computed](lists.md#how-the-lists-are-computed)).
- Rejected: keeping the cap, which leaves a large directory unlistable.

## Connection pools

- The libraries take a sqlate session and open no pool. The composition root sizes the pool through
  go-database's `Config`, whose defaults are 25 open and 5 idle.
- The load sets at least 32 idle and 32 open connections. **Observed:** in the measure program's
  load of [the lists at 100,000 items](lists.md#the-run), database/sql's default of 2 idle opened
  a connection for each write and ran out of local ports at about 80,000 files (commit `a8d76cf`).
- Today [package tree](../internal/tree/service.go) hard-codes 32 idle.
- Rejected: the constant in the library, which no composition root could size.

## The conformance suite

- `accesstest.Run(t, ctor)` runs every case against a provider, as go-storage's
  `storagetest.Run` does. Each provider's test writes a small model in its own schema language and
  passes a constructor. The suite runs in the integration tier.
- Each case is named for the [API rule](../context/access-model.md#the-api-rules) it proves:

| Case | API rule |
|---|---|
| Writes use `TOUCH`, and a precondition decides a write | 2 |
| Every write returns a token, and a read at that token reflects it | 4 |
| A bulk check answers in order, split past the provider's cap | 6 |
| A lookup keeps one limit along its cursor | 6 |
| An unknown permission is an error | 3 |
| A mistyped id is refused, not an error | none |
| A wrong key is an error, not a refusal | none |

- The last two have no rule. **Observed:** SpiceDB refuses a mistyped id and fails a wrong
  preshared key with `PermissionDenied`
  ([Errors and refused checks](spicedb-setup.md#errors-and-refused-checks)).
- The suite proves no other rule. The service enforces rule 1; the tier holds rule 5 by offering
  no relationship read; and the service's UUIDs and the check's schema validation hold rule 7.

## Left out of the tier

- There is no in-memory provider. Consumers stub the interfaces. An in-memory evaluator would
  duplicate `proof`'s independent evaluator and need a proof of its own.
- Bulk import stays native to each provider, outside the standard tier.

## Modules

- `go-access` is a nested module, `github.com/JaimeStill/spike-spicedb/go-access`, on the standard
  library alone.
- The providers become nested modules beside it in `libraries`. The check runs with `GOWORK=off`,
  so a provider builds against the unpublished base through an in-repo `replace` or a nested tag;
  `libraries` decides which. STANDARDS.md forbids `replace` only for dependencies outside this
  repository.

[authzen]: https://openid.net/specs/authorization-api-1_0.html
[best]: https://authzed.com/docs/spicedb/best-practices
[consistency]: https://authzed.com/docs/spicedb/concepts/consistency
[fdw]: https://authzed.com/docs/spicedb/ops/postgres-fdw
