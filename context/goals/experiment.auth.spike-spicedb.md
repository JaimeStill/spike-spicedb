# goal · experiment.auth.spike-spicedb

- **State:** building
- **Task:** lists
- **Branch:** lists

## Tasks

1. [x] foundation
2. [x] access-model
3. [ ] lists
4. [ ] library-design
5. [ ] libraries
6. [ ] service
7. [ ] proof
8. [ ] answer

## Task brief · lists

**Problem**

Evidence item 2 asks whether lists can be exact without a copy of SpiceDB's relationships. No list
exists yet, and SpiceDB's own lookup hasn't been measured. Until both are done, `library-design`
can't know what `go-access/postgres`'s list filter has to be, and the spike can't know whether it
must stop for OpenFGA.

**Behaviors**

1. SpiceDB runs at v1.58.0, whose LookupResources default is `lr3`. The ontology and setup pages
   name that version, and their observed facts hold against it.
2. PostgreSQL records each restricted directory as one row, keyed to its blobfs directory. An
   absent row means the directory inherits. Restrict and unrestrict write that row in the order
   the ontology documents, and PostgreSQL stores no SpiceDB relationship.
3. A seeded generator builds a tree of directories and files with restricted directories, users,
   nested groups, and grants. It writes the tree to PostgreSQL and the relationships to SpiceDB by
   bulk import. It names readers with 1, 100, 1,000, and 10,000 grants, and one with a grant on
   the root. The same seed gives the same data.
4. A directory page is refused, as not found, unless the caller may `open` the directory. If the
   caller may, the page lists:
   - every file and inheriting subdirectory;
   - every restricted subdirectory the caller may `open`;
   - by name only, every restricted subdirectory the caller may `manage` but not `open`.

   SpiceDB gets one check on the directory and one bulk check over its restricted children. Pages
   are ordered by name and continue by cursor, and each carries an exact total.
5. "Shared with me" lists each item the caller holds a grant on, directly or through nested
   groups, once. One `LookupResources` on `granted`, with a limit and a cursor, finds the items,
   and SQL pages them by name with an exact total.
6. Search matches a case-insensitive substring of a name across everything the caller can view.
   SQL expands down the tree from the caller's `granted` result with a recursive query, stopping
   at restricted directories other than granted ones, and then filters by name. Search also
   returns, by name only, the restricted directories it can't view beneath the caller's owner
   grants. A new permission over `owner` alone finds them. Pages and totals work as in
   behavior 4.
7. Every list uses `minimize_latency`. The caller's lookup results last only for one request, and
   nothing stores them.
8. Exactness: for every named reader, every page and total of every list equals what SpiceDB's own
   `CheckBulkPermissions` on `open` answers over every item. Name-only entries are compared
   against `manage`.
9. Measurement: on one 100,000-item tree, a program measures each named reader over 20 runs. It
   reports p50, p95, and max for:
   - `LookupResources` on `granted`;
   - `LookupResources` on `view`, as the baseline;
   - each list end to end, page plus total.

   The figures go on a results page linked from evidence item 2.
10. The stop: the spike stops for OpenFGA to be reconsidered in either of two cases:
    - a list differs from SpiceDB's answer, and no change within this design fixes it;
    - the `granted` lookup errors, or comes back truncated at 10,000 grants.

    Latency is recorded and never triggers the stop. The results page states the verdict.

**Test seams**

- The list functions, each taking a caller, a query, and a page, and returning a page with its
  total. The integration suite, connected to both PostgreSQL and SpiceDB, checks them against
  SpiceDB.
- The generator's output, which both the suite and the measurement program take.

**Slices**

1. **Upgrade.** Move SpiceDB to v1.58.0 and genproto rpc to its latest, and restate the version on
   the ontology and setup pages. Done when `mise run currency` exits 0 and both the check and the
   integration suite pass.
