# The lists at 100,000 items

This page records how exact the lists are, and how long SpiceDB's lookups and each list take, on
one 100,000-item tree. Each entry is marked:

- **Documented**: SpiceDB's documentation or source says so, at the link.
- **Observed**: a named test of the [integration suite](../integration), which
  `mise run test:integration` runs, or the [measure program](../cmd/measure), which
  `mise run measure` runs. Both run against SpiceDB v1.58.0 on PostgreSQL 19.0. An entry
  says so when its test runs against a stub instead, under `mise run check`.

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
- **Observed:** at 100,000 items, every list of every reader matches SpiceDB's own checks, page by
  page. The checks are untimed and at least as fresh as the load. For each reader,
  `CheckBulkPermissions` answers `granted` and `open` on all 100,001 items, the root included, and
  `manage` on the 500 restricted directories. The measure program walks each list at 1,000 a page
  and compares every entry and every page's total with those answers:
  - "Shared with me" holds the items that check `granted`.
  - The search for the empty term holds the items that check `open` and, by name only, the
    restricted directories that check `manage` and not `open`.
  - Each of the 10,001 directory pages holds the children that pass the same checks as search. A
    directory that checks no on `open` refuses the reader with `ErrNotFound`, and no other does.
  - Each list is ordered by name, byte by byte, then kind, then id.

  Every reader passed:

| Reader | Shared with me: pages, entries | Search for "": pages, entries (name only) | Directory pages: directories, pages, entries | Refused |
|---|--:|--:|--:|--:|
| 1 grant | 1, 1 | 1, 1 (0) | 0, 0, 0 | 10,001 |
| 100 grants, through 2 nested groups | 1, 100 | 1, 439 (0) | 33, 33, 339 | 9,968 |
| 1,000 grants | 1, 1,000 | 12, 11,748 (66) | 1,079, 1,079, 10,817 | 8,922 |
| 10,000 grants, through 2 nested groups | 10, 10,000 | 46, 45,746 (14) | 4,027, 4,027, 39,741 | 5,974 |
| the root's viewer | 1, 1 | 62, 61,450 (0) | 6,133, 6,133, 61,449 | 3,868 |

- **Observed:** the first run found a bug, fixed within the design. "Shared with me" and search
  failed for the reader with 10,000 grants with `InvalidArgument`: `the cursor provided does not
  have the same arguments as the original API call`. The lists asked each batch for one past the
  remaining cap, so the limit shrank along a cursor. Every batch now asks for 1,000, and a list is
  refused once its count passes the cap. The suite's case "a cap reached along a cursor lists or
  refuses whole", in `TestSharedWithMeIsExact`, follows a real cursor past one batch under a cap.

## How the lists are computed

Each list asks SpiceDB about the caller through `go-access`, then reads the tree in PostgreSQL with
the answers bound as arguments; nothing copies a relationship
([package lists](../internal/lists/doc.go)).

