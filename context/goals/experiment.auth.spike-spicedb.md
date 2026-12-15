# goal · experiment.auth.spike-spicedb

- **State:** building
- **Task:** access-model
- **Branch:** access-model

## Tasks

1. [x] foundation
2. [ ] access-model
3. [ ] lists
4. [ ] library-design
5. [ ] libraries
6. [ ] service
7. [ ] proof
8. [ ] answer

## Task brief · access-model

**Problem**

The first schema answers one example tree, and no test covers how it changes: no move, no
restricting or unrestricting an existing directory, no deletion, no nested groups more than one
level deep, and no check near SpiceDB's depth limit. Round 1 settled the model. This task proves
the schema holds that model before `lists` and `library-design` build on it. If it can't, the spike
stops so OpenFGA can be reconsidered.

**Behaviors**

1. A directory has two links: `parent`, the directory above it, and `access_parent`, the same
   directory, present only when it inherits. A file has `parent` alone. `manage` always follows
   `parent`. `view` and `edit` follow `access_parent`.
2. The schema names one permission for each operation, each defined from `view`, `edit`, or
   `manage`:
   - `view` covers opening an item.
   - `edit` covers creating in a directory, renaming, and changing contents. It is also needed on
     a move's destination.
   - `manage` covers sharing, restricting, unrestricting, moving, and deleting.
   Each operation's permission gives the answers that its base permission gives.
3. Access only adds. It flows down until a restricted directory, which uses its own grants alone.
   This holds for a restricted directory inside another restricted directory, and for a file
   grant inside a restricted directory.
4. An owner above a restricted directory manages it and everything in it, and reads nothing in it.
   Once it grants itself access, it reads it.
5. Service-wide access is a grant on the root. No other role reaches inside a restricted
   directory.
6. A member of a group nested to any allowed depth gets what the outermost group was granted.
7. Restricting an existing directory removes only its `access_parent`. Afterward the readers
   above it are refused, as are those inherited by everything beneath it. Unrestricting writes
   the same link back, and they are allowed again. Each check carries the write's token.
8. Moving an item replaces both its links in one write. Afterward:
   - The readers of the old place are refused, and those of the new place are allowed.
   - An `access_parent` left behind at the old place would leak access. A test demonstrates the
     leak, and the one-write move prevents it.
9. Each change that spans both stores, if it stops partway, leaves less access, never more:
   - Restrict removes the link in SpiceDB first.
   - Unrestrict adds it last.
   - A move removes the old links, then adds the new ones.
   The suite checks the state after the first write alone, for each of the three.
10. A grant and a revoke each take effect at the next check that carries their token.
11. Deletion leaves no access behind:
    - A deleted file's or directory's relationships are removed, and a deleted user's grants are
      removed.
    - A deleted group loses its members first, then its grants. A group deletion stopped
      between those two writes gives too little access.
12. Depth. At SpiceDB's default limit of 50 steps:
    - At 32 directory levels with 10 nested groups, every operation's permission answers
      correctly.
    - The measured boundary matches the cost of each step: each directory level and each group
      costs one, and viewing a file costs four more. Past the boundary, a check returns a
      depth-exceeded error, not a refusal.
    - A user outside a chain that is too deep, and a group inside itself, both get that error.
    - A user with a valid shallow grant, beside a chain that is too deep, is checked many times
      (at least 200), and the results are recorded whichever way they fall.
13. An ontology page records the model as tested:
    - the types, relations, and permissions, and each operation's permission;
    - the write order for each change, and that PostgreSQL decides placement and restriction when
      the stores disagree;
    - the depth figures, with the caps of 32 levels and 10 nested groups;
    - what the depth test observed.
    The access model note keeps only what the page doesn't prove, and the evidence's first item
    links to the page.

**Test seams**

- The schema's assertions, which `mise run check` validates without a running service. They
  cover every behavior that a fixed set of relationships can show (1–6).
