# goal · experiment.auth.spike-spicedb

- **State:** brief ready
- **Task:** foundation
- **Branch:** foundation

## Tasks

1. [ ] foundation
2. [ ] access-model
3. [ ] lists
4. [ ] library-design
5. [ ] libraries
6. [ ] service
7. [ ] proof
8. [ ] answer

## Task brief · foundation

**Problem**

Nothing here runs SpiceDB yet, and the model and the libraries should come from using it, not from
its documentation.

**Behaviors**
1. One command starts SpiceDB and PostgreSQL and waits until both are healthy. SpiceDB stores its
   data in a database of its own on that server. Other commands stop them, with or without deleting
   their data.
2. The schema defines users, nested groups, directories, and files, with the permissions
   [the access model](../access-model.md#access) plans.
3. The check validates the schema against written assertions, allowed and refused, without a running
   service. A wrong assertion fails it.
4. A program creates a directory tree with files through `blobfs`, writes the matching relationships
   and grants, and prints each check's expected and actual answer. It exits nonzero on a mismatch.
5. Its scenario covers an inherited read, a read through a nested group, a restricted directory that
   refuses an inherited reader and admits its own, and an owner above it who manages but can't read.
6. Running it twice gives the same result and no error.
7. A revoked grant is refused on the next check that carries the revoke's token.
8. A page under `docs/` records SpiceDB's limits on object IDs and write batches, and what setup
   showed, each marked as documented or observed.

**Test seams**
- The schema's assertions, run by SpiceDB's validator.
- The program's scenario against a running SpiceDB and PostgreSQL.

**Slices**
1. The stack starts, and the schema validates in the check.
2. The program builds the tree, writes relationships, and checks the scenario.
3. Revocation with a token, and the findings page.

**Out of scope**
- Any library, HTTP service, or list query.
- Generated data, failure handling between the stores, and measurements.

**Door**

Two-way. Nothing is released.

## Progress

slices 3/3 committed · standards done (758ae21, c5a7c99) · spec done, 1 gap closed · editor done
- redirect, brief 1: `mise run scenario` starts with a matrix of each user's permissions: done (ecd222f, 70ccf13), spec closed

## Decisions

- setup: the domain is directories and files on `blobfs`; rejected the units and documents of `spike-access-model`, which carry its model's shape.
- setup: the libraries start as nested modules of this repository and graduate only once the answer is accepted.
- foundation: PostgreSQL stays at its latest, 19.0, although 18 is the latest SpiceDB v1.57.2 lists as tested.
- foundation: there are no Go tests yet; the first integration suite adds its build tag to vet, fix, and lint in `scripts/check.sh`.

## Pending edits