- **A directory page:** one check of `open` on the directory and one bulk check of `open` and
  `manage` on its restricted children ([`DirectoryPage`](../internal/lists/service.go)).
  **Documented:** SpiceDB v1.58.0 refuses a bulk check of more than 10,000 items
  ([`maxBulkCheckCount`](https://github.com/authzed/spicedb/blob/v1.58.0/internal/services/v1/bulkcheck.go#L46)),
  so past 5,000 restricted children the SpiceDB provider splits the check into batches that read at
  one revision ([Bulk checks](libraries.md#bulk-checks)). **Observed:** a directory with 5,100
  restricted children lists whole for an owner above it, who sees some by name only, and for a
  viewer above it, from whom those are hidden (`TestADirectoryPastOneBulkCheckListsWhole`).
- **Shared with me:** the `granted` lookup on directories and files
  ([`SharedWithMe`](../internal/lists/service.go)).
- **Search:** the `granted` and `owned` lookups, expanded down the tree in SQL
  ([`Search`](../internal/lists/service.go)).

[`Authority.Gather`](../go-access/gather.go) follows each lookup to its end, in pages of the most
one lookup returns, 1,000 for SpiceDB. A list refuses a caller past its cap of grants, 10,000 by
default. Granted directories and files count together against it, and search counts owned
directories apart. A caller at the cap lists whole, even when directories alone fill it.
**Observed:** `TestSharedWithMeRefusesPastTheCap` and `TestSearchCountsOwnedApartAgainstTheSameCap`
check each side of the cap against a stub.

## The run

- **Environment:** SpiceDB v1.58.0 and PostgreSQL 19.0, each in Docker, on one machine with 22 CPUs
  and 30 GiB of memory, on 2026-12-15. The run's wall time was 321 seconds; loading took 42.
- **Connection pool:** the measure program opens PostgreSQL through go-database, with 32 open and 32
  idle connections. This page's figures come from an earlier pool, which had 32 idle connections and
  no limit on open ones. A rerun on the current pool gave the same result sizes and verdict, and
  loaded in 45 seconds.
- **Dataset:** seed 20261215 with the dataset's default options
  ([package dataset](../internal/dataset/doc.go)): 100,000 items, 10,000 directories (500 of them
  restricted) and 90,000 files, at most 12 levels deep; 1,000 users in 104 groups; 21,102 grants.
  The named readers hold 1, 100, 1,000, and 10,000 grants, the second and fourth through two
  nested groups, and the root's viewer holds `viewer` on the root alone.
- **Method:** for each reader, one warm-up run of every measure, not counted, then 20 runs of
  each, every one under `minimize_latency`, as lists run in use. Every timed run returned the
  warm-up's result sizes. p50, p95, and max are by nearest rank
  ([package measure](../internal/measure/doc.go)).
- **Measures:** `LookupResources` on `granted` and on `view`, each on directories and files,
  followed whole in batches of 1,000; `view` is the baseline, unbounded under a grant on the root.
  Each list measure is the list's first page at the default size of 50, with its total. The
  directory is the root for the root's viewer and, for each other reader, the directory it may open
  with the most children; the reader with one grant, on a file, can open none. The search term is "7", which
  40,951 of the 100,000 names hold.

## The figures

| Reader | Measure | Subject | Result | p50 ms | p95 ms | max ms |
|---|---|---|---|--:|--:|--:|
| 1 grant | LookupResources granted | directory and file | 1: 0 directories, 1 file | 1.4 | 2.0 | 2.4 |
| 1 grant | LookupResources view | directory and file | 1: 0 directories, 1 file | 0.9 | 1.6 | 1.7 |
| 1 grant | directory page | — | — | — | — | — |
| 1 grant | shared with me | — | first page 1, total 1 | 1.8 | 2.7 | 3.2 |
| 1 grant | search | "7" | first page 1, total 1 | 53.3 | 56.5 | 59.1 |
| 100 grants, through 2 nested groups | LookupResources granted | directory and file | 100: 14 directories, 86 files | 1.8 | 2.5 | 2.7 |
| 100 grants, through 2 nested groups | LookupResources view | directory and file | 439: 33 directories, 406 files | 3.1 | 11.0 | 13.6 |
| 100 grants, through 2 nested groups | directory page | /d68/d69/d232/d345/d459/d506 (19 children) | first page 19, total 19 | 1.2 | 1.9 | 3.1 |
| 100 grants, through 2 nested groups | shared with me | — | first page 50, total 100 | 2.0 | 2.8 | 11.4 |
| 100 grants, through 2 nested groups | search | "7" | first page 50, total 176 | 74.6 | 79.3 | 82.1 |
| 1,000 grants | LookupResources granted | directory and file | 1,000: 113 directories, 887 files | 4.4 | 4.8 | 5.4 |
| 1,000 grants | LookupResources view | directory and file | 11,682: 1,079 directories, 10,603 files | 52.7 | 65.4 | 76.6 |
| 1,000 grants | directory page | /d5/d7/d13/d127/d401 (21 children) | first page 21, total 21 | 1.1 | 1.4 | 1.5 |
| 1,000 grants | shared with me | — | first page 50, total 1,000 | 8.1 | 10.4 | 11.2 |
| 1,000 grants | search | "7" | first page 50, total 4,850 | 93.4 | 96.8 | 100.7 |
| 10,000 grants, through 2 nested groups | LookupResources granted | directory and file | 10,000: 1,027 directories, 8,973 files | 44.1 | 135.5 | 136.0 |
| 10,000 grants, through 2 nested groups | LookupResources view | directory and file | 45,732: 4,027 directories, 41,705 files | 301.9 | 925.1 | 926.1 |
| 10,000 grants, through 2 nested groups | directory page | /d5/d9/d10/d89/d363/d1346/d3218 (22 children) | first page 22, total 22 | 1.4 | 3.7 | 5.8 |
| 10,000 grants, through 2 nested groups | shared with me | — | first page 50, total 10,000 | 62.5 | 73.9 | 129.6 |
| 10,000 grants, through 2 nested groups | search | "7" | first page 50, total 18,730 | 1032.4 | 1122.0 | 1133.5 |
| the root's viewer | LookupResources granted | directory and file | 1: 1 directory, 0 files | 1.1 | 1.6 | 3.8 |
| the root's viewer | LookupResources view | directory and file | 61,450: 6,133 directories, 55,317 files | 361.9 | 1020.6 | 1100.3 |
| the root's viewer | directory page | / (19 children) | first page 18, total 18 | 1.6 | 3.0 | 3.5 |
| the root's viewer | shared with me | — | first page 1, total 1 | 0.9 | 2.1 | 2.4 |
| the root's viewer | search | "7" | first page 50, total 25,067 | 104.1 | 112.6 | 126.6 |

- **Observed:** "shared with me" grows with the caller's grants, to 63 ms at p50 for 10,000; the
  `granted` lookup alone takes 44 ms at p50 for the same reader.
- **Observed:** search grows with the caller's grants, the walk's starting points, more than with
  what the caller may view: 1,032 ms at p50 for the reader with 10,000 grants, who may view 45,746
  items, and 104 ms for the root's viewer, whose one grant reaches 61,450.
- **Observed:** in this run, a directory page took at most 3.7 ms at p95 for any reader, since it
  asks one check and at most one bulk check; the p95 varies between runs, and an earlier run
  measured 6.6 ms.
