# The service

The service serves the tree of directories and files over HTTP. [The README](../README.md#run-the-service)
says how to run it, and how a request names its caller.

## Routes

| Route | Answers |
|---|---|
| `GET /api/directories/{id}` | a directory's id, parent, name, version, and whether it is restricted |
| `GET /api/files/{id}` | a file's id, parent, name, version, type, and size |
| `GET /api/directories/{id}/entries` | one page of what the caller may see in the directory |
| `GET /api/shared` | one page of the items the caller holds a grant on |
| `GET /api/search?q=` | one page of the items the caller may see whose names contain `q` |
| `GET /healthz`, `GET /readyz` | whether the process is up, and whether it is ready; neither needs a caller |

The root directory's id is `00000000-0000-0000-0000-000000000000`. Opening an item also returns its
version as the `ETag`. Restricting a directory doesn't change its version.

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
| 400 | the id, the size, the cursor, or another parameter is malformed |
| 401 | the header is missing, repeated, or malformed |
| 403 | the caller may not open the item, but manages it |
| 404 | the item is missing, pending, or being deleted, or the caller may neither open nor manage it |
| 409 | the caller holds more than 10,000 grants, so a list would be partial |
| 503 | a store didn't answer, or the request took more than 10 seconds |
