# The service

The service serves the tree of directories and files, who has access to it, and the groups, over
HTTP. It also runs the relay that applies each recorded change to SpiceDB again, and the sweeper
that finishes a delete its request didn't, of [an item](#deleting) or of [a
group](#deleting-a-group). [The README](../README.md#run-the-service) says how to run it, and how a
request names its caller.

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
| `DELETE /api/directories/{id}`, `DELETE /api/files/{id}` | 204: the item is gone, with everything in it ([Deleting](#deleting)) |
| `POST /api/directories/{id}/restrict` | 204: the directory now uses its own grants alone |
| `POST /api/directories/{id}/unrestrict` | 204: the directory inherits access again |
| `POST /api/directories/{id}/grant`, `POST /api/files/{id}/grant` | 204: the user or the group has the role on the item ([Granting and revoking](#granting-and-revoking)) |
| `POST /api/directories/{id}/revoke`, `POST /api/files/{id}/revoke` | 204: the user or the group has no grant on the item |
| `GET /api/groups` | one page of every group's id and name ([Groups](#groups)) |
| `GET /api/groups/{id}/members` | one page of the group's direct members ([A group's members](#a-groups-members)) |
| `POST /api/groups` | 201: the id and the name of the group created |
| `POST /api/groups/{id}/rename` | 204: the group has the new name |
| `POST /api/groups/{id}/add`, `POST /api/groups/{id}/remove` | 204: the user or the group is, or isn't, a direct member of the group |
| `DELETE /api/groups/{id}` | 204: the group is gone, with every membership and grant it had ([Deleting a group](#deleting-a-group)) |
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
- The root can't be renamed, moved, or [deleted](#deleting).

### Deleting

A delete takes no body, and takes the item's version in `If-Match`, with the same answers as [a
rename](#renaming-and-moving) when there is none or it is another one. It checks `delete` on the
item, which an owner of it or of any directory above it has. So an owner above a restricted
directory may delete it, or an item in it, without being able to open either.

```sh
curl -X DELETE -H 'X-Development-Caller: olivia' -H 'If-Match: "2"' \
  http://127.0.0.1:8086/api/files/<id of the file>
```

- Deleting a directory deletes every directory and file beneath it, restricted ones that the caller
  can't open included. The answer doesn't say what they were. The root can't be deleted.
- A deleted item is gone for good. From then on every route answers as for an item that doesn't
  exist, and no list holds or counts it. That holds for all that a deleted directory held, too. A
  second delete is 404, and of two at once only one succeeds.
- What is created in a directory, or moved into it, as it is being deleted is deleted with it or
  refused.
- Until what SpiceDB holds about a deleted item is cleaned up, its name stays taken, so a create
  there is 409.
- A file's request does that cleanup itself: it clears every relationship that names the file from
  SpiceDB, and removes its row. If that fails, as when SpiceDB doesn't answer, the answer is still
  204, because the file is already gone to every caller. The log has a warning that names the file,
  and the sweeper finishes it.
- A directory's request leaves the cleanup to the sweeper, and wakes it. The sweeper works from the
  bottom up, so the directory's own name is the last to be free.
- The sweeper also runs when the service starts and every 30 seconds. It takes up a file that was
  deleted by itself once a minute has passed.
- A delete adds no entry to the access log, and leaves the earlier entries as they are.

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
- `kind` is `user` or `group`. A grant to a group gives its role to every member, through nested
  groups too.
- A grant to a group names it by its id, as [the list of groups](#groups) gives it. One to a group
  the service has no record of is 404, and records nothing. A revoke doesn't look for the group, so
  it can take back an imported group's grant.
- A user's `id` is 1 to 1,024 of the letters `a` to `z` in either case, digits, and `/`, `_`, `|`,
  `-`, `=`, and `+`, which is what SpiceDB takes. `*`, SpiceDB's name for every user, is refused.
  The service has no list of users, so it doesn't check that a user exists.
- The root keeps at least one user who is its owner in a grant of their own. Revoking the last one,
  or giving it a lower role, is 409. An owner through a group doesn't count, nor does one whose
  grant is recorded and not yet applied. An owner whose removal is recorded counts as removed.
- Each change adds one entry to the access log in PostgreSQL: the item, the holder, the role or its
  revoke, the caller, and the time. Entries are never updated, and no route serves them. No access
  decision and no list reads the log.
- A grant the service never changed, such as an imported one, has no entry. It stays as it is until
  the service changes that holder's grant on that item.

### Groups

Creating, renaming, deleting, and changing the members of a group each check `administer_groups` on
the root, which an owner of the root has, in a grant of their own or through a group. Anyone else
gets 403, whether or not the group exists. [A delete](#deleting-a-group) takes no body, and the
others take a JSON object with no other members than these:

| Change | Body |
|---|---|
| create, rename | `{"name": "engineering"}` |
| add, remove | `{"member": {"kind": "user", "id": "nora"}}` |

- PostgreSQL records which groups exist, their names, and which group is inside which. SpiceDB holds
  which users are in each, and PostgreSQL keeps no copy of that.
- A name is 1 to 255 characters, with no control character and no white space at either end. No two
  groups have the same name, because the name is how people tell them apart. Names that differ only
  in case are different. A taken name is 409, which reveals nothing, because every caller may list
  the names.
- A new group has no members and no grants, and its creator isn't put in it. A rename changes no
  one's access, so it takes no version, and the last one wins.
- A member gets what the group is granted, and a removed one loses it at the next check. What the
  member is granted directly, or through another group, stays.
- A member is a `user` or a `group`, whose `id` follows [the rules of a
  holder's](#granting-and-revoking). The members of a group inside another get what the outer one is
  granted.
- A group can't be inside itself, directly or through others, and a chain of groups, each inside the
  next, holds at most 10. An add that would break either is 409, and records nothing. The chain
  counts every group above and below the new link.
- Adding a group that the service has no record of is 404. Removing one doesn't look for it, so an
  imported group can be taken out, whatever its id.
- Adding or removing the same member again succeeds, is recorded, and is applied again.
- Each add and removal makes one entry in the access log: the group, the member, whether it was
  added or removed, the caller, and the time. Creating or renaming a group makes none.
- A membership the service never changed, such as an imported one, has no entry. It stays as it is
  until the service changes it. The limits on nesting don't count [a nested group written straight
  to SpiceDB](libraries.md#nested-groups).
- Changing the members of a group that the service has no record of is 404, and nothing is recorded.
  That includes one whose members were written straight to SpiceDB.

After [the scenario](../README.md#run-the-scenario), `staff` reads `/projects`, and `olivia` owns
the root. List the groups, add `sam` to `staff` by its id, and search as `sam` before and after:

```sh
curl -H 'X-Development-Caller: olivia' http://127.0.0.1:8086/api/groups
curl -H 'X-Development-Caller: olivia' -H 'Content-Type: application/json' \
  -d '{"member": {"kind": "user", "id": "sam"}}' \
  http://127.0.0.1:8086/api/groups/<id of staff>/add
curl -H 'X-Development-Caller: sam' http://127.0.0.1:8086/api/search
```

A search can take a few seconds to show the change; opening an item shows it at once.

### Deleting a group

A delete takes no body and no `If-Match`, because a group has no version. The group can still have
members:

```sh
curl -X DELETE -H 'X-Development-Caller: olivia' http://127.0.0.1:8086/api/groups/<id of staff>
```

- The group is gone at once, for good: every route answers 404 for it, and a second delete is 404
  too. Its name is free.
- Its members lose what it was granted. Its grants on items, its members, and its place in other
  groups are all removed, imported ones included. The groups that were inside it stay, with their
  own members and grants. They lose only what reached them through it.
- A change that names the group, sent at the same time, either commits first, and the delete removes
  what it wrote, or comes after and is a 404. Revoking the group's grant, or taking the group out of
  another, still succeeds, with nothing left to remove.
- If SpiceDB doesn't take the removal, the answer is the 503 for [a change not yet
  applied](#recorded-not-yet-applied). The group is deleted, and its members may keep what it was
  granted until the sweeper finishes.
- The sweeper removes what SpiceDB holds about every deleted group again, once the delete is 5
  seconds old. So a grant to the group that reached SpiceDB late, up to 5 seconds after the delete,
  goes too.
- A delete adds no entry to the access log, and leaves the earlier entries as they are.

### When a change doesn't finish

Another request can move or rename an item, or mark it for deletion, between a change's check and
its commit. The change is then refused, and nothing is recorded:

- 409, if it is the item being granted on or revoked on, or the directory being restricted,
  unrestricted, created in, or moved into.
- 412, if it is the item being renamed, moved, or deleted, as for any other version but its own.
- 404, if it is the item being deleted, and the other request deleted it. For an item being renamed
  or moved it is 404 or 412, by which request came first to the item.

Deleting a directory marks all it holds, so the same goes for an item beneath it. A create in a
directory, or a move into it, that commits just before the directory is deleted can be a 404 too,
because the item is deleted before the change is applied.

[The version guard](libraries.md#the-version-guard) records what can still change in between.

A change commits to PostgreSQL first, then is applied to SpiceDB. A change that fails before the
commit, or after it, is usually a 503, whose `type` says whether the change was recorded. A rename
and a group's creation have nothing to apply, so their 503 always means that nothing was recorded.
So does the 503 of an item's delete, because one whose [cleanup](#deleting) fails after the commit
is a 204. When the commit itself fails, the answer is a 500 that says the change may be recorded,
because the service can't tell. Making that change again is safe. If a create was recorded, the
second is refused because its name is taken. If a rename or a move was recorded, the second, with
the same `If-Match`, is refused because the version has changed. If a delete was recorded, the
second is 404.

### Recorded, not yet applied

When PostgreSQL has the change and SpiceDB may not, the 503's `type` is
`https://github.com/JaimeStill/spike-spicedb/blob/main/docs/service.md#recorded-not-yet-applied`,
and its `id` is the changed or created item's, or that of the group that was deleted or whose member
changed. The relay applies the change once it is 5 seconds old and SpiceDB answers. A group's delete
is finished by the sweeper instead, also once it is 5 seconds old and SpiceDB answers. Until then
access may be as it was: after a restrict, readers above can still open the directory; after a
create, no one can open the new item; and after a move, the item is still open to the readers of the
directory it left, and not to those of its new one. After a grant or a revoke, the holder still has
the role it had before, or none. After an add, the member doesn't have what the group is granted
yet, and after a removal, it still does. After a group's delete, its members may still have what it
was granted. After a group's removal or its delete, adding groups before it is applied can make
[some checks and lists fail](ontology.md#a-removal-not-yet-applied) with a 503 until then. Don't
repeat a create, a move, or a group's delete: the name is taken, the item has a new version, or the
group is gone. Any other change can be repeated.

### Nothing recorded

Any other 503, with the `type` `about:blank`, means that nothing was recorded, so the change must be
made again.

## Lists

A list takes `size`, from 1 to 1,000 and 50 by default, and `cursor`, the `next` of the page before.
Each page gives the exact `total` of the whole list, but for [who has access](#who-has-access) and
[a group's members](#a-groups-members). An entry with `name_only` true is a restricted directory
that the caller manages but can't open.

What a list of items holds can lag a change to a grant or a group by a few seconds. Opening an item
never does, and neither does the check on a directory before its page
([Freshness](libraries.md#freshness)).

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

### All groups

`GET /api/groups` lists every group's `id` and `name`, ordered by name, byte by byte, so capitals
come before small letters. Any caller may list them. The names are public to callers; who is in a
group isn't. It comes from PostgreSQL alone, so it shows a create, a rename, or a delete at once.

### A group's members

`GET /api/groups/{id}/members` lists a group's direct members, for a caller who has
`administer_groups` on the root.

```json
{
  "items": [
    {"kind": "group", "id": "01a275db-9d2e-70a4-ac85-90dc5cc3327a"},
    {"kind": "user", "id": "nora"}
  ],
  "page": 1,
  "size": 50,
  "more": false
}
```

- It shows what SpiceDB holds, an imported member included. A group in it is one member, and its own
  members aren't listed.
- It shows an applied add or removal at once. One that is [recorded and not yet
  applied](#recorded-not-yet-applied) doesn't show.
- There is no `total`, as for [who has access](#who-has-access).
- Every page checks `administer_groups` again. Later pages show the members as they were for the
  first, so none is skipped or repeated, and a list begun again shows what changed since.

## Errors

Errors are [problem documents](https://www.rfc-editor.org/rfc/rfc9457):

| Status | When |
|---|---|
| 400 | the id, the body, a name, a type, a holder, a member, a role, `If-Match`, the size, the cursor, or another parameter is malformed; the root is renamed, moved, deleted, restricted, or unrestricted; or an item is moved to the directory it is in |
| 401 | the header is missing, repeated, or malformed |
| 403 | the operation is refused to a caller who may open or manage the item ([What a refusal reveals](#what-a-refusal-reveals)), or the caller may not administer [groups](#groups) |
| 404 | the item, or the directory it would move into, is missing, pending, or being deleted, or the caller may neither open nor manage it; or the group, or a group being added to it, is missing |
| 409, on a list | the caller holds more than 10,000 grants, so the list would be partial; or the directories above an item changed between two pages of who has access to it |
| 409, on a change to the tree | the name is taken, also by an item whose [delete](#deleting) isn't cleaned up; a directory would move into itself or beneath itself, or be below the level limit; or a directory changed while a change to it, or a create in it or a move into it, was being checked |
| 409, on a grant or a revoke | the item changed while the request was being checked; or the root's last owner who is a user would be revoked or given a lower role |
| 409, on a group | the name is taken; a group would be inside itself; or a chain of nested groups would hold more than 10 |
| 412 | the item to rename, move, or delete isn't at the version in `If-Match` |
| 413 | the body is over 16 KiB |
| 428 | a rename, a move, or a delete has no `If-Match` |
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

Groups hide only their members. Every caller may list their ids and names, so a grant to a missing
group says that the group is what is missing.

## Limits and shutdown

A request has 10 seconds. A change that is already writing to SpiceDB when they end, or when the
client disconnects, still has the rest of that write's 2 seconds. So does a delete of a file or a
group that is already clearing it.

On an interrupt, the service stops taking requests and answers those in hand. Then the relay
finishes the event in hand, and beside it the sweeper finishes the clearings in hand, of an item and
of a group, each of at most 2 seconds. Then the stores close. Events the relay hasn't reached stay
in the outbox for the next start, and deletes the sweeper hasn't finished stay in PostgreSQL. All of
it has 20 seconds, which `SPIKE_SHUTDOWN_TIMEOUT` changes. The service won't start with less than 19
seconds: 12 for the last request, and 7 for an event, which the relay applies only once it is 5
seconds old. The sweeper stops within those 7. An event that also waits for a connection or for its
item's lock can take longer, up to 8 seconds before the relay gives up and leaves it for its next
pass.

The relay logs each event it fails to apply. The sweeper logs each pass that fails to finish a
delete, and what failed. It leaves an item or a group that SpiceDB refuses and goes on, and when
SpiceDB doesn't answer it ends the pass until the next one. `/readyz` reports the relay as not ready
while it can't read the outbox.
