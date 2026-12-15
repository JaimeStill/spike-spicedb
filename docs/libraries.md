# The libraries as designed

This page records the design of the three libraries the service reaches SpiceDB through:
`go-access`, the common interface, called the standard tier; `go-access/spicedb`, its SpiceDB
provider; and `go-access/postgres`, the reliable writes and the list filter.

`go-access`, its conformance suite, and the SpiceDB provider are built, and the spike's code runs on
them. The package documentation of [go-access](../go-access/doc.go),
[accesstest](../go-access/accesstest/doc.go), and [spicedb](../go-access/spicedb/doc.go) lists what
each exports. `go-access/postgres` is planned. It belongs to `reliable-writes`, a new task between
`libraries` and `service`, as does sizing the connection pool through go-database.

Each section states its decisions and the alternatives they reject, and marks its evidence:

- **Documented**: a specification, or the documentation or source of SpiceDB or a library, says so,
  at the link.
- **Observed**: a page of this repository records it, at the link, or a named test shows it. The
  tests that need a real SpiceDB run under `mise run test:integration`.
- **Open**: a gap in the design that no task has settled yet.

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
- A write whose precondition doesn't hold fails with `ErrPreconditionFailed`, which no other failure
  matches. The gRPC code can't tell them apart. **Observed:** SpiceDB fails an unmet precondition
  ([Write batches](spicedb-setup.md#write-batches)) and an unknown permission
  ([Errors and refused checks](spicedb-setup.md#errors-and-refused-checks)) with the same
  `FailedPrecondition`. The provider matches the reason in the error's details instead.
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
- The step is [`Client.WriteSchema`](../go-access/spicedb/client.go), apart from the constructor,
  which calls nothing. Each program and suite runs it before its first read or write. **Observed:**
  writing the same schema again leaves the relationships and the answers as they were
  (`TestWriteSchema_AgainLeavesRelationshipsAndAnswers`).

## Freshness

- The tier names three choices: the fastest answer, at least as fresh as a token, and fully
  consistent. The provider maps each to SpiceDB's own
  ([package spicedb](../go-access/spicedb/doc.go)).
- In the service, opening or changing an item will check fully consistent. Lists take the fastest
  answer, `minimize_latency`.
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

This section is the design `reliable-writes` starts from. Neither the outbox nor the relay is built.

- `parent` and `access_parent` derive from the tree. They are written through go-messaging's
  outbox, in the same transaction as the tree's change. The request that made the change applies
  them right after the commit. One relay applies them in sequence order as the backstop for a
  request that stops before it does.
- The updates converge when the last one applied to an item is its latest, because applying one
  again changes nothing: `TOUCH` writes a relationship whether or not it exists, and **Observed:**
  deleting a relationship that is already gone succeeds ([A missed write can leave a directory
  open](spicedb-setup.md#a-missed-write-can-leave-a-directory-open)). This is the design that
  evidence item 3 tests ([the evidence](../context/README.md#the-evidence)).
- **Open:** a request that commits, then stalls before it applies its own change, can overwrite a
  later change for good. Request A commits an unrestrict and stalls. Request B commits a restrict of
  the same directory and applies it. The relay applies both and marks them done. Then A writes
  `access_parent`, and nothing corrects it: the directory is recorded as restricted and open to the
  readers above it. This was found by reading the code, not tested. Today's write order has the same
  gap: an unrestrict that stalls between its two writes can undo a later restrict. `reliable-writes`
  settles it.
- There is one relay, because two relays taking rows with `SKIP LOCKED` could apply one item's
  updates out of order.
- `context/auth-strategy.md` §9, in standards-lab/org, already commits grant writes to the same
  outbox.
- `reliable-writes` replaces today's write order with this one. The code still follows today's,
  which [the access model as tested](ontology.md#the-write-order-for-each-change) records.
- Rejected: the ordered writes plus a repair. Each change needs its own order, and a change stopped
  partway stays wrong, with too much access after a missed delete, until someone runs the repair.

## The list filter

- The gather lives in `go-access`: [`Authority.Gather`](../go-access/gather.go) follows a Resource
  Search along its cursor, at one fixed limit, and returns the ids once each, refusing past a cap.
  [Package lists](../internal/lists/doc.go) gathers through it.
- `go-access/postgres` was to publish one sqlate pattern that binds an id set as one array
  parameter.
- **Open:** one such pattern can't serve the lists, and `reliable-writes` settles what does.
  - **Documented:** a pattern's parameters pass through the include and compile as the including
    statement's own, and a pattern never includes another ([sqlate's concepts][sqlate]). An include
    has no way to rename a parameter. Registering the patterns under another namespace changes the
    include's name, not its parameters' names. So including one pattern twice binds one set twice.
  - Every list's statement binds two or more sets: [a directory page][page] binds `opened` and
    `name_only`, [shared with me][shared] binds `directories` and `files`, and [search][search]
    binds `directories`, `files`, and `owned`.
  - Search's `directories` and `owned` are bound inside [the hierarchy walk][walk], which is itself
    a pattern, so it can't include a published one.
- The hierarchy walk, the recursive query over blobfs's `parent_id`, stays the service's. This
  matches `context/auth-strategy.md` §2: the library publishes the universal half, and each service
  builds the containment half over its own hierarchy.
- Rejected: SpiceDB's [Postgres Foreign Data Wrapper][fdw]. **Documented:** it is experimental and
  runs as a proxy server. It adds a server to run, and it makes the same SpiceDB calls.

## Bulk checks

- The `spicedb` provider splits a bulk check past SpiceDB's 10,000-item cap into ordered batches.
  Each batch after the first reads at the exact snapshot of the first batch's `checked_at` token, so
  one page reflects one revision.
- **Observed:** the provider asks for that snapshot in every batch after the first
  (`TestEvaluations_SplitsPastTheCap`, against a stand-in server), and SpiceDB answers a list one
  past the cap in order (`TestConformance`).
- **Observed:** a directory with 5,100 restricted children, two checks each, lists whole
  (`TestADirectoryPastOneBulkCheckListsWhole`).
- Rejected: keeping the cap, which leaves a directory with more than 5,000 restricted children
  unlistable.

## Connection pools

`reliable-writes` builds this section. Today [package tree](../internal/tree/service.go) opens its
own pool and hard-codes 32 idle connections.

- `go-access/postgres` takes a sqlate session and opens no pool. The composition root sizes the pool
  through go-database's `Config`, whose defaults are 25 open and 5 idle.
- The load will set at least 32 idle and 32 open connections. **Observed:** in the measure program's
  load of [the lists at 100,000 items](lists.md#the-run), database/sql's default of 2 idle opened
  a connection for each write and ran out of local ports at about 80,000 files (commit `a8d76cf`).
- Rejected: the constant in the library, which no composition root could size.

## The conformance suite

- `accesstest.Suite` is a struct whose `Run` method runs every case against a provider, through
  `Authority` and `Relationships`, as a consumer reaches it. It is in the base module, on the
  standard library alone.
- A provider's test supplies what the suite can't know: `New`, a constructor of a provider whose
  engine holds the suite's model; `NewWrongKey`, the same with a key the engine refuses; and `Bulk`,
  a count of evaluations past what the provider sends in one request. The test writes the model,
  users, groups, and documents with one permission, in its engine's own schema language
  ([package accesstest](../go-access/accesstest/doc.go)).
- Rejected: `Run(t, ctor)`, the shape of go-storage's `storagetest.Run`. The suite takes two
  constructors of one type, which positional arguments could swap.
- The SpiceDB provider runs the suite in the integration tier, on a stack of its own
  ([the integration suites](../README.md#run-the-integration-suites)), because writing one schema
  replaces another.
- **Observed:** every case can fail. Each fails against providers that give one constant answer
  (`TestRun_FailsEveryCaseOfABrokenProvider`), and each fails against the SpiceDB provider wrapped
  with a defect of its own (`TestConformance_FailsADefect`).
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
- The suite proves rule 3 only in part: neither it nor the tier refuses an action that names a
  relation.
- The suite proves no other rule. The service will enforce rule 1; the tier holds rule 5 by offering
  no relationship read; and the service's UUIDs and the check's schema validation hold rule 7.

## Left out of the tier

- There is no in-memory provider. Consumers stub the interfaces. An in-memory evaluator would
  duplicate `proof`'s independent evaluator and need a proof of its own.
- Bulk import stays native to each provider, outside the standard tier. SpiceDB's is
  [`Client.Import`](../go-access/spicedb/import.go), which takes any number of relationships,
  returns a token, and reports whether it imported them or touched them. **Observed:** repeating it
  converges, and a refused import leaves nothing (`TestImport_RepeatsAndConverges`,
  `TestImport_LeavesNothingOfARefusedImport`).
- [Package dataset](../internal/dataset/doc.go) declares the import it needs as an interface of its
  own, and each composition root adapts the provider's to it, so the package names no provider.

## Modules

- `go-access` is a nested module, `github.com/JaimeStill/spike-spicedb/go-access`, on the standard
  library alone.
- Each provider is a nested module beneath it. `go-access/spicedb` is built, and only its `go.mod`
  and the root module's require SpiceDB's client.
- Each module requires its unpublished siblings at `v0.0.0` through a relative `replace`, because
  the check runs with `GOWORK=off`. Go applies only the main module's `replace` directives, so the
  root module names both siblings itself. STANDARDS.md forbids `replace` only for dependencies
  outside this repository.
- Rejected: nested tags. A tag must be pushed before a provider can build against it, and a released
  tag can't be cut again.
- The check refuses SpiceDB's client, its API types, and gRPC everywhere but the provider module and
  the root [integration package](../integration/doc.go), which keeps a direct client to check
  answers independently ([.golangci.yml](../.golangci.yml)). It doesn't refuse an import of the
  provider itself. Today only the two composition roots, [internal/app](../internal/app/doc.go) and
  [internal/measure](../internal/measure/doc.go), and the tests import it.

[authzen]: https://openid.net/specs/authorization-api-1_0.html
[best]: https://authzed.com/docs/spicedb/best-practices
[consistency]: https://authzed.com/docs/spicedb/concepts/consistency
[fdw]: https://authzed.com/docs/spicedb/ops/postgres-fdw
[sqlate]: https://github.com/standards-lab/sqlate/blob/v0.9.0/docs/concepts.md#patterns-and-includes
[page]: ../internal/lists/statements/directory_page.sql
[shared]: ../internal/lists/statements/shared_with_me.sql
[search]: ../internal/lists/statements/search.sql
[walk]: ../internal/lists/patterns/reached_directories.sql
