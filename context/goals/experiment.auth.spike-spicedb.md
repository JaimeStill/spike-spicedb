# goal · experiment.auth.spike-spicedb

- **State:** idle
- **Task:** none
- **Branch:** none

## Tasks

1. [x] foundation
2. [x] access-model
3. [x] lists
4. [ ] library-design
5. [ ] libraries
6. [ ] service
7. [ ] proof
8. [ ] answer

## Decisions

- setup: the domain is directories and files on `blobfs`; rejected the units and documents of `spike-access-model`, which carry its model's shape.
- setup: the libraries start as nested modules of this repository and graduate only once the answer is accepted.
- foundation: PostgreSQL stays at its latest, 19.0, although 18 is the latest SpiceDB v1.57.2 lists as tested.
- access-model: rejected an `inherits` flag that inheriting requires, with `&`, in place of `access_parent`: it needs a `user:*` wildcard.
- lists: "shared with me" and search start from `LookupResources` on `granted`; rejected `LookupResources` on `view` (unbounded under a grant on the root), a SQL page filtered by `CheckBulkPermissions` (no exact total), Materialize (AuthZed Dedicated only), and OpenFGA's `ListObjects` (capped).
- lists: rejected a closure table; the recursive query over blobfs's `parent_id` stands unless measurements require one.
- lists: the seeded tree-and-grants generator here replaces spike-access-model's `dataset`, which models units and documents and has no tag; `proof` reuses it.
- lists: exactness here is checked against SpiceDB's own bulk checks; the independent evaluator and the 1M-item scale are left to `proof`.
- lists: the stop is exactness or an error or truncation at 10,000 grants, never latency.
- lists: a directory page's bulk check stays unbatched, failing past 5,000 restricted children (SpiceDB's 10,000-item cap); `library-design` decides batching, and the tree's idle-pool size.

## Pending edits
