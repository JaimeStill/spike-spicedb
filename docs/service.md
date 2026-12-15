# The service

The service serves the tree of directories and files over HTTP, and runs the relay that applies each
recorded change to SpiceDB again. [The README](../README.md#run-the-service)
says how to run it, and how a request names its caller.

## Routes

| Route | Answers |
|---|---|
| `GET /api/directories/{id}` | a directory's id, parent, name, version, and whether it is restricted |
| `GET /api/files/{id}` | a file's id, parent, name, version, type, and size |
| `GET /api/directories/{id}/entries` | one page of what the caller may see in the directory |
| `GET /api/shared` | one page of the items the caller holds a grant on |
| `GET /api/search?q=` | one page of the items the caller may see whose names contain `q` |
| `POST /api/directories/{id}/directories` | 201: the record of the directory created in the directory |
| `POST /api/directories/{id}/files` | 201: the record of the file created in the directory |
| `POST /api/directories/{id}/restrict` | 204: the directory now uses its own grants alone |
| `POST /api/directories/{id}/unrestrict` | 204: the directory inherits access again |
| `GET /healthz`, `GET /readyz` | whether the process is up, and whether it is ready; neither needs a caller |

The root directory's id is `00000000-0000-0000-0000-000000000000`. Opening or creating an item also
returns its version as the `ETag`. Restricting a directory doesn't change its version.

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
  directory can't hold two directories of one name, nor two files. A taken name is 409 even when the
  caller can't see the item that holds it, such as a restricted directory, so the refusal reveals
  that the name is in use.
- A directory can't be created below the level limit, 32 [levels](ontology.md#depth) below the root
  by default. `SPIKE_LEVEL_LIMIT` sets it, from 1 to 32. Directories already deeper stay. Files add
  no level.

### Restricting

Restricting and unrestricting take no body. Each checks its own permission, `restrict` or
`unrestrict`, which an owner of the directory or of any directory above it has. Making either change
again succeeds and applies it again. The root inherits from nothing, so it can't be restricted or
unrestricted.

### When a change doesn't finish

If the directory being changed, or created in, is moved, renamed, or marked for deletion between the
check and the commit, the answer is 409 and nothing is recorded.
[What that leaves open](libraries.md#the-version-guard) is in the libraries as designed.

A change commits to PostgreSQL first, then is applied to SpiceDB. If either fails, the answer is a
503, whose `type` says whether the change was recorded:

### Recorded, not yet applied

When PostgreSQL has the change and SpiceDB may not, the 503's `type` is
`https://github.com/JaimeStill/spike-spicedb/blob/main/docs/service.md#recorded-not-yet-applied`,
and its `id` is the changed or created item's. The relay applies the change once it is 5 seconds old
and SpiceDB answers. Until then access may be as it was: after a restrict, readers above can still
open the directory, and after a create, no one can open the new item. Don't repeat the create: its
name is taken.

### Nothing recorded

Any other 503, with the `type` `about:blank`, means that nothing was recorded, so the change must be
made again.

## Lists

A list takes `size`, from 1 to 1,000 and 50 by default, and `cursor`, the `next` of the page before.
Each page gives the exact `total` of the whole list. An entry with `name_only` true is a restricted
directory that the caller manages but can't open.

What a list holds can lag a change to a grant by a few seconds. Opening an item never does, and
neither does the check on a directory before its page
([Freshness](libraries.md#freshness)).

## Errors

Errors are [problem documents](https://www.rfc-editor.org/rfc/rfc9457):

| Status | When |
|---|---|
| 400 | the id, the body, a name, a type, the size, the cursor, or another parameter is malformed, or the root is restricted or unrestricted |
| 401 | the header is missing, repeated, or malformed |
| 403 | the operation is refused to a caller who may open or manage the item, which for a create is the directory it creates in |
| 404 | the item is missing, pending, or being deleted, or the caller may neither open nor manage it |
| 409 | the caller holds more than 10,000 grants, so a list would be partial; the directory changed while a change to it, or a create in it, was being checked; the name is taken; or the directory would be below the level limit |
| 413 | the body is over 16 KiB |
| 500 | the service failed; if the body says that the change may be recorded, its commit failed partway, and making it again is safe: a create that was recorded is then refused, because its name is taken |
| 503 | a store didn't answer, or the request ran out of time; [a change's 503](#changes) says whether it was recorded |

## Limits and shutdown

A request has 10 seconds. A change that is already writing to SpiceDB when they end, or when the
client disconnects, still has the rest of that write's 2 seconds.

On an interrupt, the service stops taking requests and answers those in hand. Then the relay
finishes the event in hand, and the stores close. Events the relay hasn't reached stay in the outbox
for the next start. All of it has 20 seconds, which `SPIKE_SHUTDOWN_TIMEOUT` changes. The service
won't start with less than 19 seconds: 12 for the last request, and 7 for an event, which the relay
applies only once it is 5 seconds old. An event that also waits for a connection or for its
directory's lock can take longer, up to 8 seconds before the relay gives up and leaves it for its
next pass.

The relay logs each event it fails to apply. `/readyz` reports the relay as not ready while it can't
read the outbox.
