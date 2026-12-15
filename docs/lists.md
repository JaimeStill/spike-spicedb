# The lists at 100,000 items

This page records how exact the lists are, and how long SpiceDB's lookups and each list take, on
one 100,000-item tree. Each entry is marked:

- **Documented**: SpiceDB's documentation or source says so, at the link.
- **Observed**: a named test of the [integration suite](../integration), which
  `mise run test:integration` runs, or the [measure program](../cmd/measure), which
  `mise run measure` runs. Both run against SpiceDB v1.58.0 on PostgreSQL 19.0.

## The verdict

The lists hold at 100,000 items, and nothing here stops the spike for OpenFGA to be reconsidered.
The spike stops if a list differs from SpiceDB's answer and no change within this design fixes it,
or if the `granted` lookup errors or comes back truncated at 10,000 grants. Latency is recorded and
never stops it.

- **Observed:** every list matches SpiceDB's own checks, at 2,000 items, page by page:
  `TestDirectoryPagesAreExact`, `TestSharedWithMeIsExact`, and `TestSearchIsExact` compare every
  entry and total with SpiceDB's bulk checks of `open`, `manage`, and `granted` on every item.
- **Observed:** at 100,000 items, the `granted` lookup of the reader with 10,000 grants returned
  all 10,000, without an error, followed in batches of 1,000 under one cursor per resource type.
- **Observed:** at 100,000 items, a spot check once per reader, untimed: the "shared with me" total
  equals the items `CheckBulkPermissions` answers `granted` on, and the total of a search for the
  empty term equals the items it answers `open` on plus the restricted directories it answers
  `manage` and not `open` on. Every reader passed:

| Reader | Shared with me | Granted checks | Search for "" | Open checks | Restricted, manage without open |
|---|--:|--:|--:|--:|--:|
| 1 grant | 1 | 1 | 1 | 1 | 0 |
| 100 grants, through 2 nested groups | 100 | 100 | 439 | 439 | 0 |
| 1,000 grants | 1,000 | 1,000 | 11,748 | 11,682 | 66 |
| 10,000 grants, through 2 nested groups | 10,000 | 10,000 | 45,746 | 45,732 | 14 |
| the root's viewer | 1 | 1 | 61,450 | 61,450 | 0 |

- **Observed:** the first run found a bug, fixed within the design. "Shared with me" and search
  failed for the reader with 10,000 grants with `InvalidArgument`: `the cursor provided does not
  have the same arguments as the original API call`. The lists asked each batch for one past the
  remaining cap, so the limit shrank along a cursor. Every batch now asks for 1,000, and a list is
  refused once its count passes the cap. The suite's case "a cap reached along a cursor lists or
  refuses whole", in `TestSharedWithMeIsExact`, follows a real cursor past one batch under a cap.

## How the lists are computed

Each list asks SpiceDB about the caller, then reads the tree in PostgreSQL with the answers bound as
arguments; nothing copies a relationship ([package lists](../internal/lists/doc.go)).

