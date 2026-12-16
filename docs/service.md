# The service

The service serves the tree of directories and files over HTTP, and runs the relay that applies each
recorded change to SpiceDB again. [The README](../README.md#run-the-service) says how to run it, and
how a request names its caller.

## Routes

| Route | Answers |
|---|---|
| `GET /api/directories/{id}` | a directory's id, parent, name, version, and whether it is restricted |
| `GET /api/files/{id}` | a file's id, parent, name, version, type, and size |
| `GET /api/directories/{id}/entries` | one page of what the caller may see in the directory |
| `GET /api/directories/{id}/access`, `GET /api/files/{id}/access` | one page of the grants that give access to the item ([Who has access](#who-has-access)) |
| `GET /api/shared` | one page of the items the caller holds a grant on |
| `GET /api/search?q=` | one page of the items the caller may see whose names contain `q` |
| `POST /api/directories/{id}/directories` | 201: the record of the directory created in the directory |
| `POST /api/directories/{id}/files` | 201: the record of the file created in the directory |
| `POST /api/directories/{id}/rename`, `POST /api/files/{id}/rename` | 204: the item has the new name |
| `POST /api/directories/{id}/move`, `POST /api/files/{id}/move` | 204: the item is in the new directory |
| `POST /api/directories/{id}/restrict` | 204: the directory now uses its own grants alone |
| `POST /api/directories/{id}/unrestrict` | 204: the directory inherits access again |
| `POST /api/directories/{id}/grant`, `POST /api/files/{id}/grant` | 204: the user has the role on the item ([Granting and revoking](#granting-and-revoking)) |
| `POST /api/directories/{id}/revoke`, `POST /api/files/{id}/revoke` | 204: the user or the group has no grant on the item |
| `GET /healthz`, `GET /readyz` | whether the process is up, and whether it is ready; neither needs a caller |

The root directory's id is `00000000-0000-0000-0000-000000000000`. Opening, creating, renaming, or
moving an item also returns its version as the `ETag`. Restricting a directory doesn't change its
version, and neither does a grant or a revoke on an item.

## Changes

### Creating

A create takes a JSON object and no other members than these:

| Creating | Body |
|---|---|
| a directory | `{"name": "audits"}` |
| a file | `{"name": "plan.md", "type": "text/markdown"}` |

Each checks `create` on the directory it creates in, which an editor or an owner there has. The
answer's `Location` is the new item's route.

- The new item inherits access. The create grants no one anything on it, its creator included.
- A file is a record without contents, so its size is 0. Its `type` is required, and must be a media
  type.
- A name is 1 to 255 characters, with no `/` and no control character, and isn't `.` or `..`. A
  directory can't hold two directories of one name, nor two files of one name. A taken name is 409,
  even when [the caller can't see the item that holds it](#what-a-refusal-reveals).
- A directory can't be created below the level limit, 32 [levels](ontology.md#depth) below the root
  by default. `SPIKE_LEVEL_LIMIT` sets it, from 1 to 32. Directories already deeper stay. Files add
  no level.

### Renaming and moving

Both take the item's version in `If-Match`, as its `ETag` gave it, such as `If-Match: "3"`, and a
JSON object with no other members than these:

| Change | Body | Checks |
|---|---|---|
| rename | `{"name": "plan-2027.md"}` | `rename` on the item, which an editor or an owner there has |
| move | `{"parent_id": "01a275db-9cde-7661-b15d-b6ccfb021ce9"}` | `move` on the item, which an owner of it or of any directory above it has, and `create` on the new directory |

- The version guards against a change the caller hasn't seen. Without it, the answer is 428. If the
  item isn't at that version, the answer is 412: open the item again to see what changed. The checks
  come first, so a caller who may not see the item gets its 404 whatever the version.
- Neither answer has a body, only the new version as the `ETag`. An owner above a restricted
  directory may move it and what it holds, and not open them, so the answer gives no record.
- Only opening, creating, renaming, or moving an item returns its version. So an owner who can't
  open an item needs the version from someone who can, or [grants itself
  access](#granting-and-revoking) and opens it.
- A rename changes no one's access. The name follows [the rules of a create](#creating).
- A move keeps the item's name, so a name taken in the new directory is 409. What a directory holds
  moves with it. The item now inherits from its new directory, and keeps its own grants. A
  restricted directory stays restricted, so only who manages it changes.
- Moving an item to the directory it is in is 400. Moving a directory into itself or beneath itself
  is 409.
- A directory can't move where it, or any directory beneath it, would be below the level limit. That
  is 409, and a file never meets it.
- The root can't be renamed or moved.

### Restricting

Restricting and unrestricting take no body. Each checks its own permission, `restrict` or
`unrestrict`, which an owner of the directory or of any directory above it has. Making either change
again succeeds and applies it again. The root inherits from nothing, so it can't be restricted or
unrestricted.

### Granting and revoking

Both take a JSON object with no other members than these:

| Change | Body |
|---|---|
| grant | `{"holder": {"kind": "user", "id": "paula"}, "role": "viewer"}` |
| revoke | `{"holder": {"kind": "user", "id": "paula"}}` |

Each checks `share` on the item, which an owner of it or of any directory above it has. So an owner
above a restricted directory, who can't open it, can grant itself access and then open it.

- `role` is `viewer`, `editor`, or `owner`. A user or a group holds at most one role on an item once
  the service changes its grant there: a grant replaces the role it had, in one SpiceDB write.
- A revoke names the holder and no role, and removes whatever role it has on the item. It doesn't
  touch what the holder has through a directory above or through a group.
- Making either change again succeeds, is recorded, and is applied again. So does revoking a holder
  that has nothing there.
- A revoke takes a `kind` of `user` or `group`. A grant takes a `user` alone, and one to a group is
  400, because the service has no record of groups to show that one exists.
- A holder's `id` is 1 to 1,024 of the letters `a` to `z` in either case, digits, and `/`, `_`, `|`,
  `-`, `=`, and `+`, which is what SpiceDB takes. `*`, SpiceDB's name for every user, is refused.
  The service has no list of users either, so it doesn't check that a user exists.
- The root keeps at least one user who is its owner in a grant of their own. Revoking the last one,
  or giving it a lower role, is 409. An owner through a group doesn't count, nor does one whose
  grant is recorded and not yet applied. An owner whose removal is recorded counts as removed.
- Each change adds one entry to the access log in PostgreSQL: the item, the holder, the role or its
  revoke, the caller, and the time. Entries are never updated, and no route serves them. No access
  decision and no list reads the log.
- A grant the service never changed, such as an imported one, has no entry. It stays as it is until
  the service changes that holder's grant on that item.

### When a change doesn't finish

If an item being granted on or revoked on, or a directory being restricted, unrestricted, created
in, or moved into, is itself moved, renamed, or marked for deletion between the check and the
commit, the answer is 409. If that happens to an item being renamed or moved, the answer is 412, as
for any other version but its own. Nothing is recorded either way. [What that leaves
open](libraries.md#the-version-guard) is in the libraries as designed.

A change commits to PostgreSQL first, then is applied to SpiceDB. A change that fails before the
commit, or after it, is usually a 503, whose `type` says whether the change was recorded. A rename
has nothing to apply, so its 503 always means that nothing was recorded. When the commit itself
fails, the answer is a 500 that says the change may be recorded, because the service can't tell.
Making that change again is safe. If a create was recorded, the second is refused because its name
is taken. If a rename or a move was recorded, the second, with the same `If-Match`, is refused
because the version has changed.

### Recorded, not yet applied

When PostgreSQL has the change and SpiceDB may not, the 503's `type` is
`https://github.com/JaimeStill/spike-spicedb/blob/main/docs/service.md#recorded-not-yet-applied`,
and its `id` is the changed or created item's. The relay applies the change once it is 5 seconds old
and SpiceDB answers. Until then access may be as it was: after a restrict, readers above can still
open the directory; after a create, no one can open the new item; and after a move, the item is
still open to the readers of the directory it left, and not to those of its new one. After a grant
or a revoke, the holder still has the role it had before, or none. Don't repeat a create or a move:
the name is taken, or the item has a new version. Any other change can be repeated.

### Nothing recorded

Any other 503, with the `type` `about:blank`, means that nothing was recorded, so the change must be
made again.

## Lists

A list takes `size`, from 1 to 1,000 and 50 by default, and `cursor`, the `next` of the page before.
Each page but one of [who has access](#who-has-access) gives the exact `total` of the whole list. An
entry with `name_only` true is a restricted directory that the caller manages but can't open.

What a list of items holds can lag a change to a grant by a few seconds. Opening an item never does,
and neither does the check on a directory before its page ([Freshness](libraries.md#freshness)).

### Who has access

`GET /api/directories/{id}/access` and `GET /api/files/{id}/access` list the grants that give access
to an item. Each checks `share` on the item, which an owner of it or of any directory above it has.

```json
{
  "items": [
    {
      "holder": {"kind": "user", "id": "paula"},
      "role": "owner",
      "on": {"kind": "directory", "id": "01a275db-9cde-7661-b15d-b6ccfb021ce9"},
      "manage_only": false
    }
  ],
  "page": 1,
  "size": 50,
  "more": false
}
```

- `holder` is a `user` or a `group`. A group is listed as the group, never as its members, so the
  list doesn't name every person with access.
- `role` is `viewer`, `editor`, or `owner`, and `on` is the item or the directory above it that the
  grant was made on. `on` gives no name, because the caller may not be able to see that directory.
- The item's own grants come first, then those of each directory above it, nearest first.
- Above a restricted directory, only owners' grants reach the item. They have `manage_only` true:
  the holder can manage the item, and this grant doesn't let it open the item. A viewer's or an
  editor's grant there gives nothing on the item, so it isn't listed.
- There is no `total`. An exact one would need reading every grant for each page.
- PostgreSQL says which directories are above the item and which are restricted. So while a move, a
  restrict, or an unrestrict is [recorded and not yet applied](#recorded-not-yet-applied), the list
  already shows what it will give.
- **Open:** `share` is checked against SpiceDB, and the directories above come from PostgreSQL. So
  while a move is recorded and not yet applied, or when one lands between the two reads, a caller
  who manages only the place the item left can be shown the grants of its new place. Once the move
  is applied, that caller is refused.

The list shows an applied grant or revoke at once, and every page checks `share` again. These can
change between two pages:

- If the item, or a directory above it, has moved, been restricted, or been unrestricted in a way
  that changes what the list holds, the next page is a 409. Start again without a cursor.
- If a grant changes on the directory the list is partway through, later pages still show that
  directory's grants as they were when the list reached it. So no page skips or repeats a grant.
  Directories the list hasn't reached are read as they are by then. A list begun again shows the
  change.

## Errors

Errors are [problem documents](https://www.rfc-editor.org/rfc/rfc9457):

| Status | When |
|---|---|
| 400 | the id, the body, a name, a type, a holder, a role, `If-Match`, the size, the cursor, or another parameter is malformed; a grant is to a group; the root is renamed, moved, restricted, or unrestricted; or an item is moved to the directory it is in |
| 401 | the header is missing, repeated, or malformed |
| 403 | the operation is refused to a caller who may open or manage the item ([What a refusal reveals](#what-a-refusal-reveals)) |
| 404 | the item, or the directory it would move into, is missing, pending, or being deleted, or the caller may neither open nor manage it |
| 409 | the caller holds more than 10,000 grants, so a list would be partial; an item changed while a grant or a revoke on it was being checked; a directory changed while a change to it, or a create in it or a move into it, was being checked; the root's last owner who is a user would be revoked or given a lower role; the name is taken; a directory would move into itself or beneath itself; a directory would be below the level limit; or the directories above an item changed between two pages of who has access to it |
| 412 | the item to rename or move isn't at the version in `If-Match` |
| 413 | the body is over 16 KiB |
| 428 | a rename or a move has no `If-Match` |
| 500 | the service failed, or PostgreSQL closed the request's connection as it stopped; the body says so when [a change may be recorded](#when-a-change-doesnt-finish) |
| 503 | a store couldn't be reached or didn't answer, or the request ran out of time; [a change's 503](#changes) says whether it was recorded |

### What a refusal reveals

A refusal never reveals an item to a caller who can't already see it. A caller refused an operation
gets a 403 if it may open or manage the item, and otherwise a 404, the same answer as for an item
that doesn't exist. So an owner above a restricted directory gets a 403 on opening it, or anything
in it, because it manages them. Everyone else without access gets a 404. A create is an operation on
the directory it creates in. A move is one on the item and one on its new directory.

A taken name is the exception. `blobfs` keeps names unique in a directory, so a create, a rename, or
a move to a name that a hidden item holds is a 409, which reveals that the name is in use.

## Limits and shutdown

A request has 10 seconds. A change that is already writing to SpiceDB when they end, or when the
client disconnects, still has the rest of that write's 2 seconds.

On an interrupt, the service stops taking requests and answers those in hand. Then the relay
finishes the event in hand, and the stores close. Events the relay hasn't reached stay in the outbox
for the next start. All of it has 20 seconds, which `SPIKE_SHUTDOWN_TIMEOUT` changes. The service
won't start with less than 19 seconds: 12 for the last request, and 7 for an event, which the relay
applies only once it is 5 seconds old. An event that also waits for a connection or for its item's
lock can take longer, up to 8 seconds before the relay gives up and leaves it for its next pass.

The relay logs each event it fails to apply. `/readyz` reports the relay as not ready while it can't
read the outbox.