2. **Restricted directories and generated data.** The restricted-directory table, the generator,
   and its bulk load, with the suite connected to PostgreSQL. Demo: one seed loads the same tree
   and relationships twice, and SpiceDB refuses the root's viewer inside each restricted
   directory that PostgreSQL records.
3. **Directory pages.** Behaviors 4 and 7, with exactness (behavior 8) for directory pages. Demo:
   every reader's pages and totals match SpiceDB, including the restricted directories that the
   owners above them see by name only.
4. **Shared with me.** Behavior 5 and its exactness. Demo: each named reader's granted items,
   paged and totalled, match SpiceDB.
5. **Search.** The `owner`-only permission and its assertions, and behavior 6 with its exactness.
   Demo: a substring search by the root's viewer, a nested-group reader, and an owner above a
   restricted directory matches SpiceDB.
6. **Measurement and verdict.** Behaviors 9 and 10. The program runs through its own mise task,
   not inside the `-race` suite, and writes the results page. Demo: the task prints the table, and
   the page states the stop verdict.

**Out of scope**

- Everything that belongs to `proof`: the independent evaluator, the 1M-item run, failures of
  either store, the delay after a revoke, and operating cost.
- The `go-access` interfaces and modules, which belong to `library-design` and `libraries`.
- The service and its HTTP surface.
- A closure table and a trigram index, unless the measurements require them.
- LookupResources response batching, which no released authzed-go supports.

**Door**

Two-way: the spike releases nothing, and every piece stays inside this repository.

## Progress

slices 6/6 committed · standards done · spec done (round 2) · editor —
- slice 1: left the setup page's `minimize_latency` freshness observation as is; a re-probe missed writes on v1.57.2 and v1.58.0 alike. For `proof`, which measures the delay after a revoke.
- slice 6: the first 100,000-item run failed "shared with me" and search for the 10,000-grant reader: the lists shrank a lookup's limit mid-cursor, which SpiceDB refuses. A bug within the design, not a stop; slice 6 fixes it and reruns.
- spec round 1: behavior 8 compared only totals at 100,000 items; closed by comparing every page of every list for every named reader. The freshness-token option stays as API rule 4's seam.

## Decisions

- setup: the domain is directories and files on `blobfs`; rejected the units and documents of `spike-access-model`, which carry its model's shape.
- setup: the libraries start as nested modules of this repository and graduate only once the answer is accepted.
- foundation: PostgreSQL stays at its latest, 19.0, although 18 is the latest SpiceDB v1.57.2 lists as tested.
- access-model: rejected an `inherits` flag that inheriting requires, with `&`, in place of `access_parent`: it needs a `user:*` wildcard.
- lists: "shared with me" and search take `LookupResources` on `granted`, then expand over the tree in SQL; rejected `LookupResources` on `view` (unbounded under a grant on the root), a SQL page filtered by `CheckBulkPermissions` (no exact total), Materialize (AuthZed Dedicated only), and OpenFGA's `ListObjects` (capped).
- lists: a directory page is a check of `open` on the directory, then SQL, then one bulk check of `open` and `manage` over its restricted children.
- lists: the owners above a restricted directory see it by name only, through `manage` on directory pages and an `owner`-only permission in search.
- lists: PostgreSQL keeps one row per restricted directory, keyed to blobfs, and an absent row means the directory inherits; lists trust it.
- lists: the tree is expanded by a recursive query over blobfs's `parent_id`; a closure table is rejected unless measurements require it.
- lists: "shared with me" is the granted items themselves; search is a case-insensitive substring match, expanding down from grants and then filtering.
- lists: lookup results live only for one request; nothing stores them.
- lists: the seeded tree-and-grants generator here replaces spike-access-model's `dataset`, which models units and documents and has no tag; `proof` reuses it.
- lists: exactness here is checked against SpiceDB's own bulk checks; the independent evaluator and the 1M-item scale are left to `proof`.
- lists: the stop is exactness or an error or truncation at 10,000 grants, never latency.

## Pending edits
