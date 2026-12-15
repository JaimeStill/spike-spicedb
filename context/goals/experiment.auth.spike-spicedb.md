# goal · experiment.auth.spike-spicedb

- **State:** idle
- **Task:** none
- **Branch:** none

## Tasks

1. [x] foundation
2. [x] access-model
3. [ ] lists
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

## Pending edits