- A Go integration suite behind its own build tag. It reaches the running SpiceDB through
  authzed-go, and covers what needs writes or more than 25 steps (7–12). The check vets, fixes,
  and lints it with its tag. A mise task starts a stack of its own, under a second compose project
  name and on ports of its own, runs the suite, and removes that stack and its data whatever the
  result; it never touches the development stack. The suite writes UUIDs unique to each test.

**Slices**

1. **The full schema.** The per-operation permissions are added, and the assertions cover
   behaviors 1–6:
   - a restricted directory inside another restricted one;
   - a file grant inside a restricted directory;
   - groups nested 3 deep;
   - an owner above that granted itself access, and one that didn't;
   - service-wide access through the root;
   - every operation's permission, allowed and refused.

   Demo: `mise run check`.
2. **The integration suite and the depth limit.** The tag, the mise task, and the check's tagged
   gates, with behavior 12 as the first tests. Demo: the suite prints the measured boundary and
   the counts from the shallow-grant trials.
3. **Changes over time.** Behaviors 7–11 against the running stack, each check carrying its
   write's token. Demo: the suite passes, and the partway states show less access.
4. **The ontology page.** Behavior 13. The access model note is trimmed to what remains open, and
   the evidence links to the page. Demo: `mise run check`, with lint-context passing, and a read
   for coherence.

**Out of scope**

- Lists, "shared with me", search, the `restricted` value in PostgreSQL, and how owners above see
  that a restricted directory exists: `lists`.
- The repair, the reliable writes, and the provider's error mapping: `library-design` and
  `libraries`.
- Enforcing the caps of 32 levels and 10 nested groups, refusing a group inside itself, checking a
  move against the cap, recording an owner's grant to itself, and hooks for removing a file's or
  directory's relationships on delete: `service`.
- Changing SpiceDB's depth limit, expiring grants, and caveats.
- The scenario program stays a demo. It changes only where the schema forces it. Its checks of
  `view`, `edit`, and `manage` stay valid, and it isn't the evidence for this task.

**Door**

Two-way. Nothing is released, and the schema, the suite, and the page can all be revised.
`library-design` builds on these permissions and write orders, so changing them later means
revisiting that task.

## Progress

slices 4/4 committed · standards done · spec done (1 gap closed) · editor —
- escalation, before slice 2: the suite's mise task, development stack or its own? its own, under a second compose project, removed after each run
- decided, slice 2: a level is a directory below the root, which is level 0; measured boundary 46 for viewing a file, as derived

## Decisions

- setup: the domain is directories and files on `blobfs`; rejected the units and documents of `spike-access-model`, which carry its model's shape.
- setup: the libraries start as nested modules of this repository and graduate only once the answer is accepted.
- foundation: PostgreSQL stays at its latest, 19.0, although 18 is the latest SpiceDB v1.57.2 lists as tested.
- foundation: there are no Go tests yet; the first integration suite adds its build tag to vet, fix, and lint in `scripts/check.sh`.
- access-model: a directory keeps two links, `parent` and `access_parent`; every create and move writes both in one call. Rejected the `inherits` flag, which needs a `user:*` wildcard.
- access-model: PostgreSQL decides placement and restriction when the stores disagree; a repair rebuilds `parent` and `access_parent` from it. Grants and memberships live in SpiceDB alone.
- access-model: a change spanning both stores leaves less access if it stops: remove in SpiceDB first, add last; a move removes old links, commits, then adds new ones.
- access-model: caps are 32 directory levels and 10 nested groups at SpiceDB's default 50 steps; `service` enforces them and refuses a group inside itself.
- access-model: service-wide access is a grant on the root; no role reaches inside a restricted directory until its owner grants itself access.
- access-model: only `manage` shares, restricts, unrestricts, moves, and deletes; `edit` creates, renames, and changes contents, and is needed on a move's destination.
- access-model: the schema names one permission per operation, defined from `view`, `edit`, and `manage`.

## Pending edits
