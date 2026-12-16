# The libraries as designed

This page records the design of the three libraries the service reaches SpiceDB through:
`go-access`, the common interface, called the standard tier; `go-access/spicedb`, its SpiceDB
provider; and `go-access/postgres`, the reliable writes.

All three are built, as is `go-access`'s conformance suite, and [the service](service.md) runs on
them. `go-access/postgres` applies one change, from a request or from the outbox's relay, and every
change the service makes to a relationship runs on it. The package documentation of
[go-access](../go-access/doc.go), [accesstest](../go-access/accesstest/doc.go),
[spicedb](../go-access/spicedb/doc.go), and [postgres](../go-access/postgres/doc.go) lists what each
exports.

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
- Reading relationships themselves is an interface of its own, `RelationshipReader`, behind a front
  of its own, `Inspector`, described [below](#reading-relationships).
- Writes are a second interface, since AuthZEN has none. A write applies `TOUCH` and `DELETE`
  updates atomically under preconditions and returns the provider's token. A write over the
  provider's per-call maximum of updates or preconditions is refused, never split, so a caller
  never sees half of one applied.
- A write whose precondition doesn't hold fails with `ErrPreconditionFailed`, which no other failure
  matches. The provider recognizes it by the reason in the error's details, because the gRPC code is
  not enough. **Observed:** SpiceDB returns `FailedPrecondition` both for an unmet precondition
  ([Write batches](spicedb-setup.md#write-batches)) and for an unknown permission
  ([Errors and refused checks](spicedb-setup.md#errors-and-refused-checks)).
- Removing everything that names one object is [an operation of its own](#clearing-an-object).
- Typed operations, such as a move or a restrict, and the caps on depth and group nesting are the
  service's, built on the tier.
- Rejected: SpiceDB's own vocabulary, renamed to be neutral. It would carry one engine's shape
  into every consumer; AuthZEN is an engine-neutral standard.

## Reading relationships

A list of who has access shows grants as they were given, which no decision read returns. So the
tier offers one paged read of the relationships written on one resource,
[`Inspector.Relationships`](../go-access/inspector.go), and can narrow it to one relation.

- It is apart from `Reader` and `Authority`, so a consumer of decisions never holds it. In the
  service, only [package sharing](../internal/sharing/doc.go) does.
- It returns only what is written on the resource, inherits nothing, and leaves a group as a group.
- **SpiceDB binds a cursor to its limit.** **Observed:** continuing a cursor under another limit is
  `InvalidArgument` (`TestSpiceDBRefusesACursorUnderAnotherLimit`). One page of an access list spans
  several resources, so it asks each for only what the page still has room for. The provider
  therefore sends every request at one limit, 1,000, and stops the stream once it has the page. So a
  read can change its limit along its token, where a Resource Search can't.
- **SpiceDB continues a cursor at its first page's revision, even when fully consistent.**
  **Documented:** the [consistency middleware][middleware] always takes the cursor's revision.
  **Observed:** a page read after every relationship was deleted still returns them, and a read
  begun again returns none (`TestReadRelationships_ContinuesAtTheFirstPagesRevision`). The tier's
  contract allows it: a later page is at least as fresh as the first. [The
  service](service.md#who-has-access) says what that means for its list.
- **Documented:** SpiceDB refuses a cursor once its revision is past the
  [garbage collection window][gc]. The provider reports that, and a cursor SpiceDB can't read, as
  `ErrInvalidToken`, which the service answers with a 400.
- Rejected: reading each resource's grants again from the start for every page, which would show a
  change on the next page. Each page would cost more than the one before, and it would depend on an
  order SpiceDB doesn't promise.
- Rejected: the read as a method of `Reader`, which would give relationships to every consumer of
  decisions.
- Rejected: a list of every person with access, from SpiceDB's `LookupSubjects`, which has no limit
  or cursor.

## Clearing an object

Deleting an object for good means removing every relationship that names it: those written on it,
and those where it is the subject, such as what a group was granted, through `group:x#member`.
[`Relationships.Clear`](../go-access/relationships.go) does both, for an object of any type, and
every provider implements it. The service calls it for [a deleted item](#deleting-an-item) and for
[a deleted group](#deleting-a-group).

- It removes any number of relationships, succeeds when there are none, and returns the provider's
  token. A read at that token sees every removal. It refuses an object with no type or no id with
  `ErrIncompleteObject`, because SpiceDB takes an empty field to mean any value.
- **It may be partly done after an error**, unlike a write, so the caller repeats it until it
  succeeds. The SpiceDB provider makes two deletes, each a transaction: first the relationships on
  the object, then those where it is the subject. If the first fails, everything may remain. If the
  second fails, only those where the object is the subject may. A delete whose answer is lost may
  still have been applied.
- **It marks nothing as deleted.** A relationship written while it runs may stay, and one written
  afterward does.
- **Two filters cover every type in the schema.** **Documented:** SpiceDB's filter needs
  [no resource type][filter], and one that names only a subject's type and id matches that subject
  under every resource type, with or without a relation. So the provider never reads the schema.
- **SpiceDB's limit of 1,000 doesn't apply.** **Documented:** it caps the limit a delete
  [asks for][delete], and the provider asks for none.
- **Observed:** SpiceDB clears a user, a group, and a document, and leaves every other object's
  relationships, those of an id that begins with the cleared one included. It clears 1,001
  relationships on an object, and 1,001 that name one as the subject (`TestConformance`).
- [`Applier.Clear`](../go-access/postgres/applier.go) clears an item under the lock its applies
  take. **Observed:** it waits for an apply that is already writing, and removes what that wrote
  (`TestClear_WaitsForAnApplyAlreadyWritingAndRemovesWhatItWrote`). An apply that waits for it reads
  the item's record afterward (`TestClear_HoldsBackAnApplyThatThenReadsTheStateAfterIt`). So the
  record must say that the item is gone before it is cleared.
- **An outage is told from a refusal.** A write or a clearing that the engine doesn't answer matches
  `ErrUnavailable`, and one that it refuses doesn't. So a caller with more objects to clear knows
  whether to go on, without importing the provider. The SpiceDB provider goes by the gRPC code:

  | Code | When | Matches |
  |---|---|---|
  | `Unavailable` | **Observed:** SpiceDB is stopped | yes |
  | `DeadlineExceeded` | **Observed:** SpiceDB, or its PostgreSQL, is paused and the caller's time runs out | yes |
  | `Internal`, then `Unknown` | **Observed:** SpiceDB's PostgreSQL is stopped | yes |
  | `ResourceExhausted` | **Documented:** SpiceDB [has no connection to write with][errors] | yes |
  | `FailedPrecondition` | **Observed:** the schema doesn't define the type | no |
  | `InvalidArgument` | **Observed:** the id is malformed | no |
  | `PermissionDenied` | **Observed:** the preshared key is wrong | no |
  | `Aborted` | **Documented:** the write [conflicted with another][errors] | no |
  | `Canceled` | **Observed:** the caller gave up | no |

  `TestConformance` tells the two apart against SpiceDB, with a write whose time is up and two that
  it refuses, and `TestWriteAndClear_TellAnOutageFromARefusal` checks every code against a stand-in
  server. The observations in the table come from one run that stopped and paused the containers of
  a stack of its own.
- **What remains.** The lock is the cleared item's alone, so an apply of another item can still
  write a relationship that names the cleared one as its subject, unless its state function holds
  that one's record, as [the service's does for a group](#deleting-a-group). And a write that timed
  out can land after the clearing. Only another clearing removes either.
- **It is one call, with the 2 seconds of an apply**, however much names the object. **Observed:** a
  group with 10,000 members and 10,000 grants took 0.37 to 0.41 seconds in 10 clearings, on a new
  stack with nothing else running on it. No test keeps that measurement.
- Rejected: a method of the SpiceDB provider alone, outside the tier.
- Rejected: reading the relationships and deleting each. The tier reads them only by resource, so it
  can't find those where the object is the subject.

## The schema

- Writing the schema is a step of its own, [`Client.WriteSchema`](../go-access/spicedb/client.go),
  which the composition root runs before serving, as it runs a migration. The provider's constructor
  calls nothing. **Documented:** SpiceDB's [best practices][best] say to treat a
  schema update as a database migration: keep it in the codebase, test it, and write it on deploy.
- The standard tier has no schema operation, because each engine's schema language is its own.
- The step always writes the schema and never compares it first. **Observed:** reading the schema
  back sorts its definitions by name and moves its comments, so the stored schema can't be compared
  with the file as text ([Schema and client](spicedb-setup.md#schema-and-client)).
- Each program and suite runs the step before its first read or write. **Observed:** writing the
  same schema again leaves the relationships and the answers as they were
  (`TestWriteSchema_AgainLeavesRelationshipsAndAnswers`).

## Freshness

- The tier names three choices: the fastest answer, at least as fresh as a token, and fully
  consistent. The provider maps each to SpiceDB's own
  ([package spicedb](../go-access/spicedb/doc.go)).
- [Package items](../internal/items/doc.go) checks with full consistency when a caller opens,
  creates, or changes an item, lists a directory or who has access to an item, or administers
  groups, so a revoke counts at once. **Observed:** a caller is refused by the first request after
  its grant is deleted (`TestTheServiceSeesARevokeAtOnce`).
- What a list of items holds comes from the fastest answer, `minimize_latency`, the restricted
  directories in a directory's page included. The lists of who has access and of a group's members
  are read fully consistent.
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

Every relationship the service writes to SpiceDB comes from PostgreSQL's record: first from the
request that makes the change, then again from a relay. `parent` and `access_parent` come from the
tree, a grant and a user's membership from [the access log](#grants-and-the-access-log), and a
group's membership of another from [the nested groups](#nested-groups). [Package
changes](../internal/changes/doc.go) makes the changes, and [package
relay](../internal/relay/doc.go) wires the relay, which runs in [the
service](../internal/service/doc.go).

- The transaction that records a change also inserts one event into go-messaging's outbox. Right
  after the commit, the request that made the change applies it to SpiceDB through
  `go-access/postgres`.
- The event names the item and the relationships the change ended, and never what SpiceDB should
  hold. A restrict ends the directory's `access_parent`; an unrestrict and a create end nothing. A
  move ends the item's `parent` and, for a directory, its `access_parent`, restricted or not. A
  grant and a revoke end nothing, and their event names the holder too. The event of an add or a
  removal names the group as its item and the member, a user or a group, as its holder. A change is
  recorded and applied even when PostgreSQL already records what it asks for, but for a create and a
  move, which are then refused.
- A rename changes no relationship, so it commits to PostgreSQL alone, with no event, and so does a
  group's creation. **Observed:** renaming a directory and a file leaves no outbox row and makes no
  SpiceDB write, where a move makes both (`TestARenameWritesNothingToSpiceDBAndNoEvent`). Creating
  and renaming groups leaves no event (`TestAnyCallerListsEveryGroupByName`). A delete, of [an
  item](#deleting-an-item) or of [a group](#deleting-a-group), has no event either, though it
  changes SpiceDB.
- An apply locks the item, reads its record, and makes at most one SpiceDB write from what it read
  ([package postgres](../go-access/postgres/doc.go)). The function that turns an item's record into
  relationships is the spike's, [`changes.State`](../internal/changes/service.go), never the
  library's. When the event names no holder, it requires `parent` of a file, and nothing else. Of a
  directory below the root it requires `parent`, and `access_parent` unless the directory is
  restricted, when it requires that `access_parent` be gone. It requires no link of the root. When
  the event names a holder, it requires [that holder's grant](#grants-and-the-access-log) or
  membership alone, and that [a deleted group](#deleting-a-group) hold none. It requires nothing of
  an item that is being deleted or no longer exists.
- **A file is created without contents, in one transaction.** blobfs writes a file in two steps, a
  pending row before the object is stored and an available one after it. A create here stores no
  object, so [`tree.Service.CreateFile`](../internal/tree/service.go) runs both steps in the
  transaction that records the event. **Observed:** when the event can't be recorded, no file and no
  directory is left (`TestACreateThatCannotRecordItsEventLeavesNoItem`).
- **The applier's statement is verified at startup.**
  [`Applier.Verify`](../go-access/postgres/applier.go) prepares the statement that locks an item,
  and the [service](../internal/service/doc.go) calls it before it listens, after the migrations. So
  a database that can't run the statement stops the startup, not the first change.
- go-messaging's migrations run between blobfs's and the spike's, in every database
  ([package tree](../internal/tree/doc.go)).
- A change that commits and isn't applied returns `changes.ErrNotApplied`, which wraps the cause. A
  directory deleted between an unrestrict's commit and its apply leaves nothing to write, so the
  unrestrict returns `blobfs.ErrNotFound` (`TestADirectoryDeletedBeforeTheApply`).
- **A stalled request can't overwrite a later change.** **Observed:** an unrestrict commits and
  stalls, before its apply or inside its SpiceDB write, while a restrict of the same directory
  commits. When both finish, the directory is closed
  (`TestAStalledRequestLeavesALaterChangeInPlace`). With the same stalls and each request writing
  the change it recorded, PostgreSQL records the directory as restricted and SpiceDB leaves it open
  (`TestAStalledRequestThatAppliesItsRecordedChangeReopensTheDirectory`).
- **The relay applies every event again, through the same path.** go-messaging's relay gives each
  committed event to [`Applier.Handle`](../go-access/postgres/handler.go), which reads the change
  from it and applies it as the request does. So a change whose request stopped, or couldn't reach
  SpiceDB, is applied later. Because an apply writes what PostgreSQL records by then, applying an
  event late, twice, or out of order does no harm. **Observed:** the suites force each case below,
  and a second test shows how it goes wrong without what protects it:

| Case | Converges | Without its protection |
|---|---|---|
| Events that commit in the opposite order to their insertion | `TestTheRelayConvergesWhenEventsCommitOutOfOrder` | a relay that applies the recorded change leaves the directory open |
| An event applied again after a later change | `TestTheRelayNeverReopensADirectoryWhenItReplaysAnEarlierChange` | a relay that applies the recorded change reopens the directory until it reaches the later event |
| A restrict racing an unrestrict, whichever commits last | `TestARestrictRacingAnUnrestrictConverges` | requests that apply their recorded changes leave the first to commit in place |
| An item moved twice, then the first move's event applied again | `TestHandle_ConvergesWhenAnEarlierMoveIsReplayed`, with a stand-in for SpiceDB | a write of the recorded move puts the item back where the first move left it |
| The same over SpiceDB, through package changes: a create's or an earlier move's event applied again after later moves, for a directory and a file | `TestAnEarlierEventReplayedAfterAMoveLeavesTheLatestDirectoryAlone` | a write of the recorded change links the item to two directories |
| A grant that stalls before its commit, after it, or in its SpiceDB write, while a revoke commits | `TestAStalledGrantNeverOutlivesALaterRevoke` | requests that apply their recorded changes leave the grant in place |
| A timed-out grant that lands after its revoke | `TestTheRelayTakesBackAGrantThatLandsAfterItsRevoke` | with no relay pass, the grant stays |
| A timed-out add to a group, of a user or of a group, that lands after the member's removal | `TestTheRelayTakesBackAnAddThatLandsAfterItsRemoval` | with no relay pass, the member stays |
| A group's removal from another while its add hasn't committed | `TestRacingChangesToNestedGroupsRunOneAtATime` | with no lock, the removal finds nothing to remove, and the group stays nested |
| SpiceDB unreachable for the request | `TestTheRelayAppliesAChangeRecordedWhileSpiceDBWasUnreachable` | with no relay, SpiceDB keeps the old link |
| A timed-out write that lands after a newer one | `TestTheRelayCorrectsATimedOutWriteThatLandsAfterANewerOne` | a relay that doesn't wait runs too early, and the directory stays open |

- **Observed:** when SpiceDB is cut off between the service's check and its write, the service
  answers 503, and its own relay applies the change once SpiceDB is back
  (`TestTheServicesRelayAppliesAChangeSpiceDBMissed`). It does the same for a create of either kind,
  and then applies the change recorded behind it
  (`TestTheServicesRelayAppliesACreateSpiceDBMissed`), and for a move of either kind
  (`TestTheServicesRelayAppliesAMoveSpiceDBMissed`), for a grant and a revoke
  (`TestTheServicesRelayAppliesAGrantAndARevokeSpiceDBMissed`), and for an add and a removal of a
  group's member (`TestTheServicesRelayAppliesAMembershipSpiceDBMissed`).
- **The relay waits before it applies an event.** A SpiceDB write that timed out can still land,
  after a newer one. So `Handle` waits until its event is 5 seconds old, and an apply's state read
  and write share 2 seconds. The 3 seconds between are the relay's margin: a timed-out write that
  lands within it is corrected. The wait holds the event's row and one connection, and a relay that
  is stopping finishes it first. **Observed:** the service, interrupted while its relay holds an
  event, applies the event and exits 0 (`TestTheServiceStopsOnceItsRelayAppliesTheEventInHand`).
- **Only an event that can't be decoded is quarantined.** A quarantined event is never applied, so
  `Handle` marks permanent only data that isn't a whole change, a relationship of another item
  included. Every other failure, PostgreSQL's or SpiceDB's, leaves the event in the outbox for the
  next pass. **Observed:** a pass during an outage leaves the event pending, and the next pass
  applies it; an event that isn't a change is quarantined, and the one behind it is applied
  (`TestTheRelayQuarantinesOnlyAnEventItCannotDecode`).
- The event's data is `go-access/postgres`'s [`Change`](../go-access/postgres/entities.go) as JSON,
  and that form is the library's contract, because an outbox can hold an event across a release
  (`TestChange_KeepsItsJSONForm`). An event recorded before `Change` had a `Subject` decodes as one
  with none. The reverse isn't safe: a program from before `Subject` ignores it, so it applies the
  item's links and drops the grant's event without applying it. Stop every older program before a
  newer one records a grant. The same goes for a change to a group's members: an older program's
  state function fails on a group, so its relay holds that event and every later one.
- **What remains.** The relay doesn't close these:
  - A SpiceDB write that lands after the relay's margin. It can undo a newer change, and nothing
    corrects it until the item is applied again. The margin counts from when the event is
    recorded, not from its commit, so a transaction that stays open after recording its event
    shortens it. A clock that differs between the service's hosts shifts it too. A fence inside
    SpiceDB would close it, and none is designed.
  - An event that fails every time. The relay applies events one at a time, so every later one waits
    behind it. A SpiceDB outage is meant to do this. A defect does it too: a state function that
    always fails or returns another item's relationship, an item of a type it doesn't know, or a
    write SpiceDB always refuses. The relay never drops the event, so the fix is to correct the
    code. At each pass it gives the failure to the `Report` function its caller supplies, and
    nothing else records it. The service's writes it to the log.
  - A nesting allowed while the removal of another isn't applied yet. SpiceDB can then hold a cycle
    or a chain past the cap, and [some requests fail](ontology.md#a-removal-not-yet-applied) until
    the relay applies the removal.
  - A change whose request stopped or failed before applying it. Access stays wrong until the relay
    applies it, at least 5 seconds after it was recorded, and `proof` will measure for how long.
- `context/auth-strategy.md` §9, in standards-lab/org, plans for grant writes to emit events through
  go-messaging's outbox. A grant made through the service does: its event commits with its log
  entry.
- Rejected: applying the change each request recorded. It converges only when the last one applied
  is the latest, which a stalled request breaks.
- Rejected: the relay alone, with no apply in the request. A restrict would return while the
  directory is still open.
- Rejected: a table of `go-access/postgres`'s own in place of go-messaging's outbox. It adds a
  migration and a retry loop to prove.
- Rejected: the ordered writes plus a repair. Each change needs its own order, and a change stopped
  partway stays wrong, with too much access after a missed delete, until someone runs the repair.

### Deleting an item

The item's own row records its delete, so a delete has no event. A delete has three steps: it
commits the row as being deleted, clears the item's relationships, and removes the row ([package
changes](../internal/changes/doc.go)). A file's request does all three. A directory's request
commits the directory and everything beneath it as being deleted, and wakes the sweeper, which does
the rest from the bottom up. [Package sweeper](../internal/sweeper/doc.go) runs blobfs's sweep,
which finds the rows still being deleted, through go-database's sweeper.

- **The commit ends the item for every caller.** Each route on an item reads PostgreSQL before it
  asks SpiceDB anything, and each list keeps only the items that aren't being deleted. **Observed:**
  between the delete and its cleanup, no list holds or counts the file, and opening it, listing its
  access, and changing it are 404 (`TestADeletedFileIsGoneFromEveryListBeforeItsCleanup`). The same
  holds for a directory and for each item beneath it, in a restricted directory too
  (`TestADeletedDirectoryIsGoneFromEveryListBeforeItsSweep`). An access list whose check came before
  the delete is 404 too (`TestAnAccessListHidesAnItemDeletedSinceItsCheck`).
- **A directory goes last.** **Observed:** the sweep that a directory's delete wakes clears each
  item before the directory it is in. While SpiceDB refuses to clear the top directory alone,
  everything beneath it goes and its name stays taken. Once cleared, SpiceDB names none of them and
  the name is free (`TestTheServiceDeletesADirectoryAndEverythingInIt`).
- **An item being deleted requires nothing.** The state function reads that from the row, for its
  links and for its grants, so an earlier event that is applied again writes nothing back.
  **Observed:** replaying a file's and a directory's create, grant, and move, and a directory's
  restrict and unrestrict, leaves SpiceDB naming neither, before the row goes and after. Without
  that rule the replay restores them (`TestNoEarlierEventRestoresAnItemBeingDeleted`).
- **The clearing takes the item's lock**, so an apply that is already writing finishes first, and
  the clearing removes what it wrote. **Observed:** without the lock, what that apply writes stays
  (`TestAFilesCleanupWaitsForAnApplyAlreadyWriting`).
- **A delete first holds the file's row**, because blobfs answers a second delete as it does the
  first. A directory's can't hold its row first, because blobfs takes its tree lock before any row,
  and two deletes that each held the row would wait for each other. It is refused instead when
  blobfs reports that it marked no directory. **Observed:** of two deletes of one item at once one
  is 404, and by blobfs's answer alone both succeed (`TestOfTwoDeletesAtOnceOneSucceeds`).
- **Nothing is left behind in a directory being deleted.** A create in a directory and a move into
  it hold its row, or take the tree lock, until they commit, and the delete changes that row under
  the tree lock. **Observed:** when a create or a move of a file or a directory races the delete of
  the directory above its new one, the second waits for the first. Committed first, the item is
  deleted and swept with the rest; committed second, it is refused. Without the hold and the tree
  lock neither waits, and an item that isn't deleted stays beneath a deleted directory, until a
  sweep marks it (`TestAnItemEnteringADirectoryAsItIsDeletedIsDeletedOrRefused`).
- **A directory's delete can't deadlock with another change.** It takes the tree lock, then the
  directories' rows, then the files'. A change to a directory's place takes the tree lock first too.
  A grant, a restrict, a create of a file, and a move of one wait for one of those rows before they
  hold another. A file's rename was the exception: it changes the file, then waits for the one that
  has its new name, while the delete holds that one and waits for the file. So a rename first holds
  the file's directory. **Observed:** a rename to a taken name then waits for the delete and is 404,
  and without that hold PostgreSQL ends one of the two as a deadlock
  (`TestARenameToATakenNameNeverDeadlocksWithItsDirectorysDelete`). That the others can't is read
  from blobfs's statements, and no test forces it.
- **The sweeper finishes what a request didn't.** It runs at start, when woken, and every 30
  seconds, in passes of 100 rows, one instance of the service at a time. Each row goes only after
  its item is cleared, so a pass can stop anywhere and be run again. **Observed:** it finishes
  deletes that SpiceDB missed, once SpiceDB is back (`TestTheSweeperFinishesADeleteSpiceDBMissed`),
  and a directory being deleted, with a restricted directory and files in it
  (`TestASweepFinishesWhatDeletesLeftOnAPoolOfThree`). While one instance sweeps, another skips its
  turn (`TestSweepersOfTwoInstancesTakeTurns`).
- **It takes a file outside a deleted directory once it is a minute old**, which leaves a delete's
  own request to finish first: one has 10 seconds, and 2 more for a clearing it has begun. blobfs
  applies the same age to files whose creation never finished. Only the scenario and the dataset's
  load commit such a file, and they complete it as soon as its few bytes are discarded.
- **When SpiceDB doesn't answer, the pass ends.** A failed row spends none of a pass's 100, so
  without this a pass would try every row, for up to 2 seconds each. When SpiceDB refuses one item,
  that item stays and the pass goes on. **Observed:** with SpiceDB cut off and five files to finish,
  a pass tries one, and all five when it isn't told that SpiceDB is unreachable
  (`TestASweepEndsWhenSpiceDBStopsAnsweringAndALaterOneFinishes`). With one refused, it finishes the
  others (`TestASweepLeavesARefusedFileAndFinishesTheRest`). Cut off during a directory's delete, a
  pass tries one of its items, nothing reappears once SpiceDB is back, and the next pass finishes it
  (`TestADirectorysSweepEndsWhenSpiceDBStopsAnsweringAndALaterOneFinishes`).
- **A failed cleanup holds up no event**, because a delete has none. **Observed:** the relay
  publishes every event past it (`TestADeletedFileIsGoneFromEveryListBeforeItsCleanup`).
- **A shutdown ends a pass at the clearing in hand**, so the sweeper stops within 2 seconds, beside
  the relay and not after it. **Observed:** the service, interrupted while SpiceDB leaves a clearing
  unanswered and the relay holds an event, applies the event and exits 0, and the next start
  finishes the deletes (`TestAShutdownDuringASweepStopsInTimeAndTheNextStartResumes`).
- **What remains.**
  - A write from an earlier apply that timed out can land after the clearing. Until the row goes,
    the next sweep clears it. After that nothing does, and SpiceDB keeps a relationship that names a
    missing item. It gives no one anything through the service, because PostgreSQL has no such item
    and the service never uses an id twice. If it is a grant, it still counts toward its holder's
    [cap of 10,000](lists.md#how-the-lists-are-computed).
  - A deleted directory's grants, and those on everything it held, count toward that cap until the
    sweep clears them.
  - An item whose clearing always looks like an outage ends every pass, and the rows behind it wait.
    That is one that always runs out of time, or that SpiceDB always answers with `Internal` or
    `Unknown`, which the provider reports as SpiceDB being unreachable. None is known: a clearing is
    two deletes by id.
- Rejected: an event for the delete, applied by the relay. The relay applies events in order, so one
  item that SpiceDB refuses to clear would hold up every later change.
- Rejected: clearing before the commit. A delete that then failed would leave an item that no one
  may open.

### Deleting a group

A group's delete removes its row at once, so its name is free while SpiceDB may still name the
group. The same statement adds the group to a table of deleted groups ([package
groups](../internal/groups/doc.go)). The request then clears the group, as a file's does. Once the
delete is 5 seconds old, the sweeper finds the group in that table, clears it again, and removes its
row there.

- **The clearing covers both sides of the group**: its members, and, as a subject, its grants and
  its place in other groups. It needs no list of them, so imported ones go too. **Observed:** after
  the delete SpiceDB names the group nowhere, with imported relationships on each side of it
  (`TestTheServiceDeletesAGroupWithEverythingThatNamesIt`).
- **A deleted group holds nothing, whatever the log says.** The log still has the entry that gave
  the group a role, so an earlier grant's event would write it again. So the state function looks
  the group up, and when there is no such group it requires that each role the entry names be gone.
  Its memberships need no such rule: a group with no row has no nesting, and as an item it requires
  nothing. **Observed:** replaying a grant on a directory and on a file, a membership, and a nesting
  each way leaves SpiceDB naming the group nowhere, before the sweeper forgets it and after. Without
  seeing that the group is gone, the replay restores both roles and a member
  (`TestNoEarlierEventRestoresADeletedGroup`).
- **A group that was never recorded is left alone**, because the log has no entry that gives it a
  role. The service records one only while it holds the group's row, so such an entry means that the
  group existed. **Observed:** an imported group's grant stays through the same replays. A revoke of
  one is an entry, and removes its roles as before.
- **The delete waits for an apply that is already writing.** An apply of the group's own members
  takes the group's lock, which the clearing takes too. A grant to the group, and a nesting of it in
  another, take the other item's lock. So for them the state function holds the group's row, and the
  apply's transaction keeps it until its write returns. The delete's commit waits for it, and a
  later apply finds no row. **Observed:** with an apply held in its SpiceDB write, the delete waits,
  and then SpiceDB names the group nowhere, for a grant to it, a user's membership, and a nesting
  each way. Without the hold, or without the lock, it doesn't wait, and what the apply writes stays
  (`TestAGroupsDeleteWaitsForAnApplyAlreadyWriting`).
- **It can't deadlock with another change to a group.** It takes the lock of [the nested
  groups](#nested-groups), then the group's row, and only then the rows of its nestings. A change to
  a nesting takes the lock first too, and a grant, a rename, and an apply each hold one group's row
  at most. **Observed:** with the delete held before its commit, an add, a removal, a second delete,
  a grant, a revoke, and a rename each wait for it and are answered. When the delete takes the row
  before the lock, PostgreSQL ends one of the two as a deadlock, for each change that takes the lock
  (`TestAChangeThatMeetsAGroupsDeleteNeverDeadlocks`). [Two renames](#the-version-guard) can still
  deadlock with each other.
- **The sweeper waits 5 seconds**, because a write to SpiceDB that timed out can land until then, as
  [the relay](#derived-relationships) waits for it. **Observed:** a grant that timed out lands after
  its group's delete, and after the relay has applied its event. The sweeper takes the group no
  sooner than 5 seconds after the delete, and removes the grant; without the sweeper it stays
  (`TestAGrantThatLandsAfterItsGroupsDeleteIsRemovedOnceTheDeleteIsOldEnough`).
- **The groups have a sweeper of their own**, beside the items', because one sweeper runs its passes
  one after another, and a slow clearing of a group would hold up the items'. It runs at start,
  every 30 seconds, and 5 seconds after a delete's request wakes it, one instance at a time. Like
  the items', it goes on past a refusal, and ends its pass when SpiceDB doesn't answer.
  **Observed:** it finishes a delete that SpiceDB missed
  (`TestAGroupsDeleteSpiceDBMissedIsFinishedByTheSweeper`), finishes every group but a refused one
  (`TestAGroupSweepOnAPoolOfTwoGoesPastARefusalAndALaterOneFinishes`), and tries one of three with
  SpiceDB cut off (`TestAGroupSweepEndsWhenSpiceDBStopsAnsweringAndALaterOneFinishes`). With both
  sweepers' clearings unanswered, the service still stops in time
  (`TestAShutdownDuringASweepStopsInTimeAndTheNextStartResumes`).
- **What remains.**
  - A write that timed out and lands after the sweeper has forgotten the group stays in SpiceDB. If
    it is a grant, it gives its role to the group's members, and a cleared group has none, unless a
    membership landed as late.
  - A delete that SpiceDB missed leaves its members' access until the sweeper finishes it, and a
    group that SpiceDB always refuses to clear keeps it. The log names that group at every pass.
  - A group whose clearing always looks like an outage ends every pass of the groups' sweeper, as
    such [an item](#deleting-an-item) ends the items'.
- Rejected: an event for the delete, for [the reason an item's has none](#deleting-an-item).
- Rejected: refusing to delete a group that has members. The members would have to be removed one by
  one, and another could be added meanwhile.

### Grants and the access log

SpiceDB holds the grants. PostgreSQL holds a log of the changes the service made to them, one entry
for each ([package sharing](../internal/sharing/doc.go)). An entry commits in the transaction that
records its event, and the log is only ever added to. A delete adds none, because an entry names a
holder and a role.

- **An apply covers one holder on one item.** A grant's `Change` names its holder in `Subject`, and
  the library passes that to the state function. The state is then the holder's three roles on the
  item: the newest entry's written, and the others removed. Without a `Subject` the state is the
  item's links. So a grant writes no other holder's, and a move or a restrict writes no grant.
  **Observed:** `TestAChangeWritesNoGrantButItsOwnHolders`.
- The lock is still the item's, for a grant as for a move, so there is one lock to take and no order
  to keep. The cost is that applies of two holders' grants on one item wait for each other.
- **The newest entry is the one with the highest sequence number**, not the latest time or commit.
  Two racing changes can commit in the opposite order to their numbers. The log then still gives one
  answer, and every apply after both commits writes it.
- **A grant with no entry is left alone**, so an imported one stays until the service changes it.
  **Observed:** `TestAnImportedGrantStaysUntilItIsChanged`.
- **A membership is logged and applied the same way**, with the group as the item, the member as the
  holder, and `member` as the only role. So one log, one state function, and one kind of lock serve
  both, and no table lists a group's current users. [A group in a group](#nested-groups) is logged
  too, and has a record of its own. A member with no entry is left alone. **Observed:**
  `TestAnImportedMemberStaysUntilItIsChanged`. The lock is the group's, so a change to a group's
  members waits for another there, and not for a grant to the group, whose lock is the item's.
- **A group being granted to, being added to another, or having a member added or removed, exists at
  the commit.** The change takes a shared lock on the group's row, and a delete or a rename of the
  group waits for it. The service makes each group's id, so no id is used twice. **Observed:** a
  delete waits for a grant to the group and for an add of a user to it to commit, and without the
  lock it doesn't. For an add of a group to another, or its removal, it waits either way, because
  both take the lock of [the nested groups](#nested-groups)
  (`TestAGroupsDeleteWaitsForAChangeThatNamesItToCommit`). A grant and an add of the group to
  another that waited for its delete are refused
  (`TestAChangeThatNamesAGroupWaitsForItsDeleteAndIsRefused`). [Deleting a group](#deleting-a-group)
  records what becomes of its grants.
- **A program that writes groups to SpiceDB records their names first**, with
  [`groups.Service.Ensure`](../internal/groups/service.go), when the service must know them. It
  returns the id to write under. The scenario does this. The generated dataset doesn't, because only
  the lists run over it, and they need no record of its groups.
- **Every holder the service records can be applied.** A write that SpiceDB always refuses would
  hold up every later event, so a holder's id is checked before anything is recorded, against the
  rule SpiceDB's API has for an object id, without its wildcard. **Observed:** ids of every allowed
  character, and of 1,024, are granted and revoked (`TestEveryHolderIDTheServiceTakesIsApplied`).
- **No decision and no list reads the log, or the nested groups.** **Observed:** with both tables
  gone, opens, lists, access lists, and lists of groups and members answer as before
  (`TestNoDecisionAndNoListReadsTheAccessLogOrTheNestedGroups`). An apply reads the log, and so does
  the rule below, which can refuse a change and never allows anyone anything.
- **The root keeps an owner who is a user.** The owners are in SpiceDB, imported ones included, and
  a removal can be in the log alone. So a change to the root's grants takes a lock that lasts until
  its commit. One that would take a user's `owner` role then reads the root's owners, fully
  consistent, and leaves out each whose newest entry is a revoke or a lower role. It refuses the
  change if no other user is left. **Observed:** of two owners who remove each other at once, the
  second waits and is refused; without the lock both commit, and the root has no owner
  (`TestTwoRacingRemovalsNeverTakeTheRootsLastOwner`). A removal that SpiceDB missed counts as made
  (`TestAnOwnersRemovalCountsOnceItIsRecorded`).
- The transaction and its lock stay open for that read, which has at most 2 seconds. It stops at the
  first other owner, so it is long only when many of the root's owners are groups.
- **What remains.** A program that writes SpiceDB itself, such as an import, doesn't take the lock,
  so it can remove the owner that a change through the service counted on.
- Rejected: no log. Nothing would then correct a timed-out grant that lands after its revoke.
- Rejected: a table of the current grants, which would be a copy of SpiceDB's relationships.
- Rejected: SpiceDB's Watch API, which reports changes and corrects nothing.

### Nested groups

PostgreSQL records which group is directly inside which, in a table that [package
groups](../internal/groups/doc.go) keeps. It isn't a copy of SpiceDB's relationships: PostgreSQL
owns it, and the `member` relationships between groups derive from it, as `parent` does from the
tree.

- A group's add or removal changes that record in the transaction that adds its log entry and its
  event. The state function then requires `member` between the two when the record holds the link,
  and otherwise requires that it be gone. It doesn't go by the log, which has no entry for a link an
  import recorded.
- **Both limits are checked in that transaction, from the record alone.** A recursive query walks up
  from the outer group and down from the inner one. It keeps each group once for each distance it is
  reached at, and stops at 10, so groups that share groups don't multiply its work. **Observed:** it
  answers for 9 levels of 12 groups, each in every group of the level above
  (`TestAGroupReachedByManyPathsIsCountedOnce`).
- **Changes to nested groups take one lock**, held to the commit, so they run one at a time.
  **Observed:** of two adds that together pass the cap, or make a cycle, the second waits and is
  refused; without the lock both commit (`TestRacingChangesToNestedGroupsRunOneAtATime`).
- **A removal takes the lock too**, though it can't break a limit. It can't see an add of the same
  link that hasn't committed, so without the lock it would remove nothing. The link would stay, with
  a removal as its newest entry.
- The lock comes first, then the outer group's row, then the inner one's. No change takes it while
  it holds a group's row, so no two wait for each other in a circle.
- [Deleting a group](#deleting-a-group) takes the lock too. It deletes the group's row, and its
  links' rows with it, so a group can be deleted with groups in it. An event for a deleted link then
  requires that the link be gone.
- **An import records the groups it nests.** Before it writes the memberships to SpiceDB, it calls
  [`groups.Service.Ensure`](../internal/groups/service.go) for each group and `EnsureNested` for
  each link, which refuses what the service refuses. The scenario does this
  (`TestEnsureRecordsAGroupAndANestingOnce`). A link that only SpiceDB holds gives access and can be
  removed through the service (`TestAnImportedNestingStaysUntilItIsRemoved`), but no limit counts
  it, so an add beside it can leave a cycle or a chain too deep in SpiceDB for good.
- Rejected: counting from SpiceDB. Its lookup of a group's subjects has no limit, and no lock would
  cover the count and the write.

## The version guard

A request's check and its commit are two steps, and what it checked can change between them. So each
change compares versions in its own transaction, under a lock on the row that lasts until the
commit, and a difference refuses the change.

When a request restricts or unrestricts a directory, creates in it, or moves an item into it, the
service reads the directory's version before the check, and the change compares it again
([`tree.Service.Hold`](../internal/tree/service.go)). It does the same for the directory or the file
that a request grants or revokes on. When a request renames or moves an item, its caller gives the
item's version in `If-Match`, so the guard also catches a change made since the caller last opened
the item. blobfs compares that version as it updates the item's row. A delete takes its version the
same way.

- **What it covers.** At the commit, no guarded item or directory has been moved, renamed, or marked
  for deletion since its check. **Observed:** the service refuses a restrict and an unrestrict of a
  directory that any of the three changed after the check, and without the guard it records them
  (`TestTheServiceRefusesAChangeToADirectoryThatChangedSinceItsCheck`). It refuses a create the same
  way; without the guard it creates in a renamed or a moved directory, and blobfs alone refuses one
  marked for deletion (`TestTheServiceRefusesACreateInADirectoryThatChangedSinceItsCheck`). It
  refuses a rename and a move when the item changed after the check, and a move when the new
  directory did; without the guard it makes them after a rename or a move
  (`TestTheServiceRefusesARenameOrMoveOfWhatChangedSinceItsCheck`). It refuses a grant on a
  directory or a file that any of the three changed. Without the guard it records the grant, and
  applies it unless the item is being deleted
  (`TestTheServiceRefusesAGrantOnAnItemThatChangedSinceItsCheck`). It refuses a delete when the item
  changed after the check (`TestADeleteRefusesAnItemThatChangedSinceItsCheck`). It refuses a change
  to an item when a directory above it was deleted after the check
  (`TestAChangeBeneathADirectoryDeletedSinceItsCheckIsRefused`). An edit that starts after the
  comparison waits for the commit, and without the lock it doesn't
  (`TestAnEditWaitsForAChangeToCommit`, and for a grant on a file
  `TestAnEditOfAFileWaitsForAGrantOnItToCommit`).
- The item's lock is shared, so these don't wait on each other for it: grants on the item, and, for
  a directory, changes to its restriction, creates of files in it, moves of files into it, and
  renames of files in it.
  Changes to the root's grants do wait, for [the root's owners](#grants-and-the-access-log).
- **The level limit needs a second lock.** A directory's level changes when any directory above it
  moves, which the version guard doesn't see. So a directory's create and its move first take
  blobfs's tree lock, and hold it until the commit. Each takes the tree lock, then the parent's row,
  then changes its own, so no two wait for each other in a circle. A directory's rename takes the
  tree lock too, because blobfs renames by moving, though it changes no level. Under the lock, a
  move also reads the links the directory leaves, and measures how deep its subtree now goes. A file
  has no level, so its create and its move take no tree lock. **Observed:** while a move waits to
  commit, a directory's create waits for it and a file's doesn't
  (`TestADirectoryCreateWaitsForAMoveAndAFileCreateDoesNot`). When a create races a move, or two
  moves race, and either alone would fit the limit, the second to take the lock is refused; without
  the lock both commit, and a directory is below the limit
  (`TestRacingChangesNeverPassTheLevelLimitTogether`).
- **Two renames that swap names can deadlock.** When two files in one directory, or two groups, each
  take the other's name at once, each rename waits for the other. PostgreSQL ends one, which answers
  500 and changes nothing. A stress run saw this once, for two files. For two groups it is read from
  the statements. No test forces either.
- **What remains.** A request past its check can finish under access that its caller has just lost,
  because these can still change in between:
  - A grant or a group membership is revoked. The next check sees it at once. So an owner whose own
    access is being revoked can still finish a grant it had begun, to itself included.
  - A directory above is moved or restricted. The next check sees it once it is applied.
  - The directory or the item itself is restricted or unrestricted, which doesn't change its
    version. So an item can move into a directory restricted after the check, by a caller who can no
    longer create there.

## The list filter

- `go-access` collects a caller's whole id set: [`Authority.Gather`](../go-access/gather.go) follows
  a Resource Search along its cursor, at one fixed limit, and returns each id once. It refuses a set
  past a cap. [Package lists](../internal/lists/doc.go) calls it for every lookup.
- `go-access/postgres` publishes no filter. `Authority.Gather` is the half every list shares, and
  each list's statement names its own id sets.
- Rejected: one sqlate pattern that binds an id set as one array parameter. It can't serve the
  lists:
  - **Documented:** a pattern's parameters compile as the including statement's own, and a pattern
    never includes another ([sqlate's concepts][sqlate]). An include can't rename a parameter, and
    registering the pattern under another namespace changes only the include's name. So a statement
    that includes one pattern twice binds the same set twice.
  - Every list's statement binds two or more sets: [a directory page][page] binds `opened` and
    `name_only`, [shared with me][shared] binds `directories` and `files`, and [search][search]
    binds `directories`, `files`, and `owned`.
  - Search's `directories` and `owned` are bound inside [the hierarchy walk][walk], which is itself
    a pattern, so it can't include a published one.
- Rejected: one pattern that binds several named sets. It would be merged into search's recursive
  query to save one line.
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

- Each program's composition root opens one pool through go-database and closes it. The integration
  suite opens one for the tests that share a database, and one for each test with a database of its
  own. [Package tree](../internal/tree/service.go) takes the pool and never closes it.
- The pools take go-database's defaults, 25 open and 5 idle connections, except the measure
  program's, which allows 32 open and 32 idle. **Observed:** with database/sql's default of 2 idle,
  loading the tree of [the lists at 100,000 items](lists.md#the-run) opened a connection for each
  write and ran out of local ports at about 80,000 files (commit `a8d76cf`).
- `go-access/postgres` takes a sqlate session over the caller's pool and opens none
  ([package postgres](../go-access/postgres/doc.go)). An apply holds one connection from before it
  waits for the item's lock until its SpiceDB write returns.
- The relay holds a second connection, for the event's row, while the apply runs. So
  [`relay.New`](../internal/relay/relay.go) refuses a pool limited to one open connection, with an
  error that names the minimum, two. **Observed:** two are enough
  (`TestTheRelayRunsOnAPoolOfTwoConnections`).
- The sweeper holds one connection for its turn, and one for the directory it removes, while the
  clearing takes a third. So [`sweeper.New`](../internal/sweeper/sweeper.go) refuses a pool limited
  to fewer than three. **Observed:** three are enough
  (`TestASweepFinishesWhatDeletesLeftOnAPoolOfThree`). The groups' sweeper holds its turn and the
  clearing's, so `sweeper.NewGroups` refuses fewer than two, and two are enough
  (`TestAGroupSweepOnAPoolOfTwoGoesPastARefusalAndALaterOneFinishes`). The service runs the relay
  and both sweepers over one pool.
- Rejected: a constant in the package that uses the pool, which no composition root could size.

## The conformance suite

- `accesstest.Suite` is a struct whose `Run` method runs every case against a provider, through
  `Authority`, `Inspector`, and `Relationships`, as a consumer does. It is in the base module and
  imports only the standard library beyond it.
- A provider's test fills the struct's three fields with what the suite can't know. `New` builds a
  provider whose engine holds the suite's model. `NewWrongKey` builds one with a key the engine
  refuses. `Bulk` is a count of evaluations past what the provider sends in one request.
- The provider's test also writes the suite's model, which has users, groups, and documents with one
  permission, in its engine's own schema language
  ([package accesstest](../go-access/accesstest/doc.go)).
- Rejected: `Run(t, ctor)`, the shape of go-storage's `storagetest.Run`. The suite takes two
  constructors of one type, which positional arguments could swap.
- The SpiceDB provider runs the suite in the integration tier, on a stack of its own
  ([the integration suites](../README.md#run-the-integration-suites)), because writing one schema
  replaces another.
- **Observed:** every case can fail. Each fails against providers that give one constant answer
  (`TestRun_FailsEveryCaseOfABrokenProvider`), and against the SpiceDB provider wrapped to break
  what that case checks (`TestConformance_FailsADefect`).
- The table gives the [API rule](../context/access-model.md#the-api-rules) each case proves:

| Case | API rule |
|---|---|
| Writes use `TOUCH`, and a precondition decides a write | 2 |
| Every write returns a token, and a read at that token reflects it | 4 |
| A bulk check answers in order, split past the provider's cap | 6 |
| A lookup keeps one limit along its cursor | 6 |
| A read of relationships pages through a resource's own, each once | none |
| A read of relationships keeps to its limit, which can change along its token | 6 |
| A read of relationships reflects the last write | none |
| A clearing removes every relationship that names an object, and no other | 4 |
| An unknown permission is an error | 3 |
| A mistyped id is refused, not an error | none |
| A wrong key is an error, not a refusal | none |
| A write the engine doesn't answer is told from one it refuses | none |

- Five cases prove behavior that no rule covers. Of the mistyped id and the wrong key, **Observed:**
  SpiceDB refuses a mistyped id and fails a wrong preshared key with `PermissionDenied` ([Errors and
  refused checks](spicedb-setup.md#errors-and-refused-checks)).
- The suite proves rule 3 only in part: neither it nor the tier refuses an action that names a
  relation.
- The suite proves no other rule. The service enforces rule 1, for a directory's create and move and
  for [a nested group](#nested-groups); the tier holds rule 5 by [keeping its one relationship
  read](#reading-relationships) out of `Authority`; and the service's UUIDs and the check's schema
  validation hold rule 7.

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
- Each provider is a nested module beneath it. Only `go-access/spicedb`'s `go.mod` and the root
  module's require SpiceDB's client.
- `go-access/postgres` is a nested module too, on `go-access`, go-core, and sqlate. Its `go.mod`
  also requires go-database and sqlate's PostgreSQL module, which only its tests import.
- Each module requires its unpublished siblings at `v0.0.0` through a relative `replace`, because
  the check runs with `GOWORK=off`. Go applies only the main module's `replace` directives, so the
  root module names each sibling it requires itself. STANDARDS.md forbids `replace` only for
  dependencies outside this repository.
- Rejected: nested tags. A tag must be pushed before a provider can build against it, and a released
  tag can't be cut again.
- The check refuses SpiceDB's client, its API types, and gRPC everywhere but the provider module and
  the root [integration package](../integration/doc.go), which keeps a direct client to check
  answers independently ([.golangci.yml](../.golangci.yml)).
- The check refuses the provider itself everywhere but its own module, the tests, and the three
  composition roots: [internal/app](../internal/app/doc.go),
  [internal/measure](../internal/measure/doc.go), and
  [internal/service](../internal/service/doc.go).
- **Observed:** no package the service is composed of reaches the provider, SpiceDB's client, or
  gRPC, directly or through another package, and its composition root reaches all three
  (`TestOnlyTheCompositionRootReachesSpiceDB`).
- The check refuses go-messaging in every `go-access` module, because the composition root wires the
  outbox and the relay. The library's handler takes go-core's event, which go-messaging's relay
  delivers.

[authzen]: https://openid.net/specs/authorization-api-1_0.html
[best]: https://authzed.com/docs/spicedb/best-practices
[consistency]: https://authzed.com/docs/spicedb/concepts/consistency
[middleware]: https://github.com/authzed/spicedb/blob/v1.58.0/pkg/middleware/consistency/consistency.go
[filter]: https://github.com/authzed/spicedb/blob/v1.58.0/internal/services/v1/relationships.go#L783
[errors]: https://github.com/authzed/spicedb/blob/v1.58.0/internal/services/shared/errors.go
[delete]: https://github.com/authzed/spicedb/blob/v1.58.0/internal/services/v1/relationships.go#L546
[gc]: https://github.com/authzed/spicedb/blob/v1.58.0/pkg/cmd/datastore/datastore.go#L120
[fdw]: https://authzed.com/docs/spicedb/ops/postgres-fdw
[sqlate]: https://github.com/standards-lab/sqlate/blob/v0.9.0/docs/concepts.md#patterns-and-includes
[page]: ../internal/lists/statements/directory_page.sql
[shared]: ../internal/lists/statements/shared_with_me.sql
[search]: ../internal/lists/statements/search.sql
[walk]: ../internal/lists/patterns/reached_directories.sql