- **A directory page:** one check of `open` on the directory and one bulk check of `open` and
  `manage` on its restricted children ([`DirectoryPage`](../internal/lists/service.go)).
  **Documented:** SpiceDB v1.58.0 refuses a bulk check of more than 10,000 items
  ([`maxBulkCheckCount`](https://github.com/authzed/spicedb/blob/v1.58.0/internal/services/v1/bulkcheck.go#L46)),
  so a directory with more than 5,000 restricted children can't be listed until the check is split.
- **Shared with me:** the `granted` lookup on directories and files
  ([`SharedWithMe`](../internal/lists/service.go)).
- **Search:** the `granted` and `owned` lookups, expanded down the tree in SQL
  ([`Search`](../internal/lists/service.go)).

## The run

- **Environment:** SpiceDB v1.58.0 and PostgreSQL 19.0, each in Docker, on one machine with 22 CPUs
  and 30 GiB of memory, on 2026-12-15. The run's wall time was 158 seconds; loading took 43.
- **Dataset:** seed 20261215 with the dataset's default options
  ([package dataset](../internal/dataset/doc.go)): 100,000 items, 10,000 directories (500 of them
  restricted) and 90,000 files, at most 12 levels deep; 1,000 users in 104 groups; 21,102 grants. The named
  readers hold 1, 100, 1,000, and 10,000 grants, the second and fourth through two nested groups,
  and the root's viewer holds `viewer` on the root alone.
- **Method:** for each reader, one warm-up run of every measure, not counted, then 20 runs of
  each, every one under `minimize_latency`, as lists run in use; each run gave the warm-up's result
  sizes. p50, p95, and max are by nearest rank ([package measure](../internal/measure/doc.go)).
- **Measures:** `LookupResources` on `granted` and on `view`, each on directories and files,
  followed whole in batches of 1,000; `view` is the baseline, unbounded under a grant on the root.
  The lists are each first page at the default size of 50, with the list's total. The directory is
  the root for the root's viewer and, for each other reader, the directory it may open with the most
  children; the reader with one grant, on a file, can open none. The search term is "7", which
  40,951 of the 100,000 names hold.

## The figures

| Reader | Measure | Subject | Result | p50 ms | p95 ms | max ms |
|---|---|---|---|--:|--:|--:|
| 1 grant | LookupResources granted | directory and file | 1: 0 directories, 1 file | 1.3 | 2.1 | 2.2 |
| 1 grant | LookupResources view | directory and file | 1: 0 directories, 1 file | 0.7 | 1.6 | 2.0 |
| 1 grant | directory page | — | — | — | — | — |
| 1 grant | shared with me | — | first page 1, total 1 | 1.1 | 2.2 | 2.4 |
| 1 grant | search | "7" | first page 1, total 1 | 59.6 | 75.4 | 79.3 |
| 100 grants, through 2 nested groups | LookupResources granted | directory and file | 100: 14 directories, 86 files | 2.1 | 3.1 | 8.7 |
| 100 grants, through 2 nested groups | LookupResources view | directory and file | 439: 33 directories, 406 files | 3.4 | 4.6 | 4.7 |
| 100 grants, through 2 nested groups | directory page | /d68/d69/d232/d345/d459/d506 (19 children) | first page 19, total 19 | 1.7 | 2.6 | 2.7 |
| 100 grants, through 2 nested groups | shared with me | — | first page 50, total 100 | 1.8 | 2.7 | 3.2 |
| 100 grants, through 2 nested groups | search | "7" | first page 50, total 176 | 99.8 | 103.2 | 105.7 |
| 1,000 grants | LookupResources granted | directory and file | 1,000: 113 directories, 887 files | 5.7 | 7.5 | 8.3 |
| 1,000 grants | LookupResources view | directory and file | 11,682: 1,079 directories, 10,603 files | 55.2 | 77.5 | 151.0 |
| 1,000 grants | directory page | /d5/d7/d13/d127/d401 (21 children) | first page 21, total 21 | 1.2 | 2.5 | 2.7 |
| 1,000 grants | shared with me | — | first page 50, total 1,000 | 8.3 | 15.0 | 15.6 |
| 1,000 grants | search | "7" | first page 50, total 4,850 | 249.9 | 256.0 | 258.1 |
| 10,000 grants, through 2 nested groups | LookupResources granted | directory and file | 10,000: 1,027 directories, 8,973 files | 40.8 | 52.1 | 104.9 |
| 10,000 grants, through 2 nested groups | LookupResources view | directory and file | 45,732: 4,027 directories, 41,705 files | 307.4 | 865.1 | 875.0 |
| 10,000 grants, through 2 nested groups | directory page | /d5/d9/d10/d89/d363/d1346/d3218 (22 children) | first page 22, total 22 | 1.4 | 5.6 | 6.1 |
| 10,000 grants, through 2 nested groups | shared with me | — | first page 50, total 10,000 | 63.7 | 125.2 | 143.8 |
| 10,000 grants, through 2 nested groups | search | "7" | first page 50, total 18,730 | 1040.2 | 1100.3 | 1104.8 |
| the root's viewer | LookupResources granted | directory and file | 1: 1 directory, 0 files | 0.9 | 1.5 | 3.2 |
| the root's viewer | LookupResources view | directory and file | 61,450: 6,133 directories, 55,317 files | 341.9 | 1018.9 | 1066.3 |
| the root's viewer | directory page | / (19 children) | first page 18, total 18 | 1.6 | 3.7 | 4.3 |
| the root's viewer | shared with me | — | first page 1, total 1 | 0.9 | 3.9 | 4.4 |
| the root's viewer | search | "7" | first page 50, total 25,067 | 107.6 | 125.6 | 136.6 |

- **Observed:** "shared with me" grows with the caller's grants, to 64 ms at p50 for 10,000; the
  `granted` lookup alone takes 41 ms at p50 for the same reader.
- **Observed:** search grows with what the caller may view: 1,040 ms at p50 for the reader with
  10,000 grants, whose search walks 18,730 matches of 45,746 viewable items, and 108 ms for the
  root's viewer, whose walk starts at one directory.
- **Observed:** a directory page stays under 6 ms at p95 for every reader, since it asks one check
  and at most one bulk check.
